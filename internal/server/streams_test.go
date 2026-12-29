package server_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func TestStreamAPI(t *testing.T) {
	r, c := qbitRig(t)
	ui := client()
	code, body := r.api(ui, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	r.want("setup", code, body, 200, "")
	if err := r.eng.Config.Update(func(s *engine.Settings) error {
		s.Arrs = []arr.Instance{{ID: "app", Kind: arr.Radarr, Name: "Films", Category: "films", Streaming: true, URL: "http://127.0.0.1:1"}}
		s.PublicURL = r.url
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, body = r.api(ui, "GET", "/settings", nil)
	r.want("streaming default", code, body, 200, `"streaming":true`)
	code, body = r.api(ui, "PUT", "/settings", map[string]string{"streamURL": "https://user:secret@example.test"})
	r.want("reject secrets", code, body, 400, "adresse")
	set := r.eng.Config.Get()
	code, body = r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	r.want("login", code, body, 200, "Ok.")
	code, body = r.form(c, "torrents/add", url.Values{"urls": {film}, "category": {"films"}})
	r.want("add", code, body, 200, "Ok.")
	var address string
	for range 120 {
		v, _ := r.eng.Item(hash)
		if v.Phase == engine.Done {
			data, err := os.ReadFile(filepath.Join(v.ContentPath, "Film.strm"))
			if err != nil {
				t.Fatal(err)
			}
			address = strings.TrimSpace(string(data))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.HasPrefix(address, r.url+"/stream/") {
		t.Fatal("no signed address")
	}
	code, body = r.api(c, "GET", "/streams", nil)
	r.want("no machine access", code, body, 401, "")
	code, body = r.api(ui, "GET", "/streams", nil)
	r.want("titles", code, body, 200, `"state":"ready"`)
	if strings.Contains(body, "magnet") || strings.Contains(body, "/stream/") || strings.Contains(body, "secret") {
		t.Fatal("private fields returned")
	}
	code, body = r.form(c, "torrents/delete", url.Values{"hashes": {hash}, "deleteFiles": {"true"}})
	r.want("delete transfer", code, body, 200, "")
	req, _ := http.NewRequest("GET", address, nil)
	req.Header.Set("Range", "bytes=5-14")
	code, body = r.do(client(), req)
	if code != 206 || len(body) != 10 {
		t.Fatal(code, len(body))
	}
	code, body = r.api(ui, "DELETE", "/streams/"+r.eng.Streams()[0].ID, nil)
	r.want("stop", code, body, 200, "")
	code, body = r.do(client(), req)
	r.want("revoked", code, body, 404, "")
}
