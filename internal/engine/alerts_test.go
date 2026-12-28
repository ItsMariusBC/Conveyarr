package engine

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestSendAlert(t *testing.T) {
	var path, title, body string
	status := 204
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		path, title, body = r.URL.Path, r.Header.Get("Title"), string(raw)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	a := Alert{Kind: AlertShared, Text: "Partage terminé sur TorBox", Names: []string{"@everyone"}}
	const secret = "/api/webhooks/1/my-secret-token"
	for to, want := range map[string]string{
		"discord": `{"allowed_mentions":{"parse":[]},"content":"**Conveyarr** Partage terminé sur TorBox\n- @everyone"}`,
		"ntfy":    "Partage terminé sur TorBox\n- @everyone",
		"webhook": `"kind":"shared"`,
	} {
		if err := sendAlert(t.Context(), to, srv.URL+secret, a); err != nil || path != secret || !strings.Contains(body, want) || (title != "") != (to == "ntfy") {
			t.Error(to, err, path, title, body)
		}
	}
	status = 404
	refused := sendAlert(t.Context(), "discord", srv.URL+secret, a)
	srv.Close()
	for _, err := range []error{refused, sendAlert(t.Context(), "ntfy", srv.URL+secret, a), sendAlert(t.Context(), "webhook", "http://a b"+secret, a)} {
		if err == nil || strings.Contains(err.Error(), "my-secret-token") {
			t.Error("wrong error:", err)
		}
	}
	for i := range 30 {
		a.Names = append(a.Names, fmt.Sprint(i, strings.Repeat("é", 400)))
	}
	if n := len([]rune("**Conveyarr** " + a.message())); n > 2000 {
		t.Error("too long for Discord:", n)
	}
}

func TestCheckAlertURL(t *testing.T) {
	for _, c := range []struct {
		to, url string
		ok      bool
	}{
		{"", "", true}, {"discord", "https://discord.com/api/webhooks/1/abc", true}, {"ntfy", "https://ntfy.sh/topic", true}, {"webhook", "http://home:8123/api/webhook/x", true},
		{"discord", "https://discord.com/channels/1", false}, {"ntfy", "https://ntfy.sh/", false}, {"webhook", "", false}, {"webhook", "file:///etc/passwd", false}, {"mail", "https://a.b/c", false},
	} {
		if err := CheckAlertURL(c.to, c.url); (err == nil) != c.ok {
			t.Error(c, err)
		}
	}
}

func TestAlertNearAQuota(t *testing.T) {
	used := 46
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"success":true,"value":{"dayCount":{"current":%d,"value":50},"daySize":{"current":1,"value":50}}}`, used)
	})
	b := e.boxes[0]
	e.Config.s.DebridKey, e.Config.s.AlertFull = "test", true
	e.watch(b)
	b.nextQuota = time.Time{}
	e.watch(b)
	if a := e.Alerts(); len(a) != 1 || !strings.Contains(a[0].Text, "92 % des torrents du jour") {
		t.Error("wrong alerts:", a)
	}
	e.Config.s.AlertFull = false
	e.limited(b, &debrid.Error{Code: "maxTorrent"})
	e.Config.s.AlertFull = true
	e.limited(b, &debrid.Error{Code: "maxTorrent"})
	e.limited(b, &debrid.Error{Code: "maxTorrent"})
	if a := e.Alerts(); len(a) != 2 || b.quota.Place {
		t.Error("wrong alerts:", a, b.quota)
	}
	for i := range 250 {
		e.tell(AlertFull, fmt.Sprint(i))
	}
	if a := e.Alerts(); len(a) != 200 || a[0].ID != 252 || e.NewAlerts() != 200 {
		t.Error("wrong list:", len(a), a[0], e.NewAlerts())
	}
	e.SeeAlerts(250)
	if n := e.NewAlerts(); n != 2 {
		t.Error("new alerts:", n)
	}
}

func TestMostShared(t *testing.T) {
	e := accountEngine(t, func(http.ResponseWriter, *http.Request) {})
	b := e.boxes[0]
	now := time.Now()
	set := e.Config.Get()
	set.SeedHours, set.SeedPrivateHours = 72, 72
	var rows []debrid.Torrent
	add := func(name string, ratio float64, change func(*removal, *debrid.Torrent)) {
		r := removal{ID: name, Hash: name, Name: name, Account: b.account, DoneAt: now.Add(-time.Hour)}
		row := debrid.Torrent{ID: name, Hash: name, Name: name, Ratio: ratio, Percent: 100, Status: debrid.StatusSeeding}
		change(&r, &row)
		e.removals, rows = append(e.removals, r), append(rows, row)
	}
	add("low", 1, func(*removal, *debrid.Torrent) {})
	add("best", 3, func(*removal, *debrid.Torrent) {})
	add("older", 3, func(r *removal, _ *debrid.Torrent) { r.DoneAt = now.Add(-2 * time.Hour) })
	add("private", 9, func(r *removal, _ *debrid.Torrent) { r.Private = true })
	add("privatethere", 9, func(_ *removal, t *debrid.Torrent) { t.Private = true })
	add("asked", 9, func(r *removal, _ *debrid.Torrent) { r.SeedMinutes = 90 })
	add("chosen", 9, func(r *removal, _ *debrid.Torrent) { r.Plan.Mode = PlanKeep })
	add("foreign", 9, func(r *removal, _ *debrid.Torrent) { r.Foreign = true })
	add("downloading", 9, func(r *removal, t *debrid.Torrent) { t.Percent, t.Status = 50, debrid.StatusDownloading })
	add("kept", 9, func(_ *removal, t *debrid.Torrent) { t.Status = debrid.StatusFinished })
	rows = append(rows, debrid.Torrent{ID: "unknown", Hash: "unknown", Ratio: 9, Percent: 100, Status: debrid.StatusSeeding})
	e.items["listed"] = &Item{Hash: "listed", RemoteID: "listed", Account: b.account, Owned: true, Phase: Done, RemoteDoneAt: now}
	rows = append(rows, debrid.Torrent{ID: "listed", Hash: "listed", Ratio: 5, Percent: 100, Status: debrid.StatusSeeding})
	for stop, want := range map[bool]string{false: "older", true: "listed"} {
		if got, ok := e.mostShared(b, rows, set, stop); !ok || got.ID != want {
			t.Errorf("stop %v chose %q, want %q", stop, got.ID, want)
		}
	}
	e.items["listed"].Phase = Local // its files are still downloading here
	if got, _ := e.mostShared(b, rows, set, true); got.ID != "older" {
		t.Error("chose", got.ID)
	}
}
