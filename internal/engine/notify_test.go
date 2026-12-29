package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

var everything = Settings{AlertNames: true, AlertDetails: true, AlertPoster: true}

func TestSendAlert(t *testing.T) {
	var path, body string
	var head http.Header
	status := 204
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		path, head, body = r.URL.Path, r.Header, string(raw)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	const secret = "/api/webhooks/1/my-secret-token"
	m, _ := Preview(AlertImported, everything)
	send := func(to string) {
		t.Helper()
		if err := send(t.Context(), to, srv.URL+secret, m); err != nil || path != secret {
			t.Fatal(to, err, path)
		}
	}

	send("discord")
	var d struct {
		Username string
		Content  string
		Allowed  struct{ Parse []string } `json:"allowed_mentions"`
		Embeds   []embed
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil || len(d.Embeds) != 1 || d.Username != "Conveyarr" || d.Content != "" || d.Allowed.Parse == nil {
		t.Fatal("wrong message:", err, body)
	}
	e := d.Embeds[0]
	if e.Author.Name != "Importé par Radarr" || e.Title != "Le Grand Convoyeur (2026)" || !strings.Contains(e.Description, "`Le.Grand.Convoyeur.2026.") ||
		e.Color != 0x2fa36b || e.Thumbnail == nil || !strings.HasPrefix(e.Thumbnail.URL, "https://") || e.Timestamp == "" {
		t.Error("wrong embed:", body)
	}
	if len(e.Fields) != 3 || e.Fields[0] != (embedField{"Qualité", "WEBDL-1080p", true}) || e.Fields[1].Value != "8,4 Go" || e.Fields[2].Value != "TorBox" {
		t.Error("wrong details:", e.Fields)
	}

	send("ntfy")
	if head.Get("Title") != "=?utf-8?b?SW1wb3J0w6kgcGFyIFJhZGFycg==?=" || head.Get("Tags") != "white_check_mark" || head.Get("Attach") != m.Poster ||
		body != "Le Grand Convoyeur (2026)\nLe.Grand.Convoyeur.2026.MULTi.1080p.WEB.x265-DEMO\nWEBDL-1080p · 8,4 Go · TorBox" {
		t.Error("wrong notification:", head, body)
	}

	send("webhook")
	for _, want := range []string{`"kind":"imported"`, `"title":"Le Grand Convoyeur (2026)"`, `"names":["Le.Grand.`, `"message":"Le Grand Convoyeur (2026)\n`, `"poster":"https://`} {
		if !strings.Contains(body, want) {
			t.Error("missing", want, "in", body)
		}
	}

	status = 404
	refused := sendTo(t, "discord", srv.URL+secret, m)
	srv.Close()
	for _, err := range []error{refused, sendTo(t, "ntfy", srv.URL+secret, m), sendTo(t, "webhook", "http://a b"+secret, m)} {
		if err == nil || strings.Contains(err.Error(), "my-secret-token") {
			t.Error("wrong error:", err)
		}
	}
}

func sendTo(t *testing.T, to, address string, m Message) error {
	return send(t.Context(), to, address, m)
}

func TestAlertContent(t *testing.T) {
	it := &Item{Name: "Secret.Film.2026", TotalSize: 5e9, Error: "Secret.Film.2026/a.mkv : disque plein", ErrorKind: FailLocal}
	secret := arr.Media{Title: "Secret Film (2026)", Episode: "S01E02 Secret", Poster: "https://x/secret.jpg", Link: "https://x/secret"}
	notices := []notice{
		{Kind: AlertShared, Title: "Partage terminé", Names: []string{"Secret.Film.2026"}},
	}
	for _, kind := range []string{AlertAdded, AlertFinished, AlertImported, AlertFailed} {
		notices = append(notices, step(kind, it, "TorBox", arr.Instance{ID: "r", Name: "Radarr"}, everything))
	}
	for _, n := range notices {
		for _, to := range []string{"discord", "ntfy", "webhook"} {
			show := func(set Settings) string {
				body, head := render(to, n.message(set, secret))
				return strings.ToLower(string(body) + fmt.Sprint(head))
			}
			hidden := show(Settings{AlertDetails: true, AlertPoster: true})
			if strings.Contains(hidden, "secret") {
				t.Error(n.Kind, to, "shows a name:", hidden)
			}
			if !strings.Contains(show(everything), "secret") {
				t.Error(n.Kind, to, "shows no name")
			}
			if n.Kind != AlertShared && strings.Contains(show(everything), "5 go") == strings.Contains(show(Settings{AlertNames: true}), "5 go") {
				t.Error(n.Kind, to, "ignores the choice of the details")
			}
			if strings.Contains(show(Settings{AlertNames: true, AlertDetails: true}), "secret.jpg") {
				t.Error(n.Kind, to, "shows the poster")
			}
		}
	}
	// Without an application to ask, the torrent gives its name to the alert.
	if m := notices[1].message(everything, arr.Media{}); m.Title != "Secret.Film.2026" || len(m.Names) != 0 {
		t.Error("wrong message:", m)
	}
	failed := step(AlertFailed, &Item{Name: "a", ErrorKind: FailStalled, Error: "aucune progression"}, "TorBox", arr.Instance{ID: "r", Name: "Radarr"}, Settings{AutoBlocklist: true})
	if failed.Text != "Aucune progression" {
		t.Error("wrong reason:", failed.Text)
	}
}

func TestDiscordLimits(t *testing.T) {
	n := notice{Kind: AlertFailed, Release: strings.Repeat("é", 3000), Text: strings.Repeat("_", 9000)}
	shared := notice{Kind: AlertShared, Title: strings.Repeat("*", 900)}
	for i := range 300 {
		shared.Names = append(shared.Names, fmt.Sprint(i, "`@everyone ", strings.Repeat("é", 400)))
		n.Details = append(n.Details, Detail{"Taille", strings.Repeat("é", 3000)})
	}
	for _, m := range []Message{n.message(everything, arr.Media{Title: strings.Repeat("a", 900)}), shared.message(everything, arr.Media{})} {
		e := discordEmbed(m)
		total := len([]rune(e.Author.Name + e.Title + e.Description))
		for _, f := range e.Fields {
			total += len([]rune(f.Name + f.Value))
			if len([]rune(f.Value)) > 1024 {
				t.Error("field too long")
			}
		}
		if len([]rune(e.Title)) > 256 || len([]rune(e.Description)) > 4096 || len(e.Fields) > 25 || total > 6000 {
			t.Error("too long for Discord:", len([]rune(e.Title)), len([]rune(e.Description)), len(e.Fields), total)
		}
	}
	if e := discordEmbed(shared.message(everything, arr.Media{})); strings.Count(e.Description, "`") != 20 || !strings.HasSuffix(e.Description, "… et 290 de plus") {
		t.Error("wrong list:", e.Description)
	}
	if e := discordEmbed(Message{Title: "a_b*c", Text: "[x](y)"}); e.Title != `a\_b\*c` || e.Description != `\[x](y)` {
		t.Error("the text changes the style:", e.Title, e.Description)
	}
}

// receiver is a service that keeps what it gets.
func receiver(t *testing.T, answer func(n int, w http.ResponseWriter)) (string, <-chan Message) {
	t.Helper()
	got, n := make(chan Message, 50), 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m Message
		json.NewDecoder(r.Body).Decode(&m)
		n++
		if answer != nil {
			answer(n, w)
		}
		got <- m
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/hook", got
}

func next(t *testing.T, got <-chan Message) Message {
	t.Helper()
	select {
	case m := <-got:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no alert")
		return Message{}
	}
}

func none(t *testing.T, got <-chan Message) {
	t.Helper()
	select {
	case m := <-got:
		t.Error("unexpected alert:", m)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestTransferAlerts(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/config/downloadclient" {
			fmt.Fprint(w, `{"id":1,"autoRedownloadFailed":false,"autoRedownloadFailedFromInteractiveSearch":true}`)
			return
		}
		if r.URL.Path != "/api/v3/parse" || r.URL.Query().Get("title") != "Movie" {
			t.Error("unexpected", r.URL)
		}
		fmt.Fprint(w, `{"movie":{"title":"The Movie","year":2026,"tmdbId":7,"images":[{"coverType":"poster","url":"/MediaCover/1/poster.jpg","remoteUrl":"https://image.tmdb.org/t/p/original/a.jpg"}]}}`)
	})
	address, got := receiver(t, nil)
	e.boxes[0].account = "account"
	set := &e.Config.s
	set.AlertTo, set.AlertURL, set.AlertNames, set.AlertDetails, set.AlertPoster = "webhook", address, true, true, true
	set.AlertSend = []string{AlertImported, AlertFailed}
	it.TotalSize, it.Phase, it.DoneAt = 2e9, Done, time.Now()

	e.updateImport(set.Arrs[0], arrJob{it: it, category: "movies", added: it.AddedAt, done: it.DoneAt}, arr.QueueItem{}, true, nil)
	m := next(t, got)
	if m.Kind != AlertImported || m.Title != "The Movie (2026)" || !slices.Equal(m.Names, []string{"Movie"}) || m.Poster != "https://image.tmdb.org/t/p/w500/a.jpg" || m.Link != "https://www.themoviedb.org/movie/7" {
		t.Error("wrong alert:", m)
	}

	e.mu.Lock()
	it.setFailed(FailStalled, "aucune progression")
	e.save(it)
	e.save(it)
	e.measure()
	e.mu.Unlock()
	if m := next(t, got); m.Kind != AlertFailed || m.Text != "Aucune progression" {
		t.Error("wrong alert:", m)
	}
	none(t, got)
	e.mu.Lock()
	it.Phase, it.Error = Pending, ""
	e.save(it)
	it.setFailed(FailStalled, "aucune progression")
	e.save(it)
	e.mu.Unlock()
	next(t, got) // it failed again

	e.mu.Lock()
	e.tellStep(AlertAdded, it) // not chosen
	e.mu.Unlock()
	none(t, got)
	if len(e.Alerts()) != 0 {
		t.Error("the steps of the transfers are not for the journal")
	}
}

func TestAlertsGoWhereTheUserWants(t *testing.T) {
	e := fileEngine(t)
	address, got := receiver(t, nil)
	set := &e.Config.s
	set.AlertTo, set.AlertURL, set.AlertSend, set.AlertNames = "webhook", address, []string{AlertShared, AlertProblem}, true

	e.tell(AlertShared, "only sent")
	if m := next(t, got); m.Title != "only sent" || len(e.Alerts()) != 0 {
		t.Error("wrong alert:", m, e.Alerts())
	}
	set.AlertShared, set.AlertSend = true, []string{}
	e.tell(AlertShared, "only kept")
	none(t, got)
	if a := e.Alerts(); len(a) != 1 || a[0].Text != "only kept" {
		t.Error("wrong journal:", a)
	}

	set.AlertSend = []string{AlertProblem}
	b := e.boxes[0]
	b.note(&debrid.Error{Code: "badToken"})
	e.watch(b)
	e.watch(b)
	if m := next(t, got); m.Kind != AlertProblem || !strings.Contains(m.Title, b.dl.Name()) {
		t.Error("wrong alert:", m)
	}
	none(t, got)
}

func TestSilentApplication(t *testing.T) {
	e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	address, got := receiver(t, nil)
	set := &e.Config.s
	set.AlertTo, set.AlertURL, set.AlertSend = "webhook", address, []string{AlertProblem}
	it.Phase, it.DoneAt = Done, time.Now()
	e.arrTick()
	none(t, got) // it may only restart
	e.arrDown["r"] = time.Now().Add(-10 * time.Minute)
	it.arrCheckedAt = time.Time{}
	e.arrTick()
	if m := next(t, got); !strings.Contains(m.Title, "Radarr ne répond plus") {
		t.Error("wrong alert:", m)
	}
}

func TestAlertQueue(t *testing.T) {
	e := fileEngine(t)
	address, got := receiver(t, func(n int, w http.ResponseWriter) {
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0.05")
			w.WriteHeader(429)
		case 5:
			w.WriteHeader(404) // trying again is useless
		}
	})
	set := &e.Config.s
	set.AlertTo, set.AlertURL, set.AlertSend = "webhook", address, []string{AlertShared}
	for i := range 6 {
		e.tell(AlertShared, fmt.Sprint(i))
	}
	var titles []string
	for range 7 {
		titles = append(titles, next(t, got).Title)
	}
	if !slices.Equal(titles, []string{"0", "0", "1", "2", "3", "4", "5"}) {
		t.Error("wrong order:", titles)
	}
	none(t, got)
}

func TestChosenAlerts(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, c := range []struct {
		saved string
		want  []string
	}{
		{`{}`, []string{AlertImported, AlertFailed, AlertShared, AlertExpiry, AlertFull, AlertSubscription, AlertProblem}},
		{`{"alertTo":"ntfy","alertURL":"https://ntfy.sh/x","alertShared":false}`, []string{AlertExpiry, AlertFull}}, // as before the choice existed
		{`{"alertTo":"ntfy","alertSend":[]}`, []string{}},
		{`{"alertSend":["problem","mail","added","added"]}`, []string{AlertAdded, AlertProblem}},
	} {
		if err := db.PutMeta("settings", json.RawMessage(c.saved)); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the choice stays after a restart
			cfg, err := LoadConfig(db)
			if err != nil {
				t.Fatal(err)
			}
			if set := cfg.Get(); set.AlertSend == nil || !slices.Equal(set.AlertSend, c.want) || !set.AlertNames || !set.AlertDetails || !set.AlertPoster {
				t.Error(c.saved, "gives", set.AlertSend)
			}
			if err := cfg.Update(func(*Settings) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPreview(t *testing.T) {
	for _, k := range kinds {
		m, ok := Preview(k.id, everything)
		if !ok || m.Event == "" || m.Title == "" || m.Color == "" || m.Message == "" {
			t.Error("wrong example:", k.id, m)
		}
	}
	if m, _ := Preview(AlertSubscription, everything); len(m.Details) != 0 || m.Poster != "" || len(m.Names) != 0 {
		t.Error("subscription preview includes a movie", m)
	}
	if _, ok := Preview("other", everything); ok {
		t.Error("example of nothing")
	}
}

func TestSearchNoticeDependsOnGrab(t *testing.T) {
	for _, source := range []string{"InteractiveSearch", "Rss"} {
		e, it := arrEngine(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v3/config/downloadclient":
				fmt.Fprint(w, `{"id":1,"autoRedownloadFailed":true,"autoRedownloadFailedFromInteractiveSearch":false}`)
			case "/api/v3/history":
				fmt.Fprintf(w, `{"totalRecords":1,"records":[{"id":3,"downloadId":%q,"eventType":"grabbed","date":"1970-01-01T00:02:00Z","data":{"releaseSource":%q}}]}`, it40, source)
			default:
				t.Error(r.URL)
			}
		})
		address, got := receiver(t, nil)
		e.Config.s.AlertTo, e.Config.s.AlertURL = "webhook", address
		it.setFailed(FailStalled, "aucune progression")
		e.deliver(step(AlertFailed, it, "TorBox", e.Config.s.Arrs[0], e.Config.s))
		if msg := next(t, got); strings.Contains(msg.Text, "recherche automatique") != (source == "Rss") {
			t.Error(source, msg.Text)
		}
	}
}
