package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
)

func seedboxEngine(t *testing.T, h http.HandlerFunc) *Engine {
	t.Helper()
	e := fileEngine(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	e.Debrid = debridlink.New(srv.URL, func() string { return e.Config.Get().DebridKey })
	e.Config.s.RemoveRemote = true
	e.account = srv.URL + "/test"
	e.Config.s.DebridScope = "test"
	return e
}

func TestRemovalConfirmation(t *testing.T) {
	for _, reply := range []string{`{"success":false,"error":"badId"}`, `{"success":true,"value":["a"]}`} {
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				fmt.Fprint(w, reply)
			} else {
				fmt.Fprint(w, `{"success":true,"value":[{"id":"b"}]}`)
			}
		})
		e.removals = []removal{{Account: e.account, Hash: "first", ID: "a"}, {Account: e.account, Hash: "second", ID: "b"}}
		e.runRemovals()
		if len(e.removals) != 1 || e.removals[0].ID != "b" || !e.nextRemoval.After(time.Now()) {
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
		code           int
		phase          Phase
		owned          bool
	}{
		{"ordinary success", "s", "a", 200, Remote, false},
		{"creation", "s", "a", 201, Remote, true},
		{"wrong hash", "s", "b", 201, Pending, false},
		{"incomplete metadata", "s", "", 201, Remote, false},
		{"missing id", "", "a", 200, Pending, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" {
					t.Error("unexpected inventory", r.URL)
					fmt.Fprint(w, `{"success":true,"value":[]}`)
					return
				}
				w.WriteHeader(tc.code)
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

func TestRetryChangesID(t *testing.T) {
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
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
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
			panic(http.ErrAbortHandler)
		}
		fmt.Fprintf(w, `{"success":true,"value":[{"id":"s","hashString":%q,"status":4}]}`, strings.Repeat("a", 40))
	})
	h, _ := e.Add(AddRequest{Magnet: seedMagnet("a")})
	restarted, err := New(e.db, e.Config, e.Debrid, nil, e.root)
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
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			close(start)
			<-resume
			fmt.Fprint(w, `{"success":true,"value":["s"]}`)
		} else if r.Method == "POST" {
			fmt.Fprint(w, `{"success":true,"value":{"id":"new"}}`)
		} else {
			fmt.Fprintf(w, `{"success":true,"value":[{"id":"s","hashString":%q}]}`, strings.Repeat("a", 40))
		}
	})
	e.queueRemoval(removal{ID: "s", Hash: strings.Repeat("a", 40), Account: e.account})
	done := make(chan struct{})
	go func() { defer close(done); e.runRemovals() }()
	<-start
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
	if err != nil || e.item(h).Phase != Pending {
		t.Error("adopted during deletion", err)
	}
	close(resume)
	<-done
	e.submitTick()
	if it := e.item(h); it.RemoteID != "new" || it.Owned {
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
	it.Paused, it.Phase, it.Owned, it.RemoteID, it.Account = false, Remote, true, "s", e.account
	it.Files = []*File{{ID: "f", Path: "film", Size: 50, Percent: 0, url: "stale", Completed: 10}}
	e.queueRemoval(removal{ID: "previous", Account: e.account, Hash: "old", After: time.Now().Add(time.Hour)})
	if err := e.SetDebridKey(t.Context(), "replacement", "one"); err != nil || !it.Owned || it.RemoteID != "s" {
		t.Fatal("same account", err, it)
	}
	done := make(chan struct{})
	go func() { defer close(done); e.remoteTick() }()
	<-start
	if err := e.SetDebridKey(t.Context(), "other", "two"); err != nil {
		t.Error(err)
	}
	if it.Phase != Pending || it.RemoteID != "" || it.Owned || it.Files[0].url != "" || it.Files[0].Completed != 10 {
		t.Error("bad reset", it)
	}
	e.submitTick()
	close(resume)
	<-done
	if it.Phase != Remote || it.RemotePercent != 0 || it.Owned {
		t.Error("old poll reused", it)
	}
	for i := range e.removals {
		e.removals[i].After = time.Time{}
	}
	e.runRemovals()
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
	if err := e.SetDebridKey(t.Context(), "other", "two"); err != nil {
		t.Error(err)
	}
	e.submitTick()
	close(resume)
	<-done
	if it := e.item(strings.Repeat("a", 40)); it.RemoteID != "new" || it.Owned {
		t.Error("old submission reused", it)
	}
}

func TestOnlyRemoveConfirmedCreation(t *testing.T) {
	deleted := 0
	e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
		row := fmt.Sprintf(`{"id":"s","hashString":%q,"status":4}`, strings.Repeat("a", 40))
		switch r.Method {
		case "POST":
			w.WriteHeader(201)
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
	restart, err := New(e.db, e.Config, e.Debrid, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	restart.ctx = t.Context()
	restart.runRemovals()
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
	it.Paused, it.Phase, it.RemoteID = false, Remote, "s"
	it.Files = []*File{{ID: "f", Path: "film"}}
	it.advancedAt = time.Now().Add(-65 * time.Minute)
	poll := func() { e.nextPoll = time.Time{}; e.remoteTick() }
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
	it := &Item{Phase: Remote, Hash: strings.Repeat("a", 40), RemoteID: "s"}
	e.items[it.Hash] = it
	for _, status := range []int{debridlink.StatusQueued, debridlink.StatusVerifying, debridlink.StatusPaused, debridlink.StatusDownloading} {
		it.maint = status == debridlink.StatusDownloading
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
	it := &Item{Phase: Remote, Hash: h, RemoteID: "s", Resubmits: 2, Idle: 30 * time.Second, observedAt: time.Now().Add(-time.Hour)}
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
