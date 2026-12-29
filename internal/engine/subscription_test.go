package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

func TestSubscriptionAlerts(t *testing.T) {
	const day = 86400
	left, plan := 8*day, 1
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"success":true,"value":{"username":"demo","accountType":%d,"premiumLeft":%d}}`, plan, left)
	})
	e.Config.s.AlertSubscription = true
	check := func(seconds, want int, text string) {
		t.Helper()
		left = seconds
		restarted, err := New(e.db, e.Config, e.Services(), nil, e.root)
		if err != nil {
			t.Fatal(err)
		}
		restarted.ctx = t.Context()
		restarted.watch(restarted.boxes[0])
		a := restarted.Alerts()
		if len(a) != want || want > 0 && (a[0].Kind != AlertSubscription || !strings.Contains(a[0].Text, text) || !strings.Contains(a[0].Text, "Debrid-Link")) {
			t.Errorf("%d seconds left: got %v, want %d alerts, last about %q", seconds, a, want, text)
		}
	}
	check(7*day+1, 0, "")
	check(0, 0, "")
	plan = 0
	check(day, 0, "")
	plan = 2
	check(day, 0, "")
	plan = 1
	check(7*day, 1, "7 jours")
	check(7*day-2, 1, "7 jours")
	check(day, 2, "24 heures")
	check(day-2, 2, "24 heures")
}

func TestSubscriptionSentWithoutJournal(t *testing.T) {
	address, got := receiver(t, nil)
	until := time.Now().Add(20 * time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"success":true,"data":{"id":42,"plan":1,"premium_expires_at":%q}}`, until.Format(time.RFC3339))
	}))
	defer srv.Close()
	e := accountEngine(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":{"username":"demo","accountType":1,"premiumLeft":72000}}`)
	})
	box := &seedbox{dl: torbox.New(srv.URL).ForAccount("test"), account: "box"}
	s := &e.Config.s
	s.AlertTo, s.AlertURL, s.AlertSend = "webhook", address, []string{AlertSubscription}
	e.watch(e.boxes[0])
	e.watch(box)
	e.wg.Wait()
	if len(e.Alerts()) != 0 || len(got) != 2 {
		t.Fatal(e.Alerts(), len(got))
	}
	for _, name := range []string{"Debrid-Link", "TorBox"} {
		if m := next(t, got); m.Kind != AlertSubscription || !strings.Contains(m.Title, name) || !strings.Contains(m.Title, "24 heures") {
			t.Error(m)
		}
	}
	until = until.Add(2 * time.Hour) // a new expiry within the same day
	box.nextPlan = time.Time{}
	e.watch(box)
	e.wg.Wait()
	if len(got) != 1 {
		t.Error("missed the new expiry")
	}
}

func TestCooldownRetry(t *testing.T) {
	for _, pause := range []time.Duration{5 * time.Minute, 12 * time.Hour} {
		e := fileEngine(t)
		until := time.Now().Add(pause).Truncate(time.Second)
		it := &Item{Hash: strings.Repeat("a", 40), Phase: Pending}
		b := e.boxes[0]
		err := e.submissionError(b, it, &debrid.Error{Code: "maxTorrent", RetryAt: until}, e.Config.Get(), true)
		if err != nil || e.view(it).RetryAt != until.Unix() || b.quota.Until.Unix() != until.Unix() {
			t.Error(err, it.nextTry, b.quota.Until, until)
		}
	}
}
