package torbox

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestWebLimits(t *testing.T) {
	var count int
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		count++
		if r.URL.Path != "/v1/api/webdl/createwebdownload" || r.FormValue("link") != "https://host.example/a" || r.FormValue("password") != "pass" {
			t.Error("wrong request")
		}
		fmt.Fprint(w, `{"success":true,"data":{"webdownload_id":42,"hash":"abc"}}`)
	}).(debrid.WebProvider).Web()
	req := debrid.Request{Link: "https://host.example/a", Password: "pass"}
	for range 60 {
		if item, err := c.Add(t.Context(), req); err != nil || item.ID != "42" {
			t.Fatal(item, err)
		}
	}
	if _, err := c.WithKey("secret").Add(t.Context(), req); debrid.Code(err) != "floodDetected" || count != 60 || time.Until(err.(*debrid.Error).RetryAt) < 59*time.Minute {
		t.Fatal(count, err)
	}
}

func TestWebErrors(t *testing.T) {
	for code, want := range map[string]string{"DOWNLOAD_LIMIT_REACHED": "quota", "UNSUPPORTED_SITE": "hébergeur", "INVALID_OPTION": "lien", "TEMPORARILY_DISABLED": "indisponible", "private-token": "refusée"} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"success":false,"error":%q,"detail":"private-token"}`, code)
		}).(debrid.WebProvider).Web()
		_, err := c.Add(t.Context(), debrid.Request{Link: "https://example.org/private-token"})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private-token") {
			t.Error(code, err)
		}
	}
}
