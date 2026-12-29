package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

type routeClient struct {
	debrid.Client
	id                string
	actions           []string
	cache             bool
	cacheErr, refusal error
	adds              []debrid.Request
	result            debrid.Torrent
}

func (c *routeClient) ID() string                                                   { return c.id }
func (c *routeClient) Name() string                                                 { return c.id }
func (c *routeClient) Actions() []string                                            { return c.actions }
func (c *routeClient) Endpoint() string                                             { return c.id }
func (c *routeClient) ForAccount(string) debrid.Client                              { return c }
func (c *routeClient) TrackBlocks(map[string]time.Time, func(map[string]time.Time)) {}
func (c *routeClient) Seedbox(context.Context) (map[string]string, error)           { return nil, nil }
func (c *routeClient) Torrents(context.Context) ([]debrid.Torrent, error)           { return nil, nil }
func (c *routeClient) Cached(_ context.Context, hashes []string) (map[string]bool, error) {
	return map[string]bool{hashes[0]: c.cache}, c.cacheErr
}
func (c *routeClient) Add(_ context.Context, r debrid.Request) (debrid.Torrent, error) {
	c.adds = append(c.adds, r)
	if c.refusal != nil {
		return debrid.Torrent{}, c.refusal
	}
	return c.result, nil
}
func (c *routeClient) Choose(context.Context, string, []string) error {
	return &debrid.Error{Code: "infringingFile"}
}
func (c *routeClient) List(_ context.Context, ids []string) (map[string]debrid.Torrent, error) {
	return map[string]debrid.Torrent{ids[0]: c.result}, nil
}

func routingEngine(t *testing.T, ids ...string) (*Engine, []*routeClient) {
	t.Helper()
	e := fileEngine(t)
	s := &e.Config.s
	s.Provider, s.DebridScope, s.Together, s.RemoveRemote = ids[0], "main", true, true
	s.OtherDebrids = map[string]DebridAccess{}
	var clients []*routeClient
	for _, id := range ids {
		c := &routeClient{id: id, result: debrid.Torrent{ID: id, Status: debrid.StatusDownloading}}
		clients = append(clients, c)
		e.services = append(e.services, c)
		if id != s.Provider {
			s.OtherDebrids[id] = DebridAccess{Key: "test", Scope: id}
		}
	}
	if err := e.openAccounts(); err != nil {
		t.Fatal(err)
	}
	return e, clients
}

func stall(e *Engine, it *Item) {
	it.Idle, it.observedAt = time.Hour, time.Now()
	e.checkStalled(Settings{StallMinutes: 1}, map[string]*Item{it.RemoteID: it}, it.observedAt)
}

func TestRoutingSurvivesRestart(t *testing.T) {
	e, c := routingEngine(t, "a", "b", "c")
	c[0].refusal = &debrid.Error{Code: "notAddTorrent"}
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
	if err != nil || e.item(h).RemoteID != "b" {
		t.Fatal(h, err)
	}
	it := e.item(h)
	it.Files = []*File{{Path: "film.mkv", Size: 100, Completed: 15, GID: "active"}}
	writeFile(t, e.partPath(it, it.Files[0]), "123456789012345")
	writeFile(t, e.partPath(it, it.Files[0])+".aria2", "partial")
	stall(e, it)
	if it.Phase != Pending || it.RemoteID != "" || !slices.Equal(it.Stopping, []string{"active"}) || len(e.removals) != 1 || e.removals[0].ID != "b" {
		t.Fatal("did not leave stalled account", it, e.removals)
	}
	e, err = New(e.db, e.Config, e.services, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	e.ctx = t.Context()
	e.submitTick()
	it = e.item(h)
	if it.RemoteID != "c" || len(c[0].adds) != 1 || len(c[1].adds) != 1 || len(c[2].adds) != 1 || it.Files[0].Completed != 15 {
		t.Fatal("wrong service after restart", it)
	}
	stall(e, it)
	if it.Phase != Failed || it.ErrorKind != FailStalled {
		t.Fatal("did not stop after last service", it)
	}
	if err := e.Retry(h); err != nil {
		t.Fatal(err)
	}
	if len(it.Tried) != 0 {
		t.Fatal("retry kept the previous services", it.Tried)
	}
	e.submitTick()
	first := it.RemoteID
	stall(e, it)
	e.submitTick()
	if it.Phase != Remote || it.RemoteID == first {
		t.Fatal("retry did not reopen other services", it)
	}
}

func TestRoutingGoneAndNoLink(t *testing.T) {
	for _, cause := range []string{"gone", "no link", "empty", "link refused"} {
		t.Run(cause, func(t *testing.T) {
			e, c := routingEngine(t, "a", "b")
			h, err := e.Add(AddRequest{Magnet: seedMagnet("b")})
			if err != nil {
				t.Fatal(err)
			}
			it := e.item(h)
			switch cause {
			case "gone":
				it.Resubmits = 2
				e.lost(it)
				if len(e.removals) != 0 {
					t.Fatal("scheduled deletion of a missing torrent")
				}
			case "no link", "empty":
				c[0].result.Status, c[0].result.Percent = debrid.StatusFinished, 100
				if cause == "empty" {
					c[0].result.Nodes = []debrid.Node{}
				}
				e.RetryAll()
				e.remoteTick(e.boxes[0])
				if cause == "no link" {
					it.noURLSince = time.Now().Add(-11 * time.Minute)
				}
				e.RetryAll()
				e.remoteTick(e.boxes[0])
			case "link refused":
				f := &File{Path: "film.mkv", retries: maxRetries}
				it.Phase, it.Files = Local, []*File{f}
				e.linkFailed(e.boxes[0], it, f, &debrid.Error{Code: "badId"})
			}
			e.submitTick()
			if it.RemoteID != "b" || len(c[0].adds) != 1 {
				t.Fatal("did not switch", it)
			}
		})
	}
}

func TestRoutingPinnedAndPrivate(t *testing.T) {
	for _, private := range []bool{false, true} {
		e, c := routingEngine(t, "a", "b")
		req := AddRequest{Magnet: seedMagnet("b"), Provider: "a"}
		if private {
			req.Provider = ""
			c[0].result.Private = true
		}
		h, err := e.Add(req)
		if err != nil {
			t.Fatal(err)
		}
		it := e.item(h)
		e.linkFailed(e.boxes[0], it, &File{}, &debrid.Error{Code: "maxData"})
		if it.Phase != Remote || it.Private != private {
			t.Fatal("moved despite source restriction", it)
		}
		stall(e, it)
		if it.Phase != Failed || len(c[1].adds) != 0 {
			t.Fatal("moved on stall", it)
		}
	}
}

func TestRoutingPrivateRefusal(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	c[0].refusal = &debrid.Error{Code: "notAddTorrent"}
	file := []byte("d4:infod6:lengthi12e4:name8:film.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee")
	if _, err := e.Add(AddRequest{File: file}); err == nil || len(c[1].adds) != 0 {
		t.Fatal("reoffered private file", err)
	}
}

func TestRoutingFailedOnAdd(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	c[0].result.Failed, c[0].result.ErrorString = true, "échec du transfert"
	h, err := e.Add(AddRequest{Magnet: seedMagnet("f")})
	if err != nil {
		t.Fatal(err)
	}
	e.submitTick()
	if e.item(h).RemoteID != "b" || len(e.removals) != 1 || e.removals[0].ID != "a" {
		t.Fatal("lost the failed transfer or its replacement", e.item(h), e.removals)
	}
}

func TestRoutingRemoteRejection(t *testing.T) {
	for _, step := range []string{"status", "link", "selection"} {
		t.Run(step, func(t *testing.T) {
			e, clients := routingEngine(t, "a", "b", "c")
			hash, err := e.Add(AddRequest{Magnet: seedMagnet("f")})
			if err != nil {
				t.Fatal(err)
			}
			it := e.item(hash)
			for i, c := range clients {
				if len(c.adds) != 1 || it.RemoteID != c.id || it.Phase != Remote || len(e.kickArr) != 0 {
					t.Fatalf("before %s: %v on %s, %d notifications", c.id, it.Phase, it.RemoteID, len(e.kickArr))
				}
				e.mu.Lock()
				switch step {
				case "status":
					e.applyTorrent(it, debrid.Torrent{ID: c.id, Failed: true, ErrorString: "refus"}, e.Config.Get())
				case "link":
					e.linkFailed(e.boxes[i], it, &File{}, &debrid.Error{Code: "infringingFile"})
				case "selection":
					err = e.selectRemote(c, it, c.result, func(*Item, string) bool { return false })
				}
				e.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				e.submitTick()
			}
			if it.Phase != Failed || it.ErrorKind != FailRejected || len(e.kickArr) != 1 {
				t.Fatal("last refusal", it.Phase, it.ErrorKind, len(e.kickArr))
			}
		})
	}
}

func TestRoutingPrivateAtSelection(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	h, err := e.Add(AddRequest{Magnet: seedMagnet("f")})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(h)
	e.mu.Lock()
	err = e.selectRemote(c[0], it, debrid.Torrent{ID: "a", Private: true}, func(*Item, string) bool { return false })
	e.mu.Unlock()
	e.submitTick()
	if err != nil || !it.Private || it.ErrorKind != FailRejected || len(c[1].adds) != 0 {
		t.Fatal("did not respect private flag at selection", it.Private, it.ErrorKind, err)
	}
}

func TestRoutingSharingPlan(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	c[0].actions = []string{debrid.ActionShare}
	c[1].actions = []string{debrid.Stop}
	h, err := e.Add(AddRequest{Magnet: seedMagnet("f"), Plan: Plan{Mode: PlanRatio, Ratio: 2}})
	if err != nil {
		t.Fatal(err)
	}
	stall(e, e.item(h))
	if e.item(h).Phase != Failed {
		t.Error("queued despite no compatible service")
	}
	if err := e.SendTo(h, "b", true); err == nil {
		t.Error("dropped the requested ratio")
	}
}

func TestRoutingFetchedTransfer(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	hash := accountKey(e.boxes[0].account, "id")
	if err := e.fetchTorrent(e.boxes[0], debrid.Torrent{ID: "id"}, hash, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.SendTo(hash, "b", true); err == nil {
		t.Fatal("queued a local account key as a torrent")
	}
	it := e.item(hash)
	e.lost(it)
	e.submitTick()
	if it.Phase != Failed || len(c[0].adds)+len(c[1].adds) != 0 {
		t.Fatal("replaced a transfer fetched from an account")
	}
}

func TestRoutingPrivateAccountRemoved(t *testing.T) {
	e, c := routingEngine(t, "a", "b", "c")
	c[0].result.Private = true
	h, err := e.Add(AddRequest{Magnet: seedMagnet("e")})
	if err != nil {
		t.Fatal(err)
	}
	// A restart can happen between changing the settings and detaching items.
	e.Config.s.Provider, e.Config.s.OtherDebrids = "b", map[string]DebridAccess{"c": {Key: "test", Scope: "c"}}
	e, err = New(e.db, e.Config, e.services, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	e.ctx = t.Context()
	e.submitTick()
	if len(c[1].adds)+len(c[2].adds) != 0 {
		t.Fatal("sent a private torrent to another account")
	}
	if err := e.SendTo(h, "c", true); err != nil {
		t.Fatal(err)
	}
	e.submitTick()
	if e.item(h).RemoteID != "c" {
		t.Fatal("confirmed change did not take effect")
	}
}

func TestRoutingFullAndRefusedServices(t *testing.T) {
	e, c := routingEngine(t, "a", "b", "c")
	c[0].refusal = &debrid.Error{Code: "maxData"}
	h, err := e.Add(AddRequest{Magnet: seedMagnet("f")})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(h)
	e.boxes[0].quota = rejection{}
	stall(e, it)
	e.submitTick()
	if it.RemoteID != "c" || len(c[0].adds) != 1 {
		t.Fatal("repeated service after a quota refusal", it.RemoteID, len(c[0].adds))
	}
}

func TestRoutingRejectsUnknownProvider(t *testing.T) {
	e, _ := routingEngine(t, "a", "b")
	if _, err := e.Add(AddRequest{Magnet: seedMagnet("f"), Provider: "unknown"}); err == nil {
		t.Fatal("queued an item that can never be sent")
	}
}

func TestRoutingInterruptedSubmission(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a"), Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(h)
	it.Account, it.Submitting, it.Paused = e.boxes[0].account, true, false
	c[0].refusal = &debrid.Error{Code: "notAddTorrent"}
	e.submitTick()
	if it.RemoteID != "b" || len(c[0].adds) != 1 {
		t.Fatal("confirmed refusal after an interrupted submission", it.Phase, it.RemoteID)
	}
}

func TestRoutingCacheHint(t *testing.T) {
	for _, tc := range []struct {
		service string
		hit     bool
		err     error
	}{
		{"b", true, nil}, {"a", false, nil}, {"a", false, errors.New("cache unavailable")},
	} {
		e, c := routingEngine(t, "a", "b")
		c[1].cache, c[1].cacheErr = tc.hit, tc.err
		h, err := e.Add(AddRequest{Magnet: seedMagnet("c")})
		if err != nil || e.item(h).RemoteID != tc.service {
			t.Fatal(tc, err, e.item(h))
		}
	}
}

func TestRoutingByCategory(t *testing.T) {
	e, c := routingEngine(t, "a", "b", "c")
	e.Config.s.CachedOnly = true
	e.Config.s.Arrs = []arr.Instance{
		{Kind: arr.Radarr, Category: "movies", Provider: "b", CachedOnly: new(false)},
		{Kind: arr.Sonarr, Category: "tv"},
	}
	c[0].cache = true
	c[1].refusal = &debrid.Error{Code: "torrentTooBig"}
	h, err := e.Add(AddRequest{Magnet: seedMagnet("a"), Category: "movies"})
	if err != nil || len(c[1].adds) != 1 || c[1].adds[0].CachedOnly || e.item(h).RemoteID != "a" || c[0].adds[0].CachedOnly {
		t.Fatal("preference or override lost", err)
	}
	c[0].result.ID = "tv"
	h, err = e.Add(AddRequest{Magnet: seedMagnet("b"), Category: "tv"})
	if err != nil || e.item(h).RemoteID != "tv" || !c[0].adds[1].CachedOnly {
		t.Fatal("did not inherit global setting", err)
	}
	e.Config.s.CachedOnly = false
	e.Config.s.Arrs[0].CachedOnly = new(true)
	h, err = e.Add(AddRequest{Magnet: seedMagnet("c"), Category: "movies", Provider: "c"})
	if err != nil || e.item(h).RemoteID != "c" || !c[2].adds[0].CachedOnly {
		t.Fatal("explicit choice ignored", err)
	}
}

func TestSendTo(t *testing.T) {
	e, c := routingEngine(t, "a", "b")
	c[0].result.Private = true
	h, err := e.Add(AddRequest{Magnet: seedMagnet("c")})
	if err != nil {
		t.Fatal(err)
	}
	it := e.item(h)
	it.setFailed(FailStalled, "stalled")
	for _, id := range []string{"a", "b", "unknown"} {
		if err := e.SendTo(h, id, false); err == nil || it.Phase != Failed {
			t.Fatal("unconfirmed change", id)
		}
	}
	if err := e.SendTo(h, "b", true); err != nil {
		t.Fatal(err)
	}
	e.submitTick()
	if it.RemoteID != "b" || it.Want != "b" || it.Error != "" || !it.Private {
		t.Fatal(it)
	}
	it.Phase = Done
	if err := e.SendTo(h, "a", true); err == nil {
		t.Fatal("moved a finished torrent")
	}
}
