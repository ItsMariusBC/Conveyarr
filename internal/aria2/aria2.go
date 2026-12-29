// Package aria2 runs an aria2c process tuned for large HTTPS downloads and
// talks to it over JSON-RPC. It can also use an aria2 that runs elsewhere.
package aria2

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Tuning holds the performance settings.
type Tuning struct {
	MaxConcurrent int // files downloaded at the same time
	Connections   int // connections per file, 16 at most
	MinSplitMB    int
	LimitKB       int // global speed limit in kB/s, 0 = unlimited
	UseHead       bool
	RemoveControl bool
}

// Client is an aria2 JSON-RPC client.
type Client struct {
	url    string
	secret string
	http   *http.Client
	ready  atomic.Bool
	alloc  string
	done   chan struct{} // closed once the process and its watcher have ended
}

func newHTTP() *http.Client {
	// aria2 is local or on the LAN: never go through an outbound proxy.
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 4}}
}

// Remote uses an aria2 that is already running, and watches it until ctx ends.
func Remote(ctx context.Context, url, secret, downloadDir string) *Client {
	c := &Client{url: url, secret: secret, http: newHTTP(), alloc: Allocation(downloadDir), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		defer c.ready.Store(false)
		first := true
		for ctx.Err() == nil {
			_, err := c.Version(ctx)
			was := c.ready.Swap(err == nil)
			if err != nil && (was || first) && ctx.Err() == nil {
				slog.Warn("aria2 externe injoignable, les téléchargements attendent", "err", err)
			}
			if err == nil && !was {
				slog.Info("aria2 externe connecté")
			}
			first = false
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}()
	return c
}

// Spawn starts aria2c and keeps it running until ctx ends. tuning is read at
// every start.
func Spawn(ctx context.Context, bin, configDir, downloadDir string, tuning func() Tuning) (*Client, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("aria2c introuvable : %w", err)
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	b := make([]byte, 24)
	rand.Read(b)
	c := &Client{
		url:    fmt.Sprintf("http://127.0.0.1:%d/jsonrpc", port),
		secret: hex.EncodeToString(b),
		http:   newHTTP(),
		alloc:  Allocation(downloadDir),
		done:   make(chan struct{}),
	}
	// The secret goes through a private file, not the command line, which any
	// local user can read.
	conf := filepath.Join(configDir, "aria2.conf")
	go func() {
		defer close(c.done)
		var wait time.Duration
		stopped := false
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(max(wait*2, time.Second), 30*time.Second)
			if !stopped {
				if err := stopPrevious(ctx, conf); err != nil {
					slog.Error("arrêt de l’ancien aria2 à vérifier", "err", err)
					continue
				}
				stopped = true
			}
			if err := writeConfig(conf, c.config(port, downloadDir, tuning())); err != nil {
				slog.Error("écriture de aria2.conf impossible", "err", err)
				continue
			}
			cmd := exec.CommandContext(ctx, path, "--conf-path="+conf, "--stop-with-process="+strconv.Itoa(os.Getpid()))
			cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
			cmd.WaitDelay = 8 * time.Second
			out := &tail{}
			cmd.Stdout, cmd.Stderr = out, out
			start := time.Now()
			if err := cmd.Start(); err != nil {
				slog.Error("démarrage d'aria2 impossible", "err", err)
			} else {
				run, cancel := context.WithCancel(ctx)
				var watcher sync.WaitGroup
				watcher.Go(func() { c.waitReady(run) })
				err = cmd.Wait()
				cancel()
				watcher.Wait()
				c.ready.Store(false)
				if ctx.Err() != nil {
					return
				}
				slog.Warn("aria2 s'est arrêté, redémarrage", "err", err, "sortie", out.String())
			}
			if time.Since(start) > time.Minute {
				wait = time.Second
			}
		}
	}()
	return c, nil
}

func writeConfig(conf, content string) error {
	f, err := os.CreateTemp(filepath.Dir(conf), ".aria2-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(content)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), conf)
}

// stopPrevious stops the aria2 of a Conveyarr that was killed. aria2 takes a
// few seconds to notice it by itself, and two processes must not write to the
// same files.
func stopPrevious(ctx context.Context, conf string) error {
	raw, err := os.ReadFile(conf)
	if err != nil {
		return nil // first start, or a file left by another user
	}
	old := &Client{http: &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}}
	for line := range strings.Lines(string(raw)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "rpc-listen-port":
			old.url = "http://127.0.0.1:" + v + "/jsonrpc"
		case "rpc-secret":
			old.secret = v
		}
	}
	if old.url == "" || old.secret == "" {
		return nil
	}
	if err := old.call(ctx, nil, "aria2.forceShutdown"); Rejected(err) {
		return err
	} else if err != nil {
		return nil // it is gone, and another program may have its port
	}
	for range 50 {
		if _, err := old.Version(ctx); err != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errors.New("aria2 répond encore après la demande d’arrêt")
}

// tail keeps the end of aria2's output, to explain an unexpected stop. aria2
// also reports download errors there, but those already come through RPC.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b); n > 1000 {
		t.b = append([]byte(nil), t.b[n-1000:]...)
	}
	return len(p), nil
}

var linkRe = regexp.MustCompile(`https?://\S+`)

// String hides the links: anyone who has one can download the file.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(linkRe.ReplaceAllString(string(t.b), "[lien]"))
}

// LimitBytes returns the rate in bytes/s without aria2's binary K suffix.
func (t Tuning) LimitBytes() int64 { return int64(t.LimitKB) * 1000 }

func (c *Client) config(port int, dir string, t Tuning) string {
	lines := []string{
		"enable-rpc=true",
		"rpc-listen-all=false",
		"rpc-listen-port=" + strconv.Itoa(port),
		"rpc-secret=" + c.secret,
		"dir=" + dir,
		"max-overall-download-limit=" + strconv.FormatInt(t.LimitBytes(), 10),
		"max-concurrent-downloads=" + strconv.Itoa(t.MaxConcurrent),
		"disk-cache=64M",
		"auto-save-interval=10",
		"check-certificate=true",
		"enable-dht=false",
		"follow-torrent=false",
		"follow-metalink=false",
		"disable-ipv6=false",
		"max-download-result=1000",
		"summary-interval=0",
		"console-log-level=error",
		"download-result=hide",
	}
	return strings.Join(lines, "\n") + "\n"
}

func (c *Client) waitReady(ctx context.Context) {
	for ctx.Err() == nil {
		if _, err := c.Version(ctx); err == nil {
			c.ready.Store(true)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Wait blocks until the process that Spawn started has ended. aria2 saves the
// position of its downloads while it stops, so leaving earlier would lose the
// last seconds and let it write behind our back.
func (c *Client) Wait() {
	if c.done != nil {
		<-c.done
	}
}

// Ready reports whether aria2 answers.
func (c *Client) Ready() bool { return c.ready.Load() }

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return "aria2 : " + e.Message }

// Rejected distinguishes a refused request from a lost reply.
func Rejected(err error) bool {
	var e *rpcError
	return errors.As(err, &e) && e.Code == 1 && e.Message != "Unauthorized"
}

func (c *Client) call(ctx context.Context, out any, method string, params ...any) error {
	if method != "system.multicall" {
		params = append([]any{"token:" + c.secret}, params...)
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "c", "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("aria2 injoignable : %w", err)
	}
	defer res.Body.Close()
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil {
		return fmt.Errorf("réponse aria2 illisible : %w", err)
	}
	if r.Error != nil {
		return r.Error
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

// Version returns aria2's version.
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	err := c.call(ctx, &v, "aria2.getVersion")
	return v.Version, err
}

// Session identifies a restart even if both probes succeeded.
func (c *Client) Session(ctx context.Context) (string, error) {
	var info struct{ SessionID string }
	if err := c.call(ctx, &info, "aria2.getSessionInfo"); err != nil {
		return "", err
	}
	if info.SessionID == "" {
		return "", errors.New("identifiant de session aria2 absent")
	}
	return info.SessionID, nil
}

// ApplyTuning changes the global limits of a running aria2.
func (c *Client) ApplyTuning(ctx context.Context, t Tuning) error {
	return c.call(ctx, nil, "aria2.changeGlobalOption", map[string]string{
		"max-overall-download-limit": strconv.FormatInt(t.LimitBytes(), 10),
		"max-concurrent-downloads":   strconv.Itoa(t.MaxConcurrent),
	})
}

// Add uses a caller-supplied GID so a lost response can be reconciled.
func (c *Client) Add(ctx context.Context, gid, url, dir, out string, t Tuning) error {
	opt := map[string]string{
		"gid":                       gid,
		"pause":                     "true", // the user may pause the item during addUri
		"dir":                       dir,
		"out":                       out,
		"split":                     strconv.Itoa(t.Connections),
		"max-connection-per-server": strconv.Itoa(t.Connections),
		"min-split-size":            strconv.Itoa(t.MinSplitMB) + "M",
		"use-head":                  strconv.FormatBool(t.UseHead),
		"remove-control-file":       strconv.FormatBool(t.RemoveControl),
		"file-allocation":           c.alloc,
		"continue":                  "false", // only resume from the control file
		"allow-overwrite":           "true",
		"auto-file-renaming":        "false",
		"always-resume":             "false",
		"max-tries":                 "5",
		"retry-wait":                "3",
		"connect-timeout":           "15",
		"timeout":                   "30",
		"user-agent":                "Conveyarr",
	}
	var got string
	if err := c.call(ctx, &got, "aria2.addUri", []string{url}, opt); err != nil {
		return err
	}
	if got != gid {
		return errors.New("identifiant aria2 inattendu")
	}
	return nil
}

// Status is the state of one download.
type Status struct {
	State     string // active, waiting, paused, error, complete, removed
	Total     int64
	Completed int64
	Speed     int64
	Conns     int
	ErrorCode string
	ErrorText string
	Missing   bool // aria2 does not know this GID (it restarted)
}

// Statuses queries many downloads with one request.
func (c *Client) Statuses(ctx context.Context, gids []string) (map[string]Status, error) {
	if len(gids) == 0 {
		return nil, nil
	}
	keys := []string{"gid", "status", "totalLength", "completedLength", "downloadSpeed", "connections", "errorCode", "errorMessage"}
	calls := make([]any, len(gids))
	for i, g := range gids {
		calls[i] = map[string]any{"methodName": "aria2.tellStatus", "params": []any{"token:" + c.secret, g, keys}}
	}
	var raw []json.RawMessage
	if err := c.call(ctx, &raw, "system.multicall", calls); err != nil {
		return nil, err
	}
	out := make(map[string]Status, len(gids))
	for i, r := range raw {
		var ok []struct {
			GID, Status, TotalLength, CompletedLength, DownloadSpeed, Connections, ErrorCode, ErrorMessage string
		}
		if err := json.Unmarshal(r, &ok); err != nil || len(ok) != 1 {
			var fault rpcError
			if len(raw) == len(gids) && json.Unmarshal(r, &fault) == nil && strings.Contains(fault.Message, gids[i]) {
				out[gids[i]] = Status{Missing: true}
			}
			continue
		}
		s := ok[0]
		gid := s.GID
		if len(raw) == len(gids) {
			if gid != "" && gid != gids[i] {
				continue
			}
			gid = gids[i]
		} else if !slices.Contains(gids, gid) {
			continue
		}
		switch s.Status {
		case "active", "waiting", "paused", "error", "complete", "removed":
		default:
			continue
		}
		n := func(v string) int64 { x, _ := strconv.ParseInt(v, 10, 64); return x }
		out[gid] = Status{
			State: s.Status, Total: n(s.TotalLength), Completed: n(s.CompletedLength), Speed: n(s.DownloadSpeed),
			Conns: int(n(s.Connections)), ErrorCode: s.ErrorCode, ErrorText: s.ErrorMessage,
		}
	}
	if len(out) != len(gids) || len(raw) != len(gids) {
		return out, errors.New("réponse aria2 incomplète ou invalide")
	}
	return out, nil
}

// Pause pauses a download.
func (c *Client) Pause(ctx context.Context, gid string) error {
	return c.call(ctx, nil, "aria2.forcePause", gid)
}

// Resume resumes a paused download.
func (c *Client) Resume(ctx context.Context, gid string) error {
	return c.call(ctx, nil, "aria2.unpause", gid)
}

// Remove stops a download and waits until aria2 no longer writes to its file.
func (c *Client) Remove(ctx context.Context, gid string) error {
	refused := c.call(ctx, nil, "aria2.forceRemove", gid)
	for range 30 {
		st, err := c.Statuses(ctx, []string{gid})
		if err != nil {
			return err
		}
		s := st[gid]
		if s.Missing {
			return nil
		}
		if s.State == "removed" || s.State == "complete" || s.State == "error" {
			c.Forget(ctx, gid)
			return nil
		}
		if refused != nil {
			return refused
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errors.New("aria2 n’a pas confirmé l’arrêt du téléchargement")
}

// Forget drops the result of a finished download from aria2's memory.
func (c *Client) Forget(ctx context.Context, gid string) {
	_ = c.call(ctx, nil, "aria2.removeDownloadResult", gid)
}

// PurgeUnder removes every download that writes below dir. An aria2 that
// outlived Conveyarr may still hold downloads from the previous run.
func (c *Client) PurgeUnder(ctx context.Context, dir string) error {
	type entry struct {
		GID string `json:"gid"`
		Dir string `json:"dir"`
	}
	keys := []string{"gid", "dir"}
	// Count from the tail: aria2 may start jobs at the head between pages.
	const page = 1000
	var jobs []entry
	for offset := -1; ; offset -= page {
		var waiting []entry
		if err := c.call(ctx, &waiting, "aria2.tellWaiting", offset, page, keys); err != nil {
			return err
		}
		if waiting == nil {
			return errors.New("file d’attente aria2 illisible")
		}
		jobs = append(jobs, waiting...)
		if len(waiting) < page {
			break
		}
	}
	var active []entry
	if err := c.call(ctx, &active, "aria2.tellActive", keys); err != nil {
		return err
	}
	if active == nil {
		return errors.New("liste des téléchargements aria2 illisible")
	}
	for _, e := range append(jobs, active...) {
		if e.GID == "" || e.Dir == "" {
			return errors.New("téléchargement aria2 sans identifiant ou dossier")
		}
		if e.Dir == dir || strings.HasPrefix(e.Dir, dir+string(filepath.Separator)) {
			if err := c.Remove(ctx, e.GID); err != nil {
				return err
			}
		}
	}
	return nil
}
