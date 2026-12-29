package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/alldebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/premiumize"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	bolt "go.etcd.io/bbolt"
)

func streamItem(t *testing.T, e *Engine) *Item {
	it, f := localItem(t, e)
	f.Size = 1 << 50
	it.StreamID = "first"
	it.Account = e.boxes[0].account
	it.Category = "films"
	e.Config.s.Arrs = []arr.Instance{{ID: "app", Kind: arr.Radarr, Category: it.Category, Streaming: true}}
	e.Config.s.PublicURL = "https://app.test"
	e.Config.s.StreamURL = "https://player.test"
	return it
}

func TestStreamPublish(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it := streamItem(t, e)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "abc") }))
	defer srv.Close()
	it.Files = append(it.Files, &File{Path: "film.fr.srt", Size: 3, Percent: 100, url: srv.URL}, &File{Path: "film.mp4", Size: 22, Percent: 100}, &File{Path: "demo.mkv", Skip: true})
	if files := e.nextFiles(5, 0); len(files) != 0 || it.notice != "" {
		t.Fatal("stream uses aria2 or disk budget", files, it.notice)
	}
	e.finalize(it)
	if !it.published() || it.Phase != Done {
		t.Fatal(it.Error)
	}
	dir := filepath.Join(it.SavePath, it.Folder)
	checkFile(t, filepath.Join(dir, "film.fr.srt"), "abc")
	s := e.streams[it.StreamID]
	checkFile(t, filepath.Join(dir, "film.strm"), "https://player.test"+e.streamPath(s, 0)+"\n")
	if files, _ := os.ReadDir(dir); len(files) != 3 || len(s.Files) != 2 {
		t.Fatal(files)
	}
	// A crash between rename and the last database write.
	it.Phase, it.Stage = Local, ".conveyarr-staging"
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	restored, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil || restored.items[it.Hash].Phase != Done {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "film.strm"), "modified")
	if it.published() {
		t.Error("wrong length accepted")
	}
	restored.items[it.Hash].Imported = true
	if err := restored.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	checkFile(t, filepath.Join(dir, "film.strm"), "modified")
	if len(restored.streams) != 1 {
		t.Error("stream lost")
	}
}

func TestStreamSidecarFailure(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it := streamItem(t, e)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "short") }))
	defer srv.Close()
	it.Files = append(it.Files, &File{Path: "subs/film.srt", Size: 14, Percent: 100, url: srv.URL + "/secret"})
	e.finalize(it)
	entries, _ := os.ReadDir(e.CategoryPath(it.Category))
	if len(entries) != 0 || len(e.streams) != 0 || it.Phase != Failed || strings.Contains(it.Error, "secret") {
		t.Fatal(entries, it.Error)
	}
}

func TestStreamProtection(t *testing.T) {
	for _, plan := range []Plan{{}, {Mode: PlanRatio, Ratio: 1}, {Mode: PlanHours}} {
		t.Run(fmt.Sprint(plan.Mode), func(t *testing.T) {
			t.Parallel()
			e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request", r.URL.Path) })
			b := e.boxes[0]
			it := streamItem(t, e)
			it.Plan, it.Owned, it.RemoteDoneAt = plan, true, time.Now().Add(-96*time.Hour)
			e.finalize(it)
			row := debrid.Torrent{ID: it.RemoteID, Hash: it.Hash, Percent: 100, Status: debrid.StatusSeeding, Ratio: 10}
			b.seen.at, b.seen.torrents = time.Now(), []debrid.Torrent{row}
			if _, ok := e.mostShared(b, b.seen.torrents, e.Config.Get(), true); ok {
				t.Error("made room")
			}
			it.Imported = true
			e.releaseRemote(it, e.Config.Get())
			if err := e.Delete(it.Hash, true); err != nil {
				t.Fatal(err)
			}
			if _, ok := e.candidate(b, row, e.Config.Get()); ok {
				t.Fatal("cleanup candidate")
			}
			if _, ok := e.mostShared(b, b.seen.torrents, e.Config.Get(), false); ok {
				t.Error("deleted to make room")
			}
			if errs := e.RemoveShared(t.Context(), []Target{{Provider: b.dl.ID(), Hash: row.Hash}}); errs[0] == nil {
				t.Fatal("removed manually")
			}
			e.runRemovals(b)
			if e.SeedCount() != 1 {
				t.Error("wrong count", e.SeedCount())
			}
		})
	}
}

type repairService struct {
	debrid.Client
	calls      int
	cachedOnly bool
	err        error
}

func (d *repairService) Add(_ context.Context, r debrid.Request) (debrid.Torrent, error) {
	d.calls++
	d.cachedOnly = r.CachedOnly
	return debrid.Torrent{Hash: r.Hash, ID: "fresh", Percent: 100, Status: debrid.StatusFinished}, d.err
}

func TestStreamRepair(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it := streamItem(t, e)
	it.Magnet = "magnet:?xt=urn:btih:" + it.Hash
	e.Config.s.AlertExpiry = true
	cache := true
	e.Config.s.Arrs[0].CachedOnly = &cache
	d := &repairService{Client: e.boxes[0].dl}
	e.use(d)
	e.finalize(it)
	b := e.boxes[0]
	s := e.streams[it.StreamID]
	b.seen.at, b.seen.err = time.Now(), errors.New("network")
	e.checkStreams(b)
	if d.calls != 0 {
		t.Fatal("repaired on a network error")
	}
	b.seen.err = nil
	e.checkStreams(b)
	if d.calls != 1 || s.RemoteID != "fresh" || !d.cachedOnly {
		t.Fatal(d.calls, s)
	}
	b.seen.at = time.Now()
	e.checkStreams(b)
	if d.calls != 1 || len(e.Alerts()) != 1 {
		t.Fatal(d.calls, e.Alerts())
	}
}

func TestStreamOldDatabase(t *testing.T) {
	t.Parallel()
	name := filepath.Join(t.TempDir(), "old.db")
	legacy, err := bolt.Open(name, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	err = legacy.Update(func(tx *bolt.Tx) error {
		for _, bucket := range []string{"items", "torrents", "meta", "history", "stats", "logs"} {
			if _, err := tx.CreateBucket([]byte(bucket)); err != nil {
				return err
			}
		}
		if err := tx.Bucket([]byte("items")).Put([]byte(hash), []byte(`{"hash":"`+hash+`","name":"Film","phase":"pending","category":"films","paused":true}`)); err != nil {
			return err
		}
		return tx.Bucket([]byte("meta")).Put([]byte("settings"), []byte(`{"publicURL":"https://radarr.test","sessionSecret":"old","arrs":[{"id":"a","kind":"radarr","category":"films"}]}`))
	})
	if err := errors.Join(err, legacy.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := LoadConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(db, cfg, nil, nil, t.TempDir())
	if err != nil || len(e.streams) != 0 || cfg.Get().SessionSecret != "old" || e.streamSecret == "old" {
		t.Fatal(err)
	}
	if v, ok := e.Item(hash); !ok || !v.Paused || v.Streaming || cfg.Get().WebDAVHash != "" || cfg.Get().WebDAVMount != "" || cfg.Get().Arrs[0].Plex || cfg.Get().Arrs[0].Streaming || cfg.Get().streamBase() != "https://radarr.test" {
		t.Fatal("legacy transfer or settings changed")
	}
}

func TestStreamOverrides(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{arr.Radarr, arr.Sonarr, arr.Whisparr, arr.Lidarr, arr.Readarr} {
		app := arr.Instance{Kind: kind, Category: "test", Streaming: true}
		set := Settings{Arrs: []arr.Instance{app}, PublicURL: "https://example.test"}
		it := &Item{Category: "test"}
		disk := false
		if err := it.setStreaming(set, &disk); err != nil || it.StreamID != "" {
			t.Error(kind, err)
		}
		if err := it.setStreaming(set, nil); (err == nil) != app.CanStream() || (it.StreamID != "") != app.CanStream() {
			t.Error(kind, err)
		}
	}
}

func TestStreamNonSharing(t *testing.T) {
	for _, provider := range []string{"premiumize", "alldebrid"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			e := fileEngine(t)
			dl := map[string]debrid.Client{"premiumize": premiumize.New("http://127.0.0.1:1"), "alldebrid": alldebrid.New("http://127.0.0.1:1")}[provider]
			e.use(dl)
			b := e.boxes[0]
			b.account = "account"
			e.Config.s.RemoveRemote = true
			it := streamItem(t, e)
			it.Owned, it.RemoteDoneAt = true, time.Now()
			e.finalize(it)
			it.Imported = true
			e.releaseRemote(it, e.Config.Get())
			if it.RemoteID == "" {
				t.Fatal("released at import")
			}
			if err := e.Delete(it.Hash, true); err != nil {
				t.Fatal(err)
			}
			if len(e.removals) != 1 || !e.needed(e.removals[0]) || e.SeedCount() != 0 {
				t.Fatal("unprotected or counted as sharing")
			}
			if err := e.StopStream(it.StreamID); err != nil || e.needed(e.removals[0]) {
				t.Fatal("still protected", err)
			}
		})
	}
}

func TestStreamKeepsSourceAndSlot(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it := streamItem(t, e)
	it.Account, e.boxes[0].account = "a", "a"
	it.Owned, it.Imported = true, true
	if err := e.db.CreateItem(it.Hash, it, []byte("source")); err != nil {
		t.Fatal(err)
	}
	e.finalize(it)
	if e.SeedCount() != 1 {
		t.Fatal("transfer counted twice")
	}
	if err := e.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	if e.SeedCount() != 1 || string(e.db.GetTorrent("stream:"+it.StreamID)) != "source" || len(e.db.GetTorrent(it.Hash)) != 0 {
		t.Fatal("missing source or slot after deletion", e.SeedCount())
	}
	if err := e.StopStream(it.StreamID); err != nil || len(e.db.GetTorrent("stream:"+it.StreamID)) > 0 || e.SeedCount() != 0 {
		t.Fatal("source or slot retained", err)
	}
}

func TestStreamDeleteDuringPublication(t *testing.T) {
	t.Parallel()
	e := fileEngine(t)
	it := streamItem(t, e)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !it.diskMu.TryLock() {
			t.Error("disk lock held waiting for subtitles")
			return
		}
		it.diskMu.Unlock()
		if err := e.Delete(it.Hash, true); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, "abc")
	}))
	defer srv.Close()
	it.Files = append(it.Files, &File{Path: "film.srt", Size: 3, Percent: 100, url: srv.URL})
	e.finalize(it)
	if len(e.items) != 0 || len(e.streams) != 0 {
		t.Fatal("deleted transfer republished")
	}
	if err := e.db.EachItem(func(_ string, _ []byte) error { return errors.New("deleted transfer saved") }); err != nil {
		t.Fatal(err)
	}
}

func TestStreamOnlyTorrents(t *testing.T) {
	t.Parallel()
	set := Settings{PublicURL: "https://player.test", Arrs: []arr.Instance{{Kind: arr.Radarr, Category: "films", Streaming: true}}}
	enabled := true
	for _, source := range []string{Usenet, Web} {
		for _, override := range []*bool{nil, &enabled} {
			it := &Item{Source: source, Category: "films"}
			if err := it.setStreaming(set, override); err != nil || it.StreamID != "" {
				t.Error(source, "must stay on disk", err)
			}
		}
	}
}

type delayedMagnet struct {
	debrid.Client
	selections int
	err        error
}

func (d *delayedMagnet) ID() string { return "realdebrid" }
func (d *delayedMagnet) Add(_ context.Context, r debrid.Request) (debrid.Torrent, error) {
	return debrid.Torrent{ID: "fresh", Hash: r.Hash, Status: debrid.StatusVerifying}, nil
}

func (d *delayedMagnet) Choose(_ context.Context, id string, _ []string) error {
	if id == "fresh" {
		d.selections++
	}
	return d.err
}

func TestStreamDelayedMagnet(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			t.Parallel()
			e := fileEngine(t)
			it := streamItem(t, e)
			it.Magnet = "magnet:?xt=urn:btih:" + it.Hash
			d := &delayedMagnet{Client: e.boxes[0].dl}
			if failed {
				d.err = errors.New("selection refused")
			}
			e.use(d)
			e.finalize(it)
			b := e.boxes[0]
			b.seen.at = time.Now()
			e.checkStreams(b)
			if err := e.openStreams(); err != nil {
				t.Fatal(err)
			}
			b.seen.at = time.Now()
			b.seen.torrents = []debrid.Torrent{{ID: "fresh", Hash: it.Hash, Waiting: true}}
			e.checkStreams(b)
			if d.selections != 1 || (e.Streams()[0].State == "unavailable") != failed {
				t.Fatal(d.selections, e.Streams())
			}
			b.seen.at = time.Now()
			e.checkStreams(b)
			if d.selections != 1 {
				t.Fatal("repeated selection")
			}
		})
	}
}
