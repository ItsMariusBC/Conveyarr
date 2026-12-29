package engine_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// Premiumize lists its transfers without their sizes, and one may be unreadable.
func TestSpeedTestOnPremiumize(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider = "premiumize" })
	r.seed("Un.mkv", 1200)
	r.seed("Deux/Film.mkv", 90_000)
	r.put(0, "Un.mkv")
	r.put(0, "Deux")
	size := func() int64 {
		t.Helper()
		if err := r.eng.TestSpeed(t.Context(), "premiumize"); err != nil {
			t.Fatal(err)
		}
		return r.eng.SpeedTests().Tests["premiumize"].Size
	}
	if n := size(); n != 90_000 {
		t.Error("not the biggest file", n)
	}
	broken := r.shared("Deux").ID
	r.fake.Fault = func(q *http.Request) (int, string) {
		if q.URL.Path == "/api/folder/list" && q.URL.Query().Get("id") == broken {
			return 200, "permanent_error"
		}
		return 0, ""
	}
	if n := size(); n != 1200 {
		t.Error("not the other file", n)
	}
	if names := r.fake.PremiumizeNames(); !slices.Equal(names, []string{"Deux", "Un.mkv"}) {
		t.Error("the account changed", names)
	}
}

func TestSpeedTestOnAllDebrid(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { s.Provider = "alldebrid" })
	r.seed("Film.mkv", 90_000)
	r.put(0, "Film.mkv")
	if err := r.eng.TestSpeed(t.Context(), "alldebrid"); err != nil {
		t.Fatal(err)
	}
	if s := r.eng.SpeedTests().Tests["alldebrid"]; s.Size != 90_000 || s.Received != 90_000 {
		t.Error(s)
	}
}
