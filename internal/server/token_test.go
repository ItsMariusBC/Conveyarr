package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

// visit calls a route as the user of the interface, or with a token.
func visit(t *testing.T, s *Server, h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else {
		w := httptest.NewRecorder()
		setSession(w, req, s.Engine.Config.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
		req.AddCookie(w.Result().Cookies()[0])
		req.Header.Set("X-Conveyarr", "1")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func newToken(t *testing.T, s *Server, h http.Handler) string {
	t.Helper()
	w := visit(t, s, h, "POST", "/api/token", "")
	var out struct{ Token string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || len(out.Token) < 32 {
		t.Fatalf("token: %d %s", w.Code, w.Body)
	}
	return out.Token
}

func TestTokenLifecycle(t *testing.T) {
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	h := s.Handler()
	if w := visit(t, s, h, "GET", "/api/summary", "anything"); w.Code != 401 {
		t.Errorf("no token yet: %d", w.Code)
	}
	first := newToken(t, s, h)
	if w := visit(t, s, h, "GET", "/api/summary", first); w.Code != 200 {
		t.Errorf("summary: %d %s", w.Code, w.Body)
	}
	settings := visit(t, s, h, "GET", "/api/settings", "").Body.String()
	if !strings.Contains(settings, `"hasToken":true`) || strings.Contains(settings, first) || strings.Contains(settings, tokenHash(first)) {
		t.Errorf("settings: %s", settings)
	}
	saved, _ := json.Marshal(s.Engine.Config.Get())
	if strings.Contains(string(saved), first) {
		t.Error("the token itself is saved")
	}

	second := newToken(t, s, h)
	if w := visit(t, s, h, "GET", "/api/summary", first); w.Code != 401 {
		t.Errorf("replaced token: %d", w.Code)
	}
	if w := visit(t, s, h, "DELETE", "/api/token", ""); w.Code != 200 {
		t.Errorf("revocation: %d %s", w.Code, w.Body)
	}
	if w := visit(t, s, h, "GET", "/api/summary", second); w.Code != 401 {
		t.Errorf("revoked token: %d", w.Code)
	}
}

func TestTokenOnlyReadsTheSummary(t *testing.T) {
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	s.Logs = NewLogs(nil)
	h := s.Handler()
	token := newToken(t, s, h)
	for _, route := range []string{
		"GET /api/state", "GET /api/settings", "GET /api/logs", "GET /api/history", "GET /api/alerts", "GET /api/diagnostic",
		"POST /api/token", "DELETE /api/token", "PUT /api/settings", "POST /api/add", "POST /api/password",
	} {
		method, path, _ := strings.Cut(route, " ")
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Conveyarr", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Errorf("%s: got %d, want 401", route, w.Code)
		}
	}
	for path, want := range map[string]int{"/api/v2/torrents/info": 403, "/api/v2/app/preferences": 403} {
		if w := visit(t, s, h, "GET", path, token); w.Code != want {
			t.Errorf("%s: got %d, want %d", path, w.Code, want)
		}
	}
	if w := visit(t, s, h, "POST", "/api/summary", token); w.Code == 200 {
		t.Error("the summary accepts a write")
	}
	// The other secrets are not tokens.
	for _, other := range []string{s.Engine.Config.Get().ClientPass, s.Engine.Config.Get().TokenHash} {
		if w := visit(t, s, h, "GET", "/api/summary", other); w.Code != 401 {
			t.Errorf("another secret opens the summary: %d", w.Code)
		}
	}
}

func TestTokenChangesNeedTheHeader(t *testing.T) {
	s := appServer(t)
	h := s.Handler()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/token", nil)
	setSession(w, req, s.Engine.Config.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
	req.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 || s.Engine.Config.Get().TokenHash != "" {
		t.Errorf("cross-site creation: %d", w.Code)
	}
}

func TestTokenAttempts(t *testing.T) {
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	h := s.Handler()
	token := newToken(t, s, h)
	call := func(token string, want int) {
		t.Helper()
		if w := visit(t, s, h, "GET", "/api/summary", token); w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
	}
	// A dashboard that works never locks itself out.
	for range maxFails * 3 {
		call(token, 200)
	}
	for range maxFails - 1 {
		call("wrong", 401)
	}
	call(token, 200)
	for range maxFails {
		call("wrong", 401)
	}
	call(token, 429)
	// The limit of the token is not that of the login.
	r := httptest.NewRequest("POST", "/api/login", nil)
	if _, limited := s.login(r, engine.Settings{}, "me", "nope", false); limited {
		t.Error("the login is limited too")
	}
	// A request without any token is not an attempt.
	req := httptest.NewRequest("GET", "/api/summary", nil)
	req.RemoteAddr = "192.0.2.9:1"
	for range maxFails * 2 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatalf("without token: %d", w.Code)
		}
	}
}

func TestSummary(t *testing.T) {
	s := appServer(t)
	hash := func(c string) string { return strings.Repeat(c, 40) }
	items := []engine.Item{
		{Hash: hash("a"), Name: "Local", Phase: engine.Local, Files: []*engine.File{{Path: "a.mkv", Size: 1000, Completed: 400}, {Path: "skip.mkv", Size: 50, Skip: true}}},
		{Hash: hash("b"), Name: "Pending", Phase: engine.Pending, TotalSize: 200},
		{Hash: hash("c"), Name: "Paused", Phase: engine.Remote, Paused: true, TotalSize: 5000},
		{Hash: hash("d"), Name: "Done", Phase: engine.Done, Imported: true, TotalSize: 10},
		{Hash: hash("e"), Name: "Failed", Phase: engine.Failed, Error: "personne ne le partage", TotalSize: 9000},
	}
	// The engine only trusts the progress of a file that is there.
	part := filepath.Join(s.Engine.Root(), ".incomplete", hash("a"))
	errs := errors.Join(os.MkdirAll(part, 0o700), os.WriteFile(filepath.Join(part, "a.mkv"), make([]byte, 1000), 0o600), os.WriteFile(filepath.Join(part, "a.mkv.aria2"), nil, 0o600))
	for i := range items {
		errs = errors.Join(errs, s.DB.PutItem(items[i].Hash, &items[i]))
	}
	now := time.Now()
	for i, r := range []engine.Record{
		{Name: "Old failure", Result: "failed", EndedAt: now.Add(-25 * time.Hour).Unix()},
		{Name: "Recent failure", Result: "failed", Error: "torrent refusé", EndedAt: now.Add(-time.Hour).Unix()},
		{Name: "Imported", Result: "imported", EndedAt: now.Unix()},
	} {
		_, err := s.DB.FinishRemoval(hash(string(rune('0'+i))), []int{}, r)
		errs = errors.Join(errs, err)
	}
	cfg := s.Engine.Config
	errs = errors.Join(errs, cfg.Update(func(set *engine.Settings) error { set.DebridKey = "secret-debrid-key"; return nil }))
	if errs != nil {
		t.Fatal(errs)
	}
	dl := debridlink.New("", func() string { return "" })
	dl.HTTP.Transport = accountTransport(func(*http.Request) string { return `{"success":true,"value":{}}` })
	var err error
	if s.Engine, err = engine.New(s.DB, cfg, []debrid.Client{dl}, &aria2.Client{}, s.Engine.Root()); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	w := visit(t, s, h, "GET", "/api/summary", newToken(t, s, h))
	var out struct {
		Active   int
		Speed    *int64
		Left     int64
		DiskFree int64
		Failed   int
		Failures []struct{ Name, Error string }
		Debrids  []struct {
			ID, Name string
			OK, Full bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err, w.Body)
	}
	if out.Active != 2 || out.Speed == nil || *out.Speed != 0 || out.Left != 800 || out.DiskFree <= 0 {
		t.Errorf("transfers: %+v", out)
	}
	if out.Failed != 2 || len(out.Failures) != 2 || out.Failures[0].Name != "Failed" || out.Failures[0].Error != "personne ne le partage" || out.Failures[1].Name != "Recent failure" {
		t.Errorf("failures: %+v", out.Failures)
	}
	if len(out.Debrids) != 1 || out.Debrids[0].ID != "debridlink" || out.Debrids[0].Name != "Debrid-Link" || !out.Debrids[0].OK || out.Debrids[0].Full {
		t.Errorf("services: %+v", out.Debrids)
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Errorf("secret in %s", w.Body)
	}
}

func TestSummaryWithoutAnything(t *testing.T) {
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	h := s.Handler()
	body := visit(t, s, h, "GET", "/api/summary", newToken(t, s, h)).Body.String()
	if !strings.Contains(body, `"failures":[]`) || !strings.Contains(body, `"debrids":[]`) {
		t.Errorf("a list is missing: %s", body)
	}
}
