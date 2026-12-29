package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

var sabClient = strings.NewReplacer("Conveyarr", "Conveyarr Usenet", "QBittorrent", "Sabnzbd", "torrent", "usenet", "42", "43").Replace(ownClient)

func TestReportUsenetFailure(t *testing.T) {
	for _, name := range []string{"Conveyarr Usenet", "Autre"} {
		t.Run(name, func(t *testing.T) {
			e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v3/downloadclient":
					fmt.Fprint(w, sabClient)
				case "/api/v3/queue":
					fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, strings.NewReplacer("torrent", "usenet", "Conveyarr", name).Replace(ownRow))
				case "/api/v3/queue/73":
					if name != "Conveyarr Usenet" || r.Method != "DELETE" || r.URL.Query().Get("skipRedownload") != "false" {
						t.Error("wrong blocklist request")
					}
				default:
					t.Error(r.URL)
				}
			})
			e.Config.s.Arrs[0].SABID = 43
			it.Source = Usenet
			it.setFailed(FailRejected, "échec")
			e.arrTick()
			if it.Reported != (name == "Conveyarr Usenet") {
				t.Error("wrong report", it.Reported)
			}
		})
	}
}

func TestUsenetImport(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		row := strings.NewReplacer("torrent", "usenet", "Conveyarr", "Conveyarr Usenet", `"id":73`, `"id":73,"trackedDownloadState":"imported"`).Replace(ownRow)
		fmt.Fprintf(w, `{"totalRecords":1,"records":[%s]}`, row)
	})
	e.Config.s.SeedHours = 72
	it.Source, it.RemoteHash, it.Phase, it.DoneAt = Usenet, "remote", Done, time.Unix(200, 0)
	it.RemoteDoneAt = time.Now()
	e.arrTick()
	box := seedbox{dl: torbox.New("").Usenet()}
	if !it.Imported || it.RemoteID != "" || len(e.removals) != 1 || !box.due(e.removals[0], e.Config.Get(), 0) || box.canShare() {
		t.Error("NZB not released after import", e.removals)
	}
}

func TestUsenetOutsideTorrentInventory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("torrent operation read NZBs: %s", r.URL.Path)
		fmt.Fprint(w, `{"success":true,"data":[]}`)
	}))
	defer srv.Close()
	e := fileEngine(t)
	e.use(torbox.New(srv.URL).Usenet().WithKey("test"))
	b := e.boxes[0]
	b.source = Usenet
	if _, err := e.PreviewCleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	since, err := e.PrepareFetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.Config.s.FetchSince = since
	b.stale()
	e.fetchNew(b)
}

func TestUsenetDoesNotEndSharing(t *testing.T) {
	e := fileEngine(t)
	e.use(torbox.New(""))
	b := e.boxes[0]
	b.quota = rejection{Place: true, Until: time.Now().Add(time.Hour)}
	e.items[it40] = &Item{Hash: it40, Source: Usenet, Want: "torbox", Phase: Pending}
	if len(e.waiting(b, e.Config.Get())) != 0 {
		t.Error("NZB waiting for a torrent slot")
	}
}
