package arr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestConnectUsenet(t *testing.T) {
	for _, kind := range []string{Radarr, Sonarr} {
		t.Run(kind, func(t *testing.T) {
			category := map[string]string{Radarr: "movieCategory", Sonarr: "tvCategory"}[kind]
			clients := map[string]downloadClient{}
			save := func(w http.ResponseWriter, r *http.Request) {
				var c downloadClient
				if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
					t.Error(err)
					return
				}
				impl := c["implementation"].(string)
				if r.Method == "POST" {
					if clients[impl] != nil {
						t.Error("duplicate client")
					}
					c["id"] = float64(len(clients) + 1)
				}
				clients[impl] = c
				json.NewEncoder(w).Encode(c)
			}
			i := serve(t, kind, map[string]http.HandlerFunc{
				"GET /base/api/v3/downloadclient": func(w http.ResponseWriter, r *http.Request) {
					list := []downloadClient{}
					for _, c := range clients {
						list = append(list, c)
					}
					json.NewEncoder(w).Encode(list)
				},
				"GET /base/api/v3/downloadclient/schema": body(strings.ReplaceAll(strings.TrimSuffix(schema, "]")+`,{"implementation":"Sabnzbd","protocol":"usenet","fields":[{"name":"host"},{"name":"port"},{"name":"useSsl"},{"name":"urlBase"},{"name":"apiKey"},{"name":"username"},{"name":"password"},{"name":"movieCategory"}]}]`, "movieCategory", category)),
				"POST /base/api/v3/downloadclient":       save,
				"PUT /base/api/v3/downloadclient/1":      save,
				"PUT /base/api/v3/downloadclient/2":      save,
			})
			ep := Endpoint{URL: "https://conveyarr/base", Username: "qbit", Password: "private", SABKey: "dedicated"}
			for range 2 {
				result, err := i.Connect(t.Context(), ep, "")
				if err != nil || result.ID != 1 || result.SABID != 2 || len(result.Others) > 0 {
					t.Fatal(result, err)
				}
				i.ClientID, i.SABID = result.ID, result.SABID
				sab := clients["Sabnzbd"]
				if sab["name"] == ClientName || sab["enable"] != true || sab["removeFailedDownloads"] != true {
					t.Fatal(sab)
				}
				f := fields(sab)
				if f["password"] != "" || f["username"] != "" || f["apiKey"] != "dedicated" || f[category] != "films" || f["urlBase"] != "base" || fields(clients["QBittorrent"])["password"] != "private" {
					t.Error("wrong credentials or category")
				}
			}
		})
	}
}

func TestUsenetValidationKeepsSecrets(t *testing.T) {
	i := serve(t, Radarr, map[string]http.HandlerFunc{
		"GET /base/api/v3/downloadclient":        body("[]"),
		"GET /base/api/v3/downloadclient/schema": body(strings.TrimSuffix(schema, "]") + `,{"implementation":"Sabnzbd","protocol":"usenet","fields":[{"name":"apiKey"}]}]`),
		"POST /base/api/v3/downloadclient": func(w http.ResponseWriter, r *http.Request) {
			var c downloadClient
			json.NewDecoder(r.Body).Decode(&c)
			if c["implementation"] == "Sabnzbd" {
				w.WriteHeader(400)
				fmt.Fprint(w, `[{"errorMessage":"https://host/api?apikey=dedicated"}]`)
				return
			}
			c["id"] = 1
			json.NewEncoder(w).Encode(c)
		},
	})
	_, err := i.Connect(t.Context(), Endpoint{URL: "http://box", SABKey: "dedicated"}, "")
	if err == nil || strings.Contains(err.Error(), "dedicated") {
		t.Error(err)
	}
}
