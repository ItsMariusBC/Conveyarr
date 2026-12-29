package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

type relayService struct {
	debrid.Client
	url              string
	links            atomic.Int32
	started, unblock chan struct{}
}

func (d *relayService) List(context.Context, []string) (map[string]debrid.Torrent, error) {
	return map[string]debrid.Torrent{"remote": {ID: "remote", Hash: "hash", Nodes: []debrid.Node{{Name: "film.mp4", Size: 10, Percent: 100, URL: "file"}}}}, nil
}
func (d *relayService) Link(ctx context.Context, _ string) (string, error) {
	n := d.links.Add(1)
	if n == 1 && d.started != nil {
		close(d.started)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-d.unblock:
		}
	}
	return fmt.Sprintf("%s/%d", d.url, n), nil
}

func relayFixture(t *testing.T, upstream http.HandlerFunc) (*Engine, *relayService, string) {
	t.Helper()
	srv := httptest.NewServer(upstream)
	t.Cleanup(srv.Close)
	e := fileEngine(t)
	d := &relayService{Client: e.boxes[0].dl, url: srv.URL}
	e.use(d)
	s := &stream{ID: "title", RemoteID: "remote", Hash: "hash", Files: []streamFile{{Path: "film.mp4", Size: 10}}}
	if err := e.saveStream(s); err != nil {
		t.Fatal(err)
	}
	return e, d, e.streamPath(s, 0)
}

func play(e *Engine, method, path, part, validator string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Range", part)
	r.Header.Set("If-Range", validator)
	w := httptest.NewRecorder()
	e.ServeStream(w, r)
	return w
}

func TestStreamRanges(t *testing.T) {
	t.Parallel()
	e, d, path := relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Range") != "" {
			t.Error("private validator forwarded")
		}
		http.ServeContent(w, r, "film.mp4", time.Time{}, strings.NewReader("0123456789"))
	})
	head := play(e, "HEAD", path, "", "")
	tag := head.Header().Get("ETag")
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != "10" || head.Header().Get("Content-Type") != "video/mp4" || tag == "" {
		t.Fatal(head)
	}
	for _, part := range []string{"bytes=15-", "bytes=3-2", "bytes=-0", "bytes=oops"} {
		if w := play(e, "GET", path, part, ""); w.Code != 416 || w.Header().Get("Content-Range") != "bytes */10" {
			t.Error(part, w)
		}
	}
	if d.links.Load() != 0 {
		t.Fatal("unnecessary calls")
	}
	for _, p := range []string{strings.Replace(path, "title", "other", 1), path + "x", strings.Replace(path, "-", "-0", 1)} {
		if w := play(e, "GET", p, "", ""); w.Code != 404 {
			t.Error(w)
		}
	}
	for _, part := range []string{"bytes=7-", "bytes=-3", "bytes=7-12"} {
		w := play(e, "GET", path, part, tag)
		if w.Code != 206 || w.Body.String() != "789" || w.Header().Get("Content-Range") != "bytes 7-9/10" {
			t.Error(part, w)
		}
	}
	if w := play(e, "GET", path, "bytes=7-", "old"); w.Code != 200 || w.Body.String() != "0123456789" || d.links.Load() != 1 {
		t.Error(w, d.links.Load())
	}
	restored, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	if play(restored, "HEAD", path, "", "").Code != 200 {
		t.Fatal("link lost on restart")
	}
	if err := restored.StopStream("title"); err != nil {
		t.Fatal(err)
	}
	if play(restored, "HEAD", path, "", "").Code != 404 {
		t.Error("revoked link accepted")
	}
}

func TestStreamRenewal(t *testing.T) {
	for _, code := range []int{401, 403, 404, 410, 200} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			t.Parallel()
			e, d, path := relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/1" {
					w.Header().Set("Content-Type", "text/html")
					w.WriteHeader(code)
					fmt.Fprint(w, "<html>private</html>")
					return
				}
				fmt.Fprint(w, "0123456789")
			})
			var wg sync.WaitGroup
			for range 12 {
				wg.Go(func() {
					if w := play(e, "GET", path, "", ""); w.Code != 200 || w.Body.String() != "0123456789" {
						t.Error(w)
					}
				})
			}
			wg.Wait()
			if n := d.links.Load(); n != 2 {
				t.Error(n)
			}
		})
	}
}

func TestStreamBrokenAndCanceled(t *testing.T) {
	t.Parallel()
	e, d, path := relayFixture(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "secret", http.StatusForbidden) })
	if w := play(e, "GET", path, "", ""); w.Code != 502 || strings.Contains(w.Body.String(), "secret") || d.links.Load() != 2 {
		t.Error(w)
	}
	start, done := make(chan struct{}), make(chan struct{})
	e, _, path = relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(start)
		<-r.Context().Done()
		close(done)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go e.ServeStream(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", path, nil))
	select {
	case <-start:
	case <-time.After(2 * time.Second):
		t.Fatal("no upstream request")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("upstream still running")
	}
}

func TestStreamMimeAndFailure(t *testing.T) {
	t.Parallel()
	e, _, url := relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
	})
	s := e.streams["title"]
	b := e.boxes[0]
	b.seen.at = time.Now().Add(-2 * time.Minute)
	play(e, "GET", url, "", "")
	if s.Files[0].link != nil || !b.seen.at.IsZero() {
		t.Error("expired link kept or inventory not requested")
	}
	for ext, want := range map[string]string{".mkv": "video/x-matroska", ".ts": "video/mp2t", ".m2ts": "video/mp2t", ".mp4": "video/mp4"} {
		s.Files[0].Path = "film" + ext
		if got := play(e, "HEAD", e.streamPath(s, 0), "", "").Header().Get("Content-Type"); got != want {
			t.Error(ext, got)
		}
	}
}

func TestStreamMislabeledPage(t *testing.T) {
	t.Parallel()
	e, d, url := relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		if r.URL.Path == "/1" {
			fmt.Fprint(w, "<html>oops")
			return
		}
		fmt.Fprint(w, "0123456789")
	})
	w := play(e, "GET", url, "", "")
	if w.Code != 200 || w.Body.String() != "0123456789" || d.links.Load() != 2 {
		t.Error("page served as video", w.Code, d.links.Load())
	}
}

func TestStreamFirstReaderLeaves(t *testing.T) {
	t.Parallel()
	e, d, url := relayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "0123456789")
	})
	d.started, d.unblock = make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	left := make(chan struct{})
	go func() {
		defer close(left)
		e.ServeStream(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", url, nil))
	}()
	select {
	case <-d.started:
	case <-time.After(2 * time.Second):
		t.Fatal("link request never started")
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- play(e, "GET", url, "", "") }()
	cancel()
	select {
	case <-left:
	case <-time.After(2 * time.Second):
		close(d.unblock)
		t.Fatal("canceled reader still waiting for the link")
	}
	close(d.unblock)
	select {
	case w := <-second:
		if w.Code != 200 || w.Body.String() != "0123456789" || d.links.Load() != 1 {
			t.Fatal("second reader", w.Code, "link calls", d.links.Load())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second reader stuck")
	}
}
