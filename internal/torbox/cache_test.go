package torbox

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestCached(t *testing.T) {
	var hashes []string
	for i := range 201 {
		hashes = append(hashes, fmt.Sprintf("%040x", i+10))
	}
	calls := 0
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v1/api/torrents/checkcached" || r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong cache request")
		}
		var body struct{ Hashes []string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Hashes) == 0 || len(body.Hashes) > 100 {
			t.Error("wrong batch", err, len(body.Hashes))
			return
		}
		switch calls {
		case 1:
			fmt.Fprintf(w, `{"success":true,"data":{%q:{"hash":%q},"other":{}}}`, strings.ToUpper(hashes[0]), hashes[0])
		case 2:
			fmt.Fprint(w, `{"success":true,"data":{}}`)
		default:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"success":false,"error":"RATE_LIMIT_EXCEEDED"}`)
		}
	}).(debrid.CacheChecker)
	got, err := c.Cached(t.Context(), hashes)
	if calls != 3 || debrid.Code(err) != "floodDetected" || len(got) != 200 || !got[hashes[0]] || got[hashes[1]] {
		t.Fatal(calls, err, got)
	}
	if _, ok := got[hashes[200]]; ok {
		t.Error("failed batch treated as a miss")
	}
	if _, err := c.Cached(t.Context(), hashes[:1]); debrid.Code(err) != "floodDetected" || calls != 3 {
		t.Fatal("ignored rate limit", err)
	}
}
