package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
)

func seedboxEngine(t *testing.T, h http.HandlerFunc) *Engine {
	t.Helper()
	e := fileEngine(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	e.Debrid = debridlink.New(srv.URL, func() string { return e.Config.Get().DebridKey })
	e.Config.s.RemoveRemote = true
	return e
}

func TestRemovalConfirmation(t *testing.T) {
	for _, reply := range []string{`{"success":false,"error":"badId"}`, `{"success":true,"value":["a"]}`} {
		e := seedboxEngine(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				fmt.Fprint(w, reply)
			} else {
				fmt.Fprint(w, `{"success":true,"value":[{"id":"b"}]}`)
			}
		})
		e.removals = []removal{{ID: "a"}, {ID: "b"}}
		e.runRemovals()
		if len(e.removals) != 1 || e.removals[0].ID != "b" || !e.nextRemoval.After(time.Now()) {
			t.Errorf("%s left %v", reply, e.removals)
		}
	}
}

func seedMagnet(letter string) string {
	return "magnet:?xt=urn:btih:" + strings.Repeat(letter, 40)
}
