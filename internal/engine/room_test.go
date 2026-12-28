package engine_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func (r *rig) alert(kind, text string) func() bool {
	return func() bool {
		return slices.ContainsFunc(r.eng.Alerts(), func(a engine.Alert) bool {
			return a.Kind == kind && strings.Contains(a.Text+strings.Join(a.Names, "\n"), text)
		})
	}
}

func crowded(s *engine.Settings) { s.RemoveRemote, s.SeedHours, s.MakeRoom = true, 72, true }

func TestRoomOnTorBox(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onTorBox(s); crowded(s) })
	r.fake.Slots = 1
	r.finish("SLOW.first.mkv")
	r.finish("SLOW.second.mkv")
	if s := r.shared("SLOW.first.mkv"); s.State != "kept" || !s.Managed || s.Until == 0 {
		t.Errorf("the first one lost more than its place: %+v", s)
	}
	if !r.alert(engine.AlertShared, "SLOW.first.mkv")() || r.alert(engine.AlertFull, "")() {
		t.Error("wrong alerts:", r.eng.Alerts())
	}
}

func TestRoomOnDebridLink(t *testing.T) {
	r := newRig(t, crowded)
	r.fake.Slots = 2
	first := r.finish("SLOW.first.mkv")
	r.finish("SLOW.listed.mkv")
	if err := r.eng.Delete(first, false); err != nil {
		t.Fatal(err)
	}
	r.finish("SLOW.second.mkv")
	if !r.left("SLOW.first.mkv")() || r.left("SLOW.listed.mkv")() || !r.alert(engine.AlertShared, "SLOW.first.mkv")() {
		t.Error("wrong torrent removed:", r.fake.Names(), r.eng.Alerts())
	}
}

func TestNoRoomWithoutTheSetting(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) { onTorBox(s); crowded(s); s.MakeRoom = false })
	r.fake.Slots = 1
	r.finish("SLOW.first.mkv")
	r.seed("SLOW.second.mkv", 1000)
	r.add("SLOW.second.mkv")
	r.until("alert", 40*time.Second, r.alert(engine.AlertFull, "TorBox est plein, 1 transfert attend une place"))
	r.until("fresh list", 35*time.Second, func() bool { return r.shared("SLOW.first.mkv").State == "sharing" })
	if n := r.eng.NewAlerts(); n != 1 {
		t.Error("new alerts:", n)
	}
}

func TestAlertAtTheEndOfASharing(t *testing.T) {
	var mu sync.Mutex
	sent := map[string][]string{}
	service := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		var m engine.Message
		json.NewDecoder(req.Body).Decode(&m)
		mu.Lock()
		defer mu.Unlock()
		for _, name := range append(m.Names, m.Title) {
			name, _, _ = strings.Cut(name, " (ratio")
			sent[name] = append(sent[name], m.Kind)
		}
	}))
	defer service.Close()
	r := newRig(t, func(s *engine.Settings) {
		onTorBox(s)
		crowded(s)
		s.AlertTo, s.AlertURL, s.AlertSend, s.AlertNames = "webhook", service.URL+"/hook", engine.AlertKinds(), true
	})
	r.fake.Ratio = 2
	hash := r.finish("SLOW.shared.mkv")
	r.finish("Quick.mkv")
	r.ok(r.eng.SetPlan(t.Context(), on(r.shared("SLOW.shared.mkv")), engine.Plan{Mode: engine.PlanRatio, Ratio: 1.5}))
	r.until("alert", 20*time.Second, r.alert(engine.AlertShared, "SLOW.shared.mkv (ratio 2,00)"))
	r.until("messages", 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Equal(sent["SLOW.shared.mkv"], []string{"added", "finished", "shared"}) && slices.Equal(sent["Quick.mkv"], []string{"added", "finished"})
	})
	if !r.left("SLOW.shared.mkv")() || hash == "" {
		t.Error("the torrent is still there")
	}
	id := r.eng.Alerts()[0].ID
	r.eng.SeeAlerts(id)
	r.stop()
	r.start(nil)
	if n := r.eng.NewAlerts(); n != 0 || len(r.eng.Alerts()) == 0 {
		t.Error("alerts after a restart:", n, r.eng.Alerts())
	}
}

func TestAlertBeforeAnExpiry(t *testing.T) {
	r := newRig(t, func(s *engine.Settings) {
		onTorBox(s)
		s.OtherDebrids = map[string]engine.DebridAccess{"debridlink": {Key: "test"}}
	})
	r.seed("EXPIRING.one.mkv", 1000)
	r.seed("Later.mkv", 1000)
	r.put(0, "EXPIRING.one.mkv")
	r.put(0, "Later.mkv")
	r.stop() // the next check is an hour away
	r.start(onTorBox)
	r.until("alert", 20*time.Second, r.alert(engine.AlertExpiry, "EXPIRING.one.mkv"))
	r.stop()
	r.start(onTorBox)
	time.Sleep(4 * time.Second)
	if a := r.eng.Alerts(); len(a) != 1 || len(a[0].Names) != 1 {
		t.Error("wrong alerts:", a)
	}
}
