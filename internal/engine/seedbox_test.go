package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/premiumize"
	"github.com/ItsMariusBC/Conveyarr/internal/torrent"
)

// seedboxEngine answers h's requests from an account that starts empty.
func seedboxEngine(t *testing.T, h http.HandlerFunc) *Engine {
	t.Helper()
	return accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/seedbox/list" && !r.URL.Query().Has("ids") {
			fmt.Fprint(w, `{"success":true,"value":[]}`)
			return
		}
		h(w, r)
	})
}

func accountEngine(t *testing.T, h http.HandlerFunc) *Engine {
	t.Helper()
	e := fileEngine(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	e.Config.s.RemoveRemote = true
	e.Config.s.DebridScope = "test"
	dl := debridlink.New(srv.URL, func() string { return "test" })
	eng, err := New(e.db, e.Config, []debrid.Client{dl}, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	eng.ctx = t.Context()
	return eng
}

func TestRemovalConfirmation(t *testing.T) {
	for _, reply := range []string{`{"success":false,"error":"badId"}`, `{"success":true,"value":["a"]}`} {
		e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				fmt.Fprint(w, reply)
			} else {
				if r.URL.Query().Get("ids") != "" {
					fmt.Fprint(w, `{"success":true,"value":[{"id":"a","hashString":"first"},{"id":"b","hashString":"second"}]}`)
				} else {
					fmt.Fprint(w, `{"success":true,"value":[{"id":"b"}]}`)
				}
			}
		})
		e.removals = []removal{{Account: e.boxes[0].account, Hash: "first", ID: "a"}, {Account: e.boxes[0].account, Hash: "second", ID: "b"}}
		e.runRemovals(e.boxes[0])
		if len(e.removals) != 1 || e.removals[0].ID != "b" || !e.boxes[0].nextRemoval.After(time.Now()) {
			t.Errorf("%s left %v", reply, e.removals)
		}
	}
}

func seedMagnet(letter string) string {
	return "magnet:?xt=urn:btih:" + strings.Repeat(letter, 40)
}

func TestSubmissionIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, id, hash string
		phase          Phase
		owned          bool
	}{
		{"creation", "s", "a", Remote, true},
		{"incomplete metadata", "s", "", Remote, true},
		{"wrong hash", "s", "b", Pending, false},
		{"missing id", "", "a", Pending, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"success":true,"value":{"id":%q,"hashString":%q,"status":4}}`, tc.id, strings.Repeat(tc.hash, 40))
			})
			h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
			if err != nil {
				t.Fatal(err)
			}
			it := e.item(h)
			if it.Phase != tc.phase || it.Owned != tc.owned || tc.phase == Pending && it.notice == "" {
				t.Errorf("phase=%s owned=%v notice=%s", it.Phase, it.Owned, it.notice)
			}
		})
	}
}

func TestPremiumizeDuplicate(t *testing.T) {
	for _, tc := range []struct {
		name, reply, source string
		interrupted, late   bool
		want                Phase
	}{
		{"existing ID", `{"status":"success","id":"old"}`, "", false, false, Remote},
		{"visible after create", `{"status":"error","message":"You already added this job."}`, seedMagnet("a"), false, true, Remote},
		{"unidentified", `{"status":"error","message":"You already added this job"}`, "", false, false, Failed},
		{"interrupted", `{"status":"error","message":"You already added this job."}`, "", true, false, Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/transfer/list":
					if tc.late && posts == 0 {
						fmt.Fprint(w, `{"status":"success","transfers":[]}`)
						return
					}
					fmt.Fprintf(w, `{"status":"success","transfers":[{"id":"old","status":"running","name":"Film","src":%q}]}`, tc.source)
				case "/api/transfer/create":
					posts++
					fmt.Fprint(w, tc.reply)
				default:
					t.Error("unexpected request", r.URL.Path)
				}
			}))
			defer srv.Close()
			e := fileEngine(t)
			e.Config.s.RemoveRemote = true
			e.use(premiumize.New(srv.URL).ForAccount("test"))
			e.boxes[0].account = "account"
			// A plan left from another service must not remove the user's torrent.
			h, err := e.Add(AddRequest{Magnet: seedMagnet("a") + "&dn=Film", Paused: tc.interrupted, Plan: Plan{Mode: PlanHours}})
			if tc.want == Failed && !tc.interrupted {
				if _, ok := err.(*RejectError); !ok || !strings.Contains(err.Error(), "déjà") || len(e.items) != 0 || posts != 1 {
					t.Fatal(err, posts)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			it := e.item(h)
			if tc.interrupted {
				it.Account, it.Submitting, it.Paused = "account", true, false
				e.submitTick()
			}
			if it.Phase != tc.want || it.Owned || it.Submitting || posts != 1 || removalFor(it, e.Config.Get()).ID != "" {
				t.Fatal(it.Phase, it.Owned, it.Submitting, posts, removalFor(it, e.Config.Get()))
			}
			if tc.want == Failed && (it.ErrorKind != FailSubmission || !strings.Contains(it.Error, "déjà")) || tc.want == Remote && it.RemoteID != "old" {
				t.Fatal(it)
			}
		})
	}
}

func TestRetryChangesID(t *testing.T) {
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			fmt.Fprintf(w, `{"success":true,"value":{"id":"new","hashString":%q}}`, strings.Repeat("a", 40))
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[{"id":"new"}]}`)
	})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	it := e.item(h)
	it.RemoteID, it.Owned = "old", true
	it.setFailed(FailStalled, "retry")
	e.Retry(h)
	e.submitTick()
	if it.Owned || it.RemoteID != "new" {
		t.Fatal("ownership migrated", it.RemoteID, it.Owned)
	}
}

func TestSingleRemoteReference(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			fmt.Fprint(w, `{"success":true,"value":{"id":"same"}}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[]}`)
	})
	e.Add(AddRequest{Magnet: seedMagnet("a")})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("b")})
	if it := e.item(h); it == nil || it.RemoteID != "" || it.notice == "" {
		t.Fatal("second attachment", it)
	}
}

func TestCheckQueueBeforePosting(t *testing.T) {
	start, resume := make(chan struct{}), make(chan struct{})
	calls := 0
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			calls++
			if calls == 1 {
				close(start)
				<-resume
			}
			fmt.Fprint(w, `{"success":true,"value":{"id":"s"}}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[]}`)
	})
	for _, c := range []string{"a", "b", "c"} {
		h, err := e.Add(AddRequest{Magnet: seedMagnet(c), Paused: true})
		if err != nil {
			t.Fatal(err)
		}
		e.SetPaused(h, false)
	}
	done := make(chan struct{})
	go func() { defer close(done); e.submitTick() }()
	<-start
	e.SetPaused(strings.Repeat("b", 40), true)
	e.Delete(strings.Repeat("c", 40), true)
	close(resume)
	<-done
	if calls != 1 {
		t.Errorf("%d POSTs", calls)
	}
}

func TestInterruptedSubmission(t *testing.T) {
	posts := 0
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
			panic(http.ErrAbortHandler)
		}
		fmt.Fprintf(w, `{"success":true,"value":[{"id":"s","hashString":%q,"status":4}]}`, strings.Repeat("a", 40))
	})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a")})
	restarted, err := New(e.db, e.Config, e.services, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	restarted.ctx = t.Context()
	restarted.submitTick()
	if it := restarted.item(h); posts != 1 || it.Owned || it.RemoteID != "s" {
		t.Fatal(posts, it)
	}
}

func TestRemovalInFlight(t *testing.T) {
	start, resume := make(chan struct{}), make(chan struct{})
	var posts atomic.Int32
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			close(start)
			<-resume
			fmt.Fprint(w, `{"success":true,"value":["s"]}`)
		} else if r.Method == "POST" {
			posts.Add(1)
			fmt.Fprint(w, `{"success":true,"value":{"id":"new"}}`)
		} else {
			fmt.Fprintf(w, `{"success":true,"value":[{"id":"s","hashString":%q}]}`, strings.Repeat("a", 40))
		}
	})
	e.queueRemoval(removal{ID: "s", Hash: strings.Repeat("a", 40), Account: e.boxes[0].account})
	done := make(chan struct{})
	go func() { defer close(done); e.runRemovals(e.boxes[0]) }()
	<-start
	added := make(chan error)
	go func() { _, err := e.Add(AddRequest{Magnet: seedMagnet("a")}); added <- err }()
	time.Sleep(100 * time.Millisecond)
	if posts.Load() != 0 {
		t.Error("adopted during deletion")
	}
	close(resume)
	<-done
	if err := <-added; err != nil {
		t.Fatal(err)
	}
	if it := e.item(strings.Repeat("a", 40)); it.RemoteID != "new" || !it.Owned {
		t.Fatal(it)
	}
}

func TestAccountChange(t *testing.T) {
	start, resume := make(chan struct{}), make(chan struct{})
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			t.Error("wrong account")
			return
		}
		if r.URL.Path == "/seedbox/activity" {
			close(start)
			<-resume
			fmt.Fprint(w, `{"success":true,"value":{"s":{"status":8,"downloadPercent":100,"files":[100]}}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer other" {
			t.Error("wrong key")
		}
		fmt.Fprintf(w, `{"success":true,"value":{"id":"s","hashString":%q,"status":4}}`, strings.Repeat("a", 40))
	})
	e.Config.s.DebridAccount = "one"
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	it := e.item(h)
	it.Paused, it.Phase, it.Owned, it.RemoteID, it.Account = false, Remote, true, "s", e.boxes[0].account
	it.Files = []*File{{ID: "f", Path: "film", Size: 50, Percent: 0, url: "stale", Completed: 10}}
	e.queueRemoval(removal{ID: "previous", Account: e.boxes[0].account, Hash: "old", After: time.Now().Add(time.Hour)})
	if err := e.SetDebrid(t.Context(), "debridlink", "replacement", "one", false); err != nil || !it.Owned || it.RemoteID != "s" {
		t.Fatal("same account", err, it)
	}
	done := make(chan struct{})
	go func() { defer close(done); e.remoteTick(e.boxes[0]) }()
	<-start
	if err := e.SetDebrid(t.Context(), "debridlink", "other", "two", false); err != nil {
		t.Error(err)
	}
	if it.Phase != Pending || it.RemoteID != "" || it.Owned || it.Files[0].url != "" || it.Files[0].Completed != 10 {
		t.Error("bad reset", it)
	}
	e.submitTick()
	close(resume)
	<-done
	if it.Phase != Remote || it.RemotePercent != 0 || !it.Owned {
		t.Error("old poll reused", it)
	}
	for i := range e.removals {
		e.removals[i].After = time.Time{}
	}
	e.runRemovals(e.boxes[0])
}

func TestOldSubmissionAfterSwitch(t *testing.T) {
	start, resume := make(chan struct{}), make(chan struct{})
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		id := "new"
		if r.Header.Get("Authorization") == "Bearer test" {
			close(start)
			<-resume
			id = "old"
		}
		fmt.Fprintf(w, `{"success":true,"value":{"id":%q,"status":4}}`, id)
	})
	e.Config.s.DebridAccount = "one"
	done := make(chan struct{})
	go func() { defer close(done); e.Add(AddRequest{Magnet: seedMagnet("a")}) }()
	<-start
	if err := e.SetDebrid(t.Context(), "debridlink", "other", "two", false); err != nil {
		t.Error(err)
	}
	e.submitTick()
	close(resume)
	<-done
	if it := e.item(strings.Repeat("a", 40)); it.RemoteID != "new" || !it.Owned {
		t.Error("old submission reused", it)
	}
}

func TestOnlyRemoveConfirmedCreation(t *testing.T) {
	deleted := 0
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		row := fmt.Sprintf(`{"id":"s","hashString":%q,"status":4}`, strings.Repeat("a", 40))
		switch r.Method {
		case "POST":
			fmt.Fprintf(w, `{"success":true,"value":%s}`, row)
		case "DELETE":
			if r.URL.Path != "/seedbox/s/remove" {
				t.Error(r.URL)
			}
			deleted++
			fmt.Fprint(w, `{"success":true,"value":["s"]}`)
		default:
			fmt.Fprintf(w, `{"success":true,"value":[%s]}`, row)
		}
	})
	e.db.PutMeta("removals", []string{"legacy"})
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(h, true); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, e.services, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	restart.ctx = t.Context()
	restart.runRemovals(restart.boxes[0])
	if deleted != 1 || len(restart.removals) != 1 || restart.removals[0].ID != "legacy" {
		t.Fatal(deleted, restart.removals)
	}
}

func TestPrioritiesDuringSubmit(t *testing.T) {
	e := fileEngine(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.ctx = ctx
	for i := range 50 {
		h := fmt.Sprintf("%040x", i)
		e.items[h] = &Item{Hash: h, Phase: Pending, Priority: int64(i)}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			e.submitTick()
		}
	}()
	a, b := strings.Repeat("0", 40), fmt.Sprintf("%040x", 1)
	if err := e.SetPriority(a, false); err != nil {
		t.Fatal(err)
	}
	if err := e.SetPriority(b, false); err != nil {
		t.Fatal(err)
	}
	<-done
	if e.item(b).Priority <= e.item(a).Priority {
		t.Fatal("priority collision")
	}
}

func TestOnlySuccessfulPollsCountAsIdle(t *testing.T) {
	reply := `{"success":false,"error":"badToken"}`
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, reply) })
	e.Config.s.StallMinutes = 1
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	it := e.item(h)
	it.Paused, it.Phase, it.Account, it.RemoteID = false, Remote, e.boxes[0].account, "s"
	it.Files = []*File{{ID: "f", Path: "film"}}
	it.advancedAt = time.Now().Add(-65 * time.Minute)
	poll := func() { e.RetryAll(); e.remoteTick(e.boxes[0]) }
	for _, body := range []string{reply, `{"success":false,"error":"maxTransfer"}`, `{"success":true,"value":[]}`, `{"success":true,"value":{"s":{"status":4,"downloadPercent":0,"files":[0]}}}`} {
		reply = body
		poll()
		if it.Phase != Remote || e.view(it).Stalled {
			t.Fatalf("abandoned after %s", body)
		}
	}
	it.observedAt = time.Now().Add(-61 * time.Second)
	poll()
	if it.ErrorKind != FailStalled {
		t.Fatal("did not count confirmed inactivity", it)
	}
}

func TestIdleClockSkipsServiceInterruptions(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Phase: Remote, Hash: strings.Repeat("a", 40), Account: e.boxes[0].account, RemoteID: "s"}
	e.items[it.Hash] = it
	for _, status := range []int{debrid.StatusQueued, debrid.StatusVerifying, debrid.StatusPaused, debrid.StatusDownloading} {
		it.maint = status == debrid.StatusDownloading
		e.applyProgress(it, status, 0, 0, 0)
		it.observedAt = time.Now().Add(-time.Minute)
		e.applyProgress(it, status, 0, 0, 0)
		if it.Idle != 0 {
			t.Fatal("provider wait counted as missing sources", status)
		}
	}
	it.maint = false
	e.applyProgress(it, 4, 0, 0, 0)
	it.advancedAt = time.Now().Add(-time.Hour)
	it.observedAt = time.Now().Add(-45 * time.Second)
	e.applyProgress(it, 4, 0, 0, 0)
	if it.Idle < 45*time.Second {
		t.Fatal(it.Idle)
	}
	e.applyProgress(it, 4, 1, 0, 0)
	if it.Idle != 0 {
		t.Fatal("progress did not restart clock")
	}
}

func TestRestartKeepsIdleButNotOfflineTime(t *testing.T) {
	e := fileEngine(t)
	h := strings.Repeat("a", 40)
	it := &Item{Phase: Remote, Hash: h, Account: e.boxes[0].account, RemoteID: "s", Resubmits: 2, Idle: 30 * time.Second, observedAt: time.Now().Add(-time.Hour)}
	if err := e.db.PutItem(h, it); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	got := restart.item(h)
	restart.applyProgress(got, 4, 0, 0, 0)
	if got.Idle != 30*time.Second || got.Resubmits != 2 {
		t.Fatal(got)
	}
}

func TestFullTorrentStartsRetention(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Phase: Remote, Private: true}
	var tor debrid.Torrent
	if err := json.Unmarshal([]byte(`{"id":"s","status":4,"downloadPercent":30,"files":[{"id":"f","name":"film.mkv","downloadPercent":100},{"id":"t","name":"note.txt","downloadPercent":0}]}`), &tor); err != nil {
		t.Fatal(err)
	}
	e.applyTorrent(it, tor, defaults())
	if it.Phase != Local || !it.RemoteDoneAt.IsZero() {
		t.Fatal("retained files started the clock", it)
	}
	e.applyProgress(it, 8, 100, 0, 0)
	if it.RemoteDoneAt.IsZero() {
		t.Fatal("completion missed during local download")
	}
}

func TestPrivateMagnetAndLaterDeadlines(t *testing.T) {
	file := []byte("d4:infod6:lengthi12e4:name8:film.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee")
	meta, err := torrent.ParseFile(file)
	if err != nil {
		t.Fatal(err)
	}
	posts := 0
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("early removal", r.URL)
			return
		}
		posts++
		fmt.Fprintf(w, `{"success":true,"value":{"id":"s","hashString":%q,"status":8,"downloadPercent":100}}`, meta.Hash)
	})
	e.Config.s.SeedPrivateHours = 72
	magnet := "magnet:?xt=urn:btih:" + meta.Hash
	h, err := e.Add(AddRequest{Magnet: magnet})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(AddRequest{File: file, SeedMinutes: 7220}); err != nil {
		t.Fatal(err)
	}
	if !e.item(h).Private {
		t.Fatal("duplicate did not mark private")
	}
	if err := e.Delete(h, true); err != nil {
		t.Fatal(err)
	}
	want := e.removals[0].After
	if time.Until(want) < 7219*time.Minute {
		t.Fatal("lost requested duration", want)
	}
	e.Config.s.SeedPrivateHours = 0
	if _, err := e.Add(AddRequest{Magnet: magnet}); err != nil {
		t.Fatal(err)
	}
	if !e.item(h).Private || !e.item(h).Owned || len(e.removals) > 0 {
		t.Fatal("did not readopt", e.item(h), e.removals)
	}
	if err := e.Delete(h, true); err != nil {
		t.Fatal(err)
	}
	if e.removals[0].After.Before(want) {
		t.Fatal("shortened deadline")
	}
	e.Config.s.SeedPrivateHours = 144
	e.runRemovals(e.boxes[0])
	if time.Until(e.removals[0].After) < 143*time.Hour {
		t.Fatal("longer setting ignored")
	}
}

func TestCheckCompletionAtRemoval(t *testing.T) {
	for _, finished := range []bool{false, true} {
		calls := 0
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				calls++
				fmt.Fprint(w, `{"success":true,"value":["s"]}`)
				return
			}
			status, pct := 4, 30
			if finished {
				status, pct = 100, 100
			}
			fmt.Fprintf(w, `{"success":true,"value":[{"id":"s","hashString":"a","status":%d,"downloadPercent":%d}]}`, status, pct)
		})
		e.Config.s.SeedPrivateHours = 72
		e.queueRemoval(removalFor(&Item{Account: e.boxes[0].account, Hash: "a", RemoteID: "s", Owned: true, Private: true}, e.Config.Get()))
		e.Config.s.RemoveRemote = false
		e.runRemovals(e.boxes[0])
		if calls != 0 {
			t.Fatal("disabled deletion")
		}
		e.Config.s.RemoveRemote = true
		e.runRemovals(e.boxes[0])
		if finished && (calls != 0 || len(e.removals) != 1 || time.Until(e.removals[0].After) < 71*time.Hour) || !finished && (calls != 1 || len(e.removals) != 0) {
			t.Fatal(finished, calls, e.removals)
		}
	}
}

func TestObserveEndAfterLocalCompletion(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":{"s":{"status":8,"downloadPercent":100}}}`)
	})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	it := e.item(h)
	it.Paused, it.Phase, it.Owned, it.Private, it.Account, it.RemoteID = false, Done, true, true, e.boxes[0].account, "s"
	e.remoteTick(e.boxes[0])
	if it.Phase != Done || it.RemoteDoneAt.IsZero() {
		t.Fatal(it)
	}
}

func TestRefusalSurvivesRestart(t *testing.T) {
	for _, tc := range []struct {
		code                  string
		deferred, cached, bad bool
	}{
		{"infringingFile", false, false, true},
		{"badTorrentFile", true, false, true},
		{"notAddTorrent", true, true, false},
		{"notAddTorrent", false, false, false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			posts := 0
			e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
				posts++
				fmt.Fprintf(w, `{"success":false,"error":%q}`, tc.code)
			})
			e.Config.s.CachedOnly = tc.cached
			req := AddRequest{Magnet: seedMagnet("a"), Automatic: true, Paused: tc.deferred}
			h, err := e.Add(req)
			if tc.deferred {
				e.SetPaused(h, false)
				e.submitTick()
				if it := e.item(h); it.Phase != Failed || badRelease(it.ErrorKind) != tc.bad || !strings.Contains(it.Error, tc.code) {
					t.Error(it)
				}
			} else if err == nil {
				t.Error("expected refusal")
			}
			dl := debridlink.New(e.services[0].Endpoint(), func() string { return "test" })
			restart, err := New(e.db, e.Config, []debrid.Client{dl}, nil, e.root)
			if err != nil {
				t.Fatal(err)
			}
			restart.ctx = t.Context()
			req.Paused = false
			if _, err := restart.Add(req); err == nil || posts != 1 {
				t.Error("repeated refusal", err, posts)
			}
			req.Automatic = false
			restart.Add(req)
			restart.submitTick()
			if posts != 2 {
				t.Error("manual attempt", posts)
			}
		})
	}
}

func TestRateLimitSurvivesRestart(t *testing.T) {
	calls := 0
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "limited", http.StatusTooManyRequests)
	})
	e.Add(AddRequest{Magnet: seedMagnet("a")})
	dl := debridlink.New(e.services[0].Endpoint(), func() string { return "test" })
	restart, err := New(e.db, e.Config, []debrid.Client{dl}, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	restart.ctx = t.Context()
	restart.Add(AddRequest{Magnet: seedMagnet("b")})
	if calls != 1 {
		t.Fatal("ignored limit", calls)
	}
}

func TestAccountQuota(t *testing.T) {
	for _, code := range []string{"maxTransfer", "maxTorrent"} {
		calls := 0
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			fmt.Fprintf(w, `{"success":false,"error":%q}`, code)
		})
		e.Add(AddRequest{Magnet: seedMagnet("a")})
		h, _ := e.Add(AddRequest{Magnet: seedMagnet("b")})
		e.boxes[0].note(nil)
		if calls != 1 || !strings.Contains(e.item(h).notice, code) || !strings.Contains(e.boxes[0].err, code) {
			t.Error("missed quota", calls, e.item(h).notice, e.boxes[0].err)
		}
		e.Config.s.CachedOnly = true
		e.Add(AddRequest{Magnet: seedMagnet("c")})
		if calls != 2 {
			t.Error("bare hash blocked", calls)
		}
	}
}

func TestClientErrorIsNotARefusal(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{{400, "badArguments"}, {503, "badTorrentFile"}} {
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprintf(w, `{"success":false,"error":%q}`, tc.code)
		})
		h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
		if err != nil || e.item(h).Phase != Pending || len(e.boxes[0].rejected) > 0 {
			t.Error("blamed torrent", err)
		}
	}
}

func TestChangedRemoteIsPreserved(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			t.Error("wrong hash removed")
		}
		fmt.Fprint(w, `{"success":true,"value":[{"id":"s","hashString":"other"}]}`)
	})
	e.queueRemoval(removal{ID: "s", Account: e.boxes[0].account, Hash: "mine"})
	e.runRemovals(e.boxes[0])
	if len(e.removals) != 1 || e.boxes[0].nextRemoval.IsZero() {
		t.Fatal("missing confirmation discarded")
	}
}

func TestOldRemovalCannotAcknowledgeNewDeadline(t *testing.T) {
	start, resume := make(chan struct{}), make(chan struct{})
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			close(start)
			<-resume
			fmt.Fprint(w, `{"success":true,"value":["s"]}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[{"id":"s","hashString":"a"}]}`)
	})
	r := removal{ID: "s", Account: e.boxes[0].account, Hash: "a"}
	e.queueRemoval(r)
	done := make(chan struct{})
	go func() { defer close(done); e.runRemovals(e.boxes[0]) }()
	<-start
	e.mu.Lock()
	r.After = time.Now().Add(72 * time.Hour)
	e.queueRemoval(r)
	e.mu.Unlock()
	close(resume)
	<-done
	if len(e.removals) != 1 || e.removals[0].After != r.After {
		t.Fatal(e.removals)
	}
}

func TestFailedInventoryDoesNotRepeatInterruptedAdd(t *testing.T) {
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			t.Error("added despite pending lookup")
		}
		fmt.Fprint(w, `{"success":false,"error":"badToken"}`)
	})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	it := e.item(h)
	it.Paused, it.Submitting = false, true
	e.submitTick()
	if !it.Submitting || it.Phase != Pending {
		t.Fatal("forgot interrupted POST")
	}
}

func TestSwitchDuringPublication(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected API call") })
	e.Config.s.DebridAccount = "one"
	it := readyItem(t, e)
	it.Account, it.RemoteID, it.Owned = e.boxes[0].account, "s", true
	if err := e.SetDebrid(t.Context(), "debridlink", "replacement", "two", false); err != nil {
		t.Fatal(err)
	}
	e.finalize(it)
	if it.Phase != Done || it.RemoteID != "" || it.Owned {
		t.Fatal(it.Phase, it.RemoteID, it.Owned)
	}
}

func TestQuotaRecoveryStartsOneAtATime(t *testing.T) {
	posts := 0
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		posts++
		fmt.Fprintf(w, `{"success":true,"value":{"id":"s%d","status":4}}`, posts)
	})
	e.boxes[0].quota.Until = time.Now().Add(-time.Minute)
	for _, c := range []string{"a", "b", "c"} {
		h, err := e.Add(AddRequest{Magnet: seedMagnet(c), Paused: true})
		if err != nil {
			t.Fatal(err)
		}
		e.SetPaused(h, false)
	}
	for i := 1; i <= 3; i++ {
		e.submitTick()
		if posts != i {
			t.Error("burst of submissions", posts)
		}
	}
}

func TestManualRetryClearsRefusal(t *testing.T) {
	refuse := true
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if refuse {
			fmt.Fprint(w, `{"success":false,"error":"notAddTorrent"}`)
		} else {
			fmt.Fprint(w, `{"success":true,"value":{"id":"s","status":4}}`)
		}
	})
	req := AddRequest{Magnet: seedMagnet("a"), Automatic: true, Paused: true}
	h, _ := e.Add(req)
	e.SetPaused(h, false)
	e.submitTick()
	refuse = false
	if err := e.Retry(h); err != nil {
		t.Fatal(err)
	}
	e.submitTick()
	if _, err := e.Add(req); err != nil {
		t.Fatal("obsolete refusal", err)
	}
}

func TestRetryCannotInheritAnotherAccount(t *testing.T) {
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		row := fmt.Sprintf(`{"id":"s","hashString":%q,"status":4}`, strings.Repeat("a", 40))
		if r.Method == "GET" {
			row = "[" + row + "]"
		}
		fmt.Fprintf(w, `{"success":true,"value":%s}`, row)
	})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	it := e.item(h)
	it.Paused, it.Account, it.Owned, it.RemoteID = false, "old", true, "s"
	e.submitTick()
	if it.Owned {
		t.Fatal("inherited another account's ownership")
	}
}

// box is an account shared with the user. Like the real service, it answers 200
// whether it creates the torrent or already has it.
type box struct {
	mu     sync.Mutex
	rows   []string // info hashes; the ID is "id-" and the hash
	broken bool
	bare   bool // metadata still missing: no info hash yet
}

func (b *box) add(hash string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !slices.Contains(b.rows, hash) {
		b.rows = append(b.rows, hash)
	}
}

func (b *box) row(hash string) string {
	shown := hash
	if b.bare {
		shown = ""
	}
	return fmt.Sprintf(`{"id":"id-%s","hashString":%q,"status":4}`, hash, shown)
}

func (b *box) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var body struct{ URL string }
		json.NewDecoder(r.Body).Decode(&body)
		_, hash, _ := strings.Cut(body.URL, "btih:")
		b.add(hash)
		fmt.Fprintf(w, `{"success":true,"value":%s}`, b.row(hash))
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.Method == "DELETE" {
		id := strings.Split(r.URL.Path, "/")[2]
		b.rows = slices.DeleteFunc(b.rows, func(h string) bool { return "id-"+h == id })
		fmt.Fprintf(w, `{"success":true,"value":[%q]}`, id)
		return
	}
	if b.broken {
		w.WriteHeader(503)
		return
	}
	var out []string
	for _, h := range b.rows {
		out = append(out, b.row(h))
	}
	fmt.Fprintf(w, `{"success":true,"value":[%s]}`, strings.Join(out, ","))
}

func TestOnlyOwnTorrentsAreRemoved(t *testing.T) {
	mine, theirs := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for name, tc := range map[string]struct {
		setup func(*box)
		kept  bool
	}{
		"created by Conveyarr":           {func(*box) {}, false},
		"added by the user in between":   {func(b *box) { b.add(theirs) }, true},
		"same, with missing metadata":    {func(b *box) { b.bare = true; b.add(theirs) }, true},
		"inventory unavailable":          {func(b *box) { b.broken = true }, true},
		"created, with missing metadata": {func(b *box) { b.bare = true }, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := &box{}
			e := accountEngine(t, b.ServeHTTP)
			if _, err := e.Add(AddRequest{Magnet: seedMagnet("a")}); err != nil || !e.item(mine).Owned {
				t.Fatal("first torrent", err)
			}
			tc.setup(b)
			if _, err := e.Add(AddRequest{Magnet: seedMagnet("b")}); err != nil || e.item(theirs).Phase != Remote {
				t.Fatal("second torrent", err)
			}
			if err := e.Delete(theirs, true); err != nil {
				t.Fatal(err)
			}
			b.broken, b.bare = false, false
			e.runRemovals(e.boxes[0])
			if slices.Contains(b.rows, theirs) != tc.kept || !slices.Contains(b.rows, mine) {
				t.Errorf("left on the account: %v", b.rows)
			}
		})
	}
}

func TestSimultaneousAddsAreBothAnswered(t *testing.T) {
	var posts atomic.Int32
	first := make(chan struct{})
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if posts.Add(1) == 1 {
			close(first)
			time.Sleep(200 * time.Millisecond)
		}
		fmt.Fprint(w, `{"success":false,"error":"notAddTorrent"}`)
	})
	e.Config.s.CachedOnly = true
	done := make(chan error)
	go func() { _, err := e.Add(AddRequest{Magnet: seedMagnet("a"), Automatic: true}); done <- err }()
	<-first
	_, second := e.Add(AddRequest{Magnet: seedMagnet("b"), Automatic: true})
	if err := <-done; err == nil || second == nil {
		t.Errorf("refusals not reported to the application: %v, %v", err, second)
	}
}

func TestSeasonStartsBeforeRemoteEnd(t *testing.T) {
	s := &fakedebrid.Server{Dir: t.TempDir()}
	writeFile(t, filepath.Join(s.Dir, "PARTIAL", "E01.mkv"), "data")
	writeFile(t, filepath.Join(s.Dir, "PARTIAL", "E02.mkv"), "more")
	e := accountEngine(t, s.ServeHTTP)
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a") + "&dn=PARTIAL"})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(h)
	starts := e.nextFiles(2, 0)
	if len(starts) != 1 || starts[0].f.Path != "E01.mkv" {
		t.Fatal("first episode did not start")
	}
	f := starts[0].f
	writeFile(t, e.partPath(it, f), "data")
	e.fileComplete(it, f)
	if !f.Done || it.Phase != Remote {
		t.Fatal("published an incomplete season", it.Phase)
	}
	e.RetryAll()
	e.remoteTick(e.boxes[0])
	if starts := e.nextFiles(2, 0); it.Phase != Local || len(starts) != 1 || starts[0].f.Path != "E02.mkv" || !it.Files[0].Done {
		t.Fatal("did not finish the season from the second episode", it)
	}
}

func TestConfirmInventory(t *testing.T) {
	for _, name := range []string{"E01.mkv", "note.txt"} {
		t.Run(name, func(t *testing.T) {
			row := fmt.Sprintf(`{"id":"s","totalSize":8,"status":100,"downloadPercent":100,"files":[{"id":"a","name":%q,"size":4,"downloadPercent":100,"downloadUrl":"a"}]}`, name)
			e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					fmt.Fprintf(w, `{"success":true,"value":%s}`, row)
				} else {
					fmt.Fprintf(w, `{"success":true,"value":[%s]}`, row)
				}
			})
			e.Config.s.IgnoreExt = []string{"txt"}
			h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
			if err != nil {
				t.Fatal(err)
			}
			it := e.item(h)
			for range 2 {
				if it.Phase != Remote {
					t.Fatalf("premature decision: %s", it.Phase)
				}
				e.RetryAll()
				e.remoteTick(e.boxes[0])
			}
			if name == "E01.mkv" && it.Phase != Local || name == "note.txt" && it.Phase != Failed {
				t.Fatal("stable inventory ignored", it.Phase)
			}
		})
	}
}

func TestRemoteFileRechecked(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.Completed, f.url = 40, ""
	for _, status := range []int{2, 8, 100} {
		var tor debrid.Torrent
		body := fmt.Appendf(nil, `{"id":"torrent","totalSize":100,"status":%d,"downloadPercent":100,"files":[{"id":"f","name":"film.mkv","size":100,"downloadPercent":56,"downloadUrl":"early"}]}`, status)
		if err := json.Unmarshal(body, &tor); err != nil {
			t.Fatal(err)
		}
		e.applyTorrent(it, tor, Settings{})
		if it.Phase != Remote || f.Percent != 56 || f.Completed != 40 || len(e.nextFiles(1, 0)) > 0 {
			t.Errorf("status %d: %s %+v", status, it.Phase, f)
		}
	}
	e.applyTorrent(it, details(t, 100, "ready"), Settings{})
	if it.Phase != Local || len(e.nextFiles(1, 0)) != 1 || f.Completed != 40 {
		t.Fatal("did not resume", it.Phase, f)
	}
}

func TestAmbiguousFileOrder(t *testing.T) {
	for _, index := range []string{"", `"i":1,`, `"i":2,`} {
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/seedbox/activity" {
				fmt.Fprint(w, `{"success":true,"value":{"s":{"status":4,"downloadPercent":51,"files":[100,2]}}}`)
				return
			}
			fmt.Fprint(w, `{"success":true,"value":[{"id":"s","totalSize":2,"status":4,"files":[
				{"id":"a","i":1,"name":"A","size":1,"downloadPercent":2,"downloadUrl":"a"},
				{"id":"b","i":0,"name":"B","size":1,"downloadPercent":100,"downloadUrl":"b"}]}]}`)
		})
		it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account}
		e.items[it.Hash] = it
		var tor debrid.Torrent
		body := fmt.Appendf(nil, `{"id":"s","status":4,"totalSize":2,"files":[
			{"id":"a",%s"name":"A","size":1,"downloadUrl":"a"},{"id":"b","i":1,"name":"B","size":1,"downloadUrl":"b"}]}`, index)
		if err := json.Unmarshal(body, &tor); err != nil {
			t.Fatal(err)
		}
		e.applyTorrent(it, tor, Settings{})
		e.remoteTick(e.boxes[0])
		if starts := e.nextFiles(2, 0); len(starts) != 1 || starts[0].f.ID != "b" {
			t.Errorf("index %q: wrong episode", index)
		}
	}
}

func TestRemoteProblemClears(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":[{"id":"s","status":4,"totalSize":1,"files":[{"id":"f","i":0,"name":"A","size":1,"downloadPercent":30}]}]}`)
	})
	it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account}
	e.items[it.Hash] = it
	var tor debrid.Torrent
	if err := json.Unmarshal([]byte(`{"id":"s","status":4,"error":5,"errorString":"tracker indisponible","totalSize":1,"files":[{"id":"f","i":0,"name":"A","size":1}]}`), &tor); err != nil {
		t.Fatal(err)
	}
	e.applyTorrent(it, tor, Settings{})
	if !strings.Contains(it.notice, "tracker indisponible") || !it.observedAt.IsZero() {
		t.Error("provider error not reported", it.notice)
	}
	e.remoteTick(e.boxes[0])
	if it.notice != "" || it.maint || it.Files[0].Percent != 30 {
		t.Error("provider error not cleared", it)
	}
	e.applyProgress(it, debrid.StatusPaused, 30, 0, 0)
	if !strings.Contains(it.notice, "pause") || !it.observedAt.IsZero() {
		t.Error("remote pause not reported", it.notice)
	}
	e.applyProgress(it, debrid.StatusDownloading, 30, 0, 0)
	if it.notice != "" {
		t.Error("stale pause", it.notice)
	}
}

func TestReplanUsesCurrentFilters(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Phase: Remote, Files: []*File{
		{ID: "old1", Path: "A.mkv", Size: 10, Done: true},
		{ID: "old2", Path: "B.mkv", Size: 10, GID: "active", Completed: 5},
		{ID: "old3", Path: "C.mp4", Size: 10, Skip: true, retries: 4, next: time.Now().Add(time.Hour)},
	}}
	var tor debrid.Torrent
	if err := json.Unmarshal([]byte(`{"id":"s","totalSize":30,"files":[
		{"id":"1","name":"A.mkv","size":10},{"id":"2","name":"B.mkv","size":10},
		{"id":"3","name":"C.mp4","size":10,"downloadPercent":100,"downloadUrl":"c"}]}`), &tor); err != nil {
		t.Fatal(err)
	}
	e.applyTorrent(it, tor, Settings{IgnoreExt: []string{"mkv"}})
	a, b, c := it.Files[0], it.Files[1], it.Files[2]
	if a.Skip || !a.Done || !b.Skip || b.Completed != 5 || !slices.Contains(it.Stopping, "active") || !c.ready() || !c.next.IsZero() || c.retries != 0 {
		t.Fatal(a, b, c, it.Stopping)
	}
}

func TestRetryFilteredTorrent(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":{"id":"s","status":8,"totalSize":10,"files":[{"id":"a","name":"E01.MKV","size":10,"downloadPercent":100,"downloadUrl":"a"}]}}`)
	})
	e.Config.s.IgnoreExt = []string{"mkv", "exe"}
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(h)
	if it.Phase != Failed || badRelease(it.ErrorKind) || !strings.Contains(it.Error, "mkv") || strings.Contains(it.Error, "exe") {
		t.Errorf("blamed the release or wrong extension: %s (%s)", it.Error, it.ErrorKind)
	}
	e.Config.s.IgnoreExt = nil
	if err := e.Retry(h); err != nil {
		t.Fatal(err)
	}
	e.submitTick()
	if it.Phase != Local || len(e.nextFiles(1, 0)) != 1 {
		t.Fatal("filter still applied", it)
	}
}

func TestLostClearsRemoteProgress(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.Completed, f.next, f.retries = 30, time.Now(), 2
	it.Cached, it.RemotePercent, it.remoteSpeed, it.peers = true, 100, 10, 2
	it.noURLSince, it.RemoteDoneAt = time.Now(), time.Now()
	e.lost(it)
	e.applyTorrent(it, debrid.Torrent{ID: "new"}, Settings{})
	if it.Resubmits != 1 || it.Cached || it.RemotePercent != 0 || it.remoteSpeed != 0 || it.peers != 0 || !it.RemoteDoneAt.IsZero() || !it.noURLSince.IsZero() || f.ready() || f.url != "" || !f.next.IsZero() || f.retries != 0 || f.Completed != 30 {
		t.Fatalf("stale state: %+v %+v", it, f)
	}
	it.Phase, f.url, f.Percent = Remote, "old", 100
	if err := e.Retry(it.Hash); err != nil || !it.needsURL() {
		t.Fatal("retry kept the link", err)
	}
}

func TestAddKeepsPollDeadline(t *testing.T) {
	var calls atomic.Int32
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			fmt.Fprintf(w, `{"success":true,"value":{"id":"s%d","status":4,"totalSize":1,"files":[{"id":"f","i":0,"size":1}]}}`, calls.Load())
			return
		}
		calls.Add(1)
		w.WriteHeader(503)
	})
	e.items["a"] = &Item{Hash: "a", Phase: Remote, Account: e.boxes[0].account, RemoteID: "a", Files: []*File{{ID: "f"}}}
	e.boxes[0].activity.next = time.Now().Add(-time.Second)
	if _, err := e.Add(AddRequest{Magnet: seedMagnet("b")}); err != nil {
		t.Fatal(err)
	}
	e.remoteTick(e.boxes[0])
	if calls.Load() != 1 {
		t.Fatal("an addition delayed a due poll")
	}
	backoff := e.boxes[0].activity.next
	if _, err := e.Add(AddRequest{Magnet: seedMagnet("c")}); err != nil {
		t.Fatal(err)
	}
	if e.boxes[0].activity.next.Before(backoff) {
		t.Fatal("an addition shortened the backoff")
	}
}

func TestIndependentPolls(t *testing.T) {
	for _, broken := range []string{"activity", "list"} {
		t.Run(broken, func(t *testing.T) {
			e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/seedbox/"+broken {
					w.WriteHeader(503)
				} else if r.URL.Path == "/seedbox/list" {
					fmt.Fprint(w, `{"success":true,"value":[{"id":"b","totalSize":1,"files":[{"id":"g","name":"video","size":1,"downloadPercent":100,"downloadUrl":"url"}]}]}`)
				} else {
					fmt.Fprint(w, `{"success":true,"value":{"a":{"status":4,"downloadPercent":25,"files":[25]}}}`)
				}
			})
			a := &Item{Hash: "a", Phase: Remote, Account: e.boxes[0].account, RemoteID: "a", AddedAt: time.Now(), Files: []*File{{ID: "f"}}}
			b := &Item{Hash: "b", Phase: Local, Account: e.boxes[0].account, RemoteID: "b", Files: []*File{{ID: "g", Path: "video", Percent: 100}}}
			e.items["a"], e.items["b"] = a, b
			e.remoteTick(e.boxes[0])
			if broken == "activity" && b.Files[0].url != "url" || broken == "list" && (a.RemotePercent != 25 || time.Until(e.boxes[0].activity.next) > 10*time.Second) {
				t.Fatal("unrelated poll affected", a.RemotePercent, b.Files[0].url, e.boxes[0].activity.next)
			}
		})
	}
}

func TestPollKeepsSuccessfulPages(t *testing.T) {
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "0" {
			fmt.Fprint(w, `{"success":true,"value":{"a":{"status":4,"downloadPercent":23,"files":[23]}},"pagination":{"next":1}}`)
		} else {
			w.WriteHeader(503)
		}
	})
	for _, id := range []string{"a", "b"} {
		e.items[id] = &Item{Hash: id, Phase: Remote, Account: e.boxes[0].account, RemoteID: id, Files: []*File{{ID: "f"}}}
	}
	e.remoteTick(e.boxes[0])
	if e.items["a"].RemotePercent != 23 || e.items["b"].missing != 0 {
		t.Fatal("lost the first page or counted a failed page as an absence")
	}
}

func TestOnlyConfirmedLossResubmits(t *testing.T) {
	var gone atomic.Bool
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("ids") {
			fmt.Fprint(w, `{"success":true,"value":[]}`)
		} else if r.URL.Query().Get("page") == "0" {
			fmt.Fprint(w, `{"success":true,"value":[],"pagination":{"next":1}}`)
		} else if gone.Load() {
			fmt.Fprint(w, `{"success":true,"value":[],"pagination":{"next":-1}}`)
		} else {
			fmt.Fprint(w, `{"success":true,"value":[{"id":"s"}],"pagination":{"next":-1}}`)
		}
	})
	it := &Item{Hash: "s", Phase: Remote, Account: e.boxes[0].account, RemoteID: "s", Owned: true, Files: []*File{{ID: "f"}}}
	e.items["s"] = it
	poll := func() {
		for range 3 {
			e.RetryAll()
			e.remoteTick(e.boxes[0])
		}
	}
	poll()
	if it.Phase != Remote || !it.Owned || it.Resubmits != 0 {
		t.Fatal("resubmitted a torrent still on the account", it)
	}
	gone.Store(true)
	poll()
	if it.Phase != Pending || it.Resubmits != 1 || it.Owned {
		t.Fatal("did not resubmit a missing torrent", it)
	}
}

func TestBadIDChecksOnlyAffectedGroup(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/seedbox/activity" {
			fmt.Fprint(w, `{"success":false,"error":"badId"}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[{"id":"b","totalSize":1,"files":[{"id":"g","name":"video","size":1,"downloadPercent":100,"downloadUrl":"url"}]}]}`)
	})
	e.items["a"] = &Item{Hash: "a", Phase: Remote, Account: e.boxes[0].account, RemoteID: "a", Files: []*File{{ID: "f"}}}
	b := &Item{Hash: "b", Phase: Local, Account: e.boxes[0].account, RemoteID: "b", Files: []*File{{ID: "g", Path: "video", Percent: 100}}}
	e.items["b"] = b
	e.remoteTick(e.boxes[0])
	if e.items["a"].Phase != Pending || b.Phase != Local || b.Files[0].url != "url" {
		t.Fatal("account check invalidated an unrelated transfer", e.items["a"].Phase, b.Phase)
	}
}

func TestChangingInventory(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account}
	e.items[it.Hash] = it
	for i, name := range []string{"A", "B", "B", "B"} {
		var tor debrid.Torrent
		body := fmt.Appendf(nil, `{"id":"s","status":8,"downloadPercent":100,"totalSize":9,"files":[{"id":"f","name":%q,"size":4,"downloadPercent":100}]}`, name)
		if err := json.Unmarshal(body, &tor); err != nil {
			t.Fatal(err)
		}
		e.applyTorrent(it, tor, Settings{})
		if (it.Phase == Local) != (i >= 2) {
			t.Errorf("reading %d: %s", i+1, it.Phase)
		}
	}
}

func TestFinishedEmptyInventoryCanBeRetried(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account}
	e.items[it.Hash] = it
	var tor debrid.Torrent
	if err := json.Unmarshal([]byte(`{"id":"s","status":100,"downloadPercent":100,"files":[]}`), &tor); err != nil {
		t.Fatal(err)
	}
	e.applyTorrent(it, tor, Settings{})
	if it.Phase != Remote {
		t.Fatal(it.Phase)
	}
	e.applyTorrent(it, tor, Settings{})
	if it.Phase != Failed || badRelease(it.ErrorKind) {
		t.Fatal("no way to recover from an empty list", it.Phase)
	}
	if err := e.Retry(it.Hash); err != nil || it.Phase != Remote {
		t.Fatal(err, it.Phase)
	}
}

func TestRestoreUnreadyFile(t *testing.T) {
	e := fileEngine(t)
	it, f := localItem(t, e)
	f.Percent = 56
	if err := e.save(it); err != nil {
		t.Fatal(err)
	}
	restart, err := New(e.db, e.Config, nil, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := restart.item(it.Hash); got.Phase != Remote {
		t.Fatal("no poll after restoring a file under verification", got.Phase)
	}
}

func TestPartialListsKeepFinishedEpisodes(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account}
	e.items[it.Hash] = it
	a := `{"id":"a","name":"A.mkv","size":4,"downloadPercent":100,"downloadUrl":"a"}`
	b := `{"id":"b","name":"B.mkv","size":4,"downloadPercent":100,"downloadUrl":"b"}`
	for i, files := range []string{a, b, a + "," + b} {
		var tor debrid.Torrent
		if err := json.Unmarshal([]byte(`{"id":"s","status":4,"totalSize":8,"files":[`+files+`]}`), &tor); err != nil {
			t.Fatal(err)
		}
		e.applyTorrent(it, tor, Settings{})
		if i == 0 {
			f := it.Files[0]
			writeFile(t, e.partPath(it, f), "data")
			e.fileComplete(it, f)
		}
	}
	if it.Phase != Local || !it.Files[0].Done {
		t.Fatal("a temporary omission lost a finished download")
	}
}

func TestJunkOnlyRelease(t *testing.T) {
	e := fileEngine(t)
	it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account}
	e.items[it.Hash] = it
	var tor debrid.Torrent
	if err := json.Unmarshal([]byte(`{"id":"s","status":100,"downloadPercent":100,"totalSize":3,"files":[
		{"id":"a","i":0,"name":"Film.2024.exe","size":2,"downloadPercent":100,"downloadUrl":"a"},
		{"id":"b","i":1,"name":"readme.txt","size":1,"downloadPercent":100,"downloadUrl":"b"}]}`), &tor); err != nil {
		t.Fatal(err)
	}
	e.applyTorrent(it, tor, defaults())
	if it.Phase != Failed || !badRelease(it.ErrorKind) {
		t.Errorf("fake release not reported: %s (%s)", it.Error, it.ErrorKind)
	}
}

func TestFinishedButNotDelivered(t *testing.T) {
	for _, tc := range []struct {
		file string
		want Phase
	}{
		{`"name":"empty.srt","size":0,"downloadPercent":0`, Local},
		{`"name":"extra.mkv","size":1,"downloadPercent":99`, Failed},
	} {
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"success":true,"value":[{"id":"s","status":100,"downloadPercent":100,"files":[
				{"id":"a","i":0,"name":"film.mkv","size":2,"downloadPercent":100,"downloadUrl":"a"},{"id":"b","i":1,%s}]}]}`, tc.file)
		})
		it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account, RemoteID: "s"}
		e.items[it.Hash] = it
		for range 2 {
			e.RetryAll()
			e.remoteTick(e.boxes[0])
		}
		if it.Phase == Remote && !it.noURLSince.IsZero() {
			it.noURLSince = time.Now().Add(-11 * time.Minute)
			e.RetryAll()
			e.remoteTick(e.boxes[0])
		}
		if it.Phase != tc.want || badRelease(it.ErrorKind) {
			t.Errorf("%s: %s %s", tc.file, it.Phase, it.Error)
		}
	}
}

func TestBlockedActivity(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/activity") {
			fmt.Fprint(w, `{"success":false,"error":"floodDetected"}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[{"id":"s","status":4,"totalSize":1,"files":[{"id":"f","i":0,"name":"A","size":1,"downloadPercent":30}]}]}`)
	})
	it := &Item{Hash: strings.Repeat("a", 40), Phase: Remote, Account: e.boxes[0].account, RemoteID: "s", Files: []*File{{ID: "f", Path: "A", Size: 1}}}
	e.items[it.Hash] = it
	e.remoteTick(e.boxes[0])
	if e.boxes[0].err != "" || it.Files[0].Percent != 30 {
		t.Errorf("/list did not take over: %q, %v %%", e.boxes[0].err, it.Files[0].Percent)
	}
}
