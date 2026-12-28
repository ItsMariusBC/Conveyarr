package server_test

import (
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func TestStats(t *testing.T) {
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir()}, false)
	c := client()
	for _, path := range []string{"/stats?period=day", "/stats/speed"} {
		if code, _ := r.api(c, "GET", path, nil); code != 401 {
			t.Error(path, "open to anyone", code)
		}
	}
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	code, body := r.api(c, "GET", "/stats?period=week&tz=Europe/Paris", nil)
	r.want("a week", code, body, 200, `"step":"day"`)
	code, body = r.api(c, "GET", "/stats?period=week&tz=Nowhere", nil)
	r.want("unknown zone", code, body, 200, `"step":"day"`)
	code, body = r.api(c, "GET", "/stats?period=century", nil)
	r.want("unknown period", code, body, 400, "période")
	code, body = r.api(c, "GET", "/stats/speed", nil)
	r.want("speeds", code, body, 200, "[")
}
