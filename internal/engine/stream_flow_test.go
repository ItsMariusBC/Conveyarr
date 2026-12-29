package engine_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/server"
)

func TestStreamThroughRestarts(t *testing.T) {
	r := newRig(t, nil)
	var handler atomic.Value
	serve := func() { handler.Store((&server.Server{Engine: r.eng}).Handler()) }
	serve()
	player := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { handler.Load().(http.Handler).ServeHTTP(w, req) }))
	defer player.Close()
	restart := func() { r.stop(); r.start(nil); serve() }
	const name = "Film.mp4"
	link, hash := magnet(name)
	source := filepath.Join(r.source, name)
	data := r.seed(name, 4096)
	ffmpeg, err := exec.LookPath("ffmpeg")
	probe, probeErr := exec.LookPath("ffprobe")
	if err == nil && probeErr == nil {
		out, err := exec.CommandContext(t.Context(), ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=96x64:rate=5", "-t", "1", "-c:v", "mpeg4", "-y", source).CombinedOutput()
		if err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
		data, _ = os.ReadFile(source)
	}
	var expired, confirmed atomic.Bool
	var commands atomic.Int32
	r.fake.Fault = func(req *http.Request) (int, string) {
		if strings.Contains(req.URL.Path, "/dl/") && expired.Swap(false) {
			return 403, "expired"
		}
		return 0, ""
	}
	dropped := filepath.Join(r.eng.Root(), "films", "Film", "Film.strm")
	library := filepath.Join(t.TempDir(), "Renamed.strm")
	video := strings.TrimSuffix(library, ".strm") + ".mp4"
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/v3/command":
			var cmd struct {
				Name  string
				Files []arr.ImportFile
			}
			json.NewDecoder(req.Body).Decode(&cmd)
			if cmd.Name == "ManualImport" {
				if len(cmd.Files) != 1 || cmd.Files[0].MovieID != 7 || filepath.Base(cmd.Files[0].Path) != name {
					t.Error("wrong import", cmd)
					w.WriteHeader(400)
					return
				}
				if err := os.Rename(cmd.Files[0].Path, video); err != nil {
					t.Error(err)
				}
				if err := os.Remove(library); err != nil {
					t.Error(err)
				}
				commands.Add(1)
			}
			fmt.Fprint(w, `{"id":10}`)
		case "/api/v3/history":
			id := 4
			if confirmed.Load() {
				id = 5
			}
			fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":3,"downloadId":%q,"eventType":"downloadFolderImported","date":%q,"movieId":7,"movie":{"movieFileId":%d},"data":{"fileId":"4","droppedPath":%q}}]}`, hash, time.Now().UTC().Format(time.RFC3339), id, dropped)
		case "/api/v3/moviefile/4":
			fmt.Fprint(w, `{"id":4,"relativePath":"Renamed.strm","quality":{"quality":{"id":7}}}`)
		case "/api/v3/moviefile/5":
			fmt.Fprintf(w, `{"id":5,"relativePath":"Renamed.mp4","size":%d}`, len(data))
		case "/api/v3/queue":
			fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
		default:
			t.Error(req.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer app.Close()
	if err := r.eng.Config.Update(func(s *engine.Settings) error {
		s.Arrs = []arr.Instance{{ID: "a", Name: "Films", Kind: arr.Radarr, Category: "films", URL: app.URL, Streaming: true}}
		s.PublicURL = player.URL
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	post := func(path string, values url.Values) {
		t.Helper()
		res, err := c.PostForm(player.URL+"/api/v2/"+path, values)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode)
		}
	}
	set := r.eng.Config.Get()
	post("auth/login", url.Values{"username": {set.ClientUser}, "password": {set.ClientPass}})
	post("torrents/add", url.Values{"urls": {link}, "category": {"films"}})
	r.until("shortcut", 10*time.Second, r.phase(hash, engine.Done))
	if err := os.Rename(dropped, library); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(library)
	address := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(address, player.URL+"/stream/") {
		t.Fatal("not a local address")
	}
	restart()
	post("torrents/delete", url.Values{"hashes": {hash}, "deleteFiles": {"true"}})
	restart()
	play := func() {
		t.Helper()
		req, _ := http.NewRequest("GET", address, nil)
		req.Header.Set("Range", "bytes=12-83")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal("no response")
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		if res.StatusCode != 206 || !bytes.Equal(got, data[12:84]) {
			t.Fatal(res.StatusCode, "wrong range")
		}
	}
	play()
	expired.Store(true)
	play()
	if expired.Load() {
		t.Fatal("link not renewed")
	}
	if err == nil && probeErr == nil {
		out, err := exec.CommandContext(t.Context(), probe, "-v", "quiet", "-show_entries", "stream=codec_name", "-of", "csv=p=0", address).Output()
		if err != nil || !strings.Contains(string(out), "mpeg4") {
			t.Fatal("ffprobe failed")
		}
		t.Log("ffprobe read MPEG-4")
	}
	r.stop()
	r.fake.Delete(name)
	r.start(nil)
	serve()
	r.until("restored torrent", 12*time.Second, func() bool { return r.fake.Calls()["/seedbox/add"] == 2 && len(r.fake.Names()) == 1 })
	restart()
	play()
	id := r.eng.Streams()[0].ID
	if err := r.eng.KeepStream(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	r.until("manual import", 20*time.Second, func() bool { return commands.Load() == 1 })
	restart()
	play()
	if r.eng.StreamCount() != 1 {
		t.Fatal("removed without confirmation")
	}
	confirmed.Store(true)
	r.until("confirmed", 15*time.Second, func() bool { return r.eng.StreamCount() == 0 })
	got, _ := os.ReadFile(video)
	if !bytes.Equal(got, data) || commands.Load() != 1 {
		t.Error("wrong replacement")
	}
	res, err := http.Get(address)
	if err != nil {
		t.Fatal("no response")
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Error("link still active")
	}
}

func TestStreamProviders(t *testing.T) {
	for _, provider := range []string{"torbox", "premiumize", "alldebrid", "realdebrid"} {
		t.Run(provider, func(t *testing.T) {
			r := newRig(t, func(s *engine.Settings) {
				s.Provider, s.RemoveRemote = provider, true
				s.PublicURL = "http://player.test"
				s.Arrs = []arr.Instance{{ID: "a", Kind: arr.Sonarr, Category: "series"}}
			})
			video := r.seed("Season/Episode.mkv", 1024)
			sub := r.seed("Season/Episode.fr.srt", 100)
			link, hash := magnet("Season")
			enabled := true
			if _, err := r.eng.Add(engine.AddRequest{Magnet: link, Category: "series", Streaming: &enabled}); err != nil {
				t.Fatal(err)
			}
			r.until("stream ready", 12*time.Second, r.phase(hash, engine.Done))
			r.same("series/Season/Episode.fr.srt", sub)
			raw, err := os.ReadFile(filepath.Join(r.eng.Root(), "series/Season/Episode.strm"))
			if err != nil {
				t.Fatal(err)
			}
			if err := r.eng.Delete(hash, true); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			r.eng.ServeStream(w, httptest.NewRequest("GET", strings.TrimSpace(string(raw)), nil))
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), video) {
				t.Fatal("wrong video", w.Code)
			}
		})
	}
}
