package server_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func TestWebAdd(t *testing.T) {
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1) }))
	defer origin.Close()
	fake := &fakedebrid.Server{Dir: t.TempDir()}
	r := newRigWithDebrid(t, fake)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body := r.api(c, "GET", "/hosts", nil)
	r.want("hosts", code, body, 200, "1fichier.com")
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	writer.WriteField("urls", "https://1fichier.com/Film.mkv?token=hidden-value\n"+origin.URL+"/private?key=hidden-value\nhttps://1fichier.com/gone?key=hidden-value\n"+film)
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
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Added != 2 || len(out.Results) != 4 || out.Results[1].Status != "rejected" || out.Results[2].Status != "rejected" {
		t.Fatal(body)
	}
	if requests.Load() != 0 || fake.Calls()["/downloader/add"] != 2 || fake.Calls()["/downloader/hosts"] != 1 {
		t.Fatal(requests.Load(), fake.Calls())
	}
	for _, path := range []string{"/state", "/logs", "/diagnostic"} {
		code, raw := r.api(c, "GET", path, nil)
		if code != 200 || strings.Contains(raw+body, "hidden-") || strings.Contains(raw+body, "https://1fichier.com") {
			t.Error(path, code, raw)
		}
	}
}

func TestWebNZBAddress(t *testing.T) {
	r, c := sabRig(t, false)
	indexer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(sampleNZB)) }))
	defer indexer.Close()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	writer.WriteField("urls", indexer.URL+"/Film.mkv.NZB?token=hidden-value")
	writer.WriteField("paused", "1")
	writer.Close()
	req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Conveyarr", "1")
	code, body := r.do(c, req)
	r.want("NZB", code, body, 200, `"status":"queued"`)
	if items := r.eng.List(); len(items) != 1 || items[0].Source != "usenet" || items[0].Name != "Film.mkv" {
		t.Error(items)
	}
}
