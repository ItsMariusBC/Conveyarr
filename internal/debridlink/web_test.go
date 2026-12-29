package debridlink

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func TestWebErrors(t *testing.T) {
	for code, want := range map[string]string{"fileNotFound": "introuvable", "badFilePassword": "mot de passe", "maxDataHost": "quota", "maintenanceHost": "indisponible", "private-token": "refusée"} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"success":false,"error":%q,"error_description":"private-token"}`, code)
		}).Web()
		_, err := c.Add(t.Context(), debrid.Request{Link: "https://example.org/private-token"})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private-token") {
			t.Error(code, err)
		}
	}
}

func TestWebHostQuota(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"success":false,"error":"maxDataHost"}`)
	}).Web()
	if _, err := c.Add(t.Context(), debrid.Request{Link: "https://host.example/film"}); debrid.Code(err) != "hostQuota" {
		t.Fatal(err)
	}
}
