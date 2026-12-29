package engine_test

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func onAllDebrid(s *engine.Settings) {
	s.Provider, s.RemoveRemote, s.SeedHours, s.SeedRatio = "alldebrid", true, 72, 2
}

func TestAllDebridDownload(t *testing.T) {
	r := newRig(t, onAllDebrid)
	film := r.seed("SLOW/Film.mkv", 1<<20)
	subs := r.seed("SLOW/Subs/fr.srt", 1200)
	r.seed("SLOW/notes.txt", 100)
	link, hash := magnet("SLOW")
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link, SeedMinutes: 60, Category: "radarr"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.eng.Item(hash); v.Phase != engine.Remote || v.Cached || v.Provider != "alldebrid" {
		t.Fatal("should wait", v)
	}
	r.until("done", 30*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/SLOW/Film.mkv", film)
	r.same("radarr/SLOW/Subs/fr.srt", subs)
	if n := r.fake.Calls()["alldebrid/link/unlock"]; n != 2 {
		t.Error(n, "links for two files")
	}
	s := r.shared("SLOW")
	if s.State != "kept" || s.Goal != 0 || s.Required != 0 || s.Until > time.Now().Unix() || r.eng.SeedCount() != 0 {
		t.Error("unexpected sharing", s)
	}
	if err := r.eng.SetPlan(t.Context(), on(s), engine.Plan{Mode: engine.PlanRatio, Ratio: 1})[0]; !errors.Is(err, debrid.ErrUnsupported) {
		t.Error("accepted a ratio", err)
	}
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal without seeding", 15*time.Second, func() bool { return r.fake.Calls()["alldebrid/magnet/delete"] == 1 })
	if left, err := r.eng.DebridClients()[0].Seedbox(t.Context()); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
}

func TestAllDebridCacheOnly(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onAllDebrid(s); s.CachedOnly = true; s.RemoveRemote = false })
	r.seed("SLOW.mkv", 1024)
	film := r.seed("Film.mkv", 1024)
	link, _ := magnet("SLOW.mkv")
	var reject *engine.RejectError
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &reject) || !strings.Contains(err.Error(), "cache") {
		t.Fatal("expected a refusal", err)
	}
	if left, err := r.eng.DebridClients()[0].Seedbox(t.Context()); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	file, hash := privateTorrent("Film.mkv", len(film))
	if _, err := r.eng.Add(engine.AddRequest{File: file, Category: "radarr"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.eng.Item(hash); !v.Cached {
		t.Fatal("not cached", v)
	}
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", film)
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	if s := r.shared("Film.mkv"); s.ID == "" || s.Managed {
		t.Error("must respect disabled removals", s)
	}
}

func TestAllDebridRetriesCacheCleanup(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onAllDebrid(s); s.CachedOnly = true; s.RemoveRemote = false })
	var deletes atomic.Int32
	r.fake.Fault = func(req *http.Request) (int, string) {
		if req.URL.Path == "/v4/magnet/delete" && deletes.Add(1) == 1 {
			return 500, "MAINTENANCE"
		}
		return 0, ""
	}
	r.seed("SLOW.mkv", 1024)
	link, _ := magnet("SLOW.mkv")
	var reject *engine.RejectError
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &reject) {
		t.Fatal(err)
	}
	r.until("retry after failed cleanup", 15*time.Second, func() bool { return deletes.Load() >= 2 })
	if left, err := r.eng.DebridClients()[0].Seedbox(t.Context()); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
}

func TestAllDebridWithTorBox(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); onAllDebrid(s) })
	r.fake.Fault = func(req *http.Request) (int, string) {
		if req.URL.Path == "/v4/magnet/upload" && strings.Contains(req.FormValue("magnets[]"), "Autre.mkv") {
			return 200, "MAGNET_TOO_MANY_ACTIVE"
		}
		return 0, ""
	}
	hash := r.finish("Film.mkv")
	if r.where(hash) != "alldebrid" {
		t.Fatal(r.where(hash))
	}
	r.seed("Partage.mkv", 1000)
	link, _ := magnet("Partage.mkv")
	if _, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link}); err != nil || r.shared("Partage.mkv").Provider != "torbox" {
		t.Error("sharing requires a service that can seed", err)
	}
	r.seed("Ratio.mkv", 1024)
	link, _ = magnet("Ratio.mkv")
	req := engine.AddRequest{Magnet: link, Provider: "alldebrid", Plan: engine.Plan{Mode: engine.PlanRatio, Ratio: 2}}
	if _, err := r.eng.Add(req); !errors.Is(err, debrid.ErrUnsupported) {
		t.Error("accepted a ratio on AllDebrid", err)
	}
	req.Provider = ""
	if hash, err := r.eng.Add(req); err != nil || r.where(hash) != "torbox" {
		t.Error("explicit sharing plan ignored", err)
	}
	r.seed("Autre.mkv", 1024)
	if other := r.add("Autre.mkv"); r.where(other) != "torbox" {
		t.Error("wrong fallback", r.where(other))
	}
}

func TestAllDebridFailure(t *testing.T) {
	r := newRig(t, onAllDebrid)
	r.seed("FAILED.mkv", 1000)
	hash := r.add("FAILED.mkv")
	r.until("permanent failure", 15*time.Second, r.phase(hash, engine.Failed))
	if v, _ := r.eng.Item(hash); v.ErrorKind != engine.FailSubmission || !strings.Contains(v.Error, "AllDebrid") {
		t.Error(v)
	}
}
