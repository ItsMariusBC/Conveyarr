package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// The limits of a speed test. A part is what a connection asks for at a time: a
// service may count what was asked for, even if the test ends before.
const (
	testTime  = 10 * time.Second
	testBytes = 100_000_000
	testPart  = 5_000_000
)

// SpeedTest is what a service sent during a test.
type SpeedTest struct {
	At          int64 `json:"at"`
	Speed       int64 `json:"speed"` // bytes per second
	Delay       int64 `json:"delay"` // milliseconds before the first byte
	Received    int64 `json:"received"`
	Size        int64 `json:"size"`              // of the file
	Connections int   `json:"connections"`       // that the service kept until the end
	Refused     int   `json:"refused,omitempty"` // connections
	// Limit is the one of the settings, if it held the test back. Others is the
	// speed of aria2 at the same time.
	Limit  int64  `json:"limit,omitempty"`
	Others int64  `json:"others,omitempty"`
	Usual  *Usual `json:"usual,omitempty"`
}

// Usual is the speed of the real downloads.
type Usual struct {
	Average int64 `json:"average"`
	Peak    int64 `json:"peak"`
}

// SpeedTests is the test in progress, if any, and the last one of each service.
type SpeedTests struct {
	Running  string               `json:"running"`
	Received int64                `json:"received"`
	Tests    map[string]SpeedTest `json:"tests"`
}

// speedTests is guarded by the lock of the engine, but for received.
type speedTests struct {
	running  string
	received atomic.Int64
	last     map[string]SpeedTest
}

var (
	// ErrTesting means that another speed test is running.
	ErrTesting = errors.New("un test de débit est déjà en cours")
	// ErrNothingToTest means that the account has no file to download.
	ErrNothingToTest = errors.New("aucun fichier prêt sur ce compte. Le test a besoin d’un torrent terminé, et n’en ajoute jamais")
)

// SpeedTests returns the results since the start.
func (e *Engine) SpeedTests() SpeedTests {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := SpeedTests{Running: e.tests.running, Tests: map[string]SpeedTest{}}
	if out.Running != "" {
		out.Received = e.tests.received.Load()
	}
	maps.Copy(out.Tests, e.tests.last)
	return out
}

// TestSpeed downloads a part of a file that a service already has, and keeps
// nothing of it. It stops with ctx.
func (e *Engine) TestSpeed(ctx context.Context, provider string) error {
	set := e.Config.Get()
	service, key := e.Service(provider), set.Debrid(provider).Key
	if service == nil || key == "" {
		return errors.New("aucune clé enregistrée pour ce service")
	}
	e.mu.Lock()
	if e.tests.running != "" {
		e.mu.Unlock()
		return ErrTesting
	}
	e.tests.running = provider
	e.tests.received.Store(0)
	dl, rows := service.ForAccount(key), []debrid.Torrent(nil)
	for _, b := range e.boxesFor("") {
		if b.dl.ID() != provider {
			continue
		}
		if dl = b.dl; time.Since(b.seen.at) < time.Minute {
			rows = b.seen.torrents // the services block those who ask too often
		}
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.tests.running = ""
		e.mu.Unlock()
	}()

	link, size, err := testFile(ctx, dl, rows)
	if err != nil {
		return err
	}
	start := time.Now()
	limited, cancel := context.WithTimeout(ctx, testTime)
	defer cancel()
	test, err := measure(limited, dl.Name(), link, size, set, &e.tests.received)
	if err != nil {
		return err
	}
	test.Others, test.Usual = e.others(start), e.usual(provider)
	slog.Info("débit de "+dl.Name()+" mesuré", "débit", fmt.Sprintf("%.1f Mo/s", float64(test.Speed)/1e6), "réponse", time.Duration(test.Delay)*time.Millisecond, "reçu", fmt.Sprintf("%.1f Mo", float64(test.Received)/1e6))
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tests.last == nil {
		e.tests.last = map[string]SpeedTest{}
	}
	e.tests.last[provider] = test
	return nil
}

// testFile returns a link to the biggest file of the biggest torrents.
func testFile(ctx context.Context, dl debrid.Client, rows []debrid.Torrent) (link string, size int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	finished := func(rows []debrid.Torrent) []debrid.Torrent {
		return slices.DeleteFunc(slices.Clone(rows), func(t debrid.Torrent) bool {
			return !remoteComplete(t.Status, t.Percent) || state(t) == sharedFailed || t.SrvMaint
		})
	}
	ready := finished(rows)
	if len(ready) == 0 {
		if rows, err = dl.Torrents(ctx); err != nil {
			return "", 0, err
		}
		if ready = finished(rows); len(ready) == 0 {
			return "", 0, ErrNothingToTest
		}
	}
	slices.SortFunc(ready, func(a, b debrid.Torrent) int { return cmp.Compare(b.TotalSize, a.TotalSize) })
	var ids []string
	for _, t := range ready[:min(len(ready), 3)] {
		ids = append(ids, t.ID)
	}
	details, err := dl.List(ctx, ids) // may have some of them despite an error
	var best debrid.File
	for _, t := range details {
		files, _ := t.Files()
		for _, f := range files {
			if f.URL != "" && f.Percent >= 100 && f.Size > best.Size {
				best = f
			}
		}
	}
	if best.URL == "" {
		return "", 0, cmp.Or(err, ErrNothingToTest)
	}
	link, err = dl.Link(ctx, best.URL)
	return link, best.Size, err
}

// measure downloads as aria2 would, until the end of ctx or of the allowed
// bytes. Its errors never show the link: anyone who has it can use it.
func measure(ctx context.Context, name, link string, size int64, set Settings, received *atomic.Int64) (SpeedTest, error) {
	total, limit := min(size, testBytes), set.Tuning().LimitBytes()
	if limit > 0 {
		total = min(total, limit*int64(testTime/time.Second))
	}
	conns := min(int64(set.Connections), max(1, size/(int64(set.MinSplitMB)<<20)), (total+testPart-1)/testPart)

	var protocols http.Protocols
	protocols.SetHTTP1(true) // HTTP/2 would put them all in a single connection
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, Protocols: &protocols, MaxConnsPerHost: int(conns), MaxIdleConnsPerHost: int(conns), DisableCompression: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	work, stop := context.WithCancel(ctx)
	defer stop()
	start := time.Now()
	var next atomic.Int64
	var first time.Time // byte
	part := func() error {
		from := next.Add(testPart) - testPart
		if from >= total {
			stop() // with fewer connections, the end would look slower
			return nil
		}
		length := min(testPart, total-from)
		req, err := http.NewRequestWithContext(work, "GET", link, nil)
		if err != nil {
			return errors.New("lien de " + name + " invalide")
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, from+length-1))
		req.Header.Set("User-Agent", "Conveyarr")
		res, err := client.Do(req)
		if err != nil {
			if ue, ok := errors.AsType[*url.Error](err); ok {
				err = ue.Err
			}
			if strings.Contains(err.Error(), "Location") { // it shows the address too
				err = errors.New("redirection invalide")
			}
			return fmt.Errorf("%s injoignable : %w", name, err)
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusOK {
			return errors.New(name + " n’accepte pas d’envoyer seulement une partie du fichier")
		}
		if res.StatusCode != http.StatusPartialContent {
			return fmt.Errorf("%s a refusé le téléchargement (HTTP %d)", name, res.StatusCode)
		}
		body, buf := io.LimitReader(res.Body, length), make([]byte, 64<<10)
		for work.Err() == nil { // what is left in memory does not count
			n, err := body.Read(buf)
			if n > 0 {
				sum := received.Add(int64(n))
				if sum == int64(n) {
					first = time.Now()
				}
				if limit > 0 {
					select {
					case <-work.Done():
					case <-time.After(time.Until(start.Add(time.Duration(float64(sum) / float64(limit) * float64(time.Second))))):
					}
				}
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("envoi de %s interrompu : %w", name, err)
			}
		}
		return nil
	}

	errs := make([]error, conns)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			for work.Err() == nil && errs[i] == nil {
				if err := part(); work.Err() == nil {
					errs[i] = err
				}
			}
		})
	}
	ended := make(chan struct{})
	go func() {
		wg.Wait()
		close(ended)
	}()
	type point struct {
		at       time.Time
		received int64
	}
	var points []point
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for running := true; running; {
		select {
		case <-ended:
			running = false
		case now := <-tick.C:
			points = append(points, point{now, received.Load()})
		}
	}
	end := point{time.Now(), received.Load()}

	failed := slices.DeleteFunc(errs, func(err error) bool { return err == nil })
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return SpeedTest{}, ctx.Err()
	case end.received == 0 && len(failed) > 0:
		return SpeedTest{}, failed[0]
	case end.received == 0:
		return SpeedTest{}, errors.New(name + " n’a rien envoyé en " + fmt.Sprint(int(testTime.Seconds())) + " secondes")
	}
	// The connections speed up at the beginning: skip it if there is enough left.
	from := point{at: first}
	if i := slices.IndexFunc(points, func(p point) bool { return p.received >= end.received/4 }); i >= 0 && points[i].received <= end.received/2 {
		from = points[i]
	}
	test := SpeedTest{
		At: end.at.Unix(), Delay: first.Sub(start).Milliseconds(), Received: end.received, Size: size,
		Speed:       int64(float64(end.received-from.received) / max(end.at.Sub(from.at).Seconds(), 0.001)),
		Connections: int(conns) - len(failed), Refused: len(failed),
	}
	if limit > 0 && test.Speed >= limit*9/10 {
		test.Limit = limit
	}
	return test, nil
}

// others returns the average speed of aria2 since the start of a test.
func (e *Engine) others(start time.Time) int64 {
	var sum, n int64
	for _, s := range e.Speeds() {
		if s.At >= start.Add(-2*time.Second).UnixMilli() {
			sum, n = sum+s.Speed, n+1
		}
	}
	return sum / max(n, 1)
}

// usual returns the speed of the downloads of the last month, or nil if there
// were too few. The hours shared with another service do not tell their speeds
// apart.
func (e *Engine) usual(provider string) *Usual {
	e.mu.Lock()
	e.saveStats()
	e.mu.Unlock()
	var u Usual
	var received int64
	var busy float64
	err := e.db.EachHour(thisHour()-30*24, func(_ int64, raw []byte) error {
		var h hourStats
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		if slices.ContainsFunc(h.Flows, func(f Flow) bool { return f.Received > 0 && f.Provider != provider }) {
			return nil
		}
		for _, f := range h.Flows {
			received += f.Received
		}
		busy, u.Peak = busy+h.Busy, max(u.Peak, h.Peak)
		return nil
	})
	if err != nil {
		slog.Error("lecture des statistiques impossible", "err", err)
	}
	if err != nil || received < testBytes || busy == 0 {
		return nil
	}
	u.Average = int64(float64(received) / busy)
	return &u
}
