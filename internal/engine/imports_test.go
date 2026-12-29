package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func blockedRow(state string) string {
	return strings.Replace(ownRow, `"id":73`, `"id":73,"trackedDownloadState":"`+state+`","statusMessages":[{"messages":["Existing file"]}]`, 1)
}

func TestImportActions(t *testing.T) {
	for _, name := range []string{"import", "other", "stale", "unknown", "missing", "category", "changed", "reject", "disabled", "refused", "no reason", "link", "usenet import", "usenet reject", "usenet wrong protocol"} {
		t.Run(name, func(t *testing.T) {
			var e *Engine
			var it *Item
			var imports, rejects atomic.Int32
			row, client := blockedRow("importPending"), ownClient
			usenet := strings.HasPrefix(name, "usenet")
			if usenet {
				client = sabClient
				row = strings.Replace(row, "Conveyarr", "Conveyarr Usenet", 1)
				if name != "usenet wrong protocol" {
					row = strings.Replace(row, "torrent", "usenet", 1)
				}
			}
			if name == "other" {
				row = strings.Replace(row, "Conveyarr", "Other", 1)
			}
			if name == "stale" {
				row = strings.Replace(row, "01:41", "00:01", 1)
			}
			if name == "no reason" {
				row = strings.Replace(row, "statusMessages", "other", 1)
			}
			app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v3/queue":
					fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, row)
				case "/api/v3/downloadclient":
					fmt.Fprint(w, client)
				case "/api/v3/manualimport":
					if r.URL.Query().Get("downloadId") != strings.ToUpper(it.Hash) {
						t.Error("wrong downloadId")
					}
					if name == "unknown" {
						fmt.Fprint(w, `[{"path":"a"}]`)
						return
					}
					if name == "category" {
						e.SetCategory(it.Hash, "other")
					}
					if name == "changed" {
						row = blockedRow("importing")
					}
					fmt.Fprint(w, `[{"path":"a","movie":{"id":7},"quality":{"quality":{"id":1}}}]`)
				case "/api/v3/config/downloadclient":
					fmt.Fprintf(w, `{"id":1,"autoRedownloadFailed":%t,"autoRedownloadFailedFromInteractiveSearch":true}`, name != "disabled")
				case "/api/v3/queue/73":
					rejects.Add(1)
					if name == "refused" {
						w.WriteHeader(500)
						fmt.Fprint(w, `{"message":"secret"}`)
						return
					}
					if err := e.Delete(it.Hash, true); err != nil {
						t.Error(err)
					}
				case "/api/v3/command":
					var cmd struct {
						Files []struct{ DownloadID string }
					}
					if json.NewDecoder(r.Body).Decode(&cmd) != nil || len(cmd.Files) != 1 || cmd.Files[0].DownloadID != strings.ToUpper(it.Hash) {
						t.Error("wrong import ID")
					}
					imports.Add(1)
					fmt.Fprint(w, `{"id":4}`)
				case "/api/v3/history":
					fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
				default:
					t.Error(r.URL)
				}
			})
			e, it = arrEngine(t, app)
			if usenet {
				it.Source, e.Config.s.Arrs[0].SABID = Usenet, 43
			}
			if name == "link" {
				it.Source = Web
			}
			it.Phase, it.DoneAt = Done, time.Unix(200, 0)
			e.arrTick()
			if e.view(it).CanResolve != (name != "other" && name != "stale" && name != "no reason" && name != "usenet wrong protocol") {
				t.Fatal("wrong actions")
			}
			if name == "missing" {
				it.lost = true
			}
			// The regular fixture swallows commands to refresh the queue.
			srv := httptest.NewServer(app)
			defer srv.Close()
			e.Config.s.Arrs[0].URL = srv.URL
			wantImport := name == "import" || name == "link" || name == "usenet import"
			wantReject := name == "reject" || name == "usenet reject"
			reject := wantReject || name == "refused" || name == "disabled"
			err := e.ResolveImport(t.Context(), it.Hash, it.AddedAt.Unix(), reject)
			e.wg.Wait()
			if (err == nil) != (wantImport || wantReject) || err != nil && strings.Contains(err.Error(), "secret") || (imports.Load() == 1) != wantImport || (rejects.Load() == 1) != (wantReject || name == "refused") || e.deleting[it.Hash] {
				t.Fatalf("import %d reject %d error %v", imports.Load(), rejects.Load(), err)
			}
		})
	}
}

func TestBlockedDelay(t *testing.T) {
	var deleted atomic.Int32
	state := "importBlocked"
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/queue":
			fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, blockedRow(state))
		case "/api/v3/downloadclient":
			fmt.Fprint(w, ownClient)
		case "/api/v3/config/downloadclient":
			fmt.Fprint(w, `{"id":1,"autoRedownloadFailed":true,"autoRedownloadFailedFromInteractiveSearch":true}`)
		case "/api/v3/queue/73":
			deleted.Add(1)
		default:
			t.Error(r.URL)
		}
	})
	it.Phase, it.DoneAt = Done, time.Unix(200, 0)
	e.arrTick()
	if !it.BlockedAt.IsZero() || deleted.Load() != 0 {
		t.Fatal("enabled by default")
	}
	e.Config.s.BlockedMinutes = 5
	e.arrTick()
	if it.BlockedAt.IsZero() || deleted.Load() != 0 {
		t.Fatal("must wait from first observation")
	}
	state = "importing"
	e.arrTick()
	if !it.BlockedAt.IsZero() {
		t.Fatal("did not reset")
	}
	state = "importPending"
	e.arrTick()
	it.BlockedAt = time.Now().Add(-6 * time.Minute)
	e.arrTick()
	e.arrTick()
	if deleted.Load() != 1 {
		t.Error("reports", deleted.Load())
	}
}
