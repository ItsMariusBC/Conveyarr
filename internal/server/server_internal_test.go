package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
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
	s.apiSaveSettings(res, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"limitKB":42,"blockedMinutes":30}`)))
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"applied":false`) || cfg.Get().LimitKB != 42 || cfg.Get().BlockedMinutes != 30 {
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
		eng, err := engine.New(db, cfg, []debrid.Client{dl}, nil, dir)
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Engine: eng, accounts: map[string]*accountCheck{}}
		s.accountStatus(eng.DebridClients()[0])
		synctest.Wait()
		w := httptest.NewRecorder()
		s.saveKey(w, httptest.NewRequest("PUT", "/api/settings", nil), "debridlink", "test", false)
		close(resume)
		synctest.Wait()
		if info := s.accountStatus(eng.DebridClients()[0]); w.Code != 200 || info == nil || info.Premium != 2 {
			t.Fatal(w.Code, info)
		}
	})
}

func appServer(t *testing.T) *Server {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(db, cfg, nil, nil, root)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Engine: e, DB: db}
}

func TestApplicationSettings(t *testing.T) {
	s := appServer(t)
	var client json.RawMessage
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /radarr/api/v3/system/status":
			fmt.Fprint(w, `{"appName":"Radarr","version":"7.1"}`)
		case "GET /radarr/api/v3/config/downloadclient":
			fmt.Fprint(w, `{"id":1,"autoRedownloadFailed":true,"autoRedownloadFailedFromInteractiveSearch":false,"extra":"secret"}`)
		case "GET /radarr/api/v3/downloadclient":
			if client == nil {
				fmt.Fprint(w, "[]")
			} else {
				fmt.Fprintf(w, "[%s]", client)
			}
		case "GET /radarr/api/v3/downloadclient/schema":
			fmt.Fprint(w, `[{"implementation":"QBittorrent","protocol":"torrent","fields":[{"name":"host"},{"name":"port"},{"name":"urlBase"},{"name":"useSsl"},{"name":"username"},{"name":"movieCategory"}]}]`)
		case "POST /radarr/api/v3/downloadclient", "PUT /radarr/api/v3/downloadclient/8":
			var c map[string]any
			json.NewDecoder(r.Body).Decode(&c)
			c["id"] = 8
			client, _ = json.Marshal(c)
			w.Write(client)
		case "GET /radarr/api/v3/filesystem":
			path := r.URL.Query().Get("path")
			if path == s.Engine.Root()+"/" {
				t.Error("tested root instead of category")
			}
			if filepath.Base(path) == "new" {
				w.WriteHeader(503)
				return
			}
			if filepath.Base(path) == "absent" {
				fmt.Fprint(w, `{"files":[]}`)
				return
			}
			files, err := os.ReadDir(path)
			if err != nil {
				t.Error(err)
			}
			var names []map[string]string
			for _, f := range files {
				names = append(names, map[string]string{"name": f.Name()})
			}
			json.NewEncoder(w).Encode(map[string]any{"files": names})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer app.Close()
	call := func(handler http.HandlerFunc, id, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.SetPathValue("id", id)
		resp := httptest.NewRecorder()
		handler(resp, req)
		if resp.Code != want {
			t.Fatalf("got %d %s, want %d", resp.Code, resp.Body, want)
		}
		return resp.Body.String()
	}
	save := func(id, category, base string, want int) {
		t.Helper()
		call(s.apiSaveArr, id, fmt.Sprintf(`{"id":%q,"kind":"radarr","name":"Radarr","url":%q,"apiKey":"test","category":%q}`, id, app.URL+base, category), want)
	}
	occupied := filepath.Join(s.Engine.Root(), "movies")
	if err := os.WriteFile(occupied, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	save("", "movies", "/radarr/", 200)
	id := s.Engine.Config.Get().Arrs[0].ID
	save("", "movies2", "/radarr", 400)
	status := func(connected bool) {
		t.Helper()
		got := call(s.apiArrStatus, id, "", 200)
		if !strings.Contains(got, fmt.Sprintf(`"connected":%v`, connected)) || !strings.Contains(got, `"configured":true`) || !strings.Contains(got, `"autoRedownloadFailedFromInteractiveSearch":false`) || strings.Contains(got, "secret") {
			t.Errorf("status: %s", got)
		}
	}
	conn := `{"publicURL":"https://[2001:db8::1]:9443/base"}`
	got := call(s.apiArrConnect, id, conn, 200)
	folder := s.Engine.CategoryPath("movies")
	if folder == occupied || !strings.Contains(got, `"sharedFolder":true`) || !strings.Contains(got, folder) {
		t.Errorf("category %q: %s", folder, got)
	}
	status(true)
	save(id, "new", "/radarr", 200)
	status(false)
	got = call(s.apiArrConnect, id, conn, 200)
	if strings.Contains(got, "sharedFolder") || !strings.Contains(got, "folderError") {
		t.Errorf("unavailable: %s", got)
	}
	status(true)
	save(id, "absent", "/radarr", 200)
	got = call(s.apiArrConnect, id, conn, 200)
	if !strings.Contains(got, `"sharedFolder":false`) || strings.Contains(got, "folderError") {
		t.Errorf("absent: %s", got)
	}
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(folder, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	save(id, "movies", "/radarr", 400)
	if s.Engine.Config.Get().Arrs[0].Category != "absent" {
		t.Error("saved unusable category")
	}
	if !strings.Contains(string(client), "[2001:db8::1]") || s.Engine.Config.Get().Arrs[0].ClientID != 8 {
		t.Errorf("client: %s", client)
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	got = call(s.apiArrConnect, id, `{"publicURL":"http://changed"}`, 500)
	if !strings.Contains(got, "client enregistré") || !strings.Contains(got, "sauvegarde impossible") {
		t.Errorf("local save failed: %s", got)
	}
}

func TestAppURL(t *testing.T) {
	for raw, want := range map[string]string{
		"HTTP://Radarr:80/base/":                  "http://radarr/base",
		"https://[2001:DB8::1]:443/base/../other": "https://[2001:db8::1]/other",
		"https://server:8080/Base/":               "https://server:8080/Base",
		"radarr:7878":                             "http://radarr:7878",
		"radarr:7878?test=1":                      "",
	} {
		if got := appURL(raw); got != want {
			t.Errorf("%s: got %q", raw, got)
		}
	}
}

func TestLocalProgress(t *testing.T) {
	v := engine.View{Phase: engine.Local, Progress: .625, RemotePercent: 100, RemoteSpeed: 123, Size: 100, Completed: 25, Peers: 4, ETA: 30}
	data := qbitTorrent(v)
	if data["progress"] != .25 || data["completed"] != int64(25) || data["downloaded"] != int64(25) || data["amount_left"] != int64(75) {
		t.Errorf("inconsistent byte counts: %v", data)
	}
	if data["dlspeed"] != int64(0) || data["eta"] != int64(noETA) || data["num_seeds"] == v.Peers || data["downloaded_session"] != nil {
		t.Errorf("unexpected statistics: %v", data)
	}
	if !matchFilter("active", "metaDL") || matchFilter("inactive", "metaDL") {
		t.Error("metadata download is not active")
	}
	if compareAny(false, true) >= 0 || compareAny(true, false) <= 0 {
		t.Error("wrong boolean order")
	}
}

func TestStateAndFiles(t *testing.T) {
	s := appServer(t)
	const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	it := engine.Item{Hash: hash, Phase: engine.Remote, Files: []*engine.File{
		{Path: "episode.mkv", Size: 400, Completed: 80}, {Path: "sample.mkv", Size: 10, Skip: true},
	}}
	failed := engine.Item{Hash: strings.Repeat("b", 40), Phase: engine.Failed}
	if err := errors.Join(s.DB.PutItem(hash, &it), s.DB.PutItem(failed.Hash, &failed)); err != nil {
		t.Fatal(err)
	}
	cfg := s.Engine.Config
	if err := cfg.Update(func(set *engine.Settings) error {
		set.Arrs = []arr.Instance{{ID: "a", ClientID: 8}, {ID: "b"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var err error
	s.Engine, err = engine.New(s.DB, cfg, nil, &aria2.Client{}, s.Engine.Root())
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	get := func(path string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		setSession(w, httptest.NewRequest("GET", "/", nil), cfg.Get().SessionSecret, sessionCookie, "ui", http.SameSiteLaxMode)
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(w.Result().Cookies()[0])
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code {
			t.Errorf("%s: got %d, want %d", path, w.Code, code)
		}
		return w.Body.String()
	}
	state := get("/api/state", 200)
	if strings.Contains(state, `"files"`) || !strings.Contains(state, `"fileCount":2`) || !strings.Contains(state, `"wanted":1`) ||
		!strings.Contains(state, `"connected":true`) || !strings.Contains(state, `"connected":false`) {
		t.Error(state)
	}
	var files []engine.FileView
	if err := json.Unmarshal([]byte(get("/api/items/"+hash+"/files", 200)), &files); err != nil || len(files) != 2 || files[0].Path != "episode.mkv" || !files[1].Skip {
		t.Errorf("files: %+v, %v", files, err)
	}
	get("/api/items/absent/files", 404)
	// Adding a failed torrent again restarts it: it is not a duplicate.
	if known := s.knownTorrents(); !known[hash] || known[failed.Hash] {
		t.Error(known)
	}
}

func TestDownloadRate(t *testing.T) {
	s := appServer(t)
	s.Engine.Aria = &aria2.Client{}
	if err := s.Engine.Config.Update(func(set *engine.Settings) error { set.LimitKB = 1000; return nil }); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for path, want := range map[string]string{
		"transfer/downloadLimit": "1000000", "transfer/info": `"dl_rate_limit":1000000`, "app/preferences": `"dl_limit":1000000`,
	} {
		req := httptest.NewRequest("GET", "/api/v2/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+s.Engine.Config.Get().ClientPass)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %s", path, w.Body)
		}
	}
}

func TestExistingClientIsRecognized(t *testing.T) {
	s := appServer(t)
	const own = `[{"id":7,"name":"Conveyarr","implementation":"QBittorrent","enable":true,"protocol":"torrent","fields":[
		{"name":"host","value":"conveyarr"},{"name":"port","value":8585},{"name":"useSsl","value":false},{"name":"movieCategory","value":"films"}]}]`
	clients := strings.Replace(own, "films", "autre", 1)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/downloadclient") {
			fmt.Fprint(w, clients)
			return
		}
		fmt.Fprint(w, `{"appName":"Radarr","version":"5.0"}`)
	}))
	defer app.Close()
	if err := s.Engine.Config.Update(func(set *engine.Settings) error {
		set.PublicURL = "http://conveyarr:8585"
		set.Arrs = []arr.Instance{{ID: "r", Kind: arr.Radarr, Name: "Radarr", URL: app.URL, Category: "films"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		clients string
		want    int
	}{{clients, 0}, {own, 7}, {`[]`, 0}} {
		clients = step.clients
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("id", "r")
		w := httptest.NewRecorder()
		s.apiArrStatus(w, req)
		if got := s.Engine.Config.Get().Arrs[0].ClientID; got != step.want {
			t.Errorf("client %d, want %d: %s", got, step.want, w.Body)
		}
	}
}

func TestSaveImportApps(t *testing.T) {
	s := appServer(t)
	for _, name := range []string{"Lidarr", "Readarr", "Whisparr"} {
		kind := strings.ToLower(name)
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"appName":%q,"version":"3.0.0"}`, name)
		}))
		t.Cleanup(app.Close)
		data := fmt.Sprintf(`{"kind":%q,"name":%q,"url":%q,"apiKey":"test-key"}`, kind, name, app.URL)
		resp := httptest.NewRecorder()
		s.apiSaveArr(resp, httptest.NewRequest("POST", "/", strings.NewReader(data)))
		inst, ok := s.Engine.Config.Get().InstanceFor(kind)
		if resp.Code != 200 || !ok || inst.Kind != kind || strings.Contains(resp.Body.String(), "test-key") {
			t.Errorf("%s: %d %s", name, resp.Code, resp.Body)
		}
	}
}

func TestTorBoxCooldown(t *testing.T) {
	for _, delta := range []time.Duration{time.Hour, -time.Hour} {
		at := time.Now().Add(delta)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/api/user/me" {
				fmt.Fprintf(w, `{"success":true,"data":{"id":42,"cooldown_until":%q}}`, at.Format(time.RFC3339))
				return
			}
			fmt.Fprint(w, `{"success":true,"data":[]}`)
		}))
		t.Cleanup(srv.Close)
		info, err := readAccount(t.Context(), torbox.New(srv.URL).ForAccount("test"))
		data, _ := json.Marshal(info)
		if err != nil || !info.OK || strings.Contains(string(data), fmt.Sprintf(`"cooldownUntil":%d`, at.Unix())) != (delta > 0) {
			t.Error(string(data), err)
		}
	}
}
