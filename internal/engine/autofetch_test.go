package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestFetchNew(t *testing.T) {
	row := func(id string) debrid.Torrent {
		return debrid.Torrent{ID: id, Hash: strings.Repeat(id, 40), Name: id + ".mkv", Status: debrid.StatusFinished, Percent: 100}
	}
	rows := []debrid.Torrent{row("a")}
	fail := false
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected submission", r.Method, r.URL)
		}
		if fail {
			fmt.Fprint(w, `{"success":false,"error":"internalError"}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "value": rows})
	})
	b := e.boxes[0]
	e.fetchNew(b)
	if len(e.items) != 0 {
		t.Fatal("enabled by default")
	}
	activate := func() {
		t.Helper()
		at, err := e.PrepareFetch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err = e.Config.Update(func(s *Settings) error { s.FetchSince = at; s.FetchCategory = "Films"; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	activate()
	rows[0].ID = "other"
	rows[0].Created = time.Now().Add(time.Hour).Unix()
	old := row("b")
	old.Created = time.Now().Add(-time.Hour).Unix()
	rows = append(rows, old, row("c"), row("d"), row("e"))
	e.removals = []removal{{Hash: row("d").Hash, Account: b.account, ID: "d", Wait: true}}
	e.items[row("e").Hash] = &Item{Hash: row("e").Hash, Phase: Done, Category: "autre"}
	fail = true
	b.stale()
	e.fetchNew(b)
	if len(e.items) != 1 {
		t.Fatal("used stale account list")
	}
	fail = false
	b.stale()
	e.fetchNew(b)
	it := e.items[row("c").Hash]
	if len(e.items) != 2 || it == nil || it.Category != "Films" || it.RemoteID != "c" || it.Account != b.account || it.Owned || e.items[row("e").Hash].Category != "autre" {
		t.Fatal(e.items, it)
	}
	if err := e.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	e2, err := New(e.db, e.Config, e.services, nil, e.root)
	if err != nil {
		t.Fatal(err)
	}
	e2.ctx = t.Context()
	rows = append(rows[:3], row("f"))
	e2.fetchNew(e2.boxes[0])
	if len(e2.items) != 1 || e2.items[row("f").Hash] == nil {
		t.Fatal("restart", e2.items)
	}
	e.Config.Update(func(s *Settings) error { s.FetchSince = time.Time{}; return nil })
	rows = append(rows, row("1"))
	activate()
	b.stale()
	e.fetchNew(b)
	if e.items[row("1").Hash] != nil {
		t.Fatal("fetched while disabled")
	}
}

func TestFetchSkipsConveyarr(t *testing.T) {
	rows := []debrid.Torrent{}
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			id := "a"
			if len(rows) > 0 {
				id = "b"
			}
			tor := debrid.Torrent{ID: id, Hash: strings.Repeat(id, 40), Name: id, Status: debrid.StatusDownloading}
			rows = append(rows, tor)
			json.NewEncoder(w).Encode(map[string]any{"success": true, "value": tor})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "value": rows})
	})
	at, err := e.PrepareFetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.Config.s.FetchSince = at
	e.Config.s.RemoveRemote = false
	hash, err := e.Add(AddRequest{Magnet: seedMagnet("a")})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Share(t.Context(), AddRequest{Magnet: seedMagnet("b")}); err != nil {
		t.Fatal(err)
	}
	e.removals = nil
	e.fetchNew(e.boxes[0])
	if len(e.items) != 0 {
		t.Fatal("recovered own torrent", e.items)
	}
}

// A transfer may only have a stable account ID, even after completion.
type noSharing struct{ debrid.Client }

func (noSharing) Actions() []string { return nil }

func TestFetchByID(t *testing.T) {
	rows := []debrid.Torrent{{ID: "old", Name: "Old.mkv"}}
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"success": true, "value": rows})
	})
	b := e.boxes[0]
	b.dl = noSharing{b.dl}
	at, err := e.PrepareFetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.Config.s.FetchSince = at
	rows = append(rows, debrid.Torrent{ID: "new", Name: "New.mkv", Status: debrid.StatusFinished, Percent: 100}, debrid.Torrent{ID: "ours", Name: "Here.mkv", Status: debrid.StatusFinished, Percent: 100})
	ours := &Item{Hash: strings.Repeat("a", 40), Account: b.account, RemoteID: "ours", Phase: Remote, Name: "Here.mkv"}
	e.items[ours.Hash] = ours
	b.stale()
	e.fetchNew(b)
	if len(e.items) != 2 {
		t.Fatal(e.items)
	}
	if err := e.Delete(ours.Hash, false); err != nil {
		t.Fatal(err)
	}
	for _, it := range e.items {
		if it.RemoteID != "new" {
			t.Fatal(it)
		}
		if err := e.Delete(it.Hash, false); err != nil {
			t.Fatal(err)
		}
	}
	rows[1].Hash = strings.Repeat("c", 40)
	b.stale()
	e.fetchNew(b)
	if len(e.items) != 0 {
		t.Fatal("removed transfer recovered", e.items)
	}
}
