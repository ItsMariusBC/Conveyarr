package server

import (
	"encoding/json"
	"fmt"
	"io"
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

// A provider gives each IPv6 subscriber at least a whole /64.
func TestLoginAttemptsIPv6(t *testing.T) {
	s := &Server{}
	s.Handler()
	limited := func(ip string) bool {
		r := httptest.NewRequest("POST", "/api/login", nil)
		r.RemoteAddr = "[" + ip + "]:1234"
		_, limited := s.login(r, engine.Settings{}, "me", "nope", false)
		return limited
	}
	for i := range maxFails {
		if limited(fmt.Sprintf("2001:db8::%x", i+1)) {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if !limited("2001:db8::ffff") {
		t.Error("another address of the same network got more attempts")
	}
	if limited("2001:db8:0:1::1") {
		t.Error("another network refused")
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

func TestSeedingTimeLimitOnAdd(t *testing.T) {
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
	if err := cfg.Update(func(s *engine.Settings) error { s.DebridKey = "test"; return nil }); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(db, cfg, nil, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/v2/torrents/add", strings.NewReader("paused=true&seedingTimeLimit=7220&urls=magnet:?xt=urn:btih:"+strings.Repeat("a", 40)))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	(&Server{Engine: eng}).qbitAdd(w, r)
	var saved struct{ SeedMinutes int }
	err = db.EachItem(func(_ string, raw []byte) error { return json.Unmarshal(raw, &saved) })
	if err != nil || saved.SeedMinutes != 7220 {
		t.Fatal(saved, err, w.Body)
	}
}

type accountTransport func(*http.Request) string

func (f accountTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

func TestOldAccountRefreshCannotReplaceValidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
		if err := cfg.Update(func(s *engine.Settings) error { s.DebridKey = "test"; return nil }); err != nil {
			t.Fatal(err)
		}
		dl := debridlink.New("", func() string { return "test" })
		resume := make(chan struct{})
		var calls atomic.Int32
		dl.HTTP.Transport = accountTransport(func(r *http.Request) string {
			if r.URL.Path == "/api/v2/account/infos" {
				if calls.Add(1) == 1 {
					<-resume
					return `{"success":true,"value":{"username":"demo","premiumLeft":86400}}`
				}
				return `{"success":true,"value":{"username":"demo","premiumLeft":172800}}`
			}
			return `{"success":true,"value":{}}`
		})
		eng, err := engine.New(db, cfg, dl, nil, dir)
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Engine: eng}
		s.accountStatus()
		synctest.Wait()
		w := httptest.NewRecorder()
		s.saveKey(w, httptest.NewRequest("PUT", "/api/settings", nil), "test")
		close(resume)
		synctest.Wait()
		if info := s.accountStatus(); w.Code != 200 || info == nil || info.Premium != 2 {
			t.Fatal(w.Code, info)
		}
	})
}
