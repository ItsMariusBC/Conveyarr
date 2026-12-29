package server_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func TestSharedTorrents(t *testing.T) {
	fake := &fakedebrid.Server{Dir: t.TempDir()}
	os.WriteFile(filepath.Join(fake.Dir, "SLOW.mkv"), []byte("data"), 0o666)
	r := testRig(t, fake, false)
	c := client()
	if code, _ := r.api(c, "GET", "/seedbox", nil); code != 401 {
		t.Error("open to anyone", code)
	}
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body := r.api(c, "PUT", "/settings", map[string]any{"provider": "torbox", "together": true, "debridKey": "secret-box-key"})
	r.want("both services", code, body, 200, `"ok":true`)

	add := func(fields map[string]string) (int, string) {
		t.Helper()
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for k, v := range fields {
			w.WriteField(k, v)
		}
		w.Close()
		req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("X-Conveyarr", "1")
		return r.do(c, req)
	}
	slow := "magnet:?xt=urn:btih:" + strings.Repeat("d", 40) + "&dn=SLOW.mkv"
	code, body = add(map[string]string{"urls": slow, "plan": `{"mode":"ratio","ratio":-1}`})
	r.want("bad plan", code, body, 400, "ratio")
	code, body = add(map[string]string{"urls": slow, "plan": "ratio"})
	r.want("unreadable plan", code, body, 400, "illisible")
	code, body = add(map[string]string{"urls": film, "mode": "share", "provider": "debridlink", "plan": `{"mode":"ratio","ratio":2}`})
	r.want("shared only", code, body, 200, `"status":"added"`)
	code, body = add(map[string]string{"urls": slow, "mode": "share", "provider": "torbox"})
	r.want("shared only", code, body, 200, `"status":"added"`)
	if len(r.eng.List()) != 0 || !slices.Equal(fake.BoxNames(), []string{"SLOW.mkv"}) {
		t.Fatal("wrong place", r.eng.List(), fake.BoxNames())
	}

	code, body = r.api(c, "GET", "/seedbox", nil)
	var list struct {
		Torrents []engine.Shared
		Services []engine.Box
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || code != 200 || len(list.Torrents) != 2 || len(list.Services) != 2 {
		t.Fatal(code, body)
	}
	if s := list.Services[1]; s.ID != "torbox" || s.Stats == nil || !slices.Contains(s.Actions, "reannounce") || slices.Contains(s.Actions, "choose") {
		t.Errorf("wrong service %+v", s)
	}
	targets := map[string]engine.Target{}
	for _, s := range list.Torrents {
		targets[s.Provider] = engine.Target{Provider: s.Provider, ID: s.ID, Hash: s.Hash}
		if s.Provider == "debridlink" && (s.Goal != 2 || !s.Managed) {
			t.Errorf("wrong plan %+v", s)
		}
	}
	link, box := targets["debridlink"], targets["torbox"]
	do := func(what, action string, body map[string]any, code int, want string) {
		t.Helper()
		got, out := r.api(c, "POST", "/seedbox/"+action, body)
		r.want(what, got, out, code, want)
		if strings.Contains(out, "secret") {
			t.Errorf("%s shows a key", what)
		}
	}
	both := []engine.Target{link, box}
	do("no target", "remove", nil, 400, "aucun torrent")
	do("unknown action", "freeze", map[string]any{"targets": both}, 404, "inconnue")
	do("only one can", "reannounce", map[string]any{"targets": both}, 200, `"done":1,"error":"ce service ne propose pas cette action","failed":1`)
	do("none can", "resume", map[string]any{"targets": both[:1]}, 400, "ne propose pas")
	do("only one stops", "stop", map[string]any{"targets": both}, 200, `"done":1,"error":"ce service ne propose pas cette action","failed":1`)
	do("plan", "plan", map[string]any{"targets": both, "plan": map[string]any{"mode": "hours", "hours": 5}}, 200, `"done":2`)
	do("bad plan", "plan", map[string]any{"targets": both, "plan": map[string]any{"mode": "hours", "hours": -5}}, 400, "durée")
	do("no change", "edit", map[string]any{"targets": both[1:]}, 400, "aucun changement")
	do("short tag", "edit", map[string]any{"targets": both[1:], "edit": map[string]any{"tags": []string{"x"}}}, 400, "étiquette")
	do("two names", "edit", map[string]any{"targets": both, "edit": map[string]any{"name": "Same"}}, 400, "un seul")
	do("rename", "edit", map[string]any{"targets": both[1:], "edit": map[string]any{"name": " Nouveau nom ", "tags": []string{"film", " "}}}, 200, `"done":1`)
	code, body = r.api(c, "GET", "/seedbox", nil)
	r.want("renamed", code, body, 200, `"name":"Nouveau nom"`)
	r.want("tagged", code, body, 200, `"tags":["film"]`)

	for _, target := range both {
		path := "/seedbox/" + target.Provider + "/" + target.Hash
		code, body = r.api(c, "GET", path+"/files", nil)
		var files []engine.SharedFile
		if err := json.Unmarshal([]byte(body), &files); err != nil || code != 200 || target == link && len(files) != 1 {
			t.Fatal(code, body)
		}
		if len(files) == 0 {
			continue
		}
		code, body = r.api(c, "POST", path+"/link", map[string]string{"file": files[0].ID})
		r.want("link", code, body, 200, `"url":"http`)
		if strings.Contains(body, "secret") {
			t.Error("the link shows a key")
		}
	}
	code, body = r.api(c, "GET", "/seedbox/torbox/"+box.Hash+"/torrent", nil)
	r.want("export", code, body, 200, "d4:info")
	code, body = r.api(c, "GET", "/seedbox/debridlink/"+link.Hash+"/torrent", nil)
	r.want("no export", code, body, 400, "ne propose pas")
	do("not waiting", "choose", map[string]any{"targets": both[:1], "unwanted": []string{"1"}}, 400, "")

	do("fetch", "fetch", map[string]any{"targets": both[:1], "category": "films"}, 200, `"done":1`)
	if items := r.eng.List(); len(items) != 1 || items[0].Category != "films" || items[0].Provider != "debridlink" {
		t.Error("not fetched", items)
	}
	do("busy", "remove", map[string]any{"targets": both}, 200, `"done":1`)
	if len(fake.BoxNames()) != 0 || len(fake.Names()) != 1 {
		t.Error("wrong torrents left", fake.BoxNames(), fake.Names())
	}
	code, body = r.api(c, "POST", "/items/"+link.Hash+"/files", map[string]any{"wanted": []string{"x"}})
	r.want("nothing to choose", code, body, 400, "choix")
}

func TestCleanupConfirmation(t *testing.T) {
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir()}, false)
	c := client()
	const path = "/seedbox/cleanup"
	code, body := r.api(c, "GET", path, nil)
	r.want("private preview", code, body, 401, "connexion")
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body = r.api(c, "POST", path, map[string]any{"confirm": true, "selection": []int{0}})
	r.want("no preview", code, body, 400, "aperçu")
	code, body = r.api(c, "GET", path, nil)
	r.want("preview", code, body, 200, `"rows":[]`)
	var p engine.Cleanup
	if err := json.Unmarshal([]byte(body), &p); err != nil || p.ID == "" || strings.Contains(body, "secret") {
		t.Fatal(body)
	}
	code, body = r.api(c, "POST", path, map[string]any{"id": p.ID, "selection": []int{0}})
	r.want("no confirmation", code, body, 400, "confirme")
}

func TestAccountDownloadSettings(t *testing.T) {
	r := newRig(t)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body := r.api(c, "GET", "/settings", nil)
	r.want("disabled by default", code, body, 200, `"autoFetch":false`)
	code, body = r.api(c, "PUT", "/settings", map[string]any{"autoFetch": true, "fetchCategory": "/invalide"})
	r.want("invalid category", code, body, 400, "catégorie")
	code, body = r.api(c, "PUT", "/settings", map[string]any{"autoFetch": true, "fetchCategory": "Mes films", "allowExt": []string{".MKV", "srt"}, "minVideoMB": 25})
	r.want("activate", code, body, 200, "ok")
	code, body = r.api(c, "PUT", "/settings", map[string]any{"maxConcurrent": 2})
	r.want("other setting", code, body, 200, "ok")
	code, body = r.api(c, "GET", "/settings", nil)
	for _, want := range []string{`"autoFetch":true`, `"fetchCategory":"Mes films"`, `"allowExt":["mkv","srt"]`, `"minVideoMB":25`} {
		r.want("saved", code, body, 200, want)
	}
}
