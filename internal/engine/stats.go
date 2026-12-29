package engine

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

// Flow sums up what one application received through one service.
type Flow struct {
	Provider string `json:"provider"`
	App      string `json:"app"` // its name or the category, empty for neither
	Received int64  `json:"received"`
	Done     int    `json:"done"`
	Failed   int    `json:"failed"`
}

// Finished is a transfer whose files have arrived.
type Finished struct {
	Source   string `json:"source,omitempty"`
	At       int64  `json:"at"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Provider string `json:"provider"`
	App      string `json:"app"`
	Cached   bool   `json:"cached,omitempty"`
	Seconds  int64  `json:"seconds"` // since it was added
}

// hourStats is what happened during one hour, as saved.
type hourStats struct {
	Flows    []Flow           `json:"flows,omitempty"`
	Sent     map[string]int64 `json:"sent,omitempty"` // by service
	Peak     int64            `json:"peak,omitempty"` // bytes per second
	Busy     float64          `json:"busy,omitempty"` // seconds of download
	Finished []Finished       `json:"finished,omitempty"`
}

func (h *hourStats) flow(provider, app string) *Flow {
	i := slices.IndexFunc(h.Flows, func(f Flow) bool { return f.Provider == provider && f.App == app })
	if i < 0 {
		i, h.Flows = len(h.Flows), append(h.Flows, Flow{Provider: provider, App: app})
	}
	return &h.Flows[i]
}

// Speed is what aria2 received at some time.
type Speed struct {
	At    int64 `json:"at"` // milliseconds
	Speed int64 `json:"speed"`
}

// meter holds the hour in progress. It is guarded by the lock of the engine.
type meter struct {
	hour    int64 // since 1970
	stats   hourStats
	changed bool
	savedAt time.Time

	got    int64 // since the last tick
	tickAt time.Time
	speeds []Speed // the last minutes
}

func thisHour() int64 { return time.Now().Unix() / 3600 }

func (e *Engine) openStats() error {
	if found, err := e.db.GetMeta("statsSince", new(int64)); err != nil {
		return err
	} else if !found {
		if err := e.db.PutMeta("statsSince", time.Now().Unix()); err != nil {
			return err
		}
	}
	e.meter.hour = thisHour()
	return e.db.EachHour(e.meter.hour, func(_ int64, raw []byte) error { return json.Unmarshal(raw, &e.meter.stats) })
}

// stats returns the hour in progress, to be changed.
func (e *Engine) stats() *hourStats {
	if hour := thisHour(); hour != e.meter.hour {
		e.saveStats()
		e.meter.hour, e.meter.stats = hour, hourStats{}
	}
	e.meter.changed = true
	return &e.meter.stats
}

func (e *Engine) saveStats() {
	if !e.meter.changed {
		return
	}
	if err := e.db.PutHour(e.meter.hour, e.meter.stats); err != nil {
		slog.Error("sauvegarde des statistiques impossible", "err", err)
	}
	e.meter.changed, e.meter.savedAt = false, time.Now()
}

// origin returns the service and the application of a transfer.
func (e *Engine) origin(it *Item) (provider, app string) {
	if b := e.seedbox(it.Account); b != nil {
		provider = b.dl.ID()
	}
	if inst, ok := it.importer(e.Config.Get()); ok {
		return provider, inst.Name
	}
	return provider, it.Category
}

// received counts what aria2 has written since the last tick.
func (e *Engine) received(it *Item, f *File, completed int64) {
	n := completed - f.Completed
	if f.resumed { // the first progress includes what was there before the start
		f.resumed = false
		return
	}
	if n > 0 {
		e.stats().flow(e.origin(it)).Received += n
		e.meter.got += n
	}
}

// measure ends a tick of aria2.
func (e *Engine) measure() {
	m, now := &e.meter, time.Now()
	var speed int64
	for _, it := range e.items {
		for _, f := range it.Files {
			speed += f.speed
		}
		e.countFailed(it)
	}
	if elapsed := now.Sub(m.tickAt); !m.tickAt.IsZero() && (speed > 0 || m.got > 0) {
		h := e.stats()
		h.Busy += min(elapsed, time.Minute).Seconds()
		h.Peak = max(h.Peak, speed)
		if elapsed >= time.Second { // aria2 gives no speed for a file that ends within a tick
			h.Peak = max(h.Peak, int64(float64(m.got)/elapsed.Seconds()))
		}
	}
	m.got, m.tickAt = 0, now
	m.speeds = append(slices.DeleteFunc(m.speeds, func(s Speed) bool { return now.UnixMilli()-s.At > 180_000 }), Speed{now.UnixMilli(), speed})
	if now.Sub(m.savedAt) > time.Minute {
		e.saveStats()
	}
}

// countFailed counts a failure once, as soon as it is saved: the application may
// remove the transfer before the next tick.
func (e *Engine) countFailed(it *Item) {
	if it.Phase == Failed && !it.counted {
		e.stats().flow(e.origin(it)).Failed++
		e.tellStep(AlertFailed, it)
	}
	it.counted = it.Phase == Failed
}

func (e *Engine) countFinished(it *Item) {
	provider, app := e.origin(it)
	total, _ := it.size()
	h := e.stats()
	h.flow(provider, app).Done++
	h.Finished = append(h.Finished, Finished{
		Source: it.Source, At: it.DoneAt.Unix(), Name: it.Name, Size: total, Provider: provider, App: app, Cached: it.Cached,
		Seconds: int64(it.DoneAt.Sub(it.attemptStart()).Seconds()),
	})
	e.saveStats()
}

func uploaded(t debrid.Torrent) int64 {
	return cmp.Or(t.Uploaded, int64(t.Ratio*float64(t.TotalSize)))
}

// countSent compares two lists of an account. What a torrent had sent before its
// first list may be old, so it does not count.
func (e *Engine) countSent(b *seedbox, rows []debrid.Torrent) {
	sent, total := make(map[string]int64, len(rows)), int64(0)
	for _, t := range rows {
		hash, n := strings.ToLower(t.Hash), uploaded(t)
		if before, known := b.seen.sent[hash]; known {
			total += max(0, n-before)
		}
		sent[hash] = n
	}
	b.seen.sent = sent
	if total > 0 {
		h := e.stats()
		if h.Sent == nil {
			h.Sent = map[string]int64{}
		}
		h.Sent[b.dl.ID()] += total
	}
}

// Speeds returns those of the last three minutes.
func (e *Engine) Speeds() []Speed {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Speed{}, e.meter.speeds...)
}

// Bar is a part of a period.
type Bar struct {
	At       int64 `json:"at"`
	Received int64 `json:"received"`
	Sent     int64 `json:"sent"`
}

// Totals are the main numbers of a period.
type Totals struct {
	Received int64 `json:"received"` // on this server
	Sent     int64 `json:"sent"`     // by the services, to the other peers
	Done     int   `json:"done"`
	Failed   int   `json:"failed"`
}

func (t *Totals) add(h hourStats) (received, sent int64) {
	for _, f := range h.Flows {
		received += f.Received
		t.Done += f.Done
		t.Failed += f.Failed
	}
	for _, n := range h.Sent {
		sent += n
	}
	t.Received += received
	t.Sent += sent
	return received, sent
}

// Stats sums up a period.
type Stats struct {
	Totals
	Period string `json:"period"`
	Since  int64  `json:"since"` // start of the measures
	Step   string `json:"step"`  // of the bars
	Bars   []Bar  `json:"bars"`

	Peak    int64            `json:"peak"`
	Busy    float64          `json:"busy"`
	Cached  int              `json:"cached"`
	Seconds int64            `json:"seconds"` // average of the finished transfers
	Flows   []Flow           `json:"flows"`
	BySent  map[string]int64 `json:"bySent"`
	Biggest []Finished       `json:"biggest"`
	// Before is the period of the same length that comes first, if it was measured.
	Before *Totals `json:"before,omitempty"`
}

// The bars of the periods.
const (
	stepHour  = "hour"
	stepDay   = "day"
	stepMonth = "month"
)

// ErrPeriod means that Stats does not know the period.
var ErrPeriod = errors.New("période inconnue")

// bars returns the start of each bar, on the calendar of now.
func bars(period string, since, now time.Time) (step string, starts []time.Time, err error) {
	y, m, d := now.Date()
	day := func(back int) time.Time { return time.Date(y, m, d-back, 0, 0, 0, 0, now.Location()) }
	month := func(back int) time.Time { return time.Date(y, m-time.Month(back), 1, 0, 0, 0, 0, now.Location()) }
	n, at := 0, day
	switch period {
	case "day":
		step, n = stepHour, 24
		at = func(back int) time.Time { return now.Truncate(time.Hour).Add(-time.Duration(back) * time.Hour) }
	case "week":
		step, n = stepDay, 7
	case "month":
		step, n = stepDay, 30
	case "year":
		step, n = stepDay, 52*7
	case "all":
		if step, n = stepDay, 30; day(91).After(since) {
			step, n, at = stepMonth, 1, month
		}
		for at(n - 1).After(since) {
			n++
		}
	default:
		return "", nil, ErrPeriod
	}
	for i := n - 1; i >= 0; i-- {
		starts = append(starts, at(i))
	}
	return step, starts, nil
}

// Stats sums up the last "day", "week", "month" or "year", or "all" the time, on
// the calendar of loc.
func (e *Engine) Stats(period string, loc *time.Location) (Stats, error) {
	s := Stats{Period: period, Flows: []Flow{}, BySent: map[string]int64{}, Biggest: []Finished{}}
	if _, err := e.db.GetMeta("statsSince", &s.Since); err != nil {
		return s, err
	}
	now := time.Now().In(loc)
	step, starts, err := bars(period, time.Unix(s.Since, 0), now)
	if err != nil {
		return s, err
	}
	s.Step = step
	for _, at := range starts {
		s.Bars = append(s.Bars, Bar{At: at.Unix()})
	}
	from := s.Bars[0].At
	first := 2*from - now.Unix()
	if period == "all" {
		first = from
	} else if s.Since <= first {
		s.Before = &Totals{}
	}

	e.mu.Lock()
	e.saveStats()
	e.mu.Unlock()
	var all hourStats
	bar := 0
	err = e.db.EachHour(first/3600, func(hour int64, raw []byte) error {
		var h hourStats
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		if hour*3600 < from {
			if s.Before != nil {
				s.Before.add(h)
			}
			return nil
		}
		for bar+1 < len(s.Bars) && s.Bars[bar+1].At <= hour*3600 {
			bar++
		}
		received, sent := s.add(h)
		s.Bars[bar].Received += received
		s.Bars[bar].Sent += sent
		s.Peak = max(s.Peak, h.Peak)
		s.Busy += h.Busy
		for _, f := range h.Flows {
			sum := all.flow(f.Provider, f.App)
			sum.Received += f.Received
			sum.Done += f.Done
			sum.Failed += f.Failed
		}
		for id, n := range h.Sent {
			s.BySent[id] += n
		}
		for _, f := range h.Finished {
			s.Seconds += f.Seconds
			if f.Cached {
				s.Cached++
			}
		}
		s.Biggest = append(s.Biggest, h.Finished...)
		return nil
	})
	if err != nil {
		return s, err
	}
	if n := len(s.Biggest); n > 0 {
		s.Seconds /= int64(n)
	}
	s.Flows = append(s.Flows, all.Flows...)
	slices.SortFunc(s.Flows, func(a, b Flow) int { return cmp.Compare(b.Received, a.Received) })
	slices.SortStableFunc(s.Biggest, func(a, b Finished) int { return cmp.Compare(b.Size, a.Size) })
	s.Biggest = s.Biggest[:min(len(s.Biggest), 10)]
	return s, nil
}
