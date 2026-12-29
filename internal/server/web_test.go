package server_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func TestWebAdd(t *testing.T) {
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, film, http.StatusFound)
	}))
	defer origin.Close()
	fake := &fakedebrid.Server{Dir: t.TempDir()}
	r := newRigWithDebrid(t, fake)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body := r.api(c, "GET", "/hosts", nil)
	r.want("hosts", code, body, 200, "1fichier.com")
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	writer.WriteField("urls", "https://file.example/Film.mkv?token=hidden-value\n"+origin.URL+"/download.php?id=42&passkey=hidden-value\nhttps://file.example/gone?key=hidden-value\nhttps://down.example/a\n"+film)
	writer.WriteField("password", "hidden-password")
	writer.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Conveyarr", "1")
	code, body = r.do(c, req)
	var out struct {
		Added   int
		Results []struct{ Status, Error string }
	}
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Added != 2 || len(out.Results) != 5 || out.Results[1].Status == "rejected" || out.Results[2].Status != "rejected" || !strings.Contains(out.Results[3].Error, "indisponible") || out.Results[4].Status != "duplicate" {
		t.Fatal(body)
	}
	if requests.Load() != 1 || fake.Calls()["/downloader/add"] != 2 || fake.Calls()["/downloader/hosts"] != 1 {
		t.Fatal(requests.Load(), fake.Calls())
	}
	for _, path := range []string{"/state", "/logs", "/diagnostic"} {
		code, raw := r.api(c, "GET", path, nil)
		if code != 200 || strings.Contains(raw+body, "hidden-") || strings.Contains(raw+body, "https://file.example") {
			t.Error(path, code, raw)
		}
	}
	set := r.eng.Config.Get()
	r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	code, body = r.form(c, "torrents/info", nil)
	if code != 200 || strings.Count(body, `"infohash_v1"`) != 2 || strings.Contains(body, "hidden-") || strings.Contains(body, "file.example") {
		t.Fatal("the applications do not see the link", body)
	}
	for _, v := range r.eng.List() {
		if v.Source != "web" {
			continue
		}
		code, body = r.form(c, "torrents/files", url.Values{"hash": {v.Hash}})
		r.want("files", code, body, 200, "")
		r.form(c, "torrents/delete", url.Values{"hashes": {v.Hash}, "deleteFiles": {"true"}})
		if _, ok := r.eng.Item(v.Hash); ok {
			t.Error("an application cannot remove an imported link")
		}
	}
}

func TestWebNZBAddress(t *testing.T) {
	r, c := sabRig(t, false)
	indexer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(sampleNZB)) }))
	defer indexer.Close()
	code, body := r.addPausedLink(c, indexer.URL+"/Film.mkv.NZB?token=hidden-value")
	r.want("NZB", code, body, 200, `"status":"queued"`)
	if items := r.eng.List(); len(items) != 1 || items[0].Source != "usenet" || items[0].Name != "Film.mkv" {
		t.Error(items)
	}
}

func TestWebMissingHosts(t *testing.T) {
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir(), Fault: func(req *http.Request) (int, string) {
		if req.URL.Path == "/api/v2/downloader/hosts" {
			return 503, "internalError"
		}
		return 0, ""
	}}, false)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	origin := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("contacted origin") }))
	defer origin.Close()
	code, body := r.addPausedLink(c, origin.URL+"/file")
	r.want("missing hosts", code, body, 200, "liste des hébergeurs indisponible")
}

func (r *rig) addPausedLink(c *http.Client, link string) (int, string) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	writer.WriteField("urls", link)
	writer.WriteField("paused", "1")
	writer.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Conveyarr", "1")
	return r.do(c, req)
}
