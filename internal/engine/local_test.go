package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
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

func details(t *testing.T, size int, url string) debrid.Torrent {
	t.Helper()
	var tor debrid.Torrent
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
	e.use(debridlink.New(s.URL, func() string { return "test" }))
	e.remoteTick(e.boxes[0])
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

func TestLostAddReply(t *testing.T) {
	e := fileEngine(t)
	_, f := localItem(t, e)
	var adds int
	fakeAria(t, e, func(m string, args []json.RawMessage) string {
		switch m {
		case "aria2.addUri":
			adds++
			var options map[string]string
			json.Unmarshal(args[2], &options)
			var stored Item
			e.db.EachItem(func(_ string, data []byte) error { return json.Unmarshal(data, &stored) })
			if len(options["gid"]) != 16 || len(stored.Files) != 1 || stored.Files[0].SourceID != partial || stored.Files[0].GID != options["gid"] {
				t.Error("download was not saved before addUri")
			}
			return ""
		case "system.multicall":
			return `{"result":[[{"status":"active","completedLength":"0","downloadSpeed":"1"}]]}`
		}
		return `{"result":"OK"}`
	})
	e.localTick()
	if f.GID == "" || f.retries != 0 || f.url == "" {
		t.Fatalf("lost an ambiguous add: %+v", f)
	}
	f.next, f.Completed = time.Time{}, 90
	e.localTick()
	if adds != 1 || f.Completed != 0 {
		t.Fatalf("%d adds, %d bytes", adds, f.Completed)
	}
}

func TestDeleteNeedsConfirmedStop(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID, f.SourceID = "a", partial
	writeFile(t, e.partPath(it, f), "keep")
	fakeAria(t, e, func(method string, args []json.RawMessage) string {
		if method == "system.multicall" {
			return `{"result":[[{"status":"active"}]]}`
		}
		return `{"error":{"code":1,"message":"busy"}}`
	})
	if err := e.Delete(it.Hash, true); err == nil || e.item(it.Hash) == nil {
		t.Fatal("deleted while aria2 may still write")
	}
	checkFile(t, e.partPath(it, f), "keep")
}

func TestFailureStopsOtherFiles(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID, f.retries = "a", maxRetries
	it.Files = append(it.Files, &File{Path: "other", GID: "b"})
	var stops int
	fakeAria(t, e, func(m string, args []json.RawMessage) string {
		switch m {
		case "aria2.forceRemove":
			stops++
			if stops == 1 {
				return `{"error":{"code":1,"message":"busy"}}`
			}
		case "system.multicall":
			if stops == 1 {
				return `{"result":[[{"status":"active"}]]}`
			}
			if stops == 2 {
				return `{"result":[[{"status":"removed"}]]}`
			}
			return `{"result":[[{"status":"complete"}],[{"status":"active"}]]}`
		}
		return `{"result":"OK"}`
	})
	e.localTick()
	if it.ErrorKind != FailLocal || stops != 1 {
		t.Fatalf("failure did not stop the other file: %s %d", it.Error, stops)
	}
	e.Retry(it.Hash)
	e.localTick()
	if stops != 2 {
		t.Fatal("lost the refused stop on retry")
	}
}

func TestUnknownStatusDoesNotBlockPublication(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	it.busy = false
	f := &File{Path: "other", GID: "a"}
	e.items["b"] = &Item{Hash: "b", Phase: Local, Files: []*File{f}}
	fakeAria(t, e, func(string, []json.RawMessage) string { return `{"result":[]}` })
	e.localTick()
	e.wg.Wait()
	if f.GID != "a" || it.Phase != Done {
		t.Fatal("unrelated publication blocked or download lost")
	}
}

func TestPlanChangeKeepsPendingStop(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID = "old"
	var tor debrid.Torrent
	json.Unmarshal([]byte(`{"id":"torrent","files":[{"id":"g","name":"new.mkv","size":100,"downloadPercent":100,"downloadUrl":"url"}]}`), &tor)
	e.applyTorrent(it, tor, Settings{})
	if len(it.Stopping) != 1 || it.Stopping[0] != "old" || len(e.nextFiles(1, 0)) != 0 {
		t.Fatal("replaced a plan without stopping its downloads")
	}
}

func TestNewAriaSession(t *testing.T) {
	e := fileEngine(t)
	id := "first"
	var purges, limits int
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		switch m {
		case "aria2.getSessionInfo":
			return fmt.Sprintf(`{"result":{"sessionId":%q}}`, id)
		case "aria2.tellWaiting":
			purges++
			if purges == 1 {
				return `{"error":{"code":1,"message":"busy"}}`
			}
		case "aria2.changeGlobalOption":
			limits++
		}
		return `{"result":[]}`
	})
	if e.syncAria() == nil || limits != 0 {
		t.Fatal("ignored failed purge")
	}
	for _, id = range []string{"first", "first", "second", "second"} {
		if err := e.syncAria(); err != nil {
			t.Fatal(err)
		}
	}
	if purges != 3 || limits != 2 {
		t.Fatalf("%d purges, %d limits", purges, limits)
	}
}

func TestRestoreWaitsForPurgeBeforeRemoval(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	it.LocalStartAt = time.Now()
	f.SourceID = partial
	writeFile(t, e.partPath(it, f), "keep")
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		if m == "aria2.getSessionInfo" {
			return `{"result":{"sessionId":"new"}}`
		}
		return `{"result":[]}`
	})
	if err := e.Delete(it.Hash, true); err == nil || it.Removing == nil {
		t.Fatal("did not defer removal")
	}
	checkFile(t, e.partPath(it, f), "keep")
	if err := e.syncAria(); err != nil || e.item(it.Hash) != nil {
		t.Fatal("pending removal not recovered", err)
	}
}

func TestPauseBlocksStartAndPublication(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		if m == "aria2.addUri" {
			t.Error("started after a pause")
		}
		return `{"result":"OK"}`
	})
	starts := e.nextFiles(1, 0)
	it.remoteSpeed = 123
	if err := e.SetPaused(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	e.start(starts[0], Settings{})
	writeFile(t, e.partPath(it, f), strings.Repeat("x", 100))
	e.fileComplete(it, f)
	e.localTick()
	e.wg.Wait()
	e.finalize(it)
	if v, _ := e.Item(it.Hash); v.Phase != Local || !v.Paused || v.RemoteSpeed != 0 || it.busy {
		t.Fatalf("pause ignored: %+v", v)
	}
	if err := e.SetPaused(it.Hash, false); err != nil {
		t.Fatal(err)
	}
	e.localTick()
	e.wg.Wait()
	if it.Phase != Done {
		t.Fatal("did not publish after resume")
	}
}

func TestPauseFollowsAria(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID = "a"
	state := "active"
	var pauses, resumes int
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		switch m {
		case "aria2.forcePause":
			pauses++
		case "aria2.unpause":
			resumes++
		case "system.multicall":
			return fmt.Sprintf(`{"result":[[{"status":%q,"downloadSpeed":"100"}]]}`, state)
		}
		return `{"error":{"code":1,"message":"busy"}}`
	})
	for _, pause := range []bool{true, false} {
		if err := e.SetPaused(it.Hash, pause); err != nil {
			t.Fatal(err)
		}
		e.localTick()
		if v, _ := e.Item(it.Hash); v.Paused != pause || v.Notice != "" {
			t.Fatalf("aria2 had no time to answer: %+v", v)
		}
		e.localTick()
		if v, _ := e.Item(it.Hash); v.Paused == pause || v.Notice == "" {
			t.Fatalf("refusal hidden: %+v", v)
		}
		if pause {
			state = "paused"
		} else {
			state = "active"
		}
		e.localTick()
		if v, _ := e.Item(it.Hash); v.Paused != pause || v.Notice != "" {
			t.Fatalf("stale pause: %+v", v)
		}
	}
	if pauses != 2 || resumes != 2 {
		t.Fatalf("commands not retried: %d pauses, %d resumes", pauses, resumes)
	}
}

func TestPauseDuringAdd(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	fakeAria(t, e, func(m string, args []json.RawMessage) string {
		if m != "aria2.addUri" {
			t.Errorf("unexpected command %s", m)
			return ""
		}
		var options map[string]string
		json.Unmarshal(args[2], &options)
		if options["pause"] != "true" {
			t.Error("could start before addUri returns")
		}
		if err := e.SetPaused(it.Hash, true); err != nil {
			t.Error(err)
		}
		return fmt.Sprintf(`{"result":%q}`, options["gid"])
	})
	e.localTick()
	if !it.Paused || f.GID == "" {
		t.Fatal("lost the pause or the download")
	}
}

func TestBlockedResumeReleasesSlot(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID = "a"
	var stopped bool
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		switch m {
		case "aria2.forceRemove":
			stopped = true
		case "system.multicall":
			if stopped {
				return `{"result":[[{"status":"removed"}]]}`
			}
			return `{"result":[[{"status":"paused"}]]}`
		}
		return `{"error":{"code":1,"message":"busy"}}`
	})
	for range 5 {
		e.localTick()
	}
	if !stopped || it.ErrorKind != FailLocal || !strings.Contains(it.Error, "reprise") || f.GID != "" {
		t.Fatal("blocked resume still occupies a slot")
	}
}

func TestOnePublicationAtATime(t *testing.T) {
	e := fileEngine(t)
	first := readyItem(t, e)
	first.busy = false
	other := &Item{Hash: strings.Repeat("b", 40), Name: "other", Phase: Local, Files: []*File{{Path: "other", Size: 4, Done: true}}}
	e.items[other.Hash] = other
	writeFile(t, e.partPath(other, other.Files[0]), "data")
	first.diskMu.Lock()
	e.localTick()
	e.mu.Lock()
	if !first.busy || other.busy || other.Phase != Local {
		t.Error("started two publications")
	}
	e.mu.Unlock()
	first.diskMu.Unlock()
	e.wg.Wait()
	e.localTick()
	e.wg.Wait()
	if first.Phase != Done || other.Phase != Done {
		t.Fatal("publication did not continue")
	}
}

func TestPauseBeforeRename(t *testing.T) {
	e := fileEngine(t)
	it := readyItem(t, e)
	link = func(from, to string) error {
		it.Paused = true // a pause recorded while copying
		return os.Link(from, to)
	}
	defer func() { link = os.Link }()
	e.finalize(it)
	if it.Phase != Local || it.busy || it.Stage != "" || it.Folder != "" {
		t.Fatal("published or failed during a pause")
	}
	checkFile(t, e.partPath(it, it.Files[0]), "data")
}

func TestSizeFailureDuringReplanStopsKeptDownload(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.sizeRetried, f.SourceID = true, partial
	writeFile(t, e.partPath(it, f), "short")
	e.fileComplete(it, f)
	it.Files = append(it.Files, &File{Path: "other", ID: "old", GID: "active"})
	var tor debrid.Torrent
	if err := json.Unmarshal([]byte(`{"id":"torrent","files":[{"id":"new","name":"film.mkv","size":100,"downloadPercent":100},{"id":"next","name":"other"}]}`), &tor); err != nil {
		t.Fatal(err)
	}
	e.applyTorrent(it, tor, Settings{})
	if it.ErrorKind != FailLocal || len(it.Stopping) != 1 || it.Stopping[0] != "active" {
		t.Fatal("lost the active download while rebuilding the list")
	}
}

func TestSlowPauseIsNotAFailure(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID, it.Paused = "a", true
	fakeAria(t, e, func(m string, _ []json.RawMessage) string {
		if m == "system.multicall" {
			return `{"result":[[{"status":"active"}]]}`
		}
		return `{"error":{"code":1,"message":"busy"}}`
	})
	for range 6 {
		e.localTick()
	}
	if it.Phase != Local || f.GID == "" {
		t.Fatalf("a slow pause failed the download: %s", it.Error)
	}
}

// aria2 reports nothing for a download that waits for its turn after a restart.
func TestWaitingDownloadKeepsProgress(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.GID, f.Completed, f.ariaState = "a", 60, "paused"
	if v, _ := e.Item(it.Hash); v.Paused || v.Notice != "" {
		t.Errorf("waiting for a slot is not a pause: %+v", v)
	}
	fakeAria(t, e, func(string, []json.RawMessage) string {
		return `{"result":[[{"status":"waiting","completedLength":"0"}]]}`
	})
	e.localTick()
	if f.Completed != 60 {
		t.Errorf("progress dropped to %d", f.Completed)
	}
}

func TestEmptyFile(t *testing.T) {
	for total, want := range map[int]bool{100: true, 200: false} {
		e := fileEngine(t)
		it := &Item{Hash: strings.Repeat("a", 40), Name: "Film", Phase: Local}
		e.items[it.Hash] = it
		var tor debrid.Torrent
		json.Unmarshal(fmt.Appendf(nil, `{"id":"t","totalSize":%d,"files":[
			{"id":"f","name":"film.mkv","downloadPercent":100,"size":100,"downloadUrl":"http://test/film"},
			{"id":"e","name":"empty.srt","downloadPercent":100}]}`, total), &tor)
		e.applyTorrent(it, tor, Settings{})
		for _, r := range e.nextFiles(5, 0) {
			if r.f.ID == "e" {
				e.start(r, Settings{})
			}
		}
		if f := it.Files[1]; f.Done != want || it.needsURL() == want {
			t.Errorf("total %d: %+v", total, f)
		}
	}
}
