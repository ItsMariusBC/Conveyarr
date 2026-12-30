package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func TestSpeedTest(t *testing.T) {
	var hold atomic.Bool
	arrived, left := make(chan struct{}, 100), make(chan struct{}, 100)
	fake := &fakedebrid.Server{Dir: t.TempDir(), Fault: func(r *http.Request) (int, string) {
		if strings.HasPrefix(r.URL.Path, "/dl/") && hold.Load() {
			arrived <- struct{}{}
			<-r.Context().Done()
			left <- struct{}{}
			return 503, "gone"
		}
		return 0, ""
	}}
	r := testRig(t, fake, false)
	c := client()
	if code, _ := r.api(c, "GET", "/speedtest", nil); code != 401 {
		t.Error("open to anyone", code)
	}
	if code, _ := r.api(c, "POST", "/speedtest/debridlink", nil); code != 401 {
		t.Error("open to anyone", code)
	}
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	state := func() (out engine.SpeedTests) {
		t.Helper()
		code, body := r.api(c, "GET", "/speedtest", nil)
		if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 || out.Tests == nil || strings.Contains(body, "secret") || strings.Contains(body, "http") {
			t.Fatal(code, body)
		}
		return out
	}
	if s := state(); s.Running != "" || len(s.Tests) != 0 {
		t.Errorf("already tested %+v", s)
	}
	try := func(what, provider string, wantCode int, want string) {
		t.Helper()
		code, body := r.api(c, "POST", "/speedtest/"+provider, nil)
		r.want(what, code, body, wantCode, want)
		if strings.Contains(body, "secret") || strings.Contains(body, "http:") {
			t.Errorf("%s shows a link or a key: %s", what, body)
		}
	}
	try("unknown service", "nope", 400, "aucune clé")
	try("no key", "torbox", 400, "aucune clé")
	try("empty account", "debridlink", 404, "aucun fichier prêt")

	share := func(link, provider string) {
		t.Helper()
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		w.WriteField("urls", link)
		w.WriteField("mode", "share")
		w.WriteField("provider", provider)
		w.Close()
		req, _ := http.NewRequest("POST", r.url+"/api/add", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("X-Conveyarr", "1")
		code, body := r.do(c, req)
		r.want("share", code, body, 200, `"status":"added"`)
	}
	share(film, "debridlink")
	try("finished torrent", "debridlink", 200, `"ok":true`)
	first := state()
	if d := first.Tests["debridlink"]; first.Running != "" || d.Received != 100_000 || d.Size != 100_000 || d.Speed <= 0 || d.At == 0 || d.Connections != 1 {
		t.Errorf("wrong result %+v", first)
	}

	hold.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST", r.url+"/api/speedtest/debridlink", nil)
		req.Header.Set("X-Conveyarr", "1")
		_, err := c.Do(req)
		ended <- err
	}()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("timeout:", what)
			}
		}
	}
	wait("start", func() bool { return state().Running == "debridlink" })
	try("second test", "debridlink", 409, "déjà en cours")
	wait("download", func() bool { return len(arrived) > 0 })
	cancel() // as a closed page does
	if err := <-ended; err == nil {
		t.Error("the page got an answer")
	}
	wait("stop", func() bool { return state().Running == "" })
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Error("still downloading")
	}
	if again := state(); again.Tests["debridlink"] != first.Tests["debridlink"] {
		t.Errorf("a cancelled test replaced the last one: %+v", again)
	}
	hold.Store(false)

	// A service that is not in use can be compared with the other one.
	code, body := r.api(c, "PUT", "/settings", map[string]any{"provider": "torbox", "together": true, "debridKey": "secret-box-key"})
	r.want("both services", code, body, 200, `"ok":true`)
	share(film, "torbox")
	try("active TorBox", "torbox", 200, `"ok":true`)
	if fake.Calls()["torbox/usenet/mylist"] != 0 {
		t.Error("speed test read the NZB inventory")
	}
	code, body = r.api(c, "PUT", "/settings", map[string]any{"provider": "debridlink", "together": false})
	r.want("only one", code, body, 200, `"ok":true`)
	try("other service", "torbox", 200, `"ok":true`)
	if s := state(); s.Tests["torbox"].Received != 100_000 || s.Tests["debridlink"].Received != 100_000 {
		t.Errorf("wrong results %+v", s)
	}
	if calls := fake.Calls(); calls["/seedbox/add"] != 1 || calls["torbox/torrents/createtorrent"] != 1 {
		t.Error("the test added a torrent", calls)
	}
	if files, _ := os.ReadDir(r.eng.Root()); len(files) != 0 {
		t.Error("the test wrote files", files)
	}
}
