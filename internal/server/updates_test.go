package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func TestNewerRelease(t *testing.T) {
	for _, tc := range []struct {
		running, latest string
		want            bool
	}{
		{"1.0.0", "v1.0.1", true},
		{"1.9.0", "v1.10.0", true},
		{"1.2.3", "v1.2.3", false},
		{"2.0.0", "v1.9.9", false},
		{"1.2.0-rc.1", "v1.2.0", true},
		{"1.2.0-rc.1", "v1.1.0", false},
		{"dev", "v1.0.0", false},
		{"dev-3a31ee6", "v1.0.0", false},
		{"1.0.0", "", false},
		{"1.0.0", "v2", false},
		{"1.0.0", "v2.0.0/../../evil", false},
	} {
		if got := newer(tc.latest, tc.running); got != tc.want {
			t.Errorf("%s after %s: %v", tc.latest, tc.running, got)
		}
	}
}

type github func(*http.Request) (int, string)

func (f github) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := f(r)
	if code == 0 {
		return nil, errors.New("connection refused")
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestUpdates(t *testing.T) {
	s := appServer(t)
	var journal bytes.Buffer
	log := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&journal, nil)))
	defer slog.SetDefault(log)
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		asked, code, body := 0, 200, `{"tag_name":"v1.2.0","html_url":"https://evil.example"}`
		answer := func(newCode int, newBody string) {
			mu.Lock()
			defer mu.Unlock()
			code, body = newCode, newBody
		}
		start := func(version string) (*Server, func()) {
			web := &Server{Engine: s.Engine, DB: s.DB, Version: version}
			web.Engine.Aria = &aria2.Client{}
			web.github = github(func(r *http.Request) (int, string) {
				mu.Lock()
				defer mu.Unlock()
				asked++
				if r.URL.String() != "https://api.github.com/repos/ItsMariusBC/Conveyarr/releases/latest" || r.Header.Get("User-Agent") != "Conveyarr" || r.Header.Get("Cookie") != "" || r.ContentLength != 0 {
					t.Errorf("request: %s %v", r.URL, r.Header)
				}
				return code, body
			})
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); web.WatchUpdates(ctx) }()
			synctest.Wait()
			return web, func() { cancel(); <-done }
		}
		check := func(what string, web *Server, wantAsked int, wantUpdate string) {
			t.Helper()
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			if got := web.update(); asked != wantAsked || got != wantUpdate {
				t.Errorf("%s: asked %d times, update %q, want %d and %q", what, asked, got, wantAsked, wantUpdate)
			}
		}

		web, stop := start("dev-3a31ee6")
		time.Sleep(72 * time.Hour)
		check("development", web, 0, "")
		stop()

		web, stop = start("1.0.0")
		check("start", web, 1, "1.2.0")
		time.Sleep(23 * time.Hour)
		check("same day", web, 1, "1.2.0")
		stop()
		web, stop = start("1.0.0")
		check("restart", web, 1, "1.2.0")

		answer(0, "")
		time.Sleep(20 * time.Hour)
		check("GitHub is down", web, 2, "1.2.0")
		answer(403, `{"message":"API rate limit exceeded"}`)
		time.Sleep(24 * time.Hour)
		check("GitHub refuses", web, 3, "1.2.0")
		answer(200, `{"tag_name":"latest"}`)
		time.Sleep(24 * time.Hour)
		check("unknown tag", web, 4, "1.2.0")

		set := func(on bool) {
			if err := s.Engine.Config.Update(func(set *engine.Settings) error { set.CheckUpdates = on; return nil }); err != nil {
				t.Error(err)
			}
		}
		set(false)
		time.Sleep(72 * time.Hour)
		check("turned off", web, 4, "")
		set(true)
		answer(200, `{"tag_name":"v1.3.0"}`)
		time.Sleep(2 * time.Hour)
		check("turned on again", web, 5, "1.3.0")
		stop()

		web, stop = start("1.3.0")
		check("updated", web, 5, "")
		stop()
	})
	if journal.Len() > 0 {
		t.Errorf("the journal mentions GitHub: %s", &journal)
	}
}

func TestUpdateSetting(t *testing.T) {
	s := appServer(t)
	// What version 1.0.0 saved has no such setting.
	err := s.DB.PutMeta("settings", map[string]any{"provider": "torbox", "maxConcurrent": 7})
	if err != nil {
		t.Fatal(err)
	}
	if s.Engine.Config, err = engine.LoadConfig(s.DB); err != nil || s.Engine.Config.Get().MaxConcurrent != 7 {
		t.Fatal(s.Engine.Config, err)
	}
	s.Engine.Aria = &aria2.Client{}
	h := s.Handler()
	s.Version, s.release = "1.0.0", lastRelease{Version: "1.1.0"}
	if !s.Engine.Config.Get().CheckUpdates {
		t.Error("off at first")
	}
	if body := visit(t, s, h, "GET", "/api/state", "").Body.String(); !strings.Contains(body, `"update":"1.1.0"`) {
		t.Errorf("state: %s", body)
	}
	if body := visit(t, s, h, "GET", "/api/settings", "").Body.String(); !strings.Contains(body, `"checkUpdates":true`) || !strings.Contains(body, `"hasToken":false`) {
		t.Errorf("settings: %s", body)
	}
	aria := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"result":"OK"}`) }))
	defer aria.Close()
	s.Engine.Aria = aria2.Remote(t.Context(), aria.URL, "", t.TempDir())
	w := httptest.NewRecorder()
	s.apiSaveSettings(w, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"checkUpdates":false}`)))
	if set := s.Engine.Config.Get(); w.Code != 200 || set.CheckUpdates || set.MaxConcurrent != 7 {
		t.Errorf("not turned off: %d %s", w.Code, w.Body)
	}
}
