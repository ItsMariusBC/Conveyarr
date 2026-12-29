package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestCleanupPreview(t *testing.T) {
	hash := func(id string) string { return strings.Repeat(id, 40) }
	var torrents []debrid.Torrent
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "0", "1"} {
		torrents = append(torrents, debrid.Torrent{ID: id, Name: id, Hash: hash(id), Percent: 100, Status: debrid.StatusFinished})
	}
	torrents[3].Status, torrents[3].Percent = debrid.StatusDownloading, 80
	var removed []string
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			removed = append(removed, strings.Split(r.URL.Path, "/")[2])
			fmt.Fprint(w, `{"success":true,"value":["a"]}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "value": torrents})
	})
	present, down := false, false
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			http.Error(w, "secret", 500)
			return
		}
		if r.URL.Path == "/api/v3/queue" {
			fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":5,"downloadId":%q}]}`, hash("0"))
			return
		}
		h := strings.ToLower(r.URL.Query().Get("downloadId"))
		if h == hash("b") {
			fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
			return
		}
		fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":1,"downloadId":%q,"movie":{"hasFile":%t}}]}`, h, present || h == hash("c"))
	}))
	defer app.Close()
	e.Config.s.Arrs = []arr.Instance{{Kind: arr.Radarr, URL: app.URL, Name: "Films"}}
	e.Config.s.SeedPrivateHours = 72
	e.items[hash("e")] = &Item{Hash: hash("e"), Phase: Done}
	e.removals = []removal{{Hash: hash("f"), ID: "f", Account: e.boxes[0].account, Private: true, DoneAt: time.Now()}}
	preview, err := e.PreviewCleanup(t.Context())
	if err != nil || len(preview.Rows) != 4 || len(removed) != 0 {
		t.Fatal(preview, removed, err)
	}
	var pick int
	for i, row := range preview.Rows {
		if row.Reason == "" || row.Eligible != (row.Name == "a" || row.Name == "1") {
			t.Fatal(row)
		}
		if row.Name == "a" {
			pick = i
			if !strings.Contains(row.Reason, "Films") {
				t.Fatal(row)
			}
		}
	}
	present = true
	if _, err := e.ConfirmCleanup(t.Context(), preview.ID, []int{pick}); err == nil || len(removed) > 0 {
		t.Fatal("file returned since preview", removed, err)
	}
	present, down = false, true
	preview, err = e.PreviewCleanup(t.Context())
	if err != nil || len(preview.Rows) == 0 {
		t.Fatal(preview, err)
	}
	for _, row := range preview.Rows {
		if row.Eligible || strings.Contains(row.Reason, "secret") {
			t.Fatal(row)
		}
	}
	down = false
	if _, err := e.ConfirmCleanup(t.Context(), preview.ID, []int{0}); err == nil || len(removed) > 0 {
		t.Fatal("unchecked row accepted", err, removed)
	}
	preview, err = e.PreviewCleanup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	torrents[0].Hash = hash("2")
	if _, err := e.ConfirmCleanup(t.Context(), preview.ID, []int{pick}); err == nil || len(removed) != 0 {
		t.Fatal("account ID reused", err, removed)
	}
	torrents[0].Hash = hash("a")
	e.boxes[0].stale()
	preview, err = e.PreviewCleanup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.items[hash("a")] = &Item{Hash: hash("a"), Phase: Pending}
	if _, err := e.ConfirmCleanup(t.Context(), preview.ID, []int{pick}); err == nil || len(removed) != 0 {
		t.Fatal("transfer added since preview", err, removed)
	}
	delete(e.items, hash("a"))
	preview, err = e.PreviewCleanup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.ConfirmCleanup(t.Context(), preview.ID, []int{pick}); n != 1 || err != nil || len(removed) != 1 || removed[0] != "a" {
		t.Fatal(n, err, removed)
	}
	if _, err := e.ConfirmCleanup(t.Context(), preview.ID, []int{pick}); err == nil || len(removed) != 1 {
		t.Fatal("preview reused", err)
	}
}
