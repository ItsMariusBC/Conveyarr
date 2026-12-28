package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
)

func localItem(t *testing.T, e *Engine) (*Item, *File) {
	t.Helper()
	f := &File{ID: "f", Path: "film.mkv", Size: 100, Percent: 100, url: "http://test/film"}
	it := &Item{Hash: strings.Repeat("a", 40), Name: "Film", Phase: Local, RemoteID: "torrent", Files: []*File{f}}
	e.items[it.Hash] = it
	if err := e.reservePart(it); err != nil {
		t.Fatal(err)
	}
	return it, f
}

func details(t *testing.T, size int, url string) debridlink.Torrent {
	t.Helper()
	var tor debridlink.Torrent
	src := fmt.Sprintf(`{"id":"torrent","files":[{"id":"f","name":"film.mkv","downloadPercent":100,"size":%d,"downloadUrl":%q}]}`, size, url)
	if err := json.Unmarshal([]byte(src), &tor); err != nil {
		t.Fatal(err)
	}
	return tor
}

func fakeAria(t *testing.T, e *Engine, reply func(string, []json.RawMessage) string) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "aria2.getVersion" {
			fmt.Fprint(w, `{"result":{"version":"1.37.0"}}`)
			return
		}
		fmt.Fprint(w, reply(req.Method, req.Params))
	}))
	t.Cleanup(s.Close)
	e.Aria = aria2.Remote(t.Context(), s.URL, "test", e.root)
}

func TestExactSizeAfterRefresh(t *testing.T) {
	for _, size := range []int{99, 100} {
		e := fileEngine(t)
		it, f := localItem(t, e)
		f.SourceID = partial
		writeFile(t, e.partPath(it, f), strings.Repeat("x", 99))
		e.fileComplete(it, f)
		if f.Done || f.Size != 100 || !it.needsURL() {
			t.Fatalf("accepted a short response: %+v", f)
		}
		e.applyTorrent(it, details(t, size, "new"), Settings{})
		if size == 99 {
			if !f.Done || f.Size != 99 || f.Completed != 99 {
				t.Fatalf("missed corrected size: %+v", f)
			}
			e.applyTorrent(it, details(t, 101, "newer"), Settings{})
			if f.Done || f.Completed != 0 || f.Size != 101 {
				t.Fatal("kept a stale validation")
			}
			continue
		}
		if f.Done || f.url != "new" || it.Phase != Local {
			t.Fatal("did not request another download")
		}
		writeFile(t, e.partPath(it, f), strings.Repeat("x", 101))
		e.fileComplete(it, f)
		e.applyTorrent(it, details(t, size, "again"), Settings{})
		if it.ErrorKind != FailLocal || !strings.Contains(it.Error, "101") || f.Done {
			t.Fatalf("expected a recoverable size error: %s", it.Error)
		}
	}
}

func TestMissingLinkAndSize(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.Size, f.url = 0, ""
	if !it.needsURL() || len(e.nextFiles(1, 0)) != 0 {
		t.Fatal("a missing size and link would create an empty file")
	}
	it.noURLSince = time.Now().Add(-11 * time.Minute)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":[{"id":"torrent","files":[{"id":"f","name":"film.mkv","downloadPercent":100}]}]}`)
	}))
	defer s.Close()
	e.Debrid = debridlink.New(s.URL, func() string { return "test" })
	e.remoteTick()
	if it.ErrorKind != FailLocal || !strings.Contains(it.Error, "lien") {
		t.Fatalf("still waiting for a link: %s", it.Error)
	}
	if err := e.Retry(it.Hash); err != nil || it.Phase != Local || !it.noURLSince.IsZero() {
		t.Fatal("cannot retry", err)
	}
}

func TestRejectedLinkIsRenewed(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	fakeAria(t, e, func(string, []json.RawMessage) string { return `{"error":{"code":1,"message":"No URI to download."}}` })
	for range maxRetries + 1 {
		f.url, f.next = "bad", time.Time{}
		e.start(ref{it, f}, Settings{})
		if f.url != "" || !f.next.After(time.Now()) {
			t.Fatal("refused link kept")
		}
	}
	if it.ErrorKind != FailLocal {
		t.Fatal("refusal did not exhaust retries")
	}
}
