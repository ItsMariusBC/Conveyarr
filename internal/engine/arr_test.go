package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

const ownClient = `[{"id":42,"name":"Conveyarr","implementation":"QBittorrent","enable":true,"protocol":"torrent","fields":[
	{"name":"host","value":"box"},{"name":"port","value":8585},{"name":"useSsl","value":false},
	{"name":"username","value":"conveyarr"},{"name":"movieCategory","value":"movies"}]}]`

func arrEngine(t *testing.T, handler http.HandlerFunc) (*Engine, *Item) {
	t.Helper()
	e := fileEngine(t)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/command" {
			fmt.Fprint(w, "{}")
			return
		}
		handler(w, r)
	}))
	t.Cleanup(app.Close)
	e.Config.s.Arrs = []arr.Instance{{ID: "r", Kind: arr.Radarr, Name: "Radarr", URL: app.URL, Category: "movies", ClientID: 42}}
	e.Config.s.AutoBlocklist, e.Config.s.RemoveRemote = true, true
	e.Config.s.PublicURL, e.Config.s.ClientUser = "http://box:8585", "conveyarr"
	it := &Item{Hash: strings.Repeat("a", 40), Name: "Movie", Category: "movies", AddedAt: time.Unix(100, 0), RemoteID: "remote", Owned: true}
	e.items[it.Hash] = it
	return e, it
}

const ownRow = `{"id":73,"downloadClient":"Conveyarr","protocol":"torrent","added":"1970-01-01T00:01:41Z","downloadId":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`

func TestReportOnlyCurrentFailure(t *testing.T) {
	for _, name := range []string{"other client", "mixed", "protocol", "old", "no date", "imported", "different endpoint", "retry", "category", "policy", "replaced", "during report", "late", "refused"} {
		t.Run(name, func(t *testing.T) {
			var e *Engine
			var it *Item
			var deletes, checks atomic.Int32
			e, it = arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v3/queue":
					row := ownRow
					switch name {
					case "other client":
						row = strings.Replace(row, "Conveyarr", "Other", 1)
					case "mixed":
						row += "," + strings.NewReplacer("Conveyarr", "Other", "73", "74").Replace(row)
					case "protocol":
						row = strings.Replace(row, "torrent", "usenet", 1)
					case "old":
						row = strings.Replace(row, "01:41", "01:39", 1)
					case "no date":
						row = strings.Replace(row, "added", "other", 1)
					case "imported":
						row = strings.Replace(row, `"id":73`, `"id":73,"trackedDownloadState":"imported"`, 1)
					case "retry":
						if err := e.Retry(it.Hash); err != nil {
							t.Error(err)
						}
					case "category":
						if err := e.SetCategory(it.Hash, "archive"); err != nil {
							t.Error(err)
						}
					case "policy":
						e.Config.Update(func(s *Settings) error { s.AutoBlocklist = false; return nil })
					case "replaced":
						e.mu.Lock()
						e.items[it.Hash] = &Item{Hash: it.Hash, Category: "movies", Phase: Failed, ErrorKind: FailStalled}
						e.mu.Unlock()
					case "late":
						if checks.Add(1) <= 11 {
							fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
							return
						}
					}
					fmt.Fprintf(w, `{"totalRecords":%d,"records":[%s]}`, strings.Count(row, "downloadId"), row)
				case "/api/v3/downloadclient":
					c := ownClient
					if name == "different endpoint" {
						c = strings.Replace(c, "box", "elsewhere", 1)
					}
					fmt.Fprint(w, c)
				case "/api/v3/queue/73":
					deletes.Add(1)
					if name == "refused" {
						w.WriteHeader(503)
					}
					if name == "during report" {
						if err := e.Retry(it.Hash); err == nil {
							t.Error("restart during the deletion")
						}
						if _, ok := e.Item(it.Hash); !ok {
							t.Error("state unavailable")
						}
					}
				default:
					t.Errorf("unexpected %s", r.URL)
				}
			})
			it.setFailed(FailStalled, "stalled")
			n := 1
			if name == "late" || name == "refused" {
				n = 12
			}
			for range n {
				it.arrCheckedAt = time.Time{}
				e.arrTick()
			}
			want := int32(0)
			if name == "during report" || name == "late" {
				want = 1
			}
			if name == "refused" {
				want = 12
			}
			if deletes.Load() != want || it.Reported != (want == 1) {
				t.Fatalf("deletes %d reported %v", deletes.Load(), it.Reported)
			}
		})
	}
}

func TestImportUnavailable(t *testing.T) {
	for _, source := range []string{"queue", "history", "change", "stale"} {
		t.Run(source, func(t *testing.T) {
			var e *Engine
			var it *Item
			e, it = arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, source) {
					w.WriteHeader(503)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/queue") {
					fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
					return
				}
				when := 201
				if source == "change" {
					e.SetCategory(it.Hash, "archive")
				}
				if source == "stale" {
					when = 199
				}
				fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":1,"eventType":"downloadFolderImported","downloadId":%q,"date":%q}]}`, it.Hash, time.Unix(int64(when), 0).Format(time.RFC3339))
			})
			it.Phase, it.DoneAt = Done, time.Unix(200, 0)
			it.lost = source == "queue" || source == "history"
			e.arrTick()
			if it.Phase != Done || it.Imported || len(e.removals) > 0 || it.lost && len(e.view(it).ArrReasons) == 0 {
				t.Errorf("phase %s, imported %v, removals %v, reasons %v", it.Phase, it.Imported, e.removals, it.arrReasons)
			}
		})
	}
}

func TestPostImportCategory(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprint(remove), func(t *testing.T) {
			e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/queue") {
					if remove {
						// The callback can arrive before the application's next queue update.
						fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, strings.Replace(ownRow, `"id":73`, `"id":73,"trackedDownloadState":"importing"`, 1))
						return
					}
					fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
					return
				}
				fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":1,"eventType":"downloadFolderImported","downloadId":%q,"date":"1970-01-01T00:04:00Z"}]}`, strings.Repeat("A", 40))
			})
			it.Phase, it.DoneAt = Done, time.Unix(200, 0)
			it.SaveDir, it.SavePath, it.Folder = "movies", filepath.Join(e.root, "movies"), "Movie"
			if err := e.save(it); err != nil {
				t.Fatal(err)
			}
			if err := e.SetCategory(it.Hash, "archive"); err != nil {
				t.Fatal(err)
			}
			if remove {
				if err := e.Delete(it.Hash, false); err != nil {
					t.Fatal(err)
				}
				e.wg.Wait()
				var r Record
				json.Unmarshal(e.db.History()[0], &r)
				if r.Result != "imported" {
					t.Errorf("history: %v", r)
				}
				return
			}
			if err := os.MkdirAll(it.SavePath, 0755); err != nil {
				t.Fatal(err)
			}
			restart, err := New(e.db, e.Config, nil, nil, e.root)
			if err != nil {
				t.Fatal(err)
			}
			restart.ctx = t.Context()
			restart.arrTick()
			if got := restart.items[it.Hash]; got == nil || !got.Imported || len(restart.removals) != 1 {
				t.Errorf("item %v, removals %v", got, restart.removals)
			}
		})
	}
}

func TestReportCallback(t *testing.T) {
	var e *Engine
	var it *Item
	e, it = arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/queue":
			fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, ownRow)
		case "/api/v3/downloadclient":
			fmt.Fprint(w, ownClient)
		case "/api/v3/queue/73":
			if err := e.Delete(it.Hash, true); err != nil {
				t.Error(err)
			}
			if _, err := e.Add(AddRequest{Magnet: "magnet:?xt=urn:btih:" + it.Hash, Paused: true}); err == nil {
				t.Error("accepted a replacement before the report finished")
			}
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	it.setFailed(FailStalled, "stalled")
	e.arrTick()
	if e.deleting[it.Hash] || e.items[it.Hash] != nil {
		t.Fatal("callback left the item reserved")
	}
}

func TestReportBeforeHistory(t *testing.T) {
	var reported atomic.Bool
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/queue":
			fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, ownRow)
		case "/api/v3/downloadclient":
			fmt.Fprint(w, ownClient)
		case "/api/v3/queue/73":
			reported.Store(true)
		case "/api/v3/history":
			if !reported.Load() {
				t.Error("history delayed failure reporting")
			}
			fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	it.setFailed(FailStalled, "stalled")
	for _, hash := range []string{"abc", "def", "ghi"} {
		e.items[hash] = &Item{Hash: hash, Phase: Done, Category: it.Category, AddedAt: it.AddedAt, DoneAt: time.Unix(200, 0)}
	}
	e.arrTick()
	if !reported.Load() {
		t.Error("failure not reported")
	}
}
