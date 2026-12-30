package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/server"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

const (
	film   = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=Film.mkv"
	hash   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	banned = "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb&dn=BANNED"
)

type rig struct {
	*testing.T
	url string
	eng *engine.Engine
}

func newRig(t *testing.T) *rig {
	return newRigWithDebrid(t, &fakedebrid.Server{Dir: t.TempDir()})
}

func newRigWithoutAria(t *testing.T) *rig {
	return testRig(t, &fakedebrid.Server{Dir: t.TempDir()}, false)
}

func newRigWithDebrid(t *testing.T, dl *fakedebrid.Server) *rig {
	return testRig(t, dl, true)
}

func qbitRig(t *testing.T) (*rig, *http.Client) {
	t.Helper()
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir()}, false)
	c := client()
	set := r.eng.Config.Get()
	code, body := r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	r.want("login", code, body, 200, "Ok.")
	return r, c
}

func testRig(t *testing.T, dl *fakedebrid.Server, withAria bool) *rig {
	t.Helper()
	t.Parallel()
	if _, err := exec.LookPath("aria2c"); withAria && err != nil {
		t.Skip("aria2c is not installed")
	}
	src, dir := dl.Dir, t.TempDir()
	os.WriteFile(filepath.Join(src, "Film.mkv"), make([]byte, 100_000), 0o666)
	fake := httptest.NewServer(dl)
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Update(func(s *engine.Settings) error { s.DebridKey = "secret-debrid-key"; return nil })
	root := filepath.Join(dir, "downloads")
	os.Mkdir(root, 0o777)
	ctx, cancel := context.WithCancel(context.Background())
	aria := &aria2.Client{}
	if withAria {
		aria, err = aria2.Spawn(ctx, "aria2c", dir, root, func() aria2.Tuning { return cfg.Get().Tuning() })
		if err != nil {
			t.Fatal(err)
		}
	}
	eng, err := engine.New(db, cfg, []debrid.Client{debridlink.New(fake.URL+"/api/v2", func() string { return "" }), torbox.New(fake.URL)}, aria, root)
	if err != nil {
		t.Fatal(err)
	}
	eng.Start(ctx)
	s := &server.Server{Engine: eng, DB: db, Logs: server.NewLogs(slog.DiscardHandler), Version: "test"}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); cancel(); eng.Wait(); db.Close(); fake.Close() })
	return &rig{t, srv.URL, eng}
}

func client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

// api calls the interface's API and returns the status and the raw answer.
func (r *rig) api(c *http.Client, method, path string, body any) (int, string) {
	r.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, r.url+"/api"+path, bytes.NewReader(raw))
	req.Header.Set("X-Conveyarr", "1")
	return r.do(c, req)
}

func (r *rig) do(c *http.Client, req *http.Request) (int, string) {
	r.Helper()
	res, err := c.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

func (r *rig) form(c *http.Client, path string, v url.Values) (int, string) {
	r.Helper()
	req, _ := http.NewRequest("POST", r.url+"/api/v2/"+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r.do(c, req)
}

func (r *rig) want(what string, code int, body string, wantCode int, wantBody string) {
	r.Helper()
	if code != wantCode || !strings.Contains(body, wantBody) {
		r.Errorf("%s: got %d %s, want %d %q", what, code, body, wantCode, wantBody)
	}
}

func TestAccount(t *testing.T) {
	r := newRig(t)
	c, other := client(), client()
	code, body := r.api(c, "GET", "/state", nil)
	r.want("state without session", code, body, 401, "")
	code, body = r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "short"})
	r.want("short password", code, body, 400, "8 caractères")
	code, body = r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "éééé"})
	r.want("short Unicode password", code, body, 400, "8 caractères")
	code, body = r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": strings.Repeat("é", 37)})
	r.want("long Unicode password", code, body, 400, "trop long")
	code, body = r.api(c, "POST", "/setup", map[string]string{"username": " me ", "password": "long enough"})
	r.want("setup", code, body, 200, "")
	code, body = r.api(other, "POST", "/setup", map[string]string{"username": "evil", "password": "long enough"})
	r.want("second setup", code, body, 400, "existe déjà")

	req, _ := http.NewRequest("POST", r.url+"/api/items/"+hash+"/pause", nil) // no custom header
	code, body = r.do(c, req)
	r.want("cross-site request", code, body, 403, "")

	r.api(other, "POST", "/login", map[string]string{"username": " me ", "password": "long enough"})
	code, body = r.api(other, "GET", "/state", nil)
	r.want("other device", code, body, 200, "items")
	code, body = r.api(c, "POST", "/password", map[string]string{"username": "me", "current": "wrong", "password": "another one"})
	r.want("wrong current password", code, body, 400, "incorrect")
	code, body = r.api(c, "POST", "/password", map[string]string{"username": "me", "current": "long enough", "password": "another one"})
	r.want("password change", code, body, 200, "")
	code, _ = r.api(other, "GET", "/state", nil)
	r.want("other device after change", code, "", 401, "")
	code, _ = r.api(c, "GET", "/state", nil)
	r.want("this device after change", code, "", 200, "")
}

func TestLoginThrottling(t *testing.T) {
	r := newRig(t)
	good := map[string]string{"username": "me", "password": "long enough"}
	r.api(client(), "POST", "/setup", good)
	for range 10 {
		r.api(client(), "POST", "/login", map[string]string{"username": "me", "password": "nope"})
	}
	code, body := r.api(client(), "POST", "/login", good)
	r.want("after 10 failures", code, body, 429, "")
}

func TestQbittorrent(t *testing.T) {
	r := newRig(t)
	set := r.eng.Config.Get()
	c := client()
	code, _ := r.form(c, "torrents/info", nil)
	r.want("without session", code, "", 403, "")
	code, body := r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {"nope"}})
	r.want("bad login", code, body, 200, "Fails.")
	code, body = r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	r.want("login", code, body, 200, "Ok.")
	code, _ = r.api(c, "GET", "/settings", nil)
	r.want("the machine session opens the interface", code, "", 401, "")

	code, body = r.form(c, "torrents/add", url.Values{"urls": {banned}, "category": {"radarr"}})
	r.want("refused torrent", code, body, 409, "infringingFile")
	code, body = r.form(c, "torrents/add", url.Values{"urls": {film}, "category": {"radarr"}})
	r.want("add", code, body, 200, "Ok.")
	code, _ = r.form(c, "torrents/properties", url.Values{"hash": {hash}})
	r.want("properties", code, "", 200, "")
	code, _ = r.form(c, "torrents/properties", url.Values{"hash": {strings.Repeat("c", 40)}})
	r.want("unknown hash", code, "", 404, "")

	var list []struct {
		State       string
		Category    string
		SavePath    string  `json:"save_path"`
		ContentPath string  `json:"content_path"`
		Ratio       float64 `json:"ratio"`
		RatioLimit  float64 `json:"ratio_limit"`
	}
	for range 100 {
		_, body = r.form(c, "torrents/info", url.Values{"category": {"radarr"}})
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		if len(list) == 1 && list[0].State == "pausedUP" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(list) != 1 || list[0].State != "pausedUP" || list[0].ContentPath != filepath.Join(list[0].SavePath, "Film") || list[0].Ratio < list[0].RatioLimit {
		t.Fatalf("not ready for import: %+v", list)
	}
	_, body = r.form(c, "torrents/info", url.Values{"category": {"tv"}})
	r.want("other category", 200, body, 200, "[]")
	r.form(c, "torrents/createCategory", url.Values{"category": {"done"}})
	r.form(c, "torrents/setCategory", url.Values{"hashes": {strings.ToUpper(hash)}, "category": {"done"}})
	_, body = r.form(c, "torrents/info", url.Values{"category": {"done"}})
	r.want("category change, upper case hash", 200, body, 200, hash)
	r.form(c, "torrents/delete", url.Values{"hashes": {hash}, "deleteFiles": {"True"}})
	_, body = r.form(c, "torrents/info", nil)
	r.want("after delete", 200, body, 200, "[]")
	if _, err := os.Stat(list[0].ContentPath); err == nil {
		t.Error("files kept after deleteFiles")
	}

	req, _ := http.NewRequest("GET", r.url+"/api/v2/app/version", nil)
	req.Header.Set("Authorization", "Bearer "+set.ClientPass)
	code, body = r.do(client(), req)
	r.want("API key", code, body, 200, "v4.6")
}

func TestStoppedAdds(t *testing.T) {
	r, c := qbitRig(t)
	code, body := r.form(c, "torrents/add", url.Values{"urls": {film}, "paused": {"True"}})
	r.want("paused magnet", code, body, 200, "Ok.")

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	f, _ := w.CreateFormFile("torrents", "x.torrent")
	io.WriteString(f, "d4:infod6:lengthi100000e4:name8:Film.mkv12:piece lengthi262144e6:pieces20:aaaaaaaaaaaaaaaaaaaaee")
	w.WriteField("stopped", "TrUe")
	w.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/v2/torrents/add", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	code, body = r.do(c, req)
	r.want("stopped file", code, body, 200, "Ok.")
	list := r.eng.List()
	if len(list) != 2 {
		t.Fatalf("got %d torrents", len(list))
	}
	for _, v := range list {
		if !v.Paused || v.Phase != engine.Pending {
			t.Errorf("%s started: %s", v.Hash, v.Phase)
		}
	}
}

func TestTorrentHashes(t *testing.T) {
	r, c := qbitRig(t)
	for _, hybrid := range []bool{false, true} {
		v1, v2 := "", strings.Repeat("c", 64)
		link := v2
		magnet := "magnet:?xt=urn:btmh:1220" + v2
		if hybrid {
			v1 = hash
			magnet = "magnet:?xt=urn:btih:" + v1 + "&xt=urn:btmh:1220" + v2
			link = magnet
		}
		code, body := r.form(c, "torrents/add", url.Values{"urls": {link}, "paused": {"True"}})
		r.want("add", code, body, 200, "Ok.")
		id := v2
		if hybrid {
			id = v1
		}
		code, body = r.form(c, "torrents/info", url.Values{"hashes": {strings.ToUpper(v2)}})
		var out []struct {
			Hash   string
			V1     string `json:"infohash_v1"`
			V2     string `json:"infohash_v2"`
			Magnet string `json:"magnet_uri"`
		}
		if code != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out) != 1 || out[0].Hash != id || out[0].V1 != v1 || out[0].V2 != v2 || out[0].Magnet != magnet {
			t.Errorf("unexpected hashes: %d %s", code, body)
		}
		code, body = r.form(c, "torrents/properties", url.Values{"hash": {v2}})
		r.want("properties", code, body, 200, `"infohash_v2":"`+v2+`"`)
		r.form(c, "torrents/delete", url.Values{"hashes": {v2}})
		if len(r.eng.List()) != 0 {
			t.Fatal("delete by v2 hash failed")
		}
	}
	v2 := "magnet:?xt=urn:btmh:1220" + strings.Repeat("d", 64) + "&dn=BANNED"
	code, body := r.form(c, "torrents/add", url.Values{"urls": {v2}})
	r.want("v2 refusal", code, body, 409, "Torrent v2")
	r.want("provider reason", code, body, 409, "infringingFile")
}

func TestQbitCategories(t *testing.T) {
	r, c := qbitRig(t)
	create := func(name string, want int) {
		t.Helper()
		code, body := r.form(c, "torrents/createCategory", url.Values{"category": {name}})
		r.want("create "+name, code, body, want, "")
	}
	create("", 400)
	for _, name := range []string{"a//b", "a/", "/a", `a\b`} {
		create(name, 409)
	}
	create("a/b", 200)
	create("a/b", 409)
	code, body := r.form(c, "torrents/createCategory", url.Values{"category": {"new"}, "savePath": {"/other"}})
	r.want("custom location", code, body, 409, "")
	code, body = r.form(c, "torrents/add", url.Values{"urls": {film}, "category": {"a/b"}, "paused": {"true"}})
	r.want("add", code, body, 200, "Ok.")
	code, body = r.form(c, "torrents/add", url.Values{"urls": {film}, "category": {"new"}})
	r.want("duplicate", code, body, 409, "a/b")
	code, body = r.form(c, "torrents/setCategory", url.Values{"hashes": {hash}, "category": {"new"}})
	r.want("new category", code, body, 200, "")
	r.form(c, "torrents/setCategory", url.Values{"hashes": {hash}, "category": {"a/b"}})
	r.form(c, "torrents/removeCategories", url.Values{"categories": {"new"}})
	code, body = r.form(c, "torrents/removeCategories", url.Values{"categories": {"a/b"}})
	r.want("category in use", code, body, 409, "")
	if v, _ := r.eng.Item(hash); v.Category != "a/b" || len(r.eng.Categories()) != 1 {
		t.Fatalf("moved torrent or changed categories: %s %v", v.Category, r.eng.Categories())
	}
	code, body = r.form(c, "torrents/setCategory", url.Values{"hashes": {hash}, "category": {""}})
	r.want("clear category", code, body, 200, "")
	code, body = r.form(c, "torrents/removeCategories", url.Values{"categories": {"a/b"}})
	r.want("remove category", code, body, 200, "")
	if v, _ := r.eng.Item(hash); v.Category != "" || len(r.eng.Categories()) != 0 {
		t.Error("category not cleared")
	}
}

func TestQbitCommands(t *testing.T) {
	r, c := qbitRig(t)
	for _, tc := range []struct {
		path string
		form url.Values
		want int
	}{
		{"torrents/add", nil, 400},
		{"torrents/files", nil, 400},
		{"torrents/files", url.Values{"hash": {hash}}, 404},
		{"torrents/delete", nil, 400},
		{"torrents/setCategory", url.Values{"hashes": {hash}}, 400},
		{"torrents/addTags", url.Values{"hashes": {hash}}, 400},
		{"torrents/setForceStart", url.Values{"hashes": {hash}}, 400},
		{"torrents/removeCategories", nil, 400},
		{"torrents/delete", url.Values{"hashes": {hash}}, 200},
		{"torrents/add", url.Values{"urls": {film}, "paused": {"True"}, "sequentialDownload": {"True"}, "firstLastPiecePrio": {"True"}, "contentLayout": {"Original"}}, 200},
		{"torrents/setShareLimits", url.Values{"hashes": {hash}, "ratioLimit": {"1"}, "seedingTimeLimit": {"30"}}, 200},
		{"torrents/setForceStart", url.Values{"hashes": {hash}, "value": {"true"}}, 200},
	} {
		code, body := r.form(c, tc.path, tc.form)
		r.want(tc.path, code, body, tc.want, "")
	}
	for _, path := range []string{"app/setPreferences", "torrents/editCategory", "torrents/recheck", "torrents/increasePrio", "torrents/setLocation", "torrents/filePrio", "torrents/createTags"} {
		code, body := r.form(c, path, url.Values{"hashes": {hash}})
		r.want(path, code, body, 501, "Conveyarr")
	}
	for _, method := range []string{"GET", "DELETE"} {
		req, _ := http.NewRequest(method, r.url+"/api/v2/torrents/delete?hashes=all", nil)
		code, body := r.do(c, req)
		r.want(method+" delete", code, body, 405, "")
	}
	if v, ok := r.eng.Item(hash); !ok || v.Paused {
		t.Error("torrent removed or still paused")
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	f, _ := w.CreateFormFile("torrents", "bad.torrent")
	io.WriteString(f, "invalid")
	w.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/v2/torrents/add", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	code, body := r.do(c, req)
	r.want("bad file", code, body, 415, "")
}

func TestQbitQueue(t *testing.T) {
	r, c := qbitRig(t)
	second := strings.Repeat("b", 40)
	code, body := r.form(c, "torrents/add", url.Values{"urls": {film + "\n" + banned}, "paused": {"True"}})
	r.want("add queue", code, body, 200, "Ok.")
	r.form(c, "torrents/topPrio", url.Values{"hashes": {second}})
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"sort=priority&offset=-1", hash},
		{"sort=priority&reverse=True&limit=1", hash},
		{"sort=priority&offset=2&limit=1", second},
		{"sort=priority&offset=-3&limit=1", second},
		{"sort=name&limit=1", second},
	} {
		code, body = r.form(c, "torrents/info?"+tc.query, nil)
		var list []struct {
			Hash     string
			Priority int
		}
		if code != 200 || json.Unmarshal([]byte(body), &list) != nil || len(list) != 1 || list[0].Hash != tc.want || list[0].Priority != map[string]int{hash: 2, second: 1}[tc.want] {
			t.Errorf("%s: got %d %s", tc.query, code, body)
		}
	}
	code, body = r.form(c, "torrents/info?sort=missing", nil)
	r.want("unknown sort", code, body, 400, "")
	code, body = r.form(c, "torrents/bottomPrio", url.Values{"hashes": {second}})
	r.want("bottom", code, body, 200, "")
	for i := 1; i <= 2; i++ {
		_, body = r.form(c, "sync/maindata", nil)
		var state struct {
			Rid      int
			Torrents map[string]struct{ Priority int }
			Server   struct {
				Status string `json:"connection_status"`
			} `json:"server_state"`
		}
		if json.Unmarshal([]byte(body), &state) != nil || state.Rid != i || state.Torrents[second].Priority != 2 || state.Server.Status != "disconnected" {
			t.Errorf("sync: %s", body)
		}
	}
	_, body = r.form(c, "app/buildInfo", nil)
	if strings.Contains(body, "libtorrent") {
		t.Errorf("unexpected build info: %s", body)
	}
}

func TestQbitFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Release"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Film.mkv", "setup.exe"} {
		if err := os.WriteFile(filepath.Join(dir, "Release", name), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := testRig(t, &fakedebrid.Server{Dir: dir}, false)
	c := client()
	set := r.eng.Config.Get()
	r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	code, body := r.form(c, "torrents/add", url.Values{"urls": {"magnet:?xt=urn:btih:" + hash + "&dn=Release"}})
	r.want("add", code, body, 200, "Ok.")
	_, body = r.form(c, "torrents/info", nil)
	r.want("wanted bytes", 200, body, 200, `"size":4`)
	r.want("all bytes", 200, body, 200, `"total_size":8`)
	_, body = r.form(c, "torrents/properties", url.Values{"hash": {hash}})
	r.want("peers", 200, body, 200, `"peers":3`)
	for _, indexes := range []string{"", "1", "1|0"} {
		q := url.Values{"hash": {hash}}
		if indexes != "" {
			q.Set("indexes", indexes)
		}
		code, body = r.form(c, "torrents/files", q)
		var files []struct {
			Index, Priority int
			Name            string
			Progress        float64
		}
		want := strings.Split(indexes, "|")
		if indexes == "" {
			want = []string{"0", "1"}
		}
		if code != 200 || json.Unmarshal([]byte(body), &files) != nil || len(files) != len(want) {
			t.Errorf("indexes %q: %d %s", indexes, code, body)
			continue
		}
		for i, f := range files {
			if strconv.Itoa(f.Index) != want[i] || f.Priority != 1-f.Index || f.Progress != 0 || strings.HasSuffix(f.Name, ".exe") != (f.Priority == 0) {
				t.Errorf("indexes %q: %+v", indexes, f)
			}
		}
	}
	for _, bad := range []string{"-1", "2", "0|abc"} {
		code, body = r.form(c, "torrents/files", url.Values{"hash": {hash}, "indexes": {bad}})
		r.want("index "+bad, code, body, 409, "")
	}
}

func TestAdditionResults(t *testing.T) {
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir(), Fault: func(*http.Request) (int, string) { return 401, "badToken" }}, false)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	prowlarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"protocol":"torrent","magnetUrl":"`+film+`"}]`)
	}))
	defer prowlarr.Close()
	r.eng.Config.Update(func(s *engine.Settings) error {
		s.Arrs = []arr.Instance{{ID: "p", Kind: arr.Prowlarr, URL: prowlarr.URL}}
		return nil
	})
	_, body := r.api(c, "GET", "/search?q=Film", nil)
	var found []struct{ Token string }
	if err := json.Unmarshal([]byte(body), &found); err != nil || len(found) != 1 {
		t.Fatal(body)
	}
	for _, status := range []string{"queued", "duplicate"} {
		code, body := r.api(c, "POST", "/grab", found[0])
		r.want("grab", code, body, 200, `"status":"`+status+`"`)
		if !strings.Contains(body, hash) || !strings.Contains(body, `"retryAt":`) {
			t.Error(body)
		}
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	other := strings.Repeat("c", 40)
	w.WriteField("urls", film+"\r\n bogus \n\n"+other+"\n"+other)
	w.CreateFormFile("torrents", "empty.torrent")
	w.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Conveyarr", "1")
	code, body := r.do(c, req)
	var out struct {
		Added   int
		Results []struct{ Status, Error string }
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 || out.Added != 1 || len(out.Results) != 5 {
		t.Fatal(body)
	}
	for i, want := range []string{"duplicate", "rejected", "queued", "duplicate", "rejected"} {
		if got := out.Results[i]; got.Status != want || (got.Error != "") != (want == "rejected") {
			t.Errorf("entry %d: %+v", i, got)
		}
	}
}

func TestUploadAndSecrets(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	f, _ := w.CreateFormFile("torrents", "x.torrent")
	io.WriteString(f, "d4:infod6:lengthi100000e4:name8:Film.mkv12:piece lengthi262144e6:pieces20:aaaaaaaaaaaaaaaaaaaaee")
	w.WriteField("urls", "n'importe quoi")
	w.WriteField("padding", strings.Repeat("x", 32<<10))
	w.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Conveyarr", "1")
	code, body := r.do(c, req)
	r.want("one good, one bad", code, body, 200, `"added":1,"results":[{"status":"rejected","error":"lien non reconnu`)

	// A saved key must not leave for another host.
	leak := make(chan string, 10)
	evil := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) { leak <- q.Header.Get("X-Api-Key") }))
	defer evil.Close()
	r.eng.Config.Update(func(s *engine.Settings) error {
		s.Arrs = []arr.Instance{{ID: "a", Kind: arr.Radarr, Name: "Radarr", URL: "http://127.0.0.1:1", APIKey: "secret-arr-key", Category: "radarr"}}
		return nil
	})
	code, body = r.api(c, "POST", "/arrs", map[string]string{"id": "a", "kind": "radarr", "name": "Radarr", "url": evil.URL, "category": "radarr"})
	r.want("changed host without key", code, body, 400, "clé API manquante")
	if len(leak) > 0 {
		t.Errorf("key sent elsewhere: %q", <-leak)
	}
	for _, p := range []string{"/state", "/settings", "/logs", "/history", "/me"} {
		_, body = r.api(c, "GET", p, nil)
		for _, secret := range []string{"secret-debrid-key", "secret-arr-key", r.eng.Config.Get().ClientPass, r.eng.Config.Get().SessionSecret} {
			if strings.Contains(body, secret) {
				t.Errorf("%s shows a secret", p)
			}
		}
	}
}

func TestRequestLimits(t *testing.T) {
	r := newRig(t)
	large := strings.Repeat("x", 32<<10)
	for _, path := range []string{"/setup", "/login"} {
		code, body := r.api(client(), "POST", path, map[string]string{"password": large})
		r.want(path, code, body, 413, "")
	}
	code, body := r.form(client(), "auth/login", url.Values{"password": {large}})
	r.want("client login", code, body, 413, "")
	for _, path := range []string{"/api/login", "/api/v2/auth/login"} {
		req, _ := http.NewRequest("POST", r.url+path, strings.NewReader("password="+large))
		req.ContentLength = -1
		req.Header.Set("X-Conveyarr", "1")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		code, body := r.do(client(), req)
		r.want("chunked "+path, code, body, 413, "")
	}
}

func TestEmptyLists(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	for _, path := range []string{"/logs", "/history"} {
		code, body := r.api(c, "GET", path, nil)
		r.want(path, code, body, 200, "[]")
	}
	for range 2 {
		code, body := r.api(c, "GET", "/state", nil)
		for _, field := range []string{"items", "apps", "categories"} {
			r.want(field, code, body, 200, `"`+field+`":[]`)
		}
		r.eng.AddCategory("films")
		r.eng.RemoveCategories([]string{"films"})
	}
}

func TestDebridKey(t *testing.T) {
	fake := &fakedebrid.Server{Dir: t.TempDir(), Fault: func(req *http.Request) (int, string) {
		if req.Header.Get("Authorization") == "Bearer restricted" && strings.HasSuffix(req.URL.Path, "/seedbox/limits") {
			return 403, "access_denied"
		}
		if req.Header.Get("Authorization") == "Bearer unavailable" {
			return 503, "server_error"
		}
		return 0, ""
	}}
	r := newRigWithDebrid(t, fake)
	// Only count key validations, not the background subscription check.
	if err := r.eng.Config.Update(func(s *engine.Settings) error { s.AlertSubscription = false; return nil }); err != nil {
		t.Fatal(err)
	}
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	for _, key := range []string{"bad", "bad", "unavailable", "restricted"} {
		code, body := r.api(c, "PUT", "/settings", map[string]string{"debridKey": key})
		want := 400
		if key == "unavailable" {
			want = 502
		}
		r.want(key, code, body, want, "non enregistrée")
		if r.eng.Config.Get().DebridKey != "secret-debrid-key" {
			t.Error("previous key lost")
		}
	}
	for range 2 {
		code, body := r.api(c, "PUT", "/settings", map[string]any{"debridKey": " new ", "maxConcurrent": 1})
		r.want("validated key", code, body, 200, `"account":{"ok":true`)
	}
	if fake.Calls()["/account/infos"] != 6 {
		t.Errorf("expected a check for each key, got %v", fake.Calls())
	}
	if set := r.eng.Config.Get(); set.DebridKey != "new" || set.MaxConcurrent != 4 {
		t.Error("key and transfer settings were not saved independently")
	}
	code, body := r.api(c, "GET", "/state", nil)
	r.want("limits timestamp", code, body, 200, `"limitsAt":`)
}

func TestSwitchDebrid(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	put := func(what string, body map[string]any, code int, want string) {
		t.Helper()
		got, out := r.api(c, "PUT", "/settings", body)
		r.want(what, got, out, code, want)
		if strings.Contains(out, "secret") {
			t.Errorf("%s shows a key", what)
		}
	}
	shows := func(want string) {
		t.Helper()
		code, body := r.api(c, "GET", "/settings", nil)
		r.want("settings", code, body, 200, want)
		if strings.Contains(body, "secret") {
			t.Error("the settings show a key")
		}
	}
	put("no key yet", map[string]any{"provider": "torbox"}, 400, "aucune clé enregistrée pour TorBox")
	put("bad key", map[string]any{"provider": "torbox", "debridKey": "bad"}, 400, "TorBox : clé API invalide")
	put("unknown service", map[string]any{"provider": "other", "debridKey": "x"}, 400, "service inconnu")
	shows(`"provider":"debridlink","savedKeys":["debridlink"]`)
	put("switch", map[string]any{"provider": "torbox", "debridKey": "secret-box-key", "maxConcurrent": 1}, 200, `"premiumDays":90`)
	shows(`"provider":"torbox","savedKeys":["debridlink","torbox"]`)
	code, body := r.api(c, "GET", "/state", nil)
	r.want("state", code, body, 200, `"debrids":[{"id":"torbox"`)
	if strings.Contains(body, "secret") {
		t.Error("the state shows a key")
	}
	put("transfer settings", map[string]any{"maxConcurrent": 3}, 200, `"ok":true`)
	put("back without typing the key", map[string]any{"provider": "debridlink"}, 200, `"ok":true`)
	set := r.eng.Config.Get()
	if set.Provider != "debridlink" || set.DebridKey != "secret-debrid-key" || set.Debrid("torbox").Key != "secret-box-key" || set.MaxConcurrent != 3 {
		t.Errorf("wrong settings: %s, %d", set.Provider, set.MaxConcurrent)
	}

	// Both at once: the service named is the one to add, not the main one.
	put("both", map[string]any{"provider": "torbox", "together": true}, 200, `"premiumDays":90`)
	shows(`"provider":"debridlink","savedKeys":["debridlink","torbox"],"together":true`)
	code, body = r.api(c, "GET", "/state", nil)
	r.want("both states", code, body, 200, `"debrids":[{"id":"debridlink"`)
	r.want("both states", code, body, 200, `{"id":"torbox","full":false,"account":{"ok":true`)
	put("bad key of the second one", map[string]any{"provider": "torbox", "together": true, "debridKey": "bad"}, 400, "TorBox : clé API invalide")
	put("new key of the second one", map[string]any{"provider": "torbox", "together": true, "debridKey": "secret-box-new"}, 200, `"ok":true`)
	if set := r.eng.Config.Get(); set.Provider != "debridlink" || set.DebridKey != "secret-debrid-key" || set.Debrid("torbox").Key != "secret-box-new" {
		t.Error("the key went to the wrong service", set.Provider)
	}
	put("other settings", map[string]any{"seedHours": 48, "seedRatio": 1.257}, 200, `"ok":true`)
	shows(`"seedRatio":1.26`)
	shows(`"together":true`)
	code, body = r.api(c, "GET", "/seedbox", nil)
	r.want("torrents of the accounts", code, body, 200, `"torrents":[]`)
	put("alone again", map[string]any{"provider": "torbox", "together": false}, 200, `"ok":true`)
	shows(`"provider":"torbox","savedKeys":["debridlink","torbox"],"together":false`)
	if n := r.eng.Config.Get().SeedHours; n != 48 {
		t.Error("sharing duration not saved", n)
	}
}

func TestSlowAccount(t *testing.T) {
	release := make(chan struct{})
	r := newRigWithDebrid(t, &fakedebrid.Server{Dir: t.TempDir(), Fault: func(req *http.Request) (int, string) {
		if strings.HasSuffix(req.URL.Path, "/account/infos") {
			<-release
		}
		return 0, ""
	}})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	c.Timeout = 2 * time.Second
	for range 2 {
		code, body := r.api(c, "GET", "/state", nil)
		r.want("state during the check", code, body, 200, `"debrids":[{"id":"debridlink","full":false}]`)
		if strings.Contains(body, `"account"`) {
			t.Error("unknown account reported")
		}
	}
	free()
	for range 100 {
		if _, body := r.api(c, "GET", "/state", nil); strings.Contains(body, `"account":{"ok":true`) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("account never reported")
}

func TestTransferSettings(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body := r.api(c, "PUT", "/settings", map[string]any{"limitKB": 20, "removeRemote": false})
	r.want("transfer", code, body, 200, "ok")
	set := r.eng.Config.Get()
	if set.MaxConcurrent != 4 || set.RemoveRemote || set.LimitKB != 20 || len(set.IgnoreExt) == 0 || set.DebridKey != "secret-debrid-key" {
		t.Error("partial update lost other settings")
	}
}

func TestAlertSettings(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	got := make(chan string, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		got <- req.URL.Path + " " + string(body)
	}))
	defer hook.Close()
	const secret = "/api/webhooks/1/secret-alert-token"
	do := func(what, method, path string, in any, code int, want string) {
		t.Helper()
		status, body := r.api(c, method, path, in)
		r.want(what, status, body, code, want)
		if strings.Contains(body, "secret-alert-token") {
			t.Errorf("%s shows the address: %s", what, body)
		}
	}
	do("defaults", "GET", "/settings", nil, 200, `"makeRoom":false,"alertShared":true,"alertExpiry":true,"alertFull":true,"alertSubscription":true,"alertTo":"","hasAlertURL":false,"alertSend":["imported","failed","shared","expiry","full","subscription","problem"],"alertKinds":["added","finished","imported","failed","shared","expiry","full","subscription","problem"],"alertNames":true,"alertDetails":true,"alertPoster":true`)
	do("nowhere", "POST", "/alerts/test", map[string]any{}, 400, "choisis où")
	do("no address", "PUT", "/settings", map[string]any{"alertTo": "discord"}, 400, "manque l’adresse")
	do("test before saving", "POST", "/alerts/test", map[string]any{"alertTo": "discord", "alertURL": hook.URL + secret}, 200, "ok")
	if sent := <-got; !strings.HasPrefix(sent, secret) || !strings.Contains(sent, "Essai : Importé par Radarr") || !strings.Contains(sent, "Le.Grand.Convoyeur") {
		t.Error("wrong test:", sent)
	}
	do("save", "PUT", "/settings", map[string]any{"alertTo": "discord", "alertURL": hook.URL + secret, "alertFull": false, "alertSubscription": false, "makeRoom": true}, 200, "ok")
	do("saved", "GET", "/settings", nil, 200, `"makeRoom":true,"alertShared":true,"alertExpiry":true,"alertFull":false,"alertSubscription":false,"alertTo":"discord","hasAlertURL":true`)
	do("other settings", "PUT", "/settings", map[string]any{"limitKB": 20}, 200, "ok")
	do("what to send", "PUT", "/settings", map[string]any{"alertSend": []string{}, "alertNames": false}, 200, "ok")
	do("nothing chosen", "GET", "/settings", nil, 200, `"hasAlertURL":true,"alertSend":[],"alertKinds":["added","finished","imported","failed","shared","expiry","full","subscription","problem"],"alertNames":false,"alertDetails":true`)
	do("test after saving", "POST", "/alerts/test", map[string]any{"kind": "shared"}, 200, "ok")
	if sent := <-got; !strings.Contains(sent, "Partage terminé") || strings.Contains(sent, "Le.Grand.Convoyeur") {
		t.Error("the test ignores the settings:", sent)
	}
	do("unknown test", "POST", "/alerts/test", map[string]any{"kind": "other"}, 400, "inconnue")
	do("preview", "GET", "/alerts/preview?kind=failed&names=true&details=true", nil, 200, `"title":"Le Grand Convoyeur (2026)"`)
	do("subscription", "GET", "/alerts/preview?kind=subscription", nil, 200, "Ton abonnement TorBox")
	do("unknown preview", "GET", "/alerts/preview?kind=other", nil, 400, "inconnue")
	do("another service needs its own", "PUT", "/settings", map[string]any{"alertTo": "ntfy"}, 400, "manque l’adresse")
	hook.Close()
	do("unreachable", "POST", "/alerts/test", map[string]any{"alertTo": "discord"}, 400, "injoignable")
	if set := r.eng.Config.Get(); set.AlertURL != hook.URL+secret || set.LimitKB != 20 {
		t.Error("the address changed")
	}
	do("off", "PUT", "/settings", map[string]any{"alertTo": ""}, 200, "ok")
	if set := r.eng.Config.Get(); set.AlertURL != "" {
		t.Error("the address stays")
	}
	do("no alert", "GET", "/alerts", nil, 200, "[]")
	do("seen", "POST", "/alerts/seen", map[string]any{"id": 4}, 200, "ok")
	do("state", "GET", "/state", nil, 200, `"alertTo":"","alerts":0`)
}

func TestSetupOrigin(t *testing.T) {
	r := newRig(t)
	h := (&server.Server{Engine: r.eng}).Handler()
	for _, tc := range []struct {
		peer, host, origin, forwarded string
		want                          int
	}{
		{"192.168.1.3:1234", "192.168.1.2:8585", "http://192.168.1.2:8585", "", 400},
		{"[::1]:1234", "[::1]", "http://[::1]", "", 400},
		{"127.0.0.1:1234", "localhost:8585", "https://example.org", "", 403},
		{"127.0.0.1:1234", "example.org", "http://example.org", "", 403},
		{"192.0.2.1:1234", "localhost", "", "", 403},
		{"127.0.0.1:1234", "localhost", "", "192.0.2.1", 403},
	} {
		req := httptest.NewRequest("POST", "/api/setup", strings.NewReader("{}"))
		req.RemoteAddr, req.Host = tc.peer, tc.host
		req.Header.Set("X-Conveyarr", "1")
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("X-Forwarded-For", tc.forwarded)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != tc.want {
			t.Errorf("%+v: got %d", tc, res.Code)
		}
	}
}

func TestLoginAttempts(t *testing.T) {
	r := newRig(t)
	password, err := bcrypt.GenerateFromPassword([]byte("long enough"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	r.eng.Config.Update(func(s *engine.Settings) error {
		s.Username, s.PasswordHash = "me", string(password)
		return nil
	})
	for _, proxy := range []netip.Addr{{}, netip.MustParseAddr("192.0.2.1")} {
		h := (&server.Server{Engine: r.eng, TrustedProxy: proxy}).Handler()
		for _, path := range []string{"/api/login", "/api/v2/auth/login"} {
			login := func(i int, ip, pass string) *httptest.ResponseRecorder {
				req := httptest.NewRequest("POST", path, strings.NewReader(`{"username":"me","password":"`+pass+`"}`))
				if path == "/api/v2/auth/login" {
					req = httptest.NewRequest("POST", path, strings.NewReader(url.Values{"username": {"me"}, "password": {pass}}.Encode()))
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
				req.Header.Set("X-Conveyarr", "1")
				req.Header.Add("X-Forwarded-For", "192.0.2."+strconv.Itoa(i))
				req.Header.Add("X-Forwarded-For", "192.0.2."+strconv.Itoa(i)+", "+ip)
				res := httptest.NewRecorder()
				h.ServeHTTP(res, req)
				return res
			}
			var n atomic.Int32
			var wg sync.WaitGroup
			for i := range 12 {
				wg.Go(func() {
					res := login(i, "192.0.2.2", "nope")
					if res.Code == 401 || res.Body.String() == "Fails." {
						n.Add(1)
					}
				})
			}
			wg.Wait()
			if n.Load() != 10 {
				t.Errorf("%s checked %d attempts, want 10", path, n.Load())
			}
			res := login(20, "192.0.2.3", "long enough")
			if (res.Code == 200) != proxy.IsValid() {
				t.Errorf("%s via %s: got %d", path, proxy, res.Code)
			}
		}
	}
}

func TestLogout(t *testing.T) {
	r := newRig(t)
	ui, other, qb := client(), client(), client()
	u, _ := url.Parse(r.url)
	good := map[string]string{"username": "me", "password": "long enough"}
	r.api(ui, "POST", "/setup", good)
	r.api(other, "POST", "/login", good)
	set := r.eng.Config.Get()
	r.form(qb, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	for _, tc := range []struct {
		c            *http.Client
		logout, path string
		want         int
	}{
		{ui, "/logout", "/settings", 401},
		{qb, "/v2/auth/logout", "/v2/app/version", 403},
	} {
		cookies := tc.c.Jar.Cookies(u)
		if len(cookies) == 0 {
			t.Fatal("no session")
		}
		code, body := r.api(tc.c, "POST", tc.logout, nil)
		r.want("logout", code, body, 200, "")
		tc.c.Jar.SetCookies(u, cookies)
		code, body = r.api(tc.c, "GET", tc.path, nil)
		r.want("revoked session", code, body, tc.want, "")
		code, body = r.api(other, "GET", "/settings", nil)
		r.want("other session", code, body, 200, "")
	}
}

func TestSearchDownloads(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	var downloads atomic.Int32
	indexer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		downloads.Add(1)
		if req.Referer() != "" {
			t.Error("unexpected referrer")
		}
		if req.URL.Path == "/file" {
			io.WriteString(w, "d4:infod6:lengthi100000e4:name8:Film.mkv12:piece lengthi262144e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee")
		} else {
			io.WriteString(w, "<html>")
		}
	}))
	defer indexer.Close()
	prowlarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1/search" {
			var results []map[string]string
			for _, name := range []string{"file", "missing"} {
				results = append(results, map[string]string{"protocol": "torrent", "downloadUrl": "http://" + req.Host + "/" + name + "?apikey=test", "magnetUrl": film})
			}
			json.NewEncoder(w).Encode(results)
			return
		}
		http.Redirect(w, req, indexer.URL+req.URL.Path, http.StatusFound)
	}))
	defer prowlarr.Close()
	r.eng.Config.Update(func(s *engine.Settings) error {
		s.Arrs = []arr.Instance{{ID: "p", Kind: arr.Prowlarr, URL: prowlarr.URL}}
		return nil
	})
	code, body := r.api(c, "GET", "/search?q=Film", nil)
	r.want("search", code, body, 200, `"date":0`)
	var found []struct{ Token string }
	if err := json.Unmarshal([]byte(body), &found); err != nil || len(found) != 2 || strings.Contains(body, "apikey") {
		t.Fatalf("unexpected results: %s", body)
	}
	for i, result := range found {
		code, body := r.api(c, "POST", "/grab", result)
		r.want("grab", code, body, 200, `"status":"added"`)
		if i == 0 && !r.eng.List()[0].Private {
			t.Error("private flag lost")
		}
	}
	if _, ok := r.eng.Item(hash); !ok || downloads.Load() != 2 {
		t.Errorf("expected file then fallback, got %d downloads", downloads.Load())
	}
	r.api(c, "DELETE", "/arrs/p", nil)
	code, body = r.api(c, "POST", "/grab", found[0])
	r.want("removed Prowlarr", code, body, 410, "expiré")
}
