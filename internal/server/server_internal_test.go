package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

func TestHealth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{Engine: &engine.Engine{Aria: &aria2.Client{}}}
		h := s.Handler()
		check := func(want int) {
			t.Helper()
			res := httptest.NewRecorder()
			h.ServeHTTP(res, httptest.NewRequest("GET", "/health", nil))
			if res.Code != want {
				t.Errorf("health: got %d, want %d", res.Code, want)
			}
		}
		check(200)
		time.Sleep(20 * time.Second)
		check(200)
		time.Sleep(time.Minute)
		check(503)
		s.healthy(true)
		time.Sleep(30 * time.Second)
		check(200)
		time.Sleep(20 * time.Second)
		check(503)
	})
}

func TestTuningUnavailable(t *testing.T) {
	var attempts atomic.Int32
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "aria2.changeGlobalOption" && attempts.Add(1) == 1 {
			fmt.Fprint(w, `{"error":{"code":1,"message":"busy"}}`)
			return
		}
		fmt.Fprint(w, `{"result":{"version":"test"}}`)
	}))
	defer rpc.Close()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Engine: &engine.Engine{Config: cfg, Aria: aria2.Remote(t.Context(), rpc.URL, "", dir)}}
	res := httptest.NewRecorder()
	s.apiSaveSettings(res, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"limitKB":42}`)))
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"applied":false`) || cfg.Get().LimitKB != 42 {
		t.Fatalf("tuning: %d %s", res.Code, res.Body)
	}
	s.retryTuning(t.Context())
	s.retryTuning(t.Context())
	if attempts.Load() != 2 || s.tuningPending {
		t.Errorf("got %d attempts, pending=%v", attempts.Load(), s.tuningPending)
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *deadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func TestLoginDeadlines(t *testing.T) {
	h := (&Server{}).Handler()
	for _, path := range []string{"/api/setup", "/api/login", "/api/v2/auth/login"} {
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.deadline.IsZero() || time.Until(w.deadline) > 15*time.Second {
			t.Errorf("%s read deadline: %v", path, w.deadline)
		}
	}
}

func TestCanceledAccountCheck(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":false,"error":"server_error"}`)
	}))
	defer fake.Close()
	s := &Server{Engine: &engine.Engine{Debrid: debridlink.New(fake.URL, func() string { return "test" })}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.accountStatus(ctx)
	if !s.accAt.IsZero() {
		t.Error("canceled request cached")
	}
}

func TestExpiredResult(t *testing.T) {
	s := &Server{releases: map[string]cachedRelease{"old": {at: time.Now().Add(-time.Hour)}}}
	w := httptest.NewRecorder()
	s.apiGrab(w, httptest.NewRequest("POST", "/api/grab", strings.NewReader(`{"token":"old"}`)))
	if w.Code != http.StatusGone {
		t.Errorf("got %d, want 410", w.Code)
	}
}
