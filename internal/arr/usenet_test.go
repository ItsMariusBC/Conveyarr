package arr

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestConnectUsenet(t *testing.T) {
	for _, tc := range []struct{ kind, api, category, protocol string }{
		{Radarr, "v3", "movieCategory", "usenet"},
		{Sonarr, "v3", "tvCategory", "usenet"},
		{Lidarr, "v1", "musicCategory", "UsenetDownloadProtocol"},
		{Readarr, "v1", "musicCategory", "usenet"},
		{Whisparr, "v3", "tvCategory", "usenet"},
		{Whisparr, "v3", "movieCategory", "usenet"},
	} {
		t.Run(tc.kind+"/"+tc.category, func(t *testing.T) {
			category, path := tc.category, "/base/api/"+tc.api+"/downloadclient"
			q := QueueItem{ID: 1, Client: "Conveyarr Usenet", Protocol: tc.protocol, Added: time.Now()}
			if !q.Reportable(q.Client, "usenet", q.Added) || q.Reportable(q.Client, "torrent", q.Added) {
				t.Error("wrong protocol for failure report")
			}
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
			i := serve(t, tc.kind, map[string]http.HandlerFunc{
				"GET " + path: func(w http.ResponseWriter, r *http.Request) {
					list := []downloadClient{}
					for _, c := range clients {
						list = append(list, c)
					}
					json.NewEncoder(w).Encode(list)
				},
				"GET " + path + "/schema": body(strings.NewReplacer("movieCategory", category, "usenet", tc.protocol).Replace(strings.TrimSuffix(schema, "]") + `,{"implementation":"Sabnzbd","protocol":"usenet","fields":[{"name":"host"},{"name":"port"},{"name":"useSsl"},{"name":"urlBase"},{"name":"apiKey"},{"name":"username"},{"name":"password"},{"name":"movieCategory"}]}]`)),
				"POST " + path:            save,
				"PUT " + path + "/1":      save,
				"PUT " + path + "/2":      save,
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
