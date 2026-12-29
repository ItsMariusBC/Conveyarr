package engine

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReportUsenetFailure(t *testing.T) {
	for _, name := range []string{"Conveyarr Usenet", "Autre"} {
		t.Run(name, func(t *testing.T) {
			e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v3/downloadclient":
					fmt.Fprint(w, strings.NewReplacer("Conveyarr", "Conveyarr Usenet", "QBittorrent", "Sabnzbd", "torrent", "usenet", "42", "43").Replace(ownClient))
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
	if !it.Imported || it.RemoteID != "" || len(e.removals) != 1 || !e.removals[0].due(e.Config.Get(), 0) || e.removals[0].wasShared(e.Config.Get()) {
		t.Error("NZB not released after import", e.removals)
	}
}
