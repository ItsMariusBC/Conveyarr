package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func TestWebDAV(t *testing.T) {
	t.Parallel()
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	h := s.Handler()
	edit := func(method, path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/webdav"+path, strings.NewReader(body))
		auth := httptest.NewRecorder()
		setSession(auth, r, s.Engine.Config.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
		r.AddCookie(auth.Result().Cookies()[0])
		r.Header.Set("X-Conveyarr", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d", method, path, w.Code)
		}
		return w.Body.String()
	}
	var pass string
	request := func(method, path, depth, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/webdav"+path, strings.NewReader(body))
		r.SetBasicAuth("lecteur", pass)
		r.Header.Set("Depth", depth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	request("OPTIONS", "/", "", "", 404)
	if w := visit(t, s, h, "POST", "/api/webdav", "bad"); w.Code != 403 {
		t.Fatalf("unprotected: %d", w.Code)
	}
	edit("POST", "", `{"user":"a:b"}`, 400)
	create := func() string {
		var out struct {
			Password string
			OK       bool
		}
		body := edit("POST", "", `{"user":"lecteur"}`, 200)
		if json.Unmarshal([]byte(body), &out) != nil || !out.OK || len(out.Password) < 32 {
			t.Fatal("missing password")
		}
		return out.Password
	}
	pass = s.Engine.Config.Get().ClientPass
	first := create()
	if w := request("OPTIONS", "/", "", "", 401); !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Fatal("missing challenge")
	}
	pass = first
	next := create()
	request("GET", "/", "", "", 401)
	pass = next
	settings := visit(t, s, h, "GET", "/api/settings", "").Body.String()
	saved, _ := json.Marshal(s.Engine.Config.Get())
	if strings.Contains(settings, pass) || strings.Contains(settings, tokenHash(pass)) || strings.Contains(string(saved), pass) || !strings.Contains(settings, `"webdavUser":"lecteur"`) {
		t.Fatal("unsafe credentials")
	}
	if w := request("OPTIONS", "/", "", "", 200); w.Header().Get("DAV") != "1" || strings.Contains(w.Header().Get("Allow"), "LOCK") {
		t.Error(w.Header())
	}
	for _, method := range []string{"PUT", "DELETE", "POST", "PATCH", "MOVE", "COPY", "MKCOL", "PROPPATCH", "LOCK", "UNLOCK", "TRACE", "REPORT"} {
		request(method, "/file", "", "", 405)
	}
	for _, depth := range []string{"infinity", "2", ""} {
		request("PROPFIND", "/", depth, "", 403)
	}
	request("PROPFIND", "/", "1", strings.Repeat("x", maxRequest+1), 413)
	for _, body := range []string{`<!DOCTYPE x [<!ENTITY hi "oops">]><propfind xmlns="DAV:">&hi;</propfind>`, `<propfind xmlns="DAV:">&#97;</propfind>`, "<bad"} {
		request("PROPFIND", "/", "1", body, 400)
	}
	for _, path := range []string{"/../api/settings", "/%2e%2e/", "/x%2fy", "//", "/a/../.conveyarr"} {
		request("PROPFIND", path, "1", "", 404)
	}
	request("PROPFIND", "/", "1", "", 207)
	dir := t.TempDir()
	body, _ := json.Marshal(map[string]string{"path": dir})
	edit("POST", "/mount", string(body), 400)
	marker := request("GET", "/.conveyarr", "", "", 200).Body.Bytes()
	if len(marker) == 0 {
		t.Fatal("empty marker")
	}
	if err := os.WriteFile(filepath.Join(dir, ".conveyarr"), marker, 0600); err != nil {
		t.Fatal(err)
	}
	edit("POST", "/mount", string(body), 200)
	if !strings.Contains(visit(t, s, h, "GET", "/api/settings", "").Body.String(), dir) {
		t.Error("verified path not saved")
	}
	for range maxFails * 2 {
		request("PROPFIND", "/", "0", "", 207)
	}
	pass = "wrong"
	for range maxFails {
		request("GET", "/", "", "", 401)
	}
	pass = next
	request("GET", "/", "", "", 429)
	edit("DELETE", "", "", 200)
	request("GET", "/.conveyarr", "", "", 404)
}

func TestPlexSettings(t *testing.T) {
	t.Parallel()
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/system/status" {
			t.Error("wrong endpoint", r.URL.Path)
		}
		w.Write([]byte(`{"appName":"Radarr","version":"7.1"}`))
	}))
	defer app.Close()
	h := s.Handler()
	payload, _ := json.Marshal(map[string]any{"kind": "radarr", "url": app.URL, "apiKey": "test", "name": "Films", "category": "films", "streaming": true, "plex": true})
	req := httptest.NewRequest("POST", "/api/arrs", strings.NewReader(string(payload)))
	w := httptest.NewRecorder()
	s.apiSaveArr(w, req)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, path := range []string{"/api/settings", "/api/state"} {
		if !strings.Contains(visit(t, s, h, "GET", path, "").Body.String(), `"plex":true`) {
			t.Errorf("missing Plex setting in %s", path)
		}
	}
	var add engine.AddRequest
	err := addOptions(httptest.NewRequest("POST", "/api/add?streaming=true&plex=true", nil), &add)
	if err != nil || !add.Plex {
		t.Fatal("lost Plex override", err)
	}
}
