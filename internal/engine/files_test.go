package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"..": "_", ".": "_", "": "_", "a/b": "a_b", `c:\x`: "c__x", "Film. ": "Film", "Amélie (2001)": "Amélie (2001)", "a\x00b": "a_b",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	long := CleanName(strings.Repeat("é", 200) + ".mkv")
	if len(long) > 230 || !strings.HasSuffix(long, "é.mkv") {
		t.Errorf("long name badly cut: %d bytes, %q", len(long), long[len(long)-10:])
	}
}

func TestPlanFiles(t *testing.T) {
	const big = 1 << 30
	plan := func(fs ...debrid.File) map[string]bool {
		out := map[string]bool{}
		for _, f := range planFiles(fs, Settings{IgnoreExt: []string{"exe", "txt"}, SkipSamples: true}) {
			out[f.Path] = !f.Skip
		}
		return out
	}
	check := func(name string, got, want map[string]bool) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
			return
		}
		for k, v := range want {
			if g, ok := got[k]; !ok || g != v {
				t.Errorf("%s: got %v, want %v", name, got, want)
			}
		}
	}
	check("shared root, junk and samples",
		plan(debrid.File{Path: "Rel/film.mkv", Size: big}, debrid.File{Path: "Rel/Sample/film-sample.mkv", Size: 1 << 20},
			debrid.File{Path: "Rel/Subs/fr.srt", Size: 9}, debrid.File{Path: "Rel/READ.TXT", Size: 9}, debrid.File{Path: "Rel/setup.exe", Size: 9}),
		map[string]bool{"film.mkv": true, "Sample/film-sample.mkv": false, "Subs/fr.srt": true, "READ.TXT": false, "setup.exe": false})
	check("a lone sample is kept", plan(debrid.File{Path: "sample.mkv", Size: 1 << 20}), map[string]bool{"sample.mkv": true})
	check("no shared root", plan(debrid.File{Path: "a/x.mkv", Size: big}, debrid.File{Path: "b/x.mkv", Size: big}),
		map[string]bool{"a/x.mkv": true, "b/x.mkv": true})
	check("traversal", plan(debrid.File{Path: "../../etc/cron.d/x.mkv", Size: big}), map[string]bool{"_/etc/cron.d/x.mkv": true})
	check("same name twice", plan(debrid.File{Path: "A.mkv", Size: big}, debrid.File{Path: "a.mkv", Size: big}),
		map[string]bool{"A.mkv": true, "a_.mkv": true})
}

func fileEngine(t *testing.T) *Engine {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cfg := &Config{db: db, s: Settings{Provider: "debridlink", DebridKey: "test"}}
	e, err := New(db, cfg, nil, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.ctx = t.Context()
	e.use(debridlink.New("http://127.0.0.1:1", func() string { return "" }))
	return e
}

// use replaces the account of an engine without any.
func (e *Engine) use(dl debrid.Client) {
	e.boxes = []*seedbox{{dl: dl, rejected: map[string]rejection{}}}
}

func writeFile(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0o640); err != nil {
		t.Fatal(err)
	}
}

func checkFile(t *testing.T, name, want string) {
	t.Helper()
	if data, err := os.ReadFile(name); err != nil || string(data) != want {
		t.Errorf("%s: got %q, %v, want %q", name, data, err, want)
	}
}

func readyItem(t *testing.T, e *Engine) *Item {
	t.Helper()
	f := &File{Path: "Subs/movie.srt", Size: 4, Percent: 100}
	it := &Item{Hash: strings.Repeat("a", 40), Name: "Film.mkv", Phase: Local, Files: []*File{f}, busy: true}
	e.items[it.Hash] = it
	writeFile(t, e.partPath(it, f), "data")
	e.fileComplete(it, f)
	return it
}

func TestPublishInventory(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	extra := filepath.Join(e.incompletePath(it.Hash), "extra")
	writeFile(t, extra, "mine")
	writeFile(t, filepath.Join(e.root, "Film.partial", "other"), "mine")
	e.finalize(it)
	if it.Phase != Done {
		t.Fatal(it.Error)
	}
	checkFile(t, filepath.Join(e.root, "Film", it.Files[0].Path), "data")
	if _, err := os.Stat(filepath.Join(e.root, "Film", "extra")); !os.IsNotExist(err) {
		t.Error("published an unlisted file")
	}
	checkFile(t, extra, "mine")
	checkFile(t, filepath.Join(e.root, "Film.partial", "other"), "mine")
}

func TestOccupiedReservation(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	it.SavePath, it.Folder = e.root, "Film"
	e.save(it)
	other := filepath.Join(e.root, "Film", it.Files[0].Path)
	writeFile(t, other, "mine")
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	got := restart.items[it.Hash]
	restart.finalize(got)
	checkFile(t, other, "mine")
	if got.Phase != Done || got.Folder == "Film" {
		t.Fatalf("reservation reused: %+v", got)
	}
	checkFile(t, filepath.Join(got.SavePath, got.Folder, got.Files[0].Path), "data")
}

func TestPublishRechecksFiles(t *testing.T) {
	for _, change := range []string{"lost", "short", "replaced", "link"} {
		t.Run(change, func(t *testing.T) {
			e := fileEngine(t)
			it := readyItem(t, e)
			name := e.partPath(it, it.Files[0])
			if err := os.Rename(name, name+".bak"); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "short":
				writeFile(t, name, "x")
			case "replaced":
				writeFile(t, name, "mine")
			case "link":
				if err := os.Symlink(name+".bak", name); err != nil {
					t.Fatal(err)
				}
			}
			e.finalize(it)
			if v, _ := e.Item(it.Hash); v.Progress == 1 || v.Completed != 0 || it.Files[0].Done {
				t.Fatalf("stale file published: %+v", v)
			}
			checkFile(t, name+".bak", "data")
		})
	}
}

func TestRestoreDownloads(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	root := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(e.root, root); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, t.TempDir()} {
		restart, err := New(e.db, e.Config, nil, nil, dir)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := restart.Item(it.Hash)
		if dir == root {
			if v.Phase != Done || v.SavePath != root {
				t.Fatalf("wrong location: %+v", v)
			}
		} else if v.Phase != Failed || v.Progress == 1 || v.Completed != 0 {
			t.Fatalf("lost download still complete: %+v", v)
		}
	}
}

func TestUnknownPartialsAreKept(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	bad := strings.Repeat("b", 40)
	if err := e.db.PutItem(bad, "unreadable"); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{bad, it.Hash, strings.Repeat("c", 40)} {
		file := filepath.Join(e.incompletePath(hash), "part.aria2")
		writeFile(t, file, "keep")
		restart.cleanOrphans()
		checkFile(t, file, "keep")
	}
}

func TestReservationMustBeSaved(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.db.Close()
	e.finalize(it)
	if it.Phase != Failed {
		t.Fatal("published despite a failed reservation")
	}
	checkFile(t, e.partPath(it, it.Files[0]), "data")
}

func TestCopyAndRecoverStage(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	f := it.Files[0]
	it.SavePath, it.SaveDir, it.Folder, it.Stage = e.root, ".", "Film", ".conveyarr-test"
	dir := filepath.Join(e.root, it.Stage)
	dst := filepath.Join(dir, f.Path)
	writeFile(t, dst, "")
	f.FinalID = partial
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(e.partPath(it, f), dst, f); err != nil {
		t.Fatal(err)
	}
	checkFile(t, dst, "data")
	st, err := os.Stat(dst)
	if err != nil || st.Mode().Perm() != 0o640 || f.FinalID != stamp(st) {
		t.Fatal("copy lost file attributes")
	}
	writeFile(t, filepath.Join(dir, "extra"), "mine")
	if _, err := New(e.db, e.Config, nil, nil, e.root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("interrupted copy left on disk")
	}
	checkFile(t, e.partPath(it, f), "data")
	checkFile(t, filepath.Join(dir, "extra"), "mine")
}

func TestPublishRejectsSymlinkParent(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	name := filepath.Dir(e.partPath(it, it.Files[0]))
	other := filepath.Join(t.TempDir(), "other")
	if err := os.Rename(name, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, name); err != nil {
		t.Fatal(err)
	}
	e.finalize(it)
	if it.Phase == Done {
		t.Error("followed a directory symlink")
	}
	checkFile(t, filepath.Join(other, "movie.srt"), "data")
}

func TestOnlyCompleteInventoryCanBePublished(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	it.Files[0].Skip = true
	e.finalize(it)
	if it.Phase == Done {
		t.Fatal("published an empty transfer")
	}
}

func TestDeleteOnlyPublishedFiles(t *testing.T) {
	for _, replace := range []bool{false, true} {
		e := fileEngine(t)
		it := readyItem(t, e)
		e.finalize(it)
		dir := filepath.Join(it.SavePath, it.Folder)
		file := filepath.Join(dir, it.Files[0].Path)
		if replace {
			if err := os.Rename(file, file+".bak"); err != nil {
				t.Fatal(err)
			}
			writeFile(t, file, "mine")
		}
		writeFile(t, filepath.Join(dir, "another/film.mkv"), "other")
		writeFile(t, filepath.Join(dir, "personal.txt"), "mine")
		if err := e.Delete(it.Hash, true); err != nil {
			t.Fatal(err)
		}
		e.wg.Wait()
		checkFile(t, filepath.Join(dir, "another/film.mkv"), "other")
		checkFile(t, filepath.Join(dir, "personal.txt"), "mine")
		if replace {
			checkFile(t, file, "mine")
		} else if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("published file was not removed")
		}
	}
}

func TestDeleteKeepsCompletedEpisodes(t *testing.T) {
	for _, phase := range []Phase{Remote, Local, Failed} {
		t.Run(string(phase), func(t *testing.T) {
			e := fileEngine(t)
			it := readyItem(t, e)
			it.Phase = phase
			later := &File{Path: "later.mkv", Size: 10, SourceID: partial}
			it.Files = append(it.Files, later)
			writeFile(t, e.partPath(it, later), "piece")
			writeFile(t, e.partPath(it, later)+".aria2", "control")
			if err := e.Delete(it.Hash, false); err != nil {
				t.Fatal(err)
			}
			e.wg.Wait()
			e.finalize(it) // already scheduled by the local loop
			checkFile(t, e.partPath(it, it.Files[0]), "data")
			for _, name := range []string{e.partPath(it, later), e.partPath(it, later) + ".aria2"} {
				if _, err := os.Stat(name); !os.IsNotExist(err) {
					t.Errorf("unfinished piece left behind: %s", name)
				}
			}
		})
	}
}

func TestDeleteNeedsDatabase(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	e.db.Close()
	if err := e.Delete(it.Hash, true); err == nil || e.item(it.Hash) != it {
		t.Error("deletion acknowledged with a closed database")
	}
	e.wg.Wait()
	checkFile(t, filepath.Join(it.SavePath, it.Folder, it.Files[0].Path), "data")
}

func TestDeleteFailureCanBeRetried(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	dir := filepath.Join(it.SavePath, it.Folder, "Subs")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if err := os.Remove(filepath.Join(dir, "movie.srt")); err == nil {
		t.Skip("can remove read-only files as root")
	}
	if err := e.Delete(it.Hash, true); err == nil || e.item(it.Hash) == nil {
		t.Fatal("lost the pending cleanup")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	e.wg.Wait()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("cleanup failed", err)
	}
	if len(e.db.History()) != 1 {
		t.Error("expected a single removal record")
	}
}

func TestDeleteReservesHashUntilCleanup(t *testing.T) {
	e := fileEngine(t)
	wait, resume := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "aria2.forceRemove" {
			close(wait)
			<-resume
		}
		if req.Method == "system.multicall" {
			w.Write([]byte(`{"result":[[{"status":"removed"}]]}`))
			return
		}
		w.Write([]byte(`{"result":{}}`))
	}))
	defer server.Close()
	e.Aria = aria2.Remote(t.Context(), server.URL, "test", e.root)
	req := AddRequest{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40), Paused: true}
	hash, err := e.Add(req)
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(hash)
	it.Files = []*File{{GID: "busy", Path: "part"}}
	writeFile(t, e.partPath(it, it.Files[0]), "data")
	result := make(chan error)
	go func() { result <- e.Delete(hash, true) }()
	<-wait
	if _, err := e.Add(req); err == nil {
		t.Error("hash reused during cleanup")
	}
	close(resume)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(req); err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.partPath(e.item(hash), it.Files[0]), "new")
	e.start(ref{it, it.Files[0]}, Settings{})
	checkFile(t, e.partPath(e.item(hash), it.Files[0]), "new")
}

func TestWaitSavesLastProgress(t *testing.T) {
	e := fileEngine(t)
	e.Aria = &aria2.Client{}
	it := readyItem(t, e)
	f := it.Files[0]
	f.Done, f.Completed = false, 1
	e.wg.Go(func() { f.Completed = 2 })
	e.Wait()
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := restart.items[it.Hash].Files[0].Completed; got != 2 {
		t.Errorf("last progress lost: %d", got)
	}
}

func TestInterruptedRemoval(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	remove := true
	it.Removing = &remove
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, &aria2.Client{}, e.root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	restart.Start(ctx)
	cancel()
	restart.Wait()
	if _, err := os.Stat(filepath.Join(it.SavePath, it.Folder)); !os.IsNotExist(err) || restart.item(it.Hash) != nil || len(e.db.History()) != 1 {
		t.Fatal("removal not recovered", err)
	}
}

func TestDeleteLeavesUnrelatedControlFile(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	f := it.Files[0]
	f.Done = false
	control := e.partPath(it, f) + ".aria2"
	writeFile(t, control, "mine")
	if err := e.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	checkFile(t, control, "mine")
}

func TestAddNeedsDatabase(t *testing.T) {
	e := fileEngine(t)
	e.db.Close()
	req := AddRequest{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40), Paused: true}
	if hash, err := e.Add(req); err == nil || hash != "" || len(e.List()) != 0 {
		t.Fatalf("add not saved: %q, %v, %v", hash, err, e.List())
	}
}

func TestMagnetReplacesOrphanSource(t *testing.T) {
	e := fileEngine(t)
	hash := strings.Repeat("a", 40)
	if err := e.db.PutTorrent(hash, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(AddRequest{Magnet: "magnet:?xt=urn:btih:" + hash, Paused: true}); err != nil {
		t.Fatal(err)
	}
	if old := e.db.GetTorrent(hash); old != nil {
		t.Fatalf("magnet retained a stale .torrent: %q", old)
	}
}

type addTransport func(*http.Request) (*http.Response, error)

func (f addTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSimultaneousAdds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := fileEngine(t)
		dl := debridlink.New("http://test", func() string { return "test" })
		e.use(dl)
		release := make(chan struct{})
		calls := 0
		dl.HTTP.Transport = addTransport(func(r *http.Request) (*http.Response, error) {
			body := `{"success":true,"value":[]}`
			if r.Method == "POST" {
				calls++
				<-release
				body = `{"success":false,"error":"badTorrentFile"}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		results := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := e.Add(AddRequest{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40)})
				results <- err
			}()
			synctest.Wait()
		}
		if len(results) != 0 || len(e.List()) != 1 {
			t.Error("premature response or missing transfer")
		}
		close(release)
		first, second := <-results, <-results
		if calls != 1 || first == nil || first != second || len(e.List()) != 0 {
			t.Errorf("%d submissions, got %v and %v", calls, first, second)
		}
	})
}

func TestDuplicateCategory(t *testing.T) {
	e := fileEngine(t)
	req := AddRequest{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40), Paused: true, Category: "manual"}
	hash, err := e.Add(req)
	if err != nil {
		t.Fatal(err)
	}
	it := e.items[hash]
	it.Imported, it.Reported, it.arrCheckedAt = true, true, time.Now()
	it.arrState, it.arrReasons = "imported", []string{"old"}
	req.Automatic, req.Category = true, "films"
	if _, err := e.Add(req); err != nil || it.Category != "films" || it.Imported || it.Reported || !it.arrCheckedAt.IsZero() || it.arrState != "" || len(it.arrReasons) > 0 {
		t.Fatalf("manual transfer not taken over: %+v, %v", it, err)
	}
	it.Imported = true
	req.Tags, req.Paused = []string{"new"}, false
	if _, err := e.Add(req); err != nil || !it.Imported || !it.Paused || len(it.Tags) != 0 {
		t.Errorf("same category changed the item: %+v, %v", it, err)
	}
	for _, category := range []string{"series", ""} {
		req.Category = category
		if _, err := e.Add(req); err == nil || !strings.Contains(err.Error(), "films") {
			t.Errorf("unexpected result for %q: %v", category, err)
		}
	}
	if it.Category != "films" || !it.Imported || slices.Contains(e.Categories(), "series") {
		t.Errorf("changed owner or created unwanted category: %s %v", it.Category, e.Categories())
	}
	if err := e.SetCategory(hash, "archived"); err != nil || !it.Imported {
		t.Errorf("the category set after the import lost the import: %+v, %v", it, err)
	}
	it.Category = "films"
	it.setFailed(FailGone, "gone")
	req.Category, req.Paused = it.Category, true
	if _, err := e.Add(req); err != nil || it.Phase != Pending {
		t.Errorf("adding a failed torrent again must retry it: %s %v", it.Phase, err)
	}
}

func TestBatchTags(t *testing.T) {
	e := fileEngine(t)
	req := AddRequest{Tags: []string{"red", "blue"}, Paused: true}
	for _, c := range []string{"a", "b"} {
		req.Magnet = "magnet:?xt=urn:btih:" + strings.Repeat(c, 40)
		if _, err := e.Add(req); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.SetTags(strings.Repeat("a", 40), []string{"red"}, false); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, eng := range []*Engine{e, restart} {
		a, _ := eng.Item(strings.Repeat("a", 40))
		b, _ := eng.Item(strings.Repeat("b", 40))
		if !slices.Equal(a.Tags, []string{"blue"}) || !slices.Equal(b.Tags, []string{"red", "blue"}) {
			t.Errorf("got tags %q and %q", a.Tags, b.Tags)
		}
	}
}

func TestAddRetriesFailureInPlace(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	it.RemoteID, it.busy = "seedbox", false
	it.setFailed(FailLocal, "move failed")
	it.Magnet = "magnet:?xt=urn:btih:" + it.Hash
	if _, err := e.Add(AddRequest{Magnet: it.Magnet, Category: "new", Paused: true, Automatic: true}); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.Item(it.Hash); v.Phase != Local || v.Category != "new" || !v.Paused || v.Completed != 4 || len(e.db.History()) != 0 {
		t.Fatalf("did not resume: %+v", v)
	}
	checkFile(t, e.partPath(it, it.Files[0]), "data")
}

func TestUnreadableItemIsNotReplaced(t *testing.T) {
	e := fileEngine(t)
	hash := strings.Repeat("a", 40)
	if err := e.db.PutItem(hash, "unreadable"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(AddRequest{Magnet: "magnet:?xt=urn:btih:" + hash, Paused: true}); err == nil {
		t.Fatal("overwrote a saved entry")
	}
}

func TestRetryRefusalKeepsFiles(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	it.setFailed(FailGone, "gone")
	it.Magnet, it.busy = "magnet:?xt=urn:btih:"+it.Hash, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"success":false,"error":"badTorrentFile"}`))
	}))
	defer srv.Close()
	e.use(debridlink.New(srv.URL, func() string { return "test" }))
	if err := e.Retry(it.Hash); err != nil {
		t.Fatal(err)
	}
	e.submitTick()
	if got := e.item(it.Hash); got == nil || got.Phase != Failed || got.ErrorKind != FailRejected || len(got.Files) != 1 {
		t.Fatalf("refusal lost the download: %+v", got)
	}
	checkFile(t, e.partPath(it, it.Files[0]), "data")
}

func TestCategoryDirectoriesStayDistinct(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	names := []string{"Film", "series/4k", "series_4k", "Films:VF", "Films_VF", "films_vf", "Café", "Cafe\u0301"}
	for _, name := range names {
		e.AddCategory(name)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	dirs := []string{filepath.Join(it.SavePath, it.Folder)}
	for _, name := range names {
		dir := e.CategoryPath(name)
		if restart.CategoryPath(name) != dir {
			t.Errorf("%s changed path on restart", name)
		}
		st, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, other := range dirs {
			if o, err := os.Stat(other); err != nil || os.SameFile(st, o) {
				t.Errorf("%s shares %s, %v", name, other, err)
			}
		}
		dirs = append(dirs, dir)
	}
}

func TestPlanReservesDirectoriesAndControls(t *testing.T) {
	long := strings.Repeat("x", 226)
	names := []string{"a", "a/file", "b/file", "B", "a.aria2", "b/file.aria2", "b/file.aria2__temp", "c.aria2/item", "d", "d.aria2__temp/sub", "c", "Café.mkv", "Cafe\u0301.mkv", strings.Repeat("dir/", 300) + "long.mkv"}
	for i := range 30 {
		names = append(names, long+string(rune('一'+i))+".mkv")
	}
	var remote []debrid.File
	for _, name := range names {
		remote = append(remote, debrid.File{Path: name})
	}
	dir := t.TempDir()
	for _, f := range planFiles(remote, Settings{}) {
		name := filepath.Join(dir, f.Path)
		if len(filepath.Base(name)) > 230 || len(name) > 1024-16 {
			t.Errorf("path too long: %d bytes for the filename, %d for the path", len(filepath.Base(name)), len(name))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Error(err)
			continue
		}
		for _, path := range []string{name, name + ".aria2", name + ".aria2__temp"} {
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				t.Error(err)
				continue
			}
			file.Close()
		}
	}
}

func TestPlanStableAfterReorder(t *testing.T) {
	a, b := debrid.File{Path: "a?.mkv"}, debrid.File{Path: "a:.mkv"}
	before, after := planFiles([]debrid.File{a, b}, Settings{}), planFiles([]debrid.File{b, a}, Settings{})
	if before[0].Path != after[1].Path || before[1].Path != after[0].Path {
		t.Fatal("two files exchanged paths")
	}
}

func TestCategoryCannotUsePartialRoot(t *testing.T) {
	e := fileEngine(t)
	e.AddCategory(" .incomplete")
	if e.CategoryPath(" .incomplete") == filepath.Join(e.root, incompleteDir) {
		t.Error("internal directory used as a category")
	}
}

func TestOldCategories(t *testing.T) {
	e := fileEngine(t)
	if err := e.db.PutMeta("categories", []string{"films", "series/4k", "series_4k"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		restart, err := New(e.db, e.Config, nil, nil, e.root)
		if err != nil {
			t.Fatal(err)
		}
		if len(restart.Categories()) != 3 || restart.CategoryPath("films") != filepath.Join(e.root, "films") || restart.CategoryPath("series/4k") == restart.CategoryPath("series_4k") {
			t.Fatal("category migration lost a path")
		}
	}
}

func TestStartPreservesUnknownFiles(t *testing.T) {
	e := fileEngine(t)
	hash, err := e.Add(AddRequest{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40), Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(hash)
	it.Phase, it.Paused = Local, false
	f := &File{Path: "file.nfo", Percent: 100, url: "http://test/file"}
	it.Files = []*File{f}
	name := e.partPath(it, f)
	writeFile(t, name, "mine")
	e.start(ref{it, f}, Settings{})
	checkFile(t, name, "mine")
	if f.Done || it.ErrorKind != FailLocal {
		t.Fatal("foreign file counted as downloaded or failure not reported")
	}
}

func TestPrepareFileRefusesAnotherDownload(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "film.mkv"), "mine")
	if err := prepareFile(dir, "film.mkv", false); err == nil {
		t.Error("accepted a file without a matching reservation")
	}
}

func TestPrepareFileProtectsControls(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "film.mkv.aria2"), "mine")
	if err := prepareFile(dir, "film.mkv", false); err == nil {
		t.Fatal("reserved a name with an existing control file")
	}
}

func TestPublishSucceedsWhenSourceCleanupFails(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	dir := filepath.Dir(e.partPath(it, it.Files[0]))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	e.finalize(it)
	if it.Phase != Done {
		t.Fatal(it.Error)
	}
	checkFile(t, filepath.Join(it.SavePath, it.Folder, it.Files[0].Path), "data")
}

// A copy has other inodes and dates, as volumes do after some reboots.
func TestRestoredCopyIsStillOurs(t *testing.T) {
	for _, phase := range []Phase{Local, Done} {
		t.Run(string(phase), func(t *testing.T) {
			e := fileEngine(t)
			it := readyItem(t, e)
			later := &File{Path: "later.mkv", Size: 10, SourceID: partial, Completed: 2}
			if phase == Done {
				e.finalize(it)
			} else {
				it.Files = append(it.Files, later)
				writeFile(t, e.partPath(it, later), "da")
				writeFile(t, e.partPath(it, later)+".aria2", "control")
			}
			if err := e.save(it); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			if err := os.CopyFS(root, os.DirFS(e.root)); err != nil {
				t.Fatal(err)
			}
			restart, err := New(e.db, e.Config, nil, &aria2.Client{}, root)
			if err != nil {
				t.Fatal(err)
			}
			got := restart.items[it.Hash]
			if _, have := got.size(); got.Phase != phase || !got.Files[0].Done || phase == Local && have != 6 {
				t.Fatalf("lost its files: %s %q", got.Phase, got.Error)
			}
			if err := restart.Delete(it.Hash, true); err != nil {
				t.Fatal(err)
			}
			restart.wg.Wait()
			filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || !d.IsDir() {
					t.Errorf("left on disk: %s %v", p, err)
				}
				return nil
			})
		})
	}
}

func TestUpgradeCleansOldTransfers(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	e.finalize(it)
	it.Files[0].SourceID, it.Files[0].FinalID = "", "" // the previous version
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := restart.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	restart.wg.Wait()
	if _, err := os.Stat(filepath.Join(it.SavePath, it.Folder)); !os.IsNotExist(err) {
		t.Error("files of the previous version left on disk", err)
	}
}

// The application moves the files: it alone can tell an import from a loss.
func TestMissingFilesAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name          string
		left, history bool
		want          Phase
	}{{"partly imported pack", true, false, Done}, {"imported while stopped", false, true, Done}, {"lost", false, false, Failed}} {
		t.Run(tc.name, func(t *testing.T) {
			app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/queue"):
					w.Write([]byte(`{"totalRecords":0,"records":[]}`))
				case strings.HasSuffix(r.URL.Path, "/history") && tc.history:
					fmt.Fprintf(w, `{"totalRecords":2,"records":[{"id":1,"episodeId":7,"eventType":"grabbed","downloadId":%[1]q,"date":%[2]q},{"id":2,"episodeId":7,"eventType":"downloadFolderImported","downloadId":%[1]q,"date":%[3]q}]}`,
						strings.Repeat("A", 40), time.Now().Format(time.RFC3339), time.Now().Add(time.Hour).Format(time.RFC3339))
				case strings.HasSuffix(r.URL.Path, "/history"):
					w.Write([]byte(`{"totalRecords":0,"records":[]}`))
				default:
					w.Write([]byte(`{}`))
				}
			}))
			defer app.Close()
			e := fileEngine(t)
			e.Config.s.Arrs = []arr.Instance{{ID: "1", Kind: "sonarr", Name: "Sonarr", URL: app.URL, APIKey: "test", Category: "tv"}}
			it := readyItem(t, e)
			it.Category = "tv"
			second := &File{Path: "second.mkv", Size: 4, Percent: 100}
			it.Files = append(it.Files, second)
			writeFile(t, e.partPath(it, second), "data")
			e.fileComplete(it, second)
			e.finalize(it)
			dir := filepath.Join(it.SavePath, it.Folder)
			gone := dir
			if tc.left {
				gone = filepath.Join(dir, second.Path)
			}
			if err := os.RemoveAll(gone); err != nil {
				t.Fatal(err)
			}
			restart, err := New(e.db, e.Config, nil, nil, e.root)
			if err != nil {
				t.Fatal(err)
			}
			restart.ctx = t.Context()
			got := restart.items[it.Hash]
			if got.Phase != Done {
				t.Fatal("gave up before asking the application")
			}
			restart.arrTick()
			if got.Phase != tc.want || got.Imported != tc.history {
				t.Errorf("got %s %q, imported %v", got.Phase, got.Error, got.Imported)
			}
		})
	}
}

func TestPublishWithoutHardLinks(t *testing.T) {
	link = func(string, string) error { return syscall.EPERM }
	defer func() { link = os.Link }()
	e := fileEngine(t)
	it := readyItem(t, e)
	f := it.Files[0]
	it.SavePath, it.SaveDir, it.Folder, it.Stage = e.root, ".", "Film", ".conveyarr-test"
	stage := filepath.Join(e.root, it.Stage)
	if err := e.save(it); err != nil { // the crash happens before the next one
		t.Fatal(err)
	}
	if err := stageFile(e.partPath(it, f), filepath.Join(stage, f.Path), f); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, e.partPath(it, f), "data")
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Error("hidden folder left on disk", err)
	}
	got := restart.items[it.Hash]
	restart.finalize(got)
	if got.Phase != Done {
		t.Fatal(got.Error)
	}
	checkFile(t, filepath.Join(e.root, "Film", f.Path), "data")
	if _, err := os.Stat(e.partDir(it)); !os.IsNotExist(err) {
		t.Error("source left on disk", err)
	}
}

func TestAccentsStayReadable(t *testing.T) {
	alone := planFiles([]debrid.File{{Path: "Ame\u0301lie.mkv"}, {Path: "Amelie.srt"}}, Settings{})
	if alone[0].Path != "Ame\u0301lie.mkv" {
		t.Errorf("renamed without a reason: %s", alone[0].Path)
	}
}

func TestPartialProgressNeedsControl(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	f := it.Files[0]
	file := e.partPath(it, f)
	e.checkPartial(it)
	if !f.Done || f.Completed != 4 {
		t.Fatal("lost a verified file")
	}
	f.Done, f.SourceID, f.GID = false, partial, "old"
	e.checkPartial(it)
	if f.GID != "" || len(it.Stopping) != 1 {
		t.Fatal("an old aria2 result could still validate the restored file")
	}
	if f.Completed != 0 {
		t.Fatal("trusted a partial without its control file")
	}
	writeFile(t, file+".aria2", "control")
	f.Completed = 4
	writeFile(t, file, "x")
	e.checkPartial(it)
	if f.Completed != 0 {
		t.Fatal("trusted progress after truncation")
	}
}

func TestTemporaryControlIsReserved(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "film.aria2__temp"), "mine")
	if prepareFile(dir, "film", false) == nil {
		t.Fatal("aria2 could overwrite the existing temporary file")
	}
}

func TestTransferMeasurements(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Hash: "a", Phase: Remote, RemotePercent: 29, Idle: 3 * time.Minute, peers: 5, observedAt: time.Now(), remoteStatus: debrid.StatusDownloading}
	e.items[it.Hash] = it
	check := func(want string) {
		t.Helper()
		raw, _ := json.Marshal(e.Summaries()[0])
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
	check(`"idleSeconds":180`)
	e.applyProgress(it, debrid.StatusVerifying, 29, 0, 0)
	check(`"remoteWait":"vérification"`)
	if e.view(it).Stalled {
		t.Error("verification reported as stalled")
	}
	e.applyProgress(it, debrid.StatusQueued, 29, 0, 0)
	check(`"remoteWait":"en file"`)
}

func TestVideoFilters(t *testing.T) {
	e := fileEngine(t)
	var set Settings
	if err := json.Unmarshal([]byte(`{"minVideoMB":2,"allowExt":["*.MKV", " .SRT ", "mp4", " "],"ignoreExt":["mp4"]}`), &set); err != nil {
		t.Fatal(err)
	}
	set.normalize()
	fs := []debrid.File{
		{Path: "Court.MKV", Size: 2<<20 - 1}, {Path: "Film.mkv", Size: 2 << 20},
		{Path: "Film.srt", Size: 1}, {Path: "Film.mp4", Size: 3 << 20}, {Path: "NFO"}, {Path: "Film.ass"},
	}
	it := &Item{}
	it.replan(fs, set)
	for i, f := range it.Files {
		if f.Skip != (i != 1 && i != 2) {
			t.Errorf("%s: skip=%t", f.Path, f.Skip)
		}
	}
	it.Wanted = []string{"Court.MKV", "Film.ass"}
	it.replan(fs, set)
	for i, f := range it.Files {
		if f.Skip != (i != 0 && i != 5) {
			t.Errorf("%s: manual choice ignored", f.Path)
		}
	}

	for _, name := range []string{"Clip.mkv", "Clip.avi", "Notice.pdf"} {
		it := &Item{Phase: Remote}
		e.applyTorrent(it, debrid.Torrent{TotalSize: 10, Nodes: []debrid.Node{{Name: name, Size: 10}}}, set)
		if it.ErrorKind != FailExcluded || strings.Contains(it.Error, "()") {
			t.Errorf("%s: %s (%s)", name, it.ErrorKind, it.Error)
		}
	}
}
