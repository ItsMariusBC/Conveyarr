package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// The kinds of Alert, which the user can turn off one by one.
const (
	AlertShared = "shared" // a sharing has ended
	AlertExpiry = "expiry" // a service will soon delete a torrent
	AlertFull   = "full"   // an account has reached its limit, or will soon
)

// The services that can receive the alerts.
const (
	alertDiscord = "discord"
	alertNtfy    = "ntfy"
	alertWebhook = "webhook"
)

// Alert is something the user may want to act on.
type Alert struct {
	ID    int64    `json:"id"`
	At    int64    `json:"at"`
	Kind  string   `json:"kind"`
	Text  string   `json:"text"`
	Names []string `json:"names,omitempty"` // of the torrents
}

type alertBook struct {
	mu   sync.Mutex
	List []Alert // the last ones, the newest first
	Seen int64   // the ID of the last one that the user has seen
	Told map[string]time.Time
}

func (s Settings) wants(kind string) bool {
	switch kind {
	case AlertShared:
		return s.AlertShared
	case AlertExpiry:
		return s.AlertExpiry
	case AlertFull:
		return s.AlertFull
	}
	return false
}

// tellOnce does not repeat the alert of a key before some time.
func (e *Engine) tellOnce(key string, again time.Duration, kind, text string, names ...string) {
	if !e.Config.Get().wants(kind) {
		return
	}
	if e.untold(key, again) {
		e.tell(kind, text, names...)
	}
}

func (e *Engine) untold(key string, again time.Duration) bool {
	b := &e.alerts
	b.mu.Lock()
	defer b.mu.Unlock()
	if time.Since(b.Told[key]) < again {
		return false
	}
	if b.Told == nil {
		b.Told = map[string]time.Time{}
	}
	maps.DeleteFunc(b.Told, func(_ string, at time.Time) bool { return time.Since(at) > 60*24*time.Hour })
	b.Told[key] = time.Now()
	return true
}

func (e *Engine) tell(kind, text string, names ...string) {
	set := e.Config.Get()
	if !set.wants(kind) {
		return
	}
	b := &e.alerts
	b.mu.Lock()
	a := Alert{ID: 1, At: time.Now().Unix(), Kind: kind, Text: text, Names: names}
	if len(b.List) > 0 {
		a.ID = b.List[0].ID + 1
	}
	b.List = append([]Alert{a}, b.List[:min(len(b.List), 199)]...)
	e.saveAlerts()
	b.mu.Unlock()
	if set.AlertTo == "" {
		return
	}
	e.wg.Go(func() {
		var err error
		for _, wait := range []time.Duration{0, 10 * time.Second, time.Minute} {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(wait):
			}
			if err = sendAlert(e.ctx, set.AlertTo, set.AlertURL, a); err == nil {
				return
			}
		}
		slog.Warn("alerte non envoyée", "vers", set.AlertTo, "err", err)
	})
}

// saveAlerts is called with the lock of the book held.
func (e *Engine) saveAlerts() {
	if err := e.db.PutMeta("alerts", &e.alerts); err != nil {
		slog.Error("sauvegarde des alertes impossible", "err", err)
	}
}

// Alerts returns the last ones, the newest first.
func (e *Engine) Alerts() []Alert {
	e.alerts.mu.Lock()
	defer e.alerts.mu.Unlock()
	return append([]Alert{}, e.alerts.List...)
}

// NewAlerts counts those that the user has not seen.
func (e *Engine) NewAlerts() int {
	e.alerts.mu.Lock()
	defer e.alerts.mu.Unlock()
	n := slices.IndexFunc(e.alerts.List, func(a Alert) bool { return a.ID <= e.alerts.Seen })
	if n < 0 {
		return len(e.alerts.List)
	}
	return n
}

// SeeAlerts remembers that the user has seen the alerts up to this one.
func (e *Engine) SeeAlerts(id int64) {
	e.alerts.mu.Lock()
	defer e.alerts.mu.Unlock()
	if len(e.alerts.List) > 0 && id > e.alerts.Seen {
		e.alerts.Seen = min(id, e.alerts.List[0].ID)
		e.saveAlerts()
	}
}

// CheckAlertURL returns an error that the user can understand.
func CheckAlertURL(to, address string) error {
	u, err := url.Parse(address)
	switch {
	case to == "":
		return nil
	case to != alertDiscord && to != alertNtfy && to != alertWebhook:
		return errors.New("destination des alertes inconnue")
	case address == "":
		return errors.New("il manque l’adresse où envoyer les alertes")
	case err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https":
		return errors.New("l’adresse des alertes doit commencer par https:// ou http://")
	case to == alertDiscord && !strings.Contains(u.Path, "/api/webhooks/"):
		return errors.New("ce n’est pas l’adresse d’un webhook Discord, elle contient « /api/webhooks/ »")
	case to == alertNtfy && strings.Trim(u.Path, "/") == "":
		return errors.New("il manque le nom du sujet ntfy à la fin de l’adresse")
	}
	return nil
}

// TestAlert sends an example, without keeping it.
func (e *Engine) TestAlert(ctx context.Context, to, address string) error {
	return sendAlert(ctx, to, address, Alert{At: time.Now().Unix(), Kind: "test", Text: "Essai réussi, tes alertes arriveront ici"})
}

func (a Alert) message() string {
	var out strings.Builder
	out.WriteString(a.Text)
	for i, name := range a.Names {
		if i == 10 {
			fmt.Fprintf(&out, "\n… et %d de plus", len(a.Names)-i)
			break
		}
		if r := []rune(name); len(r) > 150 {
			name = string(r[:150]) + "…"
		}
		out.WriteString("\n- " + name)
	}
	return out.String()
}

// sendAlert never puts the address in its errors: it gives access to the
// channel.
func sendAlert(ctx context.Context, to, address string, a Alert) error {
	var body []byte
	ctype := "application/json"
	switch to {
	case alertDiscord: // the name of a torrent must not call everyone
		body, _ = json.Marshal(map[string]any{"content": "**Conveyarr** " + a.message(), "allowed_mentions": map[string]any{"parse": []string{}}})
	case alertNtfy:
		body, ctype = []byte(a.message()), "text/plain; charset=utf-8"
	case alertWebhook:
		body, _ = json.Marshal(map[string]any{"title": "Conveyarr", "message": a.message(), "kind": a.Kind, "text": a.Text, "names": append([]string{}, a.Names...), "at": a.At})
	default:
		return errors.New("destination des alertes inconnue")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", address, bytes.NewReader(body))
	if err != nil {
		return errors.New("adresse des alertes invalide")
	}
	req.Header.Set("Content-Type", ctype)
	if to == alertNtfy {
		req.Header.Set("Title", "Conveyarr")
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
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("alerte refusée (erreur %d), vérifie l’adresse", res.StatusCode)
	}
	return nil
}

// counters are the limits whose use Conveyarr follows.
var counters = []struct{ name, label string }{
	{"dayCount", "des torrents du jour"}, {"daySize", "du volume du jour"},
	{"monthCount", "des torrents du mois"}, {"monthSize", "du volume du mois"},
}

// watch looks for what will soon happen on an account, even when nobody has the
// interface open.
func (e *Engine) watch(b *seedbox) {
	set := e.Config.Get()
	if set.DebridKey == "" {
		return
	}
	now := time.Now()
	e.mu.Lock()
	dl := b.dl
	// Only the services that can protect a torrent say when it expires.
	expiry := set.AlertExpiry && now.After(b.nextExpiry) && slices.Contains(dl.Actions(), debrid.ActionEdit)
	if expiry {
		b.nextExpiry = now.Add(time.Hour)
	}
	quota := set.AlertFull && now.After(b.nextQuota)
	if quota {
		b.nextQuota = now.Add(30 * time.Minute)
	}
	e.mu.Unlock()
	if expiry {
		e.watchExpiry(b, dl, set)
	}
	if !quota {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	limits, err := dl.Limits(ctx)
	if err != nil {
		return
	}
	if len(limits) == 0 { // this service has no counter
		e.mu.Lock()
		b.nextQuota = now.Add(24 * time.Hour)
		e.mu.Unlock()
	}
	for _, c := range counters {
		if l := limits[c.name]; l.Value > 0 && l.Current >= l.Value*0.9 {
			e.tellOnce("quota:"+b.account+":"+c.name, 20*time.Hour, AlertFull, fmt.Sprintf("%s est presque à sa limite, %d %% %s", dl.Name(), int(min(100, l.Current*100/l.Value)), c.label))
		}
	}
}

func (e *Engine) watchExpiry(b *seedbox, dl debrid.Client, set Settings) {
	rows, err := e.listing(e.ctx, b, time.Hour)
	if err != nil {
		return
	}
	const notice = 3 * 24 * time.Hour
	var names []string
	key := "expiry:" + b.account + ":"
	e.mu.Lock()
	for _, t := range rows {
		left := time.Until(time.Unix(t.Expires, 0))
		if t.Expires == 0 || t.Protected || left < 0 || left > notice {
			continue
		}
		if s := e.shared(b, t, set); s.Until > 0 && s.Until <= t.Expires {
			continue // Conveyarr removes it before
		}
		if e.untold(key+strings.ToLower(t.Hash), 60*24*time.Hour) {
			names = append(names, cmp.Or(t.Name, t.Hash))
		}
	}
	e.mu.Unlock()
	if len(names) == 1 {
		e.tell(AlertExpiry, dl.Name()+" va supprimer un torrent d’ici trois jours", names...)
	} else if len(names) > 1 {
		e.tell(AlertExpiry, fmt.Sprintf("%s va supprimer %d torrents d’ici trois jours", dl.Name(), len(names)), names...)
	}
}
