package engine_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

func onTorBox(s *engine.Settings) { s.Provider = "torbox" }

func TestTorBoxDownload(t *testing.T) {
	r := newRig(t, onTorBox)
	film := r.seed("Film.2020/Film.2020.mkv", 5<<20)
	subs := r.seed("Film.2020/Subs/fr.srt", 1200)
	r.seed("Film.2020/lisez-moi.txt", 10)
	renewed := r.seed("EXPIRED.mkv", 2<<20)
	prepared := r.seed("PREPARE.mkv", 1<<20)
	one, two, three := r.add("Film.2020"), r.add("EXPIRED.mkv"), r.add("PREPARE.mkv")
	if v, _ := r.eng.Item(one); !v.Cached {
		t.Error("missed a cached torrent", v)
	}
	if v, _ := r.eng.Item(three); v.Phase != engine.Remote || v.Cached {
		t.Error("a torrent not on the storage yet is not ready", v)
	}
	for _, hash := range []string{one, two, three} {
		r.until("done", 40*time.Second, r.phase(hash, engine.Done))
	}
	r.same("radarr/Film.2020/Film.2020.mkv", film)
	r.same("radarr/Film.2020/Subs/fr.srt", subs)
	r.same("radarr/EXPIRED/EXPIRED.mkv", renewed)
	r.same("radarr/PREPARE/PREPARE.mkv", prepared)
	if n := r.fake.Calls()["torbox/torrents/requestdl"]; n != 5 { // the ignored file needs none
		t.Errorf("%d links asked for 4 files, one of them twice", n)
	}
}

func TestTorBoxQueue(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider, s.RemoveRemote = "torbox", true })
	data := r.seed("QUEUED.mkv", 1<<20)
	r.seed("QUEUED.other.mkv", 1<<20)
	hash, other := r.add("QUEUED.mkv"), r.add("QUEUED.other.mkv")
	if v, _ := r.eng.Item(hash); v.Phase != engine.Remote || v.RemotePercent != 0 {
		t.Fatal("not waiting in the queue", v)
	}
	if err := r.eng.Delete(other, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal from the queue", 20*time.Second, func() bool { return slices.Equal(r.fake.BoxNames(), []string{"QUEUED.mkv"}) })
	r.until("done", 30*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/QUEUED/QUEUED.mkv", data)
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal under its new ID", 20*time.Second, func() bool { return len(r.fake.BoxNames()) == 0 })
}

func TestTorBoxRefusals(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider, s.CachedOnly, s.RemoveRemote = "torbox", true, true })
	r.seed("BANNED.mkv", 10)
	r.seed("SLOW.mkv", 10)
	r.seed("Film.mkv", 1000)
	var reject *engine.RejectError
	for name, why := range map[string]string{"BANNED.mkv": "légales", "SLOW.mkv": "cache"} {
		link, _ := magnet(name)
		if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &reject) || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// A torrent of the user is used, never deleted.
	link, _ := magnet("Film.mkv")
	if _, err := r.eng.Debrid.Add(context.Background(), debrid.Request{Magnet: link}); err != nil {
		t.Fatal(err)
	}
	hash := r.add("Film.mkv")
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
	r.eng.Delete(hash, true)
	time.Sleep(4 * time.Second)
	if !slices.Equal(r.fake.BoxNames(), []string{"Film.mkv"}) {
		t.Fatal("wrong torrents left", r.fake.BoxNames())
	}
}

// The time asked for by a tracker only counts if TorBox really shares.
func TestTorBoxSharing(t *testing.T) {
	r := newRig(t, onTorBox)
	seeds := make(chan string, 2)
	r.fake.Fault = func(q *http.Request) (int, string) {
		if strings.HasSuffix(q.URL.Path, "/createtorrent") {
			seeds <- q.FormValue("seed")
		}
		return 0, ""
	}
	r.seed("Film.mkv", 1000)
	r.seed("Autre.mkv", 1000)
	r.add("Film.mkv")
	link, _ := magnet("Autre.mkv")
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link, SeedMinutes: 60}); err != nil {
		t.Fatal(err)
	}
	if first, second := <-seeds, <-seeds; first != "" || second != "2" {
		t.Errorf("got %q then %q", first, second)
	}
}

// An outage of the links is not a failure of the file.
func TestTorBoxLinkOutage(t *testing.T) {
	r := newRig(t, onTorBox)
	var down atomic.Bool
	down.Store(true)
	r.fake.Fault = func(q *http.Request) (int, string) {
		if down.Load() && strings.HasSuffix(q.URL.Path, "/requestdl") {
			return 429, "RATE_LIMIT_EXCEEDED"
		}
		return 0, ""
	}
	r.seed("Film.mkv", 1000)
	r.seed("Autre.mkv", 1000)
	one := r.add("Film.mkv")
	r.add("Autre.mkv")
	r.until("notice", 10*time.Second, func() bool {
		return slices.ContainsFunc(r.eng.List(), func(v engine.View) bool { return strings.Contains(v.Notice, "patienter") })
	})
	time.Sleep(4 * time.Second)
	if n := r.fake.Calls()["torbox/torrents/requestdl"]; n != 1 {
		t.Errorf("%d calls to a blocked endpoint", n)
	}
	if v, _ := r.eng.Item(one); v.Phase != engine.Local {
		t.Error("an outage changed the transfer", v)
	}
}

func TestSwitchDebrid(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.RemoveRemote = true })
	data := r.seed("SLOW.mkv", 1<<20)
	hash := r.add("SLOW.mkv")
	if v, _ := r.eng.Item(hash); v.Phase != engine.Remote {
		t.Fatal(v)
	}
	first := r.eng.DebridClient()
	before := r.eng.Config.Get()
	if err := r.eng.SetDebrid(t.Context(), torbox.New(r.url).ForAccount("box"), "box", "42"); err != nil {
		t.Fatal(err)
	}
	r.until("added to TorBox", 10*time.Second, func() bool { return slices.Equal(r.fake.BoxNames(), []string{"SLOW.mkv"}) })
	r.until("done", 30*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/SLOW/SLOW.mkv", data)
	if !slices.Contains(r.fake.Names(), "SLOW.mkv") {
		t.Error("the torrent left on Debrid-Link was deleted")
	}
	set := r.eng.Config.Get()
	if set.Provider != "torbox" || set.DebridKey != "box" || set.DebridScope == before.DebridScope || set.Debrid("debridlink").Key != "test" {
		t.Error("wrong settings after the switch")
	}

	// What waits for its removal on TorBox is not looked for on Debrid-Link.
	r.eng.SetDebrid(t.Context(), first.ForAccount("test"), "test", before.DebridAccount)
	if set := r.eng.Config.Get(); set.Provider != "debridlink" || set.DebridKey != "test" || set.DebridScope != before.DebridScope || set.Debrid("torbox").Account != "42" || len(set.OtherDebrids) != 1 {
		t.Error("the first access did not come back")
	}
	r.stop()
	r.start(nil)
	if got := r.eng.Config.Get(); got.Provider != "debridlink" || got.Debrid("torbox").Key != "box" {
		t.Error("the access did not survive a restart")
	}
}
