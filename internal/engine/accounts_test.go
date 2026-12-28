package engine_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func together(s *engine.Settings) {
	s.Together, s.RemoveRemote = true, true
	s.OtherDebrids = map[string]engine.DebridAccess{"torbox": {Key: "box", Scope: "box"}}
}

// where returns the service that has a torrent.
func (r *rig) where(hash string) string {
	v, _ := r.eng.Item(hash)
	return v.Provider
}

func (r *rig) refuse(path string, status int, code string) {
	r.fake.Fault = func(q *http.Request) (int, string) {
		if strings.HasPrefix(q.URL.Path, path) {
			return status, code
		}
		return 0, ""
	}
}

func TestBothServicesShareTheWork(t *testing.T) {
	r := newRig(t, together)
	one, two, three := r.seed("SLOW.one.mkv", 1<<20), r.seed("SLOW.two.mkv", 1<<20), r.seed("Film.mkv", 1000)
	first, second := r.add("SLOW.one.mkv"), r.add("SLOW.two.mkv")
	if a, b := r.where(first), r.where(second); a != "debridlink" || b != "torbox" {
		t.Fatalf("got %q and %q", a, b)
	}
	third := r.add("Film.mkv")
	if got := r.where(third); got != "debridlink" {
		t.Errorf("equal load: got %q instead of the main service", got)
	}
	for _, h := range []string{first, second, third} {
		r.until("done", 40*time.Second, r.phase(h, engine.Done))
	}
	r.same("radarr/SLOW.one/SLOW.one.mkv", one)
	r.same("radarr/SLOW.two/SLOW.two.mkv", two)
	r.same("radarr/Film/Film.mkv", three)

	// Each torrent is removed from its own service.
	r.eng.Delete(first, true)
	r.eng.Delete(second, true)
	r.until("removals", 20*time.Second, func() bool { return len(r.fake.BoxNames()) == 0 && slices.Equal(r.fake.Names(), []string{"Film.mkv"}) })
}

func TestQuotaMovesToTheOtherService(t *testing.T) {
	r := newRig(t, together)
	r.refuse("/api/v2/seedbox/add", 200, "maxTorrent")
	r.seed("Film.mkv", 1000)
	r.seed("Autre.mkv", 1000)
	one, two := r.add("Film.mkv"), r.add("Autre.mkv")
	if a, b := r.where(one), r.where(two); a != "torbox" || b != "torbox" {
		t.Fatalf("got %q and %q", a, b)
	}
	if n := r.fake.Calls()["POST /seedbox/add"]; n > 1 {
		t.Errorf("%d requests to a service at its limit", n)
	}
	st := r.eng.Status().Debrids
	if len(st) != 2 || !st[0].Full || st[0].Error == "" || st[1].Full || st[1].Error != "" {
		t.Error("wrong status", st)
	}
	r.until("done", 20*time.Second, r.phase(two, engine.Done))
}

func TestOutageMovesToTheOtherService(t *testing.T) {
	r := newRig(t, together)
	r.refuse("/api/v2/seedbox/list", 503, "internalError")
	r.seed("Film.mkv", 1000)
	if hash := r.add("Film.mkv"); r.where(hash) != "torbox" {
		t.Fatal(r.eng.Item(hash))
	}
	if len(r.fake.Names()) != 0 {
		t.Error("sent to a service that does not answer", r.fake.Names())
	}
}

// A torrent does not wait for a place on TorBox while Debrid-Link has some.
func TestFullTorBoxMovesToDebridLink(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		together(s)
		s.Provider, s.OtherDebrids = "torbox", map[string]engine.DebridAccess{"debridlink": {Key: "test", Scope: "link"}}
	})
	r.seed("QUEUED.mkv", 1000)
	hash := r.add("QUEUED.mkv")
	if r.where(hash) != "debridlink" || len(r.fake.BoxNames()) != 0 {
		t.Fatal(r.where(hash), r.fake.BoxNames())
	}
}

func TestBothServicesRefuse(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.CachedOnly = true })
	r.seed("SLOW.mkv", 1000)
	link, hash := magnet("SLOW.mkv")
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); err == nil || !strings.Contains(err.Error(), "cache") {
		t.Error("accepted", err)
	}
	if _, ok := r.eng.Item(hash); ok || len(r.fake.Names())+len(r.fake.BoxNames()) != 0 {
		t.Error("left something behind")
	}
	// What one refuses for good is not tried elsewhere.
	r.eng.Config.Update(func(s *engine.Settings) error { s.CachedOnly = false; return nil })
	before := r.fake.Calls()["torbox/torrents/createtorrent"]
	r.seed("BANNED.mkv", 1000)
	link, _ = magnet("BANNED.mkv")
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); err == nil {
		t.Error("accepted")
	}
	if n := r.fake.Calls()["torbox/torrents/createtorrent"]; n != before {
		t.Error("refused torrent sent to TorBox")
	}
}

func TestLinkQuotaMovesTheTransfer(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		together(s)
		s.Provider, s.OtherDebrids = "torbox", map[string]engine.DebridAccess{"debridlink": {Key: "test", Scope: "link"}}
		s.SeedHours = 1
	})
	r.refuse("/v1/api/torrents/requestdl", 429, "DAILY_BANDWIDTH_LIMIT_EXCEEDED")
	data := r.seed("Film.mkv", 1<<20)
	hash := r.add("Film.mkv")
	r.until("done", 30*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", data)
	if r.where(hash) != "debridlink" || !slices.Equal(r.fake.BoxNames(), []string{"Film.mkv"}) {
		t.Error("the first torrent must go on sharing", r.where(hash), r.fake.BoxNames())
	}
}

func TestLeaveOneOfBothServices(t *testing.T) {
	r := newRig(t, together)
	r.seed("SLOW.one.mkv", 1000)
	r.seed("SLOW.two.mkv", 1000)
	one, two := r.add("SLOW.one.mkv"), r.add("SLOW.two.mkv")
	if r.where(two) != "torbox" {
		t.Fatal(r.where(two))
	}
	before, _ := r.eng.Item(one)
	if err := r.eng.SetDebrid(t.Context(), "debridlink", "test", "", false); err != nil {
		t.Fatal(err)
	}
	r.until("moved", 10*time.Second, func() bool { return r.where(two) == "debridlink" })
	if v, _ := r.eng.Item(one); v.Phase != before.Phase || v.Provider != "debridlink" {
		t.Error("the other transfer started again", v)
	}
	if !slices.Equal(r.fake.BoxNames(), []string{"SLOW.two.mkv"}) {
		t.Error("deleted from the account left", r.fake.BoxNames())
	}
	// Coming back only needs the saved key.
	if err := r.eng.SetDebrid(t.Context(), "torbox", "box", "42", true); err != nil {
		t.Fatal(err)
	}
	if set := r.eng.Config.Get(); set.Provider != "debridlink" || !slices.Equal(set.Providers(), []string{"debridlink", "torbox"}) {
		t.Error("wrong services", set.Providers())
	}
}

// Every torrent stays shared after its download, even once imported.
func TestSharingAfterDownload(t *testing.T) {
	settings := func(s *engine.Settings) { together(s); s.SeedHours = 48 }
	r := newRig(t, settings)
	r.seed("SLOW.one.mkv", 1000)
	r.seed("SLOW.two.mkv", 1000)
	r.seed("DEAD.mkv", 1000)
	var hashes []string
	for _, n := range []string{"SLOW.one.mkv", "SLOW.two.mkv"} {
		hashes = append(hashes, r.add(n))
	}
	dead := r.add("DEAD.mkv")
	for _, h := range hashes {
		r.until("done", 40*time.Second, r.phase(h, engine.Done))
	}
	if n := r.eng.SeedCount(); n != 2 {
		t.Errorf("%d in the queue", n)
	}
	for _, h := range append(hashes, dead) {
		if err := r.eng.Delete(h, true); err != nil {
			t.Fatal(err)
		}
	}
	// A torrent that never finished has nothing to share.
	r.until("removal of the dead one", 20*time.Second, func() bool {
		return !slices.Contains(append(r.fake.Names(), r.fake.BoxNames()...), "DEAD.mkv")
	})
	time.Sleep(4 * time.Second)
	seeds, _ := r.eng.Shared(t.Context())
	if len(seeds) != 2 || seeds[0].Provider == seeds[1].Provider {
		t.Fatal(seeds)
	}
	for _, s := range seeds {
		if left := time.Until(time.Unix(s.Until, 0)); left < 47*time.Hour || left > 48*time.Hour || s.Name == "" || s.Size == 0 || s.State != "sharing" || !s.Managed || s.Transfer {
			t.Errorf("wrong seed %+v", s)
		}
	}
	r.stop()
	r.start(settings)
	if n := r.eng.SeedCount(); n != 2 {
		t.Errorf("%d after a restart", n)
	}
	r.eng.Config.Update(func(s *engine.Settings) error { s.SeedHours = 0; return nil })
	r.until("end of the sharing", 20*time.Second, func() bool { return len(r.fake.Names())+len(r.fake.BoxNames()) == 0 })
}

// Leaving an account for the other one never deletes what the user put there.
func TestMovingKeepsTheUsersTorrent(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		together(s)
		s.Provider, s.OtherDebrids = "torbox", map[string]engine.DebridAccess{"debridlink": {Key: "test", Scope: "link"}}
	})
	r.seed("Film.mkv", 1000)
	link, _ := magnet("Film.mkv")
	if _, err := r.eng.DebridClients()[0].Add(t.Context(), debrid.Request{Magnet: link}); err != nil { // by the user
		t.Fatal(err)
	}
	r.refuse("/v1/api/torrents/requestdl", 429, "DAILY_BANDWIDTH_LIMIT_EXCEEDED")
	hash := r.add("Film.mkv")
	r.until("done", 30*time.Second, r.phase(hash, engine.Done))
	if r.where(hash) != "debridlink" {
		t.Fatal("not moved", r.where(hash))
	}
	r.eng.Delete(hash, true)
	r.until("removal of ours", 20*time.Second, func() bool { return len(r.fake.Names()) == 0 })
	time.Sleep(3 * time.Second)
	if !slices.Equal(r.fake.BoxNames(), []string{"Film.mkv"}) {
		t.Error("deleted the user's torrent", r.fake.BoxNames())
	}
}
