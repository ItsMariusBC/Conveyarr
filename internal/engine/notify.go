package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
)

// These alerts are only sent, the interface shows the same elsewhere.
const (
	AlertAdded    = "added"
	AlertFinished = "finished"
	AlertImported = "imported"
	AlertFailed   = "failed"
	AlertProblem  = "problem" // the transfers wait until the user does something
)

// The services that can receive the alerts.
const (
	alertDiscord = "discord"
	alertNtfy    = "ntfy"
	alertWebhook = "webhook"
)

// kinds are all the alerts that can be sent, in the order of the interface.
var kinds = []struct {
	id    string
	event string
	color string
	tag   string // the emoji of ntfy
	usual bool   // sent as long as the user has not chosen
}{
	{AlertAdded, "Nouveau transfert", "#4a90e2", "inbox_tray", false},
	{AlertFinished, "Téléchargement terminé", "#f4772e", "package", false},
	{AlertImported, "Importé", "#2fa36b", "white_check_mark", true},
	{AlertFailed, "Échec du transfert", "#e5484d", "x", true},
	{AlertShared, "Partage", "#2b9c8f", "seedling", true},
	{AlertExpiry, "Expiration", "#e8a33d", "hourglass_flowing_sand", true},
	{AlertFull, "Compte", "#e8a33d", "warning", true},
	{AlertSubscription, "Abonnement", "#4a90e2", "calendar", true},
	{AlertProblem, "Problème", "#e5484d", "rotating_light", true},
}

// AlertKinds returns all that can be sent.
func AlertKinds() []string {
	out := make([]string, len(kinds))
	for i, k := range kinds {
		out[i] = k.id
	}
	return out
}

// images are those that Discord and ntfy download. They do not read SVG.
const images = "https://raw.githubusercontent.com/ItsMariusBC/Conveyarr/main/web/public/"

func (s Settings) sends(kind string) bool {
	return s.AlertTo != "" && slices.Contains(s.AlertSend, kind)
}

// Detail is a short fact about a transfer.
type Detail struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Message is an alert as the user wants it. A webhook receives it as is.
type Message struct {
	Kind    string   `json:"kind"`
	Event   string   `json:"event"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Names   []string `json:"names"` // of the torrents
	Details []Detail `json:"details"`
	Poster  string   `json:"poster"`
	Link    string   `json:"link"`
	Color   string   `json:"color"`
	Message string   `json:"message"` // all of it in one text
	At      int64    `json:"at"`
}

// notice is an alert on its way.
type notice struct {
	Kind    string
	Event   string // instead of that of the kind
	Title   string
	Text    string
	Names   []string
	Details []Detail
	At      int64

	Release    string       // the torrent, for a step of a transfer
	Hidden     string       // instead of a Text that shows its name
	App        arr.Instance // knows the film or the series
	FailedHash string
	Added      time.Time
}

// step describes what has just happened to a transfer.
func step(kind string, it *Item, service string, app arr.Instance, set Settings) notice {
	n := notice{Kind: kind, Release: it.Name}
	total, _ := it.size()
	size := Detail{"Taille", volume(total)}
	switch kind {
	case AlertAdded:
		n.Event = "Ajouté sur " + service
		n.Details = []Detail{size, {"Application", app.Name}}
		if it.Cached {
			n.Text = "Déjà en cache, il arrive sur ton serveur."
		}
	case AlertFinished:
		n.Details = []Detail{size}
		if took := it.DoneAt.Sub(it.LocalStartAt); !it.LocalStartAt.IsZero() && took > 0 {
			n.Details = append(n.Details, Detail{"Durée", duration(took)}, Detail{"Débit moyen", strings.Replace(rate(total, took), ".", ",", 1)})
		}
	case AlertImported:
		n.Event = "Importé par " + app.Name
		n.Details = []Detail{size, {"Service", service}}
	case AlertFailed:
		n.Text = capital(it.Error)
		if it.ErrorKind == FailLocal { // these errors name a file
			n.Hidden = "Un problème de téléchargement ou de disque sur ton serveur."
		}
		if badRelease(it.ErrorKind) && set.AutoBlocklist && app.SupportsActions() {
			n.FailedHash, n.Added = it.Hash, it.AddedAt
		}
		n.Details = []Detail{size, {"Service", service}, {"Application", app.Name}}
	}
	n.App = app
	return n
}

// tellStep is called with the lock held.
func (e *Engine) tellStep(kind string, it *Item) {
	set := e.Config.Get()
	if !set.sends(kind) {
		return
	}
	var service string // none has accepted it yet
	if b := e.seedbox(it.Account); b != nil {
		service = b.dl.Name()
	}
	app, _ := it.importer(set)
	e.send(step(kind, it, service, app, set))
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

func volume(n int64) string {
	unit, v := "Mo", float64(n)/1e6
	if v >= 1000 {
		unit, v = "Go", v/1000
	}
	if n <= 0 {
		return ""
	}
	return strings.Replace(strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0"), ".", ",", 1) + " " + unit
}

func duration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", max(1, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%d h %02d", int(d.Hours()), int(d.Minutes())%60)
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// message keeps what the user wants to send.
func (n notice) message(set Settings, media arr.Media) Message {
	m := Message{Kind: n.Kind, Event: n.Event, Title: cut(n.Title, 200), Names: []string{}, Details: []Detail{}, At: cmp.Or(n.At, time.Now().Unix())}
	for _, k := range kinds {
		if k.id == n.Kind {
			m.Event, m.Color = cmp.Or(n.Event, k.event), k.color
		}
	}
	text := []string{n.Text}
	switch {
	case n.Release == "":
		if set.AlertNames {
			m.Names = append(m.Names, n.Names...)
		}
	case !set.AlertNames:
		m.Event, m.Title, media = "Transfert", m.Event, arr.Media{}
		text = []string{cmp.Or(n.Hidden, n.Text)}
	case media.Title == "":
		m.Title = cut(n.Release, 200)
	default:
		m.Title, m.Names, m.Link = cut(media.Title, 200), []string{n.Release}, media.Link
		text = []string{media.Episode, n.Text}
		if set.AlertPoster {
			m.Poster = media.Poster
		}
	}
	m.Text = cut(strings.Join(slices.DeleteFunc(text, func(s string) bool { return s == "" }), "\n"), 1000)
	if set.AlertDetails {
		if media.Quality != "" && len(n.Details) < 3 { // Discord puts three of them on a line
			m.Details = append(m.Details, Detail{"Qualité", media.Quality})
		}
		for _, d := range n.Details[:min(len(n.Details), 3)] {
			if d.Value != "" {
				m.Details = append(m.Details, Detail{d.Name, cut(d.Value, 100)})
			}
		}
	}

	lines := []string{m.Title, m.Text, list(m.Names, "")}
	var facts []string
	for _, d := range m.Details {
		facts = append(facts, d.Value)
	}
	lines = append(lines, strings.Join(facts, " · "))
	m.Message = strings.Join(slices.DeleteFunc(lines, func(s string) bool { return s == "" }), "\n")
	return m
}

// list shows the first names between two marks.
func list(names []string, mark string) string {
	var out []string
	for i, name := range names {
		if i == 10 {
			out = append(out, fmt.Sprintf("… et %d de plus", len(names)-i))
			break
		}
		if name = mark + cut(name, 150) + mark; len(names) > 1 {
			name = "- " + name
		}
		out = append(out, name)
	}
	return strings.Join(out, "\n")
}

type embed struct {
	Color     int           `json:"color"`
	Author    embedAuthor   `json:"author"`
	Title     string        `json:"title"`
	URL       string        `json:"url,omitempty"`
	Fields    []embedField  `json:"fields,omitempty"`
	Thumbnail *embedPicture `json:"thumbnail,omitempty"`
	Timestamp string        `json:"timestamp"`

	Description string `json:"description,omitempty"`
}

type embedAuthor struct {
	Name string `json:"name"`
	Icon string `json:"icon_url"`
}

type embedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

type embedPicture struct {
	URL string `json:"url"`
}

// plain keeps Discord from reading a style in a text.
var plain = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, "[", `\[`, "<", `\<`, "#", `\#`, "> ", `\> `)

// discordEmbed stays within the limits of Discord, which refuses the rest.
func discordEmbed(m Message) embed {
	color, _ := strconv.ParseInt(strings.TrimPrefix(m.Color, "#"), 16, 32)
	names := make([]string, len(m.Names))
	for i, name := range m.Names {
		names[i] = strings.ReplaceAll(name, "`", "'")
	}
	e := embed{
		Color: int(color), Author: embedAuthor{m.Event, images + "icon.png"}, URL: m.Link,
		Title:       cut(plain.Replace(m.Title), 250),
		Description: strings.Trim(cut(plain.Replace(m.Text), 2000)+"\n"+list(names, "`"), "\n"),
		Timestamp:   time.Unix(m.At, 0).UTC().Format(time.RFC3339),
	}
	for _, d := range m.Details {
		e.Fields = append(e.Fields, embedField{d.Name, plain.Replace(d.Value), true})
	}
	if m.Poster != "" {
		e.Thumbnail = &embedPicture{m.Poster}
	}
	return e
}

// render returns the body and the headers of a request.
func render(to string, m Message) ([]byte, map[string]string) {
	head := map[string]string{"Content-Type": "application/json"}
	var body []byte
	switch to {
	case alertDiscord: // the name of a torrent must not call everyone
		body, _ = json.Marshal(map[string]any{
			"username": "Conveyarr", "avatar_url": images + "icon.png", "embeds": []embed{discordEmbed(m)},
			"allowed_mentions": map[string]any{"parse": []string{}},
		})
	case alertNtfy:
		body = []byte(m.Message)
		head = map[string]string{"Content-Type": "text/plain; charset=utf-8", "Title": mime.BEncoding.Encode("utf-8", m.Event), "Icon": images + "icon.png", "Click": m.Link, "Attach": m.Poster}
		for _, k := range kinds {
			if k.id == m.Kind {
				head["Tags"] = k.tag
			}
		}
		switch m.Kind {
		case AlertAdded:
			head["Priority"] = "low"
		case AlertProblem:
			head["Priority"] = "high"
		}
	case alertWebhook:
		body, _ = json.Marshal(m)
	}
	return body, head
}

// refusal is the answer of a service that did not take an alert.
type refusal struct {
	code int
	wait time.Duration
}

func (r refusal) Error() string {
	if r.code == http.StatusTooManyRequests {
		return "trop d’alertes en peu de temps, réessaie dans un instant"
	}
	return fmt.Sprintf("alerte refusée (erreur %d), vérifie l’adresse", r.code)
}

// send never puts the address in its errors: it gives access to the channel.
func send(ctx context.Context, to, address string, m Message) error {
	if err := CheckAlertURL(to, address); to == "" || err != nil && address == "" {
		return cmp.Or(err, errors.New("choisis où envoyer les alertes"))
	}
	body, head := render(to, m)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", address, bytes.NewReader(body))
	if err != nil {
		return errors.New("adresse des alertes invalide")
	}
	for name, value := range head {
		if value != "" {
			req.Header.Set(name, value)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("adresse des alertes injoignable : %w", err)
	}
	res.Body.Close()
	if res.StatusCode/100 == 2 {
		return nil
	}
	wait, _ := strconv.ParseFloat(res.Header.Get("Retry-After"), 64)
	return refusal{res.StatusCode, time.Duration(max(0, min(wait, 600)) * float64(time.Second))}
}

// send puts an alert in the queue. A season would otherwise exceed the pace that
// Discord accepts.
func (e *Engine) send(n notice) {
	n.At = time.Now().Unix()
	b := &e.alerts
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.queue) >= 200 {
		slog.Warn("trop d’alertes en attente, celle-ci n’est pas envoyée", "sujet", n.Kind)
		return
	}
	b.queue = append(b.queue, n)
	if !b.sending {
		b.sending = true
		e.wg.Go(e.sendQueue)
	}
}

func (e *Engine) sendQueue() {
	b := &e.alerts
	for {
		b.mu.Lock()
		if len(b.queue) == 0 || e.ctx.Err() != nil {
			b.sending = false
			b.mu.Unlock()
			return
		}
		n := b.queue[0]
		b.queue = b.queue[1:]
		b.mu.Unlock()
		e.deliver(n)
	}
}

func (e *Engine) deliver(n notice) {
	var media arr.Media
	if n.FailedHash != "" {
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		active := n.App.CanRedownload(ctx, n.FailedHash, n.Added)
		cancel()
		if active {
			n.Text = strings.TrimSuffix(n.Text, ".") + ".\nLa recherche automatique est active dans " + n.App.Name + "."
		}
	}
	if set := e.Config.Get(); n.App.ID != "" && set.AlertNames {
		ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
		media, _ = n.App.Media(ctx, n.Release) // the alert does without it
		cancel()
	}
	var err error
	for _, wait := range []time.Duration{0, 10 * time.Second, time.Minute} {
		var r refusal
		if errors.As(err, &r) {
			if r.code/100 == 4 && r.code != http.StatusTooManyRequests {
				break
			}
			wait = cmp.Or(r.wait, wait)
		}
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(wait):
		}
		set := e.Config.Get() // the user may have corrected the address
		if set.AlertTo == "" {
			return
		}
		if err = send(e.ctx, set.AlertTo, set.AlertURL, n.message(set, media)); err == nil {
			return
		}
	}
	slog.Warn("alerte non envoyée", "sujet", n.Kind, "err", err)
}

// Preview returns an invented alert, as these settings would send it.
func Preview(kind string, set Settings) (Message, bool) {
	now := time.Now()
	const release = "Le.Grand.Convoyeur.2026.MULTi.1080p.WEB.x265-DEMO"
	it := &Item{Name: release, TotalSize: 8.4e9, LocalStartAt: now.Add(-4 * time.Minute), DoneAt: now, Error: "aucune progression sur TorBox pendant 60 min de suivi", ErrorKind: FailStalled}
	n := notice{Kind: kind}
	switch kind {
	case AlertAdded, AlertFinished, AlertImported, AlertFailed:
		n = step(kind, it, "TorBox", arr.Instance{ID: "demo", Name: "Radarr"}, set)
	case AlertShared:
		n.Title, n.Names = "Partage terminé sur TorBox", []string{withRatio(release, 2.14), withRatio("Les.Veilleurs.S01.MULTi.1080p.WEB.x264-DEMO", 1.36)}
	case AlertExpiry:
		n.Title, n.Names = "TorBox va supprimer un torrent d’ici trois jours", []string{release}
	case AlertFull:
		n.Title = "TorBox est plein, 2 transferts attendent une place"
	case AlertSubscription:
		n.Title = "Ton abonnement TorBox expire d’ici 7 jours"
		return n.message(set, arr.Media{}), true
	case AlertProblem:
		n.Title = "Radarr ne répond plus, les imports attendent"
	default:
		return Message{}, false
	}
	return n.message(set, arr.Media{Title: "Le Grand Convoyeur (2026)", Quality: "WEBDL-1080p", Poster: images + "affiche.png"}), true
}

// TestAlert sends an example, without keeping it.
func (e *Engine) TestAlert(ctx context.Context, to, address, kind string, set Settings) error {
	m, ok := Preview(kind, set)
	if !ok {
		return errors.New("alerte inconnue")
	}
	m.Event = "Essai : " + m.Event
	return send(ctx, to, address, m)
}
