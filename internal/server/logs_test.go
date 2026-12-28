package server

import (
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

func TestLogsAfterRestart(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run := func(write func(log *slog.Logger, keep func())) []LogLine {
		logs := NewLogs(slog.NewTextHandler(io.Discard, nil))
		stop := func() {}
		write(slog.New(logs), func() { stop = logs.Keep(db) })
		stop()
		return logs.Lines()
	}
	texts := func(lines []LogLine) (out []string) {
		for i, l := range lines {
			if i > 0 && l.ID != lines[i-1].ID-1 {
				t.Errorf("line %d after %d", l.ID, lines[i-1].ID)
			}
			out = append(out, l.Text)
		}
		return out
	}

	run(func(log *slog.Logger, keep func()) {
		keep()
		log.Warn("first", "nom", "Movie", "en cache", true)
	})
	lines := run(func(log *slog.Logger, keep func()) {
		log.Info("before the database")
		keep()
		log.Info("last")
	})
	if got := texts(lines); !slices.Equal(got, []string{"last", "before the database", "first"}) {
		t.Fatalf("lines: %q", got)
	}
	if first := lines[2]; first.Level != "warn" || first.Time == 0 || !slices.Equal(first.Details, [][2]string{{"nom", "Movie"}, {"en cache", "true"}}) {
		t.Errorf("first line: %+v", first)
	}

	run(func(log *slog.Logger, keep func()) {
		keep()
		for i := range logMax + 10 {
			log.Info(fmt.Sprint(i))
		}
	})
	lines = run(func(_ *slog.Logger, keep func()) { keep() })
	if got := texts(lines); len(got) != logMax || got[0] != fmt.Sprint(logMax+9) || got[logMax-1] != "10" {
		t.Errorf("%d lines kept, from %q to %q", len(got), got[0], got[len(got)-1])
	}
}
