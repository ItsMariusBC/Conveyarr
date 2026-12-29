package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// privateTorrent builds the .torrent of a private tracker.
func privateTorrent(name string, size int) ([]byte, string) {
	data := fmt.Appendf(nil, "d4:infod6:lengthi%de4:name%d:%s12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee", size, len(name), name)
	m, err := torrent.ParseFile(data)
	if err != nil {
		panic(err)
	}
	return data, m.Hash
}

// edit changes a saved item while the engine is stopped.
func (r *rig) edit(hash string, fn func(map[string]any)) {
	r.Helper()
	db, err := store.Open(filepath.Join(r.dir, "test.db"))
	if err != nil {
		r.Fatal(err)
	}
	defer db.Close()
	var it map[string]any
	db.EachItem(func(h string, raw []byte) error {
		if h == hash {
			return json.Unmarshal(raw, &it)
		}
		return nil
	})
	fn(it)
	if err := db.PutItem(hash, it); err != nil {
		r.Fatal(err)
	}
}

func TestTorrentDeletedOnTheWebsite(t *testing.T) {
	r := newRig(t, nil)
	a, b := r.seed("SLOW.a.mkv", 2<<20), r.seed("SLOW.b.mkv", 2<<20)
	ha, hb := r.add("SLOW.a.mkv"), r.add("SLOW.b.mkv")
	time.Sleep(time.Second)
	r.fake.Delete("SLOW.a.mkv")
	r.until("the other torrent goes on", 25*time.Second, r.phase(hb, engine.Done))
	r.until("the deleted one is added again", 25*time.Second, r.phase(ha, engine.Done))
	r.same("radarr/SLOW.a/SLOW.a.mkv", a)
	r.same("radarr/SLOW.b/SLOW.b.mkv", b)
}

func TestLostTorrentKeepsFinishedFiles(t *testing.T) {
	r := newRig(t, nil)
	r.seed("SLOW.S02/E01.mkv", 1<<20)
	r.seed("SLOW.S02/E02.mkv", 1<<20)
	last := r.seed("SLOW.S02/E03.mkv", 1<<20)
	hash := r.add("SLOW.S02")
	done := func() int {
		v, _ := r.eng.Item(hash)
		n := 0
		for _, f := range v.Files {
			if f.Done {
				n++
			}
		}
		return n
	}
	r.until("first episode", 20*time.Second, func() bool { return done() >= 1 })
	before := r.fake.Calls()["/dl"]
	r.fake.Delete("SLOW.S02")
	r.until("done", 40*time.Second, func() bool {
		if done() == 0 {
			t.Fatal("the finished episode was forgotten")
		}
		return r.phase(hash, engine.Done)()
	})
	r.same("radarr/SLOW.S02/E03.mkv", last)
	if n := r.fake.Calls()["/dl"] - before; n > 4 {
		t.Errorf("%d downloads for two episodes", n)
	}
}

func TestMetadataComesLater(t *testing.T) {
	r := newRig(t, nil)
	data := r.seed("META.film/film.mkv", 2<<20)
	hash := r.add("META.film")
	if v, _ := r.eng.Item(hash); v.Phase != engine.Remote || len(v.Files) != 0 {
		t.Fatalf("got %+v", v)
	}
	r.until("done", 25*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/META.film/film.mkv", data)
}

func TestPrivateTorrentKeepsSeeding(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Private.mkv", 1000)
	r.seed("Public.mkv", 1000)
	file, private := privateTorrent("Private.mkv", 1000)
	if _, err := r.eng.Add(engine.AddRequest{File: file, Category: "radarr"}); err != nil {
		t.Fatal(err)
	}
	public := r.add("Public.mkv")
	r.until("both done", 15*time.Second, func() bool { return r.phase(private, engine.Done)() && r.phase(public, engine.Done)() })
	r.eng.Delete(private, true)
	r.eng.Delete(public, true)
	if !slices.Contains(r.fake.Names(), "Public.mkv") {
		t.Fatal("an unconfirmed public torrent was removed")
	}
	r.stop()
	r.start(nil) // the delay survives a restart
	if !slices.Contains(r.fake.Names(), "Private.mkv") {
		t.Fatal("the private torrent stopped seeding at once")
	}
	// Lowering the delay cannot turn an ordinary success into a creation.
	r.eng.Config.Update(func(s *engine.Settings) error { s.SeedPrivateHours = 0; return nil })
	r.eng.Add(engine.AddRequest{File: file, Category: "radarr"})
	r.until("done again", 15*time.Second, r.phase(private, engine.Done))
	r.eng.Delete(private, true)
	if !slices.Contains(r.fake.Names(), "Private.mkv") {
		t.Fatal("an unconfirmed private torrent was removed")
	}
}

func TestRefusalIsRemembered(t *testing.T) {
	r := newRig(t, nil)
	link, _ := magnet("BANNED.film")
	add := func(auto bool) {
		var reject *engine.RejectError
		if _, err := r.eng.Add(engine.AddRequest{Magnet: link, Automatic: auto}); !errors.As(err, &reject) {
			t.Fatalf("got %v", err)
		}
	}
	for range 4 {
		add(true)
	}
	if n := r.fake.Calls()["/seedbox/add"]; n != 1 {
		t.Errorf("Radarr's searches cost %d calls", n)
	}
	add(false)
	if n := r.fake.Calls()["/seedbox/add"]; n != 2 {
		t.Error("a manual retry must ask again")
	}
}

func TestStopDuringTheMove(t *testing.T) {
	r := newRig(t, nil)
	data := r.seed("Film.mkv", 100_000)
	hash := r.add("Film.mkv")
	r.until("done", 15*time.Second, r.phase(hash, engine.Done))
	r.stop()
	// The folder has its final name, but the database does not know it yet.
	r.edit(hash, func(it map[string]any) { it["phase"] = "local"; delete(it, "doneAt") })
	r.start(nil)
	r.until("done again", 10*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", data)
	if n := r.fake.Calls()["/dl"]; n != 1 {
		t.Errorf("downloaded %d times", n)
	}
}

func TestProgressSurvivesRestart(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.LimitKB = 3000 })
	r.seed("Film.mkv", 40<<20)
	hash := r.add("Film.mkv")
	r.until("some progress", 20*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > 4<<20 })
	r.stop()
	r.start(nil)
	if v, _ := r.eng.Item(hash); v.Completed < 4<<20 {
		t.Errorf("progress fell back to %d bytes", v.Completed)
	}
}

func TestOldDatabase(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Film.mkv", 1000)
	hash := r.add("Film.mkv")
	r.until("done", 15*time.Second, r.phase(hash, engine.Done))
	r.stop()
	db, err := store.Open(filepath.Join(r.dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	var id string
	db.EachItem(func(_ string, raw []byte) error {
		var it struct{ RemoteID string }
		json.Unmarshal(raw, &it)
		id = it.RemoteID
		return nil
	})
	db.DeleteItem(hash)
	db.PutItem(strings.Repeat("d", 40), "not an item")
	db.PutMeta("removals", []string{id}) // the format of the first version
	db.Close()
	r.start(nil)
	if len(r.fake.Names()) != 1 || len(r.eng.List()) != 0 {
		t.Fatal("legacy removal without account or provenance")
	}
}

func TestSameNameTwice(t *testing.T) {
	r := newRig(t, nil)
	data := r.seed("Film.mkv", 1000)
	dir := filepath.Join(r.eng.Root(), "radarr", "Film")
	os.MkdirAll(dir, 0o777)
	os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("keep"), 0o666)
	var paths []string
	for range 3 {
		hash := r.add("Film.mkv")
		r.until("done", 15*time.Second, r.phase(hash, engine.Done))
		v, _ := r.eng.Item(hash)
		paths = append(paths, v.ContentPath)
		r.eng.Delete(hash, false) // files stay
	}
	slices.Sort(paths)
	if len(slices.Compact(slices.Clone(paths))) != 3 {
		t.Errorf("a finished folder was overwritten: %v", paths)
	}
	for _, p := range paths {
		if got, err := os.ReadFile(filepath.Join(p, "Film.mkv")); err != nil || len(got) != len(data) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "mine.txt")); err != nil {
		t.Error("the user's folder was changed")
	}
}

func TestAria2IsStoppedOnReturn(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.LimitKB = 3000 })
	r.seed("Film.mkv", 40<<20)
	hash := r.add("Film.mkv")
	r.until("some progress", 20*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > 1<<20 })
	r.stop()
	part := filepath.Join(r.dir, "downloads", ".incomplete", hash, "Film.mkv")
	before, err := os.Stat(part + ".aria2")
	if err != nil {
		t.Fatal("the position was not saved:", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if after, err := os.Stat(part + ".aria2"); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Error("aria2 still writes after the stop")
	}
}

// Hold every range at the same offset until aria2 drops the connection.
type partialFile struct {
	*bytes.Reader
	ctx      context.Context
	withheld int
}

func (f partialFile) Read(p []byte) (int, error) {
	if n := f.Len() - f.withheld; n > 0 {
		return f.Reader.Read(p[:min(n, len(p))])
	}
	<-f.ctx.Done()
	return 0, f.ctx.Err()
}

// ARIA2_RPC_URL: the user already has an aria2.
func TestExternalAria2(t *testing.T) {
	r := newRig(t, nil)
	r.stop()

	// Each restart unlocks another third, even if a whole transfer fits between polls.
	const part = 8 << 20
	data := r.seed("Film.mkv", 3*part)
	var withheld atomic.Int64
	withheld.Store(2 * part)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if n := int(withheld.Load()); n > 0 && strings.HasPrefix(q.URL.Path, "/dl/") {
			file := partialFile{bytes.NewReader(data), q.Context(), n}
			http.ServeContent(w, q, "Film.mkv", time.Time{}, file)
			return
		}
		r.fake.ServeHTTP(w, q)
	}))
	t.Cleanup(srv.Close)
	r.url = srv.URL

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	var cmd *exec.Cmd
	launch := func() {
		cmd = exec.Command("aria2c", "--enable-rpc", fmt.Sprintf("--rpc-listen-port=%d", port), "--rpc-secret=secret", "--quiet", "--dir="+t.TempDir())
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	kill := func() { cmd.Process.Kill(); cmd.Wait() }
	r.remote = fmt.Sprintf("http://127.0.0.1:%d/jsonrpc", port)
	const limitKB = 4000
	r.start(func(s *engine.Settings) { s.LimitKB = limitKB }) // aria2 starts later
	launch()
	t.Cleanup(func() { kill() })
	r.until("connection", 10*time.Second, r.eng.Aria.Ready)
	hash := r.add("Film.mkv")
	r.until("some progress", 20*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > 2<<20 })

	// Check the limit directly instead of inferring it from an unfinished download.
	const query = `{"jsonrpc":"2.0","id":"limit","method":"aria2.getGlobalOption","params":["token:secret"]}`
	resp, err := http.Post(r.remote, "application/json", strings.NewReader(query))
	if err != nil {
		t.Fatal(err)
	}
	var opts struct{ Result map[string]string }
	err = json.NewDecoder(resp.Body).Decode(&opts)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprint(limitKB * 1000)
	if got := opts.Result["max-overall-download-limit"]; got != want {
		t.Fatalf("external aria2 speed limit: got %q bytes/s, want %s", got, want)
	}

	// That aria2 goes on alone while Conveyarr restarts, then dies.
	r.stop()
	withheld.Store(part)
	r.start(nil)
	r.until("more progress", 20*time.Second, func() bool { v, _ := r.eng.Item(hash); return v.Completed > part })
	kill()
	r.until("the loss is noticed", 10*time.Second, func() bool { return !r.eng.Aria.Ready() })
	if v, _ := r.eng.Item(hash); v.Phase != engine.Local || v.Completed >= v.Size {
		t.Fatalf("expected a partial download: %s, %d/%d bytes", v.Phase, v.Completed, v.Size)
	}
	withheld.Store(0)
	launch()
	r.until("done", 30*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", data)
}
