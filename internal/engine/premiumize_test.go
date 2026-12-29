package engine_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func TestPremiumizeDownload(t *testing.T) {
	set := func(s *engine.Settings) {
		s.Provider, s.RemoveRemote, s.SeedHours, s.SeedRatio = "premiumize", true, 72, 2
	}
	r := newRig(t, set)
	film := r.seed("SLOW/Film.mkv", 1<<20)
	subs := r.seed("SLOW/Subs/fr.srt", 1200)
	r.seed("SLOW/notes.txt", 10)
	link, _ := magnet("SLOW")
	hash, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "radarr", SeedMinutes: 600})
	if err != nil || !r.phase(hash, engine.Remote)() {
		t.Fatal(hash, err)
	}
	s := r.shared("SLOW")
	if s.Hash != hash || !s.Busy || !s.Transfer || s.Goal != 0 || s.Required != 0 {
		t.Fatal(s)
	}
	if err := r.eng.RemoveShared(t.Context(), on(s))[0]; err == nil {
		t.Fatal("removed a busy transfer")
	}
	r.until("done", 40*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/SLOW/Film.mkv", film)
	r.same("radarr/SLOW/Subs/fr.srt", subs)
	r.stop()
	r.start(set)
	s = r.shared("SLOW")
	if s.Hash != hash || s.State != "sharing" || !s.Transfer || s.Busy || s.Goal != 0 || s.Required != 0 || s.Until > time.Now().Unix() {
		t.Fatal("wrong transfer after restart", s)
	}
	if err := r.eng.SetPlan(t.Context(), on(s), engine.Plan{Mode: engine.PlanRatio, Ratio: 3})[0]; err != debrid.ErrUnsupported {
		t.Error(err)
	}
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal without waiting for a ratio or duration", 15*time.Second, func() bool {
		return len(r.fake.PremiumizeNames()) == 0
	})
}

func TestPremiumizeCachedOnly(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider, s.CachedOnly = "premiumize", true })
	r.seed("SLOW.mkv", 100)
	link, _ := magnet("SLOW.mkv")
	var reject *engine.RejectError
	if _, err := r.eng.Add(engine.AddRequest{Magnet: link}); !errors.As(err, &reject) || !strings.Contains(err.Error(), "cache") || r.fake.Calls()["premiumize/transfer/create"] != 0 {
		t.Fatal(err, r.fake.Calls())
	}
	data := r.seed("Film.mkv", 1000)
	hash := r.add("Film.mkv")
	r.until("done", 25*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", data)
	if v, _ := r.eng.Item(hash); !v.Cached || !slices.Equal(r.fake.PremiumizeNames(), []string{"Film.mkv"}) {
		t.Error(v, r.fake.PremiumizeNames())
	}
}

func TestPremiumizeAlongsideTorBox(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.Provider = "premiumize" })
	r.refuse("/api/transfer/create", 200, "account_limit_reached")
	r.seed("Film.mkv", 1000)
	if hash := r.add("Film.mkv"); r.where(hash) != "torbox" {
		t.Fatal(r.eng.Item(hash))
	}
}

func TestPremiumizeOwnTransfers(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider = "premiumize" })
	r.seed("Un.mkv", 1200)
	r.seed("Deux.mkv", 1200)
	r.put(0, "Un.mkv")
	r.put(0, "Deux.mkv")
	// The API has no info hashes for transfers added outside Conveyarr.
	r.stop()
	r.start(nil)
	s := r.shared("Un.mkv")
	if s.ID == "" || s.Hash != "" || s.Magnet != "" || s.Managed {
		t.Fatal(s)
	}
	if files, err := r.eng.SharedFiles(t.Context(), on(s)[0]); err != nil || len(files) != 1 || files[0].Path != "Un.mkv" {
		t.Fatal(files, err)
	}
	r.ok(r.eng.RemoveShared(t.Context(), on(s)))
	if !slices.Equal(r.fake.PremiumizeNames(), []string{"Deux.mkv"}) {
		t.Fatal(r.fake.PremiumizeNames())
	}
	link, _ := magnet("Un.mkv")
	if _, err := r.eng.Share(t.Context(), engine.AddRequest{Magnet: link}); err != debrid.ErrUnsupported {
		t.Fatal(err)
	}
}

func TestPremiumizeTorrentFile(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider = "premiumize" })
	data := r.seed("film.mkv", 12)
	file := []byte("d4:infod6:lengthi12e4:name8:film.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee")
	hash, err := r.eng.Add(engine.AddRequest{File: file, Category: "radarr"})
	if err != nil {
		t.Fatal(err)
	}
	r.until("done", 25*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/film/film.mkv", data)
	if err := r.eng.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	r.until("removal of a private transfer", 15*time.Second, func() bool {
		return len(r.fake.PremiumizeNames()) == 0
	})
}

func TestPremiumizeFailedTransfer(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider, s.StallMinutes = "premiumize", 0 })
	r.seed("FAILED.mkv", 1200)
	hash := r.add("FAILED.mkv")
	r.until("failure reported by the service", 5*time.Second, r.phase(hash, engine.Failed))
	if v, _ := r.eng.Item(hash); v.ErrorKind != engine.FailRejected {
		t.Error(v)
	}
}

func TestPremiumizePrivateSharing(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { together(s); s.Provider = "premiumize" })
	r.seed("film.mkv", 12)
	file := []byte("d4:infod6:lengthi12e4:name8:film.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee")
	_, err := r.eng.Share(t.Context(), engine.AddRequest{File: file})
	if err != nil || len(r.fake.PremiumizeNames()) != 0 || !slices.Equal(r.fake.BoxNames(), []string{"film.mkv"}) {
		t.Fatal("private sharing needs one capable service", err, r.fake.BoxNames())
	}
}

func TestPremiumizeFetchNew(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider = "premiumize" })
	r.seed("Ancien.mkv", 200)
	r.put(0, "Ancien.mkv")
	at, err := r.eng.PrepareFetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	data := r.seed("Nouveau.mkv", 1500)
	r.put(0, "Nouveau.mkv")
	// A fresh client sees only the IDs, just like transfers added on the site.
	r.stop()
	r.start(func(s *engine.Settings) { s.FetchSince, s.FetchCategory = at, "films" })
	r.until("new transfer only", 25*time.Second, func() bool {
		items := r.eng.List()
		return len(items) == 1 && items[0].Phase == engine.Done
	})
	r.same("films/Nouveau/Nouveau.mkv", data)
	check := func() {
		t.Helper()
		s := r.shared("Nouveau.mkv")
		if !s.Transfer || s.Hash != "" || s.Magnet != "" {
			t.Errorf("local key must not become an info hash: %+v", s)
		}
		p, err := r.eng.PreviewCleanup(t.Context())
		if err != nil || len(p.Rows) != 1 || p.Rows[0].Name != "Ancien.mkv" || p.Rows[0].Eligible {
			t.Fatal(p, err)
		}
	}
	check()
	r.stop()
	r.start(nil)
	check()
	if err := r.eng.Delete(r.eng.List()[0].Hash, true); err != nil {
		t.Fatal(err)
	}
	r.stop()
	r.start(nil)
	p, err := r.eng.PreviewCleanup(t.Context())
	if err != nil || len(p.Rows) != 2 || p.Rows[0].Eligible || p.Rows[1].Eligible || len(r.eng.List()) != 0 || r.fake.Calls()["premiumize/transfer/create"] != 2 {
		t.Fatal(p, err, r.eng.List(), r.fake.Calls())
	}
}
