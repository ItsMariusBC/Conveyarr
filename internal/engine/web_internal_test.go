package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

func TestWebFileName(t *testing.T) {
	for _, name := range []string{"Album #1.flac", "Qui a tué ? .mkv", "Film.site.mkv"} {
		it := Item{Password: "site"}
		if !it.webFile(debrid.Torrent{Nodes: []debrid.Node{{Name: name}}}) || it.Name != CleanName(name) {
			t.Error(name, it.Phase)
		}
	}
	if new(Item).webFile(debrid.Torrent{Nodes: []debrid.Node{{Name: "https://file.example/token"}}}) {
		t.Fatal("accepted a URL as a file name")
	}
}

func TestWebHostsSurviveDialogClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-release
		fmt.Fprint(w, `{"success":true,"value":[{"domains":["file.example"],"status":1}]}`)
	})
	done := make(chan struct{})
	go func() { e.WebHosts(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("still waiting after the dialog closed")
	}
	close(release)
	if e.WebHosts(t.Context())["debridlink"]["file.example"] != debrid.Online {
		t.Fatal("closing the dialog invalidated the shared list")
	}
}

func TestWebLostCreation(t *testing.T) {
	for id, domain := range map[string]string{"debridlink": "1fichier.com", "torbox": "rg.to"} {
		t.Run(id, func(t *testing.T) {
			var log bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
			defer slog.SetDefault(old)
			f := &fakedebrid.Server{Dir: t.TempDir()}
			writeFile(t, filepath.Join(f.Dir, "Film.mkv"), "film")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					f.ServeHTTP(httptest.NewRecorder(), r)
					panic(http.ErrAbortHandler)
				}
				f.ServeHTTP(w, r)
			}))
			defer srv.Close()
			base := fileEngine(t)
			base.Config.s.Provider = id
			clients := []debrid.Client{debridlink.New(srv.URL+"/api/v2", nil), torbox.New(srv.URL)}
			open := func() *Engine {
				e, err := New(base.db, base.Config, clients, nil, base.root)
				if err != nil {
					t.Fatal(err)
				}
				e.ctx = t.Context()
				return e
			}
			e := open()
			h, err := e.Add(AddRequest{Link: "https://" + domain + "/Film.mkv?key=hidden-token", Password: "hidden-pass"})
			if err != nil || !e.items[h].Submitting {
				t.Fatal(err)
			}
			e = open()
			e.submitTick()
			calls := f.Calls()
			if it := e.items[h]; it.Phase != Local || it.Owned || it.Submitting || calls["/downloader/add"]+calls["torbox/webdl/createwebdownload"] != 1 {
				t.Fatal(it.Phase, calls)
			}
			raw, _ := json.Marshal(e.List())
			if strings.Contains(log.String()+string(raw), "hidden-") || strings.Contains(log.String()+string(raw), domain) {
				t.Fatal("private link or password exposed")
			}
		})
	}
}

func TestWebRefreshExpired(t *testing.T) {
	const link = "https://file.example/film?key=secret"
	var posts int
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloader/hosts":
			fmt.Fprint(w, `{"success":true,"value":[{"domains":["file.example"],"status":1}]}`)
		case "/downloader/list":
			if posts == 0 {
				fmt.Fprint(w, `{"success":true,"value":[]}`)
				return
			}
			fmt.Fprintf(w, `{"success":true,"value":[{"id":"id","url":%q,"expired":true}]}`, link)
		case "/downloader/add":
			posts++
			var form struct{ URL, Password string }
			if json.NewDecoder(r.Body).Decode(&form) != nil || form.URL != link || form.Password != "pass" {
				t.Error("wrong credentials")
			}
			fmt.Fprintf(w, `{"success":true,"value":{"id":"id","url":%q,"downloadUrl":"https://dl.example/%d","name":"Film.mkv","size":9}}`, link, posts)
		default:
			t.Error(r.URL.Path)
		}
	})
	h, err := e.Add(AddRequest{Link: link, Password: "pass"})
	if err != nil {
		t.Fatal(err)
	}
	it := e.items[h]
	it.Files[0].url = ""
	e.remoteTick(e.seedbox(it.Account))
	e.submitTick()
	if posts != 2 || it.RemoteID != "id" || !it.Owned || it.Files[0].url != "https://dl.example/2" {
		t.Fatal(posts, it.Phase, it.Owned)
	}
}

func TestWebLegacyDatabase(t *testing.T) {
	base := fileEngine(t)
	if err := base.db.PutMeta("settings", map[string]any{"provider": "debridlink", "debridKey": "test", "debridScope": "legacy", "seedHours": 17}); err != nil {
		t.Fatal(err)
	}
	h := strings.Repeat("a", 40)
	if err := base.db.PutItem(h, map[string]any{"hash": h, "magnet": seedMagnet("a"), "category": "films", "name": "Film.mkv", "phase": "pending", "paused": true}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(base.db)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(base.db, cfg, []debrid.Client{debridlink.New("", nil)}, nil, base.root)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := e.Item(h); !ok || v.Source != "" || !v.Paused || v.Category != "films" || e.Config.Get().SeedHours != 17 || len(e.choose(e.items[h], cfg.Get(), nil)) != 1 {
		t.Error(v)
	}
}

func TestWebLostResponseStaysOnItsAccount(t *testing.T) {
	it := Item{Source: Web, Link: "https://file.example/film", Account: "one", Submitting: true}
	other := &seedbox{account: "two", source: Web, dl: torbox.New(""), hosts: hostCache{domains: debrid.Hosts{"file.example": debrid.Online}}}
	if it.accepts(other) {
		t.Fatal("the initial provider has yet to confirm whether the download exists")
	}
}

func TestWebResumeAfterHostQuota(t *testing.T) {
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/webdl/hosters":
			fmt.Fprint(w, `{"success":true,"data":[{"domains":["file.example"],"status":true}]}`)
		case "/v1/api/queued/getqueued":
			fmt.Fprint(w, `{"success":true,"data":[]}`)
		case "/v1/api/webdl/mylist":
			fmt.Fprint(w, `{"success":true,"data":[{"id":1,"hash":"remote","original_url":"https://file.example/link","download_state":"failed","error":"DOWNLOAD_LIMIT_REACHED"}]}`)
		case "/v1/api/webdl/createwebdownload":
			posts++
			fmt.Fprint(w, `{"success":true,"data":{"webdownload_id":2,"hash":"remote"}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	base := fileEngine(t)
	base.Config.s.Provider = "torbox"
	e, err := New(base.db, base.Config, []debrid.Client{torbox.New(srv.URL)}, nil, base.root)
	if err != nil {
		t.Fatal(err)
	}
	e.ctx = t.Context()
	h, err := e.Add(AddRequest{Link: "https://file.example/link", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	it := e.items[h]
	it.Paused, it.Account, it.RemoteID, it.RemoteHash = false, e.boxesFor(Web)[0].account, "1", "remote"
	e.submitTick()
	if posts != 1 || it.RemoteID != "2" || it.Phase != Remote || !it.Owned {
		t.Error(posts, it.RemoteID, it.Phase)
	}
}

func TestWebImport(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, strings.Replace(ownRow, `"id":73`, `"id":73,"trackedDownloadState":"imported"`, 1))
	})
	it.Source, it.Phase, it.DoneAt = Web, Done, time.Unix(200, 0)
	e.arrTick()
	if !it.Imported || it.RemoteID != "" || len(e.removals) != 1 {
		t.Fatal("link not released after import", it.Imported, e.removals)
	}
	if err := e.Delete(it.Hash, true); err != nil {
		t.Fatal(err)
	}
	// The application never grabbed it: it cannot look for another version.
	if h := e.History(); len(h) != 1 || h[0].Result != "imported" || h[0].App != "Radarr" || h[0].ID != 0 {
		t.Error(h)
	}
}
