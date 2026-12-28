package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

const logMax = 500

// LogLine is one line of the journal.
type LogLine struct {
	ID      uint64      `json:"id"` // without gaps
	Time    int64       `json:"time"`
	Level   string      `json:"level"`
	Text    string      `json:"text"`
	Details [][2]string `json:"details,omitempty"` // names and values
}

// Logs is a slog handler that also keeps the last lines for the interface.
type Logs struct {
	next  slog.Handler
	attrs []slog.Attr
	ring  *ring
}

type ring struct {
	mu    sync.Mutex
	lines []LogLine
	last  uint64 // number of the last line
	saved uint64 // and of the last one in the database
}

func (r *ring) add(lines ...LogLine) {
	for _, l := range lines {
		r.last++
		l.ID = r.last
		r.lines = append(r.lines, l)
	}
	if n := len(r.lines); n > logMax {
		r.lines = slices.Clone(r.lines[n-logMax:])
	}
}

// NewLogs wraps a handler.
func NewLogs(next slog.Handler) *Logs { return &Logs{next: next, ring: &ring{}} }

// Enabled implements slog.Handler.
func (l *Logs) Enabled(ctx context.Context, lv slog.Level) bool { return l.next.Enabled(ctx, lv) }

// Handle implements slog.Handler.
func (l *Logs) Handle(ctx context.Context, r slog.Record) error {
	line := LogLine{Time: time.Now().Unix(), Level: strings.ToLower(r.Level.String()), Text: r.Message}
	add := func(a slog.Attr) bool {
		line.Details = append(line.Details, [2]string{a.Key, a.Value.String()})
		return true
	}
	for _, a := range l.attrs {
		add(a)
	}
	r.Attrs(add)
	l.ring.mu.Lock()
	l.ring.add(line)
	l.ring.mu.Unlock()
	return l.next.Handle(ctx, r)
}

// WithAttrs implements slog.Handler.
func (l *Logs) WithAttrs(as []slog.Attr) slog.Handler {
	return &Logs{next: l.next.WithAttrs(as), attrs: append(slices.Clone(l.attrs), as...), ring: l.ring}
}

// WithGroup implements slog.Handler.
func (l *Logs) WithGroup(name string) slog.Handler {
	return &Logs{next: l.next.WithGroup(name), attrs: l.attrs, ring: l.ring}
}

// Keep puts the lines of the previous runs before the new ones, then saves
// these every few seconds: many are written under a lock, which cannot wait for
// the disk. The returned function saves the last ones, before the database closes.
func (l *Logs) Keep(db *store.Store) (stop func()) {
	var old []LogLine
	err := db.EachLog(func(raw []byte) error {
		var line LogLine
		if err := json.Unmarshal(raw, &line); err != nil {
			return err
		}
		old = append(old, line)
		return nil
	})
	l.ring.mu.Lock()
	early := l.ring.lines
	l.ring.lines, l.ring.last = nil, 0
	if len(old) > 0 {
		l.ring.last = old[0].ID - 1
	}
	l.ring.add(old...)
	l.ring.saved = l.ring.last
	l.ring.add(early...)
	l.ring.mu.Unlock()
	if err != nil {
		slog.Error("lecture du journal impossible", "err", err)
	}

	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				l.ring.save(db)
			case <-quit:
				l.ring.save(db)
				return
			}
		}
	}()
	return func() { close(quit); <-done }
}

// save tries again later after a failure, which the engine already reports for
// its own data.
func (r *ring) save(db *store.Store) {
	r.mu.Lock()
	fresh := slices.Clone(r.lines[len(r.lines)-int(min(r.last-r.saved, uint64(len(r.lines)))):])
	r.mu.Unlock()
	if len(fresh) == 0 {
		return
	}
	raws := make([]json.RawMessage, len(fresh))
	for i, line := range fresh {
		raws[i], _ = json.Marshal(line)
	}
	if db.AddLogs(fresh[0].ID, raws, logMax) == nil {
		r.mu.Lock()
		r.saved = fresh[len(fresh)-1].ID
		r.mu.Unlock()
	}
}

// Lines returns the journal, newest first.
func (l *Logs) Lines() []LogLine {
	l.ring.mu.Lock()
	defer l.ring.mu.Unlock()
	out := slices.Clone(l.ring.lines)
	slices.Reverse(out)
	if out == nil {
		out = []LogLine{}
	}
	return out
}
