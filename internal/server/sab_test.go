package server_test

import (
	"bytes"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

const sampleNZB = `<nzb><file subject="video"><segments><segment bytes="123" number="1">example@news</segment></segments></file></nzb>`

func sabRig(t *testing.T, aria bool) (*rig, *http.Client) {
	dl := &fakedebrid.Server{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(dl.Dir, "FAILED.mkv"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	r := testRig(t, dl, aria)
	c := client()
	code, body := r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	r.want("setup", code, body, 200, "")
	if err := r.eng.SetDebrid(t.Context(), "torbox", "fake-box", "42", false); err != nil {
		t.Fatal(err)
	}
	if err := r.eng.Config.Update(func(s *engine.Settings) error { s.Usenet = true; return nil }); err != nil {
		t.Fatal(err)
	}
	return r, c
}

func (r *rig) sab(mode string) (int, string) {
	req, _ := http.NewRequest("GET", r.url+"/api?output=json&apikey="+r.eng.Config.Get().SABKey+"&mode="+mode, nil)
	return r.do(http.DefaultClient, req)
}

func (r *rig) upload(c *http.Client, route, field, name, data string) (int, string) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	f, _ := writer.CreateFormFile(field, name)
	io.WriteString(f, data)
	writer.Close()
	req, _ := http.NewRequest("POST", r.url+route, &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if field == "torrents" {
		req.Header.Set("X-Conveyarr", "1")
	}
	return r.do(c, req)
}

func TestSABConfigAndKey(t *testing.T) {
	r, c := sabRig(t, false)
	set := r.eng.Config.Get()
	if set.SABKey == "" || set.SABKey == set.ClientPass || set.SABKey == set.DebridKey {
		t.Fatal("missing dedicated key")
	}
	if err := r.eng.AddCategory("series"); err != nil {
		t.Fatal(err)
	}
	for mode, want := range map[string]string{"version": `"version":"`, "get_config": `"name":"series"`, "fullstatus&skip_dashboard=1": `"completedir":"` + r.eng.Root() + `"`, "queue&category=series": `"slots":[]`, "history": `"slots":[]`} {
		code, body := r.sab(mode)
		r.want(mode, code, body, 200, want)
		for _, secret := range []string{set.SABKey, set.ClientPass, set.DebridKey, set.SessionSecret, set.PasswordHash} {
			if strings.Contains(body, secret) {
				t.Fatalf("secret in %s", mode)
			}
		}
		if mode == "get_config" && (!strings.Contains(body, `"complete_dir":"`+r.eng.Root()+`"`) || !strings.Contains(body, `"dir":"series"`)) {
			t.Error(body)
		}
	}
	for _, route := range []string{"/settings", "/state"} {
		code, body := r.api(c, "GET", route, nil)
		r.want(route, code, body, 200, `"usenet":true`)
		if strings.Contains(body, set.SABKey) {
			t.Error("SAB key exposed")
		}
	}
	code, body := r.api(c, "GET", "/diagnostic", nil)
	if code != 200 || !strings.Contains(body, "Usenet : oui") || strings.Contains(body, set.SABKey) {
		t.Error("wrong Usenet diagnostic")
	}
	for _, bad := range []string{"", set.ClientPass, "long enough", "a", "b", "c", "d", "e", "f", "g"} {
		req, _ := http.NewRequest("GET", r.url+"/api?mode=get_config&apikey="+url.QueryEscape(bad), nil)
		code, _ := r.do(c, req)
		if code != 403 {
			t.Fatalf("wrong key: %d", code)
		}
	}
	if code, _ := r.sab("version"); code != 429 {
		t.Errorf("not rate limited: %d", code)
	}
}

func TestSABDownload(t *testing.T) {
	r, c := sabRig(t, true)
	route := "/api?mode=addfile&output=json&cat=movies&priority=-2&apikey=" + r.eng.Config.Get().SABKey
	file := sampleNZB + strings.Repeat(" ", 20000)
	id := fmt.Sprintf("%X", sha1.Sum([]byte(file)))
	code, body := r.upload(c, route, "name", "Film.mkv.nzb", file)
	r.want("addfile", code, body, 200, `"nzo_ids":["`+id+`"]`)
	code, body = r.sab("queue&start=0&limit=0&category=movies")
	for _, want := range []string{`"filename":"Film.mkv"`, `"cat":"movies"`, `"status":"Paused"`, `"timeleft":"0:00:00"`, `"nzo_id":"` + id + `"`} {
		r.want("queue", code, body, 200, want)
	}
	code, body = r.sab("queue&category=series")
	r.want("other category", code, body, 200, `"slots":[]`)
	code, body = r.sab("queue&start=1")
	r.want("offset", code, body, 200, `"slots":[]`)
	set := r.eng.Config.Get()
	r.form(c, "auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	code, body = r.form(c, "torrents/info", nil)
	r.want("qbit", code, body, 200, "[]")
	r.form(c, "torrents/delete", url.Values{"hashes": {id}})
	if err := r.eng.SetPaused(id, false); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		code, body = r.sab("history&category=movies&limit=60")
		if strings.Contains(body, `"status":"Completed"`) {
			break
		}
		if time.Now().After(end) {
			t.Fatal(body, r.eng.List())
		}
	}
	path := filepath.Join(r.eng.Root(), "movies", "Film")
	for _, want := range []string{`"storage":"` + path + `"`, `"bytes":100000`, `"category":"movies"`, `"name":"Film.mkv"`, id} {
		r.want("history", code, body, 200, want)
	}
	if _, err := os.Stat(filepath.Join(path, "Film.mkv")); err != nil {
		t.Fatal(err)
	}
	code, body = r.sab("history&name=delete&del_files=0&archive=1&value=" + id)
	r.want("delete from history", code, body, 200, `"status":true`)
	if _, err := os.Stat(filepath.Join(path, "Film.mkv")); err != nil {
		t.Fatal("del_files ignored", err)
	}
	code, body = r.api(c, "GET", "/history", nil)
	r.want("history marker", code, body, 200, `"source":"usenet"`)
}

func TestSABCommands(t *testing.T) {
	r, c := sabRig(t, false)
	_, err := r.eng.Add(engine.AddRequest{Magnet: film, Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	code, body := r.sab("queue&name=delete&del_files=1&value=" + hash)
	if code == 200 && !strings.Contains(body, `"status":false`) {
		t.Fatal("deletion of a torrent accepted")
	}
	if _, ok := r.eng.Item(hash); !ok {
		t.Fatal("torrent deleted")
	}
	route := "/api?mode=addfile&cat=tv&apikey=" + r.eng.Config.Get().SABKey
	code, body = r.upload(c, route, "name", "bad.nzb", "<html/>")
	r.want("invalid", code, body, 200, `"status":false`)
	code, body = r.upload(c, route, "name", "FAILED.mkv.nzb", sampleNZB)
	id := fmt.Sprintf("%X", sha1.Sum([]byte(sampleNZB)))
	r.want("failure", code, body, 200, id)
	code, body = r.sab("history&category=tv")
	r.want("failure", code, body, 200, `"status":"Failed"`)
	if !strings.Contains(body, `"fail_message":"TorBox`) {
		t.Error(body)
	}
	code, body = r.sab("retry&value=" + id)
	r.want("retry", code, body, 200, `"nzo_id":"`+id+`"`)
	code, body = r.upload(c, route+"&priority=-2", "name", "Film.mkv.nzb", sampleNZB+" ")
	other := fmt.Sprintf("%X", sha1.Sum([]byte(sampleNZB+" ")))
	r.want("queued", code, body, 200, other)
	code, body = r.sab("queue&name=delete&value=" + other)
	r.want("delete", code, body, 200, `"status":true`)
	if _, ok := r.eng.Item(other); ok {
		t.Fatal("not deleted")
	}
}

func TestUsenetSearchAndUpload(t *testing.T) {
	r, c := sabRig(t, true)
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1/search" {
			fmt.Fprintf(w, `[{"protocol":"usenet","title":"Film.mkv","downloadUrl":"http://%s/nzb?apikey=sensitive","infoUrl":"https://indexer.example/?apikey=sensitive"}]`, req.Host)
			return
		}
		io.WriteString(w, sampleNZB)
	}))
	defer p.Close()
	r.eng.Config.Update(func(s *engine.Settings) error {
		s.Arrs = []arr.Instance{{ID: "p", Kind: arr.Prowlarr, URL: p.URL, APIKey: "sensitive"}}
		s.Usenet = false
		return nil
	})
	code, body := r.api(c, "GET", "/search?q=Film", nil)
	r.want("disabled", code, body, 200, "[]")
	if code, _ := r.sab("version"); code == 200 {
		t.Fatal("SAB active by default")
	}
	code, body = r.api(c, "PUT", "/settings", map[string]bool{"usenet": true})
	r.want("activate", code, body, 200, "")
	code, body = r.api(c, "GET", "/search?q=Film", nil)
	var results []struct{ Token, Source string }
	if code != 200 || strings.Contains(body, "sensitive") || json.Unmarshal([]byte(body), &results) != nil || len(results) != 1 || results[0].Source != "usenet" {
		t.Fatal(body)
	}
	code, body = r.api(c, "POST", "/grab", results[0])
	r.want("grab", code, body, 200, `"status":"added"`)
	code, body = r.upload(c, "/api/add", "torrents", "Film.mkv.NZB", sampleNZB)
	r.want("manual upload", code, body, 200, `"status":"duplicate"`)
	if items := r.eng.List(); len(items) != 1 || items[0].Source != "usenet" {
		t.Fatal(items)
	}
}

func TestSABURL(t *testing.T) {
	r, _ := sabRig(t, false)
	indexer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/nzb" {
			http.Error(w, "sensitive", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="Film.nzb"`)
		io.WriteString(w, sampleNZB)
	}))
	defer indexer.Close()
	for _, path := range []string{"/denied", "/nzb"} {
		code, body := r.sab("addurl&priority=-2&name=" + url.QueryEscape(indexer.URL+path+"?apikey=sensitive"))
		r.want("addurl", code, body, 200, fmt.Sprintf(`"status":%v`, path == "/nzb"))
		if strings.Contains(body, "sensitive") {
			t.Fatal("indexer key exposed")
		}
	}
	code, body := r.sab("queue")
	r.want("addurl", code, body, 200, `"filename":"Film"`)
	if strings.Contains(body, "sensitive") {
		t.Fatal("indexer key in queue")
	}
}
