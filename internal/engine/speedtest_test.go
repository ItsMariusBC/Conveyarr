package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// source is a file server without any file. It counts what it is asked for.
type source struct {
	*httptest.Server
	mu        sync.Mutex
	asked     int64
	unbounded int
	open      int
	most      int
	conns     atomic.Int64
	gone      chan struct{} // receives when a client leaves before the end
	answer    func(w http.ResponseWriter, r *http.Request, open int) bool
	pace      time.Duration // before each 64 kB
}

func newSource(t *testing.T) *source {
	s := &source{gone: make(chan struct{}, 100)}
	s.Server = httptest.NewUnstartedServer(s)
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			s.conns.Add(1)
		}
	}
	s.Start()
	t.Cleanup(s.Close)
	return s
}

func (s *source) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var first, last int64
	_, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &first, &last)
	s.mu.Lock()
	if err != nil || last < first {
		s.unbounded++
	}
	s.asked += last - first + 1
	s.open++
	s.most = max(s.most, s.open)
	open := s.open
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.open--
		s.mu.Unlock()
	}()
	if s.answer != nil && s.answer(w, r, open) {
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/*", first, last))
	w.Header().Set("Content-Length", fmt.Sprint(last-first+1))
	w.WriteHeader(http.StatusPartialContent)
	block := make([]byte, 64<<10)
	for left := last - first + 1; left > 0; left -= int64(len(block)) {
		if s.pace > 0 {
			w.(http.Flusher).Flush()
			time.Sleep(s.pace)
		}
		if _, err := w.Write(block[:min(left, int64(len(block)))]); err != nil {
			s.gone <- struct{}{}
			return
		}
	}
}

func (s *source) counts() (asked int64, unbounded, most int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked, s.unbounded, s.most
}

func (s *source) measure(ctx context.Context, size int64, set Settings) (SpeedTest, error) {
	var received atomic.Int64
	return measure(ctx, "TorBox", s.URL+"/secret-link", size, set, &received)
}

var fast = Settings{Connections: 8, MinSplitMB: 4}

func TestSpeedTestIsBounded(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	s.pace = 100 * time.Microsecond
	test, err := s.measure(t.Context(), 50e9, fast)
	if err != nil || test.Speed <= 0 || test.Received <= testBytes/2 || test.Received > testBytes || test.Connections != 8 || test.Refused != 0 || test.Limit != 0 {
		t.Errorf("wrong result %+v %v", test, err)
	}
	if asked, unbounded, most := s.counts(); unbounded > 0 || asked > testBytes || most != 8 || s.conns.Load() != 8 {
		t.Errorf("%d requests without end, %d bytes asked for, %d at once, %d connections", unbounded, asked, most, s.conns.Load())
	}
}

func TestSpeedTestOfASmallFile(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	test, err := s.measure(t.Context(), 3e6, fast)
	if asked, _, _ := s.counts(); err != nil || test.Received != 3e6 || asked != 3e6 || test.Connections != 1 || test.Size != 3e6 {
		t.Errorf("%+v %v, %d bytes asked for", test, err, asked)
	}
}

// aria2 does not split a file into parts smaller than the setting.
func TestSpeedTestSplitsLikeAria2(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	if test, err := s.measure(t.Context(), 90<<20, Settings{Connections: 8, MinSplitMB: 40}); err != nil || test.Connections != 2 {
		t.Errorf("%+v %v", test, err)
	}
}

func TestSpeedTestEndsOnTime(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	s.pace = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
	defer cancel()
	start := time.Now()
	test, err := s.measure(ctx, 50e9, fast)
	if err != nil || test.Received == 0 || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v %v after %v", test, err, time.Since(start))
	}
	// 8 connections of 64 kB each 20 ms, at most.
	if test.Speed > 30e6 || test.Speed < 1e6 {
		t.Errorf("wrong speed %d", test.Speed)
	}
	if asked, _, _ := s.counts(); asked > 8*testPart {
		t.Errorf("a slow service was asked for %d bytes", asked)
	}
}

func TestSpeedTestMeasuresTheDelay(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	s.answer = func(http.ResponseWriter, *http.Request, int) bool { time.Sleep(150 * time.Millisecond); return false }
	if test, err := s.measure(t.Context(), 3e6, fast); err != nil || test.Delay < 150 || test.Delay > 2000 {
		t.Errorf("%+v %v", test, err)
	}
}

func TestSpeedTestIsCancelled(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	s.pace = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	if _, err := s.measure(ctx, 50e9, fast); !errors.Is(err, context.Canceled) {
		t.Error("not cancelled", err)
	}
	select {
	case <-s.gone:
	case <-time.After(5 * time.Second):
		t.Error("the service still sends")
	}
}

func TestSpeedTestFollowsTheLimit(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	set := fast
	set.LimitKB = 10_000
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	test, err := s.measure(ctx, 50e9, set)
	if err != nil || test.Limit != 10e6 || test.Speed > 12e6 || test.Received > 12e6 {
		t.Errorf("%+v %v", test, err)
	}
	set.LimitKB = 1e9
	if test, err := s.measure(t.Context(), 50e9, set); err != nil || test.Limit != 0 {
		t.Errorf("a limit out of reach held it back: %+v %v", test, err)
	}
}

func TestSpeedTestCountsRefusedConnections(t *testing.T) {
	t.Parallel()
	s := newSource(t)
	s.pace = 200 * time.Microsecond
	s.answer = func(w http.ResponseWriter, _ *http.Request, open int) bool {
		if open > 4 {
			w.WriteHeader(http.StatusTooManyRequests)
		}
		return open > 4
	}
	if test, err := s.measure(t.Context(), 50e9, fast); err != nil || test.Connections != 4 || test.Refused != 4 {
		t.Errorf("%+v %v", test, err)
	}
}

func TestSpeedTestErrors(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer func(w http.ResponseWriter, r *http.Request, open int) bool
		want   string
	}{
		"refused": {func(w http.ResponseWriter, _ *http.Request, _ int) bool {
			w.WriteHeader(http.StatusForbidden)
			return true
		}, "HTTP 403"},
		"whole file": {func(w http.ResponseWriter, _ *http.Request, _ int) bool {
			io.WriteString(w, "everything")
			return true
		}, "partie"},
		"cut": {func(w http.ResponseWriter, _ *http.Request, _ int) bool { panic(http.ErrAbortHandler) }, "injoignable"},
		"bad redirection": {func(w http.ResponseWriter, _ *http.Request, _ int) bool {
			w.Header().Set("Location", "http://cdn.example:port/file?token=secret")
			w.WriteHeader(http.StatusFound)
			return true
		}, "redirection"},
	} {
		s := newSource(t)
		s.answer = c.answer
		_, err := s.measure(t.Context(), 3e6, fast)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "TorBox") || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := newSource(t)
	s.answer = func(_ http.ResponseWriter, r *http.Request, _ int) bool { <-r.Context().Done(); return true }
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := s.measure(ctx, 3e6, fast); err == nil || !strings.Contains(err.Error(), "rien envoyé") {
		t.Error("silent service:", err)
	}
}

func TestUsualSpeed(t *testing.T) {
	e := fileEngine(t)
	now := thisHour()
	hour := func(back int64, h hourStats) {
		if err := e.db.PutHour(now-back, h); err != nil {
			t.Fatal(err)
		}
	}
	from := func(received int64, providers ...string) (flows []Flow) {
		for _, p := range providers {
			flows = append(flows, Flow{Provider: p, App: "radarr", Received: received}, Flow{Provider: p, App: "sonarr", Done: 1})
		}
		return flows
	}
	hour(5, hourStats{Flows: from(20e6, "torbox"), Busy: 2, Peak: 15e6})
	if u := e.usual("torbox"); u != nil {
		t.Errorf("a few files are enough: %+v", u)
	}
	hour(3, hourStats{Flows: from(180e6, "torbox"), Busy: 3, Peak: 90e6})
	hour(2, hourStats{Flows: from(9e9, "torbox", "debridlink"), Busy: 9, Peak: 900e6}) // whose speed is it?
	hour(24*31, hourStats{Flows: from(9e9, "torbox"), Busy: 9, Peak: 900e6})
	if u := e.usual("torbox"); u == nil || *u != (Usual{Average: 40e6, Peak: 90e6}) {
		t.Errorf("wrong speed %+v", u)
	}
	if u := e.usual("debridlink"); u != nil {
		t.Errorf("nothing was measured alone: %+v", u)
	}
}

func TestDownloadsDuringASpeedTest(t *testing.T) {
	e := fileEngine(t)
	now := time.Now()
	if n := e.others(now); n != 0 {
		t.Error("nothing runs", n)
	}
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	e.meter.speeds = []Speed{{ago(time.Minute), 500}, {ago(time.Second), 10}, {ago(-time.Second), 30}}
	if n := e.others(now); n != 20 {
		t.Error("wrong speed", n)
	}
}
