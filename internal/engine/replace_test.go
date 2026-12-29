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
)

func TestReplacement(t *testing.T) {
	for _, name := range []string{"restart", "empty", "refused", "wrong film", "already grabbed", "missing file", "empty folder"} {
		t.Run(name, func(t *testing.T) {
			next := strings.Repeat("b", 40)
			now := time.Now().UTC().Truncate(time.Second)
			var imports, grabs, blocks atomic.Int32
			var imported atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v3/downloadclient":
					fmt.Fprint(w, ownClient)
				case "GET /api/v3/history":
					id := r.URL.Query().Get("downloadId")
					if strings.EqualFold(id, next) && !imported.Load() {
						fmt.Fprint(w, `{"totalRecords":0,"records":[]}`)
						return
					}
					fmt.Fprintf(w, `{"totalRecords":2,"records":[
					{"id":7,"movieId":11,"eventType":"grabbed","date":%q,"downloadId":%q,"sourceTitle":"old","data":{"downloadClientName":"Conveyarr","guid":"private"}},
					{"id":8,"movieId":11,"eventType":"downloadFolderImported","date":%q,"downloadId":%q}]}`, now.Format(time.RFC3339), id, now.Format(time.RFC3339), id)
				case "POST /api/v3/history/failed/7":
					blocks.Add(1)
					fmt.Fprint(w, `{}`)
				case "GET /api/v3/command":
					fmt.Fprint(w, `[]`)
				case "GET /api/v3/history/since":
					if grabs.Load() == 0 && name != "already grabbed" {
						fmt.Fprint(w, `[]`)
						return
					}
					fmt.Fprintf(w, `[{"id":9,"movieId":11,"eventType":"grabbed","date":%q,"downloadId":%q,"data":{"downloadClientName":"Conveyarr","guid":"new-private"}}]`, now.Format(time.RFC3339), strings.ToUpper(next))
				case "GET /api/v3/release":
					if name == "empty" {
						fmt.Fprint(w, "[]")
						return
					}
					fmt.Fprint(w, `[{"guid":"new-private","title":"new","protocol":"torrent","indexerId":3,"downloadAllowed":true,"mappedMovieId":11,"rejections":["Existing file meets cutoff: WEB"]}]`)
				case "POST /api/v3/release":
					grabs.Add(1)
					if name == "refused" {
						w.WriteHeader(409)
						fmt.Fprint(w, `{"message":"private"}`)
						return
					}
					fmt.Fprint(w, `{"guid":"new-private","indexerId":3}`)
				case "GET /api/v3/queue":
					row := strings.NewReplacer(strings.Repeat("A", 40), strings.ToUpper(next), "1970-01-01T00:01:41Z", now.Format(time.RFC3339)).Replace(blockedRow("importBlocked"))
					fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, row)
				case "GET /api/v3/manualimport":
					movie := 11
					if name == "wrong film" {
						movie = 12
					}
					fmt.Fprintf(w, `[{"movie":{"id":%d},"path":"film.mkv","quality":{"quality":{"id":4}}}]`, movie)
				case "POST /api/v3/command":
					var c struct{ Name string }
					json.NewDecoder(r.Body).Decode(&c)
					if c.Name == "ManualImport" {
						imports.Add(1)
					}
					fmt.Fprint(w, `{"id":4}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
			}))
			defer srv.Close()
			e, it := arrEngine(t, func(http.ResponseWriter, *http.Request) { t.Error("wrong app") })
			e.Config.s.Arrs[0].URL = srv.URL
			it.Phase, it.Imported, it.AddedAt = Done, true, now.Add(-time.Hour)
			if err := e.Delete(it.Hash, false); err != nil {
				t.Fatal(err)
			}
			rec := e.history()[0]
			if rec.ID == 0 || rec.Source == nil {
				t.Fatalf("missing source %+v", rec)
			}
			rec.Replacement = "searching"
			rec.Source.Started = time.Now()
			if err := e.replaceStep(&rec); err != nil {
				if name != "refused" || strings.Contains(err.Error(), "private") {
					t.Fatal(err)
				}
				return
			}
			if name == "empty" {
				if rec.Replacement != "empty" || grabs.Load() != 0 || imports.Load() != 0 {
					t.Error(rec)
				}
				return
			}
			if rec.Replacement != "downloading" || blocks.Load() != 1 || (grabs.Load() == 1) != (name != "already grabbed") {
				t.Fatal(rec, blocks.Load(), grabs.Load())
			}
			if err := e.db.UpdateHistory(rec.ID, rec); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(e.db.History()[0]), "private") {
				t.Fatal("stored a private URL")
			}
			e2, err := New(e.db, e.Config, nil, nil, e.root)
			if err != nil {
				t.Fatal(err)
			}
			e2.ctx = t.Context()
			rec = e2.history()[0]
			if err := e2.Replace(rec.ID); err == nil {
				t.Fatal("duplicate replacement")
			}
			newItem := &Item{Hash: next, AppID: "r", Category: "movies", Phase: Local, AddedAt: now, Files: []*File{{Path: "film.mkv", Size: 3}}}
			e2.items[next] = newItem
			if err := e2.replaceStep(&rec); err != nil || imports.Load() != 0 {
				t.Fatal("premature import", err)
			}
			newItem.Phase, newItem.DoneAt, newItem.Folder, newItem.SavePath = Done, time.Now(), "film", e2.root
			path := filepath.Join(e2.root, "film", "film.mkv")
			writeFile(t, path, "abc")
			newItem.Files[0].Done = true
			newItem.Files[0].FinalID = ownStamp(filepath.Dir(path), newItem.Files[0])
			if name == "empty folder" {
				newItem.Files = nil
			}
			if name == "missing file" {
				os.Remove(path)
			}
			e2.arrTick()
			err = e2.replaceStep(&rec)
			if name == "wrong film" || name == "missing file" || name == "empty folder" {
				if err == nil || imports.Load() != 0 {
					t.Fatal("unsafe import", err)
				}
				return
			}
			if err != nil || imports.Load() != 1 || rec.Replacement != "importing" {
				t.Fatal(err, imports.Load(), rec)
			}
			imported.Store(true)
			delete(e2.items, next)
			if err := e2.replaceStep(&rec); err != nil || rec.Replacement != "replaced" || imports.Load() != 1 || grabs.Load() > 1 {
				t.Fatal(err, rec)
			}
		})
	}
}

func TestOldRecordsCannotBeReplaced(t *testing.T) {
	e := fileEngine(t)
	id, err := e.db.FinishRemoval("gone", nil, Record{Name: "old", Result: "imported"})
	if err != nil {
		t.Fatal(err)
	}
	if e.History()[0].ID != 0 || e.Replace(id) == nil {
		t.Fatal("offered replacement without application or hash")
	}
}

func TestHistoryKeepsMissingFields(t *testing.T) {
	e := fileEngine(t)
	_, err := e.db.FinishRemoval("gone", nil, map[string]any{"result": "removed", "name": "old"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(e.History())
	if strings.Contains(string(raw), "deleteFiles") {
		t.Errorf("unknown fate of these files: %s", raw)
	}
}

func TestReplacementResumesAfterSubmission(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/history" {
			t.Errorf("repeated a write or lookup after restart: %s %s", r.Method, r.URL)
		}
		fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":1,"eventType":"downloadFolderImported","movieId":12,"downloadId":"BBB","date":%q}]}`, time.Now().UTC().Format(time.RFC3339))
	})
	rec := Record{Result: "imported", Replacement: "importing", Source: &importSource{AppID: "r", Hash: it.Hash, Next: "bbb", Started: time.Now(), Requested: time.Now()}}
	id, err := e.db.FinishRemoval(it.Hash, nil, rec)
	if err != nil {
		t.Fatal(err)
	}
	e.resumeReplacements()
	e.wg.Wait()
	got := e.History()[0]
	if got.ID != id || got.Replacement != "replaced" || got.Source != nil {
		t.Fatalf("history %+v", got)
	}
}

func TestReplacementWaitsForAllEpisodes(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"totalRecords":2,"records":[
			{"id":2,"episodeId":10,"eventType":"downloadFolderImported","downloadId":"BBB","date":"1970-01-01T00:02:00Z"},
			{"id":1,"episodeId":11,"eventType":"grabbed","downloadId":"BBB","date":"1970-01-01T00:01:50Z"}]}`)
	})
	e.Config.s.Arrs[0].Kind = "sonarr"
	rec := Record{Result: "imported", Replacement: "importing", Source: &importSource{AppID: "r", Hash: it.Hash, Next: "bbb", Started: time.Unix(100, 0), Requested: time.Now()}}
	if err := e.replaceStep(&rec); err != nil || rec.Replacement != "importing" {
		t.Fatal("gave up while importing", err)
	}
	rec.Source.Requested = time.Now().Add(-6 * time.Minute)
	if err := e.replaceStep(&rec); err == nil {
		t.Fatal("did not report partial import")
	}
}
