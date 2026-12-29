package engine_test

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/alldebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/premiumize"
	"github.com/ItsMariusBC/Conveyarr/internal/realdebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

type rig struct {
	*testing.T
	eng    *engine.Engine
	fake   *fakedebrid.Server
	url    string
	source string
	dir    string
	stop   func()
	remote string // RPC address of an aria2 that runs elsewhere
}

// newRig starts an engine with a real aria2 and fake debrid services.
func newRig(t *testing.T, set func(*engine.Settings)) *rig {
	t.Helper()
	t.Parallel()
	if _, err := exec.LookPath("aria2c"); err != nil {
		t.Skip("aria2c is not installed")
	}
	r := &rig{T: t, source: t.TempDir(), dir: t.TempDir()}
	r.fake = &fakedebrid.Server{Dir: r.source, Delay: 6 * time.Second}
	srv := httptest.NewServer(r.fake)
	t.Cleanup(srv.Close)
	r.url = srv.URL
	r.start(set)
	return r
}

func (r *rig) start(set func(*engine.Settings)) {
	r.Helper()
	db, err := store.Open(filepath.Join(r.dir, "test.db"))
	if err != nil {
		r.Fatal(err)
	}
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		r.Fatal(err)
	}
	if err := cfg.Update(func(s *engine.Settings) error {
		s.DebridKey, s.SeedHours = "test", 0
		if set != nil {
			set(s)
		}
		return nil
	}); err != nil {
		r.Fatal(err)
	}
	root := filepath.Join(r.dir, "downloads")
	os.MkdirAll(root, 0o777)
	ctx, cancel := context.WithCancel(context.Background())
	var aria *aria2.Client
	if r.remote != "" {
		aria = aria2.Remote(ctx, r.remote, "secret", root)
	} else if aria, err = aria2.Spawn(ctx, "aria2c", r.dir, root, func() aria2.Tuning { return cfg.Get().Tuning() }); err != nil {
		r.Fatal(err)
	}
	services := []debrid.Client{
		debridlink.New(r.url+"/api/v2", func() string { return "" }),
		torbox.New(r.url),
		alldebrid.New(r.url),
		realdebrid.New(r.url),
		premiumize.New(r.url),
	}
	r.eng, err = engine.New(db, cfg, services, aria, root)
	if err != nil {
		r.Fatal(err)
	}
	r.eng.Start(ctx)
	stopped := false
	r.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			r.eng.Wait()
			db.Close()
		}
	}
	r.Cleanup(func() { r.stop() })
}

func (r *rig) seed(name string, size int) []byte {
	r.Helper()
	data := make([]byte, size)
	src := rand.NewChaCha8([32]byte{byte(len(name)), byte(size)})
	src.Read(data)
	p := filepath.Join(r.source, name)
	os.MkdirAll(filepath.Dir(p), 0o777)
	if err := os.WriteFile(p, data, 0o666); err != nil {
		r.Fatal(err)
	}
	return data
}

func magnet(name string) (link, hash string) {
	sum := sha1.Sum([]byte(name))
	hash = hex.EncodeToString(sum[:])
	return "magnet:?xt=urn:btih:" + hash + "&dn=" + url.QueryEscape(name), hash
}

func (r *rig) add(name string) string {
	r.Helper()
	link, hash := magnet(name)
	got, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr"})
	if err != nil || got != hash {
		r.Fatalf("add %s: %v", name, err)
	}
	return hash
}

// The limits suit an idle machine. A busy one can download three times slower.
func (r *rig) until(what string, limit time.Duration, cond func() bool) {
	r.Helper()
	for end := time.Now().Add(3 * limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	r.Fatalf("timeout: %s; items: %+v", what, r.eng.List())
}

func (r *rig) phase(hash string, p engine.Phase) func() bool {
	return func() bool { v, ok := r.eng.Item(hash); return ok && v.Phase == p }
}

func (r *rig) same(rel string, want []byte) {
	r.Helper()
	got, err := os.ReadFile(filepath.Join(r.eng.Root(), rel))
	if err != nil || !bytes.Equal(got, want) {
		r.Fatalf("%s: wrong content (%d bytes, want %d): %v", rel, len(got), len(want), err)
	}
}

func TestCachedTorrent(t *testing.T) {
	r := newRig(t, nil)
	film := r.seed("Film.2020/Film.2020.mkv", 20<<20)
	subs := r.seed("Film.2020/Subs/fr.srt", 1200)
	r.seed("Film.2020/lisez-moi.txt", 10)
	r.seed("Film.2020/vide.nfo", 0)
	hash := r.add("Film.2020")
	r.until("done", 15*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film.2020/Film.2020.mkv", film)
	r.same("radarr/Film.2020/Subs/fr.srt", subs)
	r.same("radarr/Film.2020/vide.nfo", nil)
	if _, err := os.Stat(filepath.Join(r.eng.Root(), "radarr/Film.2020/lisez-moi.txt")); err == nil {
		t.Error("an ignored file was downloaded")
	}
	v, _ := r.eng.Item(hash)
	if !v.Cached || v.Progress != 1 || v.ContentPath != filepath.Join(r.eng.Root(), "radarr", "Film.2020") {
		t.Errorf("wrong view: %+v", v)
	}

	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.fake.Names(), "Film.2020") {
		t.Error("an ordinary success did not prove creation")
	}
	if left, _ := os.ReadDir(filepath.Join(r.eng.Root(), "radarr")); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

func TestSingleFileGetsFolder(t *testing.T) {
	r := newRig(t, nil)
	data := r.seed("Film.2021.mkv", 3<<20)
	hash := r.add("Film.2021.mkv")
	r.until("done", 15*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film.2021/Film.2021.mkv", data)
}

func TestManyFilesAreNotAZip(t *testing.T) {
	r := newRig(t, nil)
	for i := range 60 {
		r.seed("Big/"+string(rune('a'+i%26))+strings.Repeat("x", i/26)+".mkv", 1000+i)
	}
	hash := r.add("Big")
	r.until("done", 40*time.Second, r.phase(hash, engine.Done))
	if got, _ := os.ReadDir(filepath.Join(r.eng.Root(), "radarr/Big")); len(got) != 60 {
		t.Errorf("got %d files", len(got))
	}
}

func TestExpiredLinkIsRenewed(t *testing.T) {
	r := newRig(t, nil)
	data := r.seed("EXPIRED.mkv", 2<<20)
	hash := r.add("EXPIRED.mkv")
	r.until("done", 40*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/EXPIRED/EXPIRED.mkv", data)
	if r.fake.Calls()["/seedbox/list"] < 2 {
		t.Fatal("downloaded without refreshing the expired link")
	}
}

func TestErrorPageIsNotAFilm(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Film.mkv", 2<<20)
	hash := r.add("Film.mkv")
	// The file shrinks after the API announced its size.
	os.WriteFile(filepath.Join(r.source, "Film.mkv"), []byte("<html>maintenance</html>"), 0o666)
	r.until("size check", 20*time.Second, func() bool {
		v, _ := r.eng.Item(hash)
		if v.Phase == engine.Done {
			t.Fatal("an error page was accepted")
		}
		return strings.Contains(v.Notice, "taille inattendue")
	})
}

func TestRefusals(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.IgnoreExt = []string{"exe"} })
	var reject *engine.RejectError
	for _, name := range []string{"BANNED.film", "unknown.film"} {
		link, _ := magnet(name)
		if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &reject) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if n := len(r.eng.List()); n != 0 {
		t.Errorf("%d refused torrents kept", n)
	}
	r.seed("Virus/film.exe", 10)
	hash := r.add("Virus")
	if v, _ := r.eng.Item(hash); v.Phase != engine.Failed || v.ErrorKind != engine.FailNoFiles {
		t.Errorf("junk accepted: %+v", v)
	}
}

func TestCachedOnly(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.CachedOnly = true })
	r.seed("Film.mkv", 10)
	link, _ := magnet("Film.mkv")
	var reject *engine.RejectError
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &reject) || !strings.Contains(err.Error(), "cache") {
		t.Errorf("got %v", err)
	}
	r.seed("CACHED.mkv", 10)
	hash := r.add("CACHED.mkv")
	if v, ok := r.eng.Item(hash); !ok || !v.Cached {
		t.Error("missed cached file", v)
	}
}

func TestNeverDeletesTheUsersTorrents(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Film.mkv", 1000)
	link, _ := magnet("Film.mkv")
	if _, err := r.eng.DebridClients()[0].Add(context.Background(), debrid.Request{Magnet: link}); err != nil { // by the user
		t.Fatal(err)
	}
	hash := r.add("Film.mkv")
	r.until("done", 15*time.Second, r.phase(hash, engine.Done))
	r.eng.Delete(hash, true)
	time.Sleep(4 * time.Second)
	if !slices.Contains(r.fake.Names(), "Film.mkv") {
		t.Fatal("a torrent of the user was deleted from the seedbox")
	}
}

func TestOutageIsNotARefusal(t *testing.T) {
	r := newRig(t, nil)
	var down atomic.Bool
	down.Store(true)
	r.fake.Fault = func(*http.Request) (int, string) {
		if down.Load() {
			return 500, "internalError"
		}
		return 0, ""
	}
	r.seed("Film.mkv", 1000)
	hash := r.add("Film.mkv")
	if v, _ := r.eng.Item(hash); v.Phase != engine.Pending || v.Notice == "" {
		t.Fatalf("got %+v", v)
	}
	down.Store(false)
	r.eng.RetryAll()
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
}

func TestFloodStopsCalls(t *testing.T) {
	r := newRig(t, nil)
	r.fake.Fault = func(q *http.Request) (int, string) {
		if strings.HasSuffix(q.URL.Path, "/activity") {
			return 429, "floodDetected"
		}
		return 0, ""
	}
	r.seed("SLOW.mkv", 1000)
	r.add("SLOW.mkv")
	time.Sleep(9 * time.Second)
	if n := r.fake.Calls()["/seedbox/activity"]; n != 1 {
		t.Errorf("%d calls to a blocked endpoint", n)
	}
}

func TestRestartResumes(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.LimitKB = 4000 })
	data := r.seed("Film.mkv", 24<<20)
	hash := r.add("Film.mkv")
	r.until("some progress", 20*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > 6<<20 })
	r.stop()
	r.start(func(s *engine.Settings) { s.LimitKB = 0 })
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", data)
}

func TestPauseAndDeleteWhileDownloading(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.LimitKB = 2000 })
	r.seed("Film.mkv", 40<<20)
	hash := r.add("Film.mkv")
	r.until("some progress", 20*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > 1<<20 })
	r.eng.SetPaused(hash, true)
	time.Sleep(2 * time.Second)
	a, _ := r.eng.Item(hash)
	time.Sleep(2 * time.Second)
	if b, _ := r.eng.Item(hash); b.Completed != a.Completed || b.Speed != 0 {
		t.Errorf("still downloading while paused: %d then %d", a.Completed, b.Completed)
	}
	r.eng.SetPaused(hash, false)
	r.until("resume", 10*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > a.Completed })
	r.eng.Delete(hash, true)
	time.Sleep(1500 * time.Millisecond)
	if left, _ := os.ReadDir(filepath.Join(r.eng.Root(), ".incomplete")); len(left) != 0 {
		t.Errorf("partial files left: %v", left)
	}
}
