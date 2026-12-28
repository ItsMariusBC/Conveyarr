package server

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
)

const logMax = 400

// LogLine is one line of the journal.
type LogLine struct {
	Time  int64  `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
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
}

// NewLogs wraps a handler.
func NewLogs(next slog.Handler) *Logs { return &Logs{next: next, ring: &ring{}} }

// Enabled implements slog.Handler.
func (l *Logs) Enabled(ctx context.Context, lv slog.Level) bool { return l.next.Enabled(ctx, lv) }

// Handle implements slog.Handler.
func (l *Logs) Handle(ctx context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	add := func(a slog.Attr) bool {
		b.WriteString(" · " + a.Key + " : " + a.Value.String())
		return true
	}
	for _, a := range l.attrs {
		add(a)
	}
	r.Attrs(add)
	l.ring.mu.Lock()
	l.ring.lines = append(l.ring.lines, LogLine{Time: time.Now().Unix(), Level: strings.ToLower(r.Level.String()), Text: b.String()})
	if n := len(l.ring.lines); n > logMax {
		l.ring.lines = slices.Clone(l.ring.lines[n-logMax:])
	}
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
