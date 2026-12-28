package engine_test

import (
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func (r *rig) stats(period string) engine.Stats {
	r.Helper()
	s, err := r.eng.Stats(period, time.UTC)
	if err != nil {
		r.Fatal(err)
	}
	return s
}

func TestStats(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Film.mkv", 300_000)
	r.finish("SLOW.other.mkv")
	r.until("done", 40*time.Second, r.phase(r.add("Film.mkv"), engine.Done))

	for period, n := range map[string]int{"day": 24, "week": 7, "month": 30, "year": 364, "all": 30} {
		s := r.stats(period)
		if len(s.Bars) != n || s.Received != 301_000 || s.Bars[n-1].Received != 301_000 || s.Done != 2 || s.Failed != 0 || s.Before != nil {
			t.Errorf("%s: %+v", period, s)
		}
	}
	s := r.stats("day")
	if len(s.Flows) != 1 || s.Flows[0] != (engine.Flow{Provider: "debridlink", App: "radarr", Received: 301_000, Done: 2}) {
		t.Errorf("wrong origin %+v", s.Flows)
	}
	if len(s.Biggest) != 2 || s.Biggest[0].Name != "Film.mkv" || s.Biggest[0].Size != 300_000 || s.Peak == 0 || s.Busy == 0 {
		t.Errorf("wrong details %+v", s)
	}
	if len(r.eng.Speeds()) == 0 {
		t.Error("no speed")
	}
	if _, err := r.eng.Stats("century", time.UTC); err != engine.ErrPeriod {
		t.Error("unknown period", err)
	}

	r.stop()
	r.start(nil)
	r.until("an idle second", 10*time.Second, func() bool { return len(r.eng.Speeds()) > 1 })
	if again := r.stats("day"); again.Received != s.Received || again.Done != 2 || again.Since != s.Since {
		t.Errorf("a restart changed %+v", again)
	}
}

func TestStatsCountFailuresOnce(t *testing.T) {
	r := newRig(t, nil)
	r.seed("Junk/readme.exe", 10)
	hash := r.add("Junk")
	r.until("failure", 20*time.Second, r.phase(hash, engine.Failed))
	r.until("count", 5*time.Second, func() bool { return r.stats("day").Failed == 1 })
	r.stop()
	r.start(nil)
	n := len(r.eng.Speeds())
	r.until("three more ticks", 10*time.Second, func() bool { return len(r.eng.Speeds()) >= n+3 })
	if s := r.stats("day"); s.Failed != 1 || s.Done != 0 {
		t.Errorf("wrong count %+v", s)
	}
}

func TestStatsOfTheSharing(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onTorBox(s); s.RemoveRemote, s.SeedHours = true, 72 })
	r.finish("SLOW.shared.mkv")
	first := r.shared("SLOW.shared.mkv")
	r.until("more sent", 70*time.Second, func() bool { return r.shared("SLOW.shared.mkv").Uploaded > first.Uploaded })
	last := r.shared("SLOW.shared.mkv")
	if s := r.stats("day"); s.Sent < last.Uploaded-first.Uploaded || s.Sent > last.Uploaded || s.BySent["torbox"] != s.Sent {
		t.Errorf("sent %d between %d and %d", s.Sent, first.Uploaded, last.Uploaded)
	}
}
