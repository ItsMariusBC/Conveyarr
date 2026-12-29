package engine_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func onRealDebrid(s *engine.Settings) {
	s.Provider, s.SeedHours, s.SeedRatio, s.RemoveRemote = "realdebrid", 72, 2, true
}

func TestRealDebridDownload(t *testing.T) {
	r := newRig(t, onRealDebrid)
	film := r.seed("META.SLOW/Film.mkv", 2<<20)
	subs := r.seed("META.SLOW/Subs/fr.srt", 1200)
	r.seed("META.SLOW/doc.txt", 30)
	link, _ := magnet("META.SLOW")
	hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr", SeedMinutes: 120})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := r.eng.Item(hash); v.Phase != engine.Remote || v.Cached {
		t.Fatal(v)
	}
	r.until("download from Real-Debrid", 40*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/META.SLOW/Film.mkv", film)
	r.same("radarr/META.SLOW/Subs/fr.srt", subs)
	if n := r.fake.Calls()["realdebrid/unrestrict/link"]; n != 2 {
		t.Error(n)
	}
	s := r.shared("META.SLOW")
	if s.State != "kept" || s.Goal != 0 || s.Required != 0 || r.eng.SeedCount() != 0 {
		t.Error("wrong sharing state", s)
	}
	if err := r.eng.SetPlan(t.Context(), on(s), engine.Plan{Mode: engine.PlanRatio, Ratio: 2})[0]; !errors.Is(err, debrid.ErrUnsupported) {
		t.Error(err)
	}
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal without seeding", 15*time.Second, func() bool { return r.fake.Calls()["realdebrid/torrents/delete"] == 1 })
	if left, err := r.eng.DebridClients()[0].Seedbox(t.Context()); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
}

func TestRealDebridChoose(t *testing.T) {
	r := newRig(t, onRealDebrid)
	r.seed("Serie/one.mkv", 32)
	data := r.seed("Serie/two.mkv", 1024)
	link, _ := magnet("Serie")
	hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr", Choose: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := r.shared("Serie"); s.State != "waiting" || !s.Transfer {
		t.Fatal(s)
	}
	if err := r.eng.ChooseFiles(t.Context(), hash, []string{"two.mkv"}); err != nil {
		t.Fatal(err)
	}
	r.until("only the chosen file", 25*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Serie/two.mkv", data)
	if v, _ := r.eng.Item(hash); v.FileCount != 1 || v.Size != 1024 {
		t.Error(v)
	}
}

func TestRealDebridRefusals(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onRealDebrid(s); s.CachedOnly = true })
	r.refuse("/rest/1.0/unrestrict/link", 403, "35")
	for file, reason := range map[string]string{"SLOW.mkv": "cache", "BANNED.mkv": "légales"} {
		r.seed(file, 1024)
		link, hash := magnet(file)
		var rejected *engine.RejectError
		if _, err := r.eng.Add(engine.AddRequest{Magnet: link, Automatic: true}); !errors.As(err, &rejected) || !strings.Contains(err.Error(), reason) {
			t.Error(file, err)
		}
		if _, ok := r.eng.Item(hash); ok {
			t.Error(file, "left in queue")
		}
	}
	if left, err := r.eng.DebridClients()[0].Seedbox(t.Context()); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
	r.seed("Film.mkv", 1024)
	hash := r.add("Film.mkv")
	r.until("final refusal at unrestrict", 10*time.Second, r.phase(hash, engine.Failed))
	if v, _ := r.eng.Item(hash); v.ErrorKind != engine.FailRejected || !strings.Contains(v.Error, "légales") {
		t.Error(v)
	}
}

func TestRealDebridTogether(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		onRealDebrid(s)
		s.Together = true
		s.OtherDebrids = map[string]engine.DebridAccess{"torbox": {Key: "box", Scope: "box"}}
	})
	r.seed("SLOW.mkv", 1024)
	r.seed("Film.mkv", 1024)
	link, _ := magnet("Film.mkv")
	if _, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link, Provider: "realdebrid"}); !errors.Is(err, debrid.ErrUnsupported) {
		t.Error("cannot seed", err)
	}
	if _, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link}); err != nil || r.shared("Film.mkv").Provider != "torbox" {
		t.Error("share on TorBox", err)
	}
	if hash := r.add("SLOW.mkv"); r.where(hash) != "realdebrid" {
		t.Error(r.eng.Item(hash))
	}
}

func TestRealDebridBlockedLinkFallback(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); onRealDebrid(s) })
	r.refuse("/rest/1.0/unrestrict/link", 403, "35")
	data := r.seed("Film.mkv", 1024)
	hash := r.add("Film.mkv")
	r.until("another service after a blocked link", 20*time.Second, r.phase(hash, engine.Done))
	if r.where(hash) != "torbox" || r.fake.Calls()["realdebrid/unrestrict/link"] != 1 {
		t.Fatal(r.where(hash), r.fake.Calls())
	}
	r.same("radarr/Film/Film.mkv", data)
}

func TestRealDebridNeverSeeds(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		onRealDebrid(s)
		s.Together = true
		s.OtherDebrids = map[string]engine.DebridAccess{"torbox": {Key: "box", Scope: "box"}}
	})
	r.seed("Film.mkv", 1024)
	link, _ := magnet("Film.mkv")
	hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Plan: engine.Plan{Mode: engine.PlanRatio, Ratio: 1.5}})
	if err != nil || r.where(hash) != "torbox" {
		t.Error(err, r.where(hash))
	}
}

func TestRealDebridExistingCacheMiss(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		onRealDebrid(s)
		s.CachedOnly = true
		s.Arrs = []arr.Instance{{ID: "movies", Kind: arr.Radarr, Category: "movies", CachedOnly: new(false)}}
	})
	r.seed("Mine.mkv", 1024)
	link, hash := magnet("Mine.mkv")
	tor, err := r.eng.DebridClients()[0].Add(t.Context(), debrid.Request{Magnet: link, Hash: hash, Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	var rejected *engine.RejectError
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &rejected) {
		t.Fatal("expected a cache miss", err)
	}
	if s := r.shared("Mine.mkv"); s.ID != tor.ID || s.Managed {
		t.Fatal("scheduled removal of an existing torrent", s)
	}
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "movies"}); err != nil {
		t.Fatal("ignored cache override for an existing torrent", err)
	}
}

func TestRealDebridExisting(t *testing.T) {
	r := newRig(t, onRealDebrid)
	r.seed("Mine/one.mkv", 1024)
	r.seed("Mine/two.mkv", 512)
	link, hash := magnet("Mine")
	dl := r.eng.DebridClients()[0]
	tor, err := dl.Add(t.Context(), debrid.Request{Magnet: link, Hash: hash, Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	r.add("Mine")
	if v, _ := r.eng.Item(hash); !v.Choosing {
		t.Fatal("lost the pending choice", v)
	}
	if err := r.eng.ChooseFiles(t.Context(), hash, []string{"two.mkv"}); err != nil {
		t.Fatal(err)
	}
	r.until("done", 20*time.Second, r.phase(hash, engine.Done))
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("gone from transfers", 10*time.Second, func() bool { _, ok := r.eng.Item(hash); return !ok })
	if ts, err := dl.Seedbox(t.Context()); err != nil || len(ts) != 1 || ts[tor.ID] != hash || r.fake.Calls()["realdebrid/torrents/addMagnet"] != 1 {
		t.Fatal("changed the user's torrent", ts, err)
	}
}

func TestRealDebridArchive(t *testing.T) {
	r := newRig(t, onRealDebrid)
	r.seed("RAR/one.mkv", 1024)
	r.seed("RAR/two.srt", 16)
	r.seed("RAR/doc.txt", 10)
	hash := r.add("RAR")
	r.until("archive refused", 20*time.Second, func() bool {
		return r.phase(hash, engine.Failed)() || r.fake.Calls()["realdebrid/torrents/selectFiles"] > 2
	})
	if v, _ := r.eng.Item(hash); !strings.Contains(v.Error, "archive RAR") || r.fake.Calls()["realdebrid/torrents/selectFiles"] != 2 {
		t.Error(v, r.fake.Calls())
	}
	if _, err := r.eng.SharedFiles(t.Context(), on(r.shared("RAR"))[0]); err == nil || !strings.Contains(err.Error(), "archive RAR") {
		t.Error("offered links to an archive", err)
	}
}

func TestRealDebridCachedChoice(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onRealDebrid(s); s.CachedOnly = true })
	r.seed("Cache/one.mkv", 1024)
	data := r.seed("Cache/two.mkv", 512)
	link, _ := magnet("Cache")
	hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr", Choose: true})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := r.eng.Item(hash); !v.Choosing || v.Phase != engine.Remote {
		t.Fatal(v)
	}
	if err := r.eng.ChooseFiles(t.Context(), hash, []string{"two.mkv"}); err != nil {
		t.Fatal(err)
	}
	r.until("chosen file from cache", 25*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Cache/two.mkv", data)
	if n := r.fake.Calls()["realdebrid/unrestrict/link"]; n != 1 {
		t.Error(n)
	}
}
