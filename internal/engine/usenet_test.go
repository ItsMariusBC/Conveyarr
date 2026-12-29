package engine_test

import (
	"crypto/sha1"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

const nzb = `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file subject="video"><segments><segment bytes="123" number="1">example@news</segment></segments></file></nzb>`

func TestUsenetDownload(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.Usenet = true; s.SeedHours = 72 })
	var heads atomic.Int32
	r.fake.Fault = func(q *http.Request) (int, string) {
		if q.Method == "HEAD" && strings.HasPrefix(q.URL.Path, "/dl/") {
			heads.Add(1)
		}
		return 0, ""
	}
	film := r.seed("QUEUED.Film/Film.mkv", 10<<20)
	r.seed("QUEUED.Film/note.txt", 50)
	r.seed("QUEUED.Film/Trailer.mkv", 300)
	r.seed("QUEUED.Film/Other.mp4", 2<<20)
	req := engine.AddRequest{File: []byte(nzb), NZB: "QUEUED.Film.nzb", Category: "radarr", Paused: true}
	hash, err := r.eng.Add(req)
	if err != nil || hash != fmt.Sprintf("%x", sha1.Sum([]byte(nzb))) {
		t.Fatal(hash, err)
	}
	if _, err := r.eng.Add(req); err != nil || len(r.eng.List()) != 1 {
		t.Fatal("duplicate", err)
	}
	r.stop()
	r.start(func(s *engine.Settings) {
		s.SeedHours = 72
		s.AllowExt, s.MinVideoMB = []string{"mkv"}, 1
	})
	if err := r.eng.SetPaused(hash, false); err != nil {
		t.Fatal(err)
	}
	r.until("TorBox queue", 10*time.Second, r.phase(hash, engine.Remote))
	if v, _ := r.eng.Item(hash); v.Source != "usenet" || v.Provider != "torbox" || v.Name != "QUEUED.Film" {
		t.Fatal(v)
	}
	r.until("aria2", 35*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/QUEUED.Film/Film.mkv", film)
	if heads.Load() == 0 {
		t.Error("aria2 did not check the TorBox file size before splitting")
	}
	stats := r.stats("all")
	if stats.Done != 1 || stats.Received != int64(len(film)) || len(stats.Biggest) != 1 || stats.Biggest[0].Source != engine.Usenet || stats.Biggest[0].Provider != "torbox" {
		t.Error(stats.Biggest, stats.Done, stats.Received)
	}
	shared, boxes := r.eng.Shared(t.Context())
	if len(shared) != 0 || len(boxes) != 2 || r.eng.SeedCount() != 0 || len(r.eng.DebridClients()) != 2 {
		t.Fatal("NZB counted as a torrent", shared, boxes)
	}
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("removed without sharing", 10*time.Second, func() bool { return len(r.fake.BoxNames()) == 0 })
	calls := r.fake.Calls()
	for _, p := range []string{"createusenetdownload", "requestdl", "mylist", "myitem", "controlusenetdownload"} {
		if calls["torbox/usenet/"+p] == 0 {
			t.Errorf("%s was not called", p)
		}
	}
}

func TestUsenetRouting(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		s.Provider, s.Together, s.Usenet, s.CachedOnly = "torbox", true, true, true
		s.OtherDebrids = map[string]engine.DebridAccess{"debridlink": {Key: "test", Scope: "dl"}}
		s.Arrs = []arr.Instance{{Kind: arr.Radarr, Category: "movies", Provider: "debridlink", CachedOnly: new(false)}}
	})
	// One torrent has already tried TorBox before the NZB is submitted.
	r.refuse("/v1/api/torrents/createtorrent", 400, "DOWNLOAD_TOO_LARGE")
	r.seed("CACHED.First.mkv", 200)
	if r.where(r.add("CACHED.First.mkv")) != "debridlink" || r.fake.Calls()["torbox/torrents/createtorrent"] != 1 {
		t.Fatal("expected a fallback for the first torrent")
	}
	r.seed("DEAD.torrent.mkv", 200)
	link, _ := magnet("DEAD.torrent.mkv")
	torrent, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "movies"})
	if err != nil || r.where(torrent) != "debridlink" || r.fake.Calls()["torbox/torrents/createtorrent"] != 1 {
		t.Fatal("lost the application preference", err)
	}
	r.seed("DEAD.news.mkv", 200)
	before := r.fake.Calls()["torbox/torrents/checkcached"]
	h, err := r.eng.Add(engine.AddRequest{NZB: "DEAD.news.mkv.nzb", File: []byte(nzb), Category: "movies", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"torbox", "debridlink"} {
		if r.eng.SendTo(h, provider, true) == nil {
			t.Fatalf("allowed sending an NZB to %s", provider)
		}
	}
	r.stop()
	r.start(nil)
	if err := r.eng.SetPaused(h, false); err != nil {
		t.Fatal(err)
	}
	r.until("NZB after restart", 8*time.Second, r.phase(h, engine.Remote))
	calls := r.fake.Calls()
	if r.where(torrent) != "debridlink" || r.where(h) != "torbox" || calls["torbox/usenet/createusenetdownload"] != 1 ||
		calls["torbox/torrents/checkcached"] != before || calls["torbox/usenet/checkcached"] != 0 {
		t.Fatal("wrong routing or cache hint", calls)
	}
	if len(r.eng.DebridClients()) != 2 || len(r.eng.Status().Debrids) != 2 {
		t.Fatal("duplicate account")
	}
}

func TestUsenetRoutingRefusal(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.Usenet = true })
	r.refuse("/v1/api/usenet/createusenetdownload", 400, "DOWNLOAD_TOO_LARGE")
	_, err := r.eng.Add(engine.AddRequest{NZB: "Film.nzb", File: []byte(nzb)})
	calls := r.fake.Calls()
	if err == nil || !strings.Contains(err.Error(), "NZB trop volumineux") || len(r.eng.List()) != 0 ||
		calls["torbox/usenet/createusenetdownload"] != 1 || calls["torbox/torrents/createtorrent"] != 0 || calls["/seedbox/add"] != 0 ||
		calls["torbox/torrents/checkcached"] != 0 || calls["torbox/usenet/checkcached"] != 0 {
		t.Fatal("lost NZB refusal", err, calls)
	}
}

func TestUsenetRequiresTorBox(t *testing.T) {
	r := newRig(t, together)
	req := engine.AddRequest{NZB: "Film.nzb", File: []byte(nzb)}
	if _, err := r.eng.Add(req); err == nil {
		t.Fatal("Usenet enabled by default")
	}
	r.eng.Config.Update(func(s *engine.Settings) error { s.Usenet = true; s.CachedOnly = true; return nil })
	for _, bad := range []string{"<html/>", "<nzb/>", "<nzb><file>", "<nzb><file><segments><segment/></segments></file></nzb>"} {
		if _, err := r.eng.Add(engine.AddRequest{NZB: "x.nzb", File: []byte(bad)}); err == nil || !strings.Contains(err.Error(), "NZB") {
			t.Error(bad, err)
		}
	}
	r.seed("SLOW.mkv", 200)
	req.NZB = "SLOW.mkv.nzb"
	if _, err := r.eng.Add(req); err == nil || !strings.Contains(err.Error(), "cache") {
		t.Fatal(err)
	}
	req.Paused = true
	hash, err := r.eng.Add(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.eng.SetDebrid(t.Context(), "debridlink", "test", "", false); err != nil {
		t.Fatal(err)
	}
	if err := r.eng.SetPaused(hash, false); err != nil {
		t.Fatal(err)
	}
	r.until("waiting for TorBox", 8*time.Second, func() bool {
		v, _ := r.eng.Item(hash)
		return v.Phase == engine.Pending && strings.Contains(v.Notice, "TorBox")
	})
	if _, err := r.eng.Add(req); err == nil {
		t.Error("allowed another NZB without TorBox")
	}
	if len(r.fake.Names()) != 0 || r.fake.Calls()["POST /seedbox/add"] > 0 {
		t.Error("NZB sent to Debrid-Link")
	}
}

func TestUsenetFailureAndRetry(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onTorBox(s); s.Usenet = true })
	r.seed("FAILED.mkv", 200)
	h, err := r.eng.Add(engine.AddRequest{File: []byte(nzb), NZB: "FAILED.mkv.nzb"})
	if err != nil {
		t.Fatal(err)
	}
	r.until("remote failure", 10*time.Second, r.phase(h, engine.Failed))
	if v, _ := r.eng.Item(h); v.ErrorKind != engine.FailRejected || v.Error == "" {
		t.Error(v)
	}
	if err := r.eng.Retry(h); err != nil {
		t.Fatal(err)
	}
	r.until("retry", 10*time.Second, func() bool { return r.fake.Calls()["torbox/usenet/createusenetdownload"] >= 2 })
	r.until("new failure after retry", 6*time.Second, r.phase(h, engine.Failed))
	if !slices.Equal(r.fake.BoxNames(), []string{"FAILED.mkv"}) {
		t.Error(r.fake.BoxNames())
	}
}

func TestUsenetExistingNZB(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onTorBox(s); s.Usenet = true })
	film := r.seed("Film.mkv", 200)
	user := r.eng.DebridClients()[0].(interface{ Usenet() debrid.Client }).Usenet()
	if _, err := user.Add(t.Context(), debrid.Request{Name: "Film.mkv", File: []byte(nzb)}); err != nil {
		t.Fatal(err)
	}
	h, err := r.eng.Add(engine.AddRequest{File: []byte(nzb), NZB: "Film.mkv.nzb"})
	if err != nil {
		t.Fatal(err)
	}
	r.until("reused", 15*time.Second, r.phase(h, engine.Done))
	r.same("Film/Film.mkv", film)
	if err := r.eng.Delete(h, true); err != nil {
		t.Fatal(err)
	}
	if len(r.fake.BoxNames()) != 1 || r.fake.Calls()["torbox/usenet/controlusenetdownload"] != 0 {
		t.Fatal("foreign NZB deleted")
	}
}

func TestUsenetMedia(t *testing.T) {
	for kind, file := range map[string]string{arr.Lidarr: "01 Sample.flac", arr.Readarr: "Volume.txt", arr.Whisparr: "Clip.mkv"} {
		t.Run(kind, func(t *testing.T) {
			app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
			}))
			t.Cleanup(app.Close)
			r := newRig(t, func(s *engine.Settings) {
				onTorBox(s)
				s.Usenet = true
				s.Arrs = []arr.Instance{{ID: "one", Kind: kind, Name: kind, URL: app.URL, Category: "media"}}
			})
			data := r.seed("Release/"+file, 200)
			hash, err := r.eng.Add(engine.AddRequest{File: []byte(nzb), NZB: "Release.nzb", Category: "media"})
			if err != nil {
				t.Fatal(err)
			}
			r.until("publication", 20*time.Second, r.phase(hash, engine.Done))
			r.same("media/Release/"+file, data)
		})
	}
}
