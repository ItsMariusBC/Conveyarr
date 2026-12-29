package engine_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
)

func TestTorBoxRequestedBytes(t *testing.T) {
	r := newRig(t, onTorBox)
	const size = 32 << 20
	var requested, gets atomic.Int64
	r.fake.Fault = func(q *http.Request) (int, string) {
		if q.Method == "GET" && strings.HasPrefix(q.URL.Path, "/dl/") {
			gets.Add(1)
			var start, end int64
			end = size - 1
			if part := q.Header.Get("Range"); part != "" {
				fmt.Sscanf(part, "bytes=%d-%d", &start, &end)
			}
			requested.Add(end - start + 1)
		}
		return 0, ""
	}
	data := r.seed("Film.mkv", size)
	hash := r.add("Film.mkv")
	r.until("done", 25*time.Second, r.phase(hash, engine.Done))
	r.same("radarr/Film/Film.mkv", data)
	if gets.Load() < 2 || requested.Load() > size*11/10 {
		t.Errorf("%d GETs requested %d bytes for %d", gets.Load(), requested.Load(), size)
	}
}

func TestTorBoxBadHead(t *testing.T) {
	for _, status := range []int{403, 405, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := newRig(t, onTorBox)
			var heads atomic.Int64
			r.fake.Fault = func(q *http.Request) (int, string) {
				if q.Method == "HEAD" {
					heads.Add(1)
					return status, "bad" // even on 200, the size is that of an error page
				}
				return 0, ""
			}
			data := r.seed("Film.mkv", 10<<20)
			hash := r.add("Film.mkv")
			r.until("done", 30*time.Second, r.phase(hash, engine.Done))
			r.same("radarr/Film/Film.mkv", data)
			if heads.Load() != 1 {
				t.Errorf("got %d HEADs, want one", heads.Load())
			}
		})
	}
}
