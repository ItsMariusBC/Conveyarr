package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/arr"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/fakedebrid"
)

func TestSearchCache(t *testing.T) {
	fake := &fakedebrid.Server{Dir: t.TempDir()}
	r := testRig(t, fake, false)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	if err := r.eng.SetDebrid(t.Context(), "torbox", "box", "42", true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.eng.DebridClients()[1].Add(t.Context(), debrid.Request{Magnet: film, Hash: hash}); err != nil {
		t.Fatal(err)
	}
	index := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `[
			{"protocol":"torrent","infoHash":%q,"downloadUrl":"http://index/?apikey=hidden"},
			{"protocol":"torrent","magnetUrl":%q},
			{"protocol":"torrent","infoHash":"bad","downloadUrl":"http://index/?apikey=hidden"},
			{"protocol":"torrent","infoHash":%q,"downloadUrl":"http://index/?apikey=hidden"},
			{"protocol":"usenet","infoHash":%q,"magnetUrl":%q,"downloadUrl":"http://index/?apikey=hidden"}
		]`, strings.ToUpper(hash), film, strings.Repeat("b", 40), hash, film)
	}))
	defer index.Close()
	r.eng.Config.Update(func(s *engine.Settings) error {
		s.Usenet = true
		s.Arrs = []arr.Instance{{ID: "p", Kind: arr.Prowlarr, URL: index.URL}}
		return nil
	})
	code, body := r.api(c, "GET", "/search?q=Film", nil)
	var results []struct{ Token string }
	if code != 200 || json.Unmarshal([]byte(body), &results) != nil || len(results) != 5 || strings.Contains(body, "hidden") || fake.Calls()["torbox/torrents/checkcached"] != 0 {
		t.Fatal("unexpected search", body)
	}
	tokens := []string{"expired"}
	for _, result := range results {
		tokens = append(tokens, result.Token)
	}
	code, body = r.api(c, "POST", "/search/cache", tokens[len(tokens)-1:])
	if code != 200 || strings.TrimSpace(body) != "{}" || fake.Calls()["torbox/torrents/checkcached"] != 0 || fake.Calls()["torbox/usenet/checkcached"] != 0 {
		t.Fatal("checked the cache for an NZB", code, body)
	}
	code, body = r.api(c, "POST", "/search/cache", tokens)
	var hits map[string][]string
	if code != 200 || json.Unmarshal([]byte(body), &hits) != nil || len(hits) != 2 || fake.Calls()["torbox/torrents/checkcached"] != 1 {
		t.Fatal("unexpected cache", code, body)
	}
	for _, key := range tokens[1:3] {
		if len(hits[key]) != 1 || hits[key][0] != "torbox" {
			t.Fatal("missing cached torrent", hits)
		}
	}
	r.api(c, "DELETE", "/arrs/p", nil)
	code, body = r.api(c, "POST", "/search/cache", tokens)
	r.want("removed indexer", code, body, 200, "{}")
}

func TestApplicationRouting(t *testing.T) {
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir()}, false)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"appName":"Sonarr","version":"4.0"}`)
	}))
	defer app.Close()
	in := map[string]any{"kind": "sonarr", "name": "Sonarr", "url": app.URL, "apiKey": "hidden", "provider": "torbox", "cachedOnly": false}
	code, body := r.api(c, "POST", "/arrs", in)
	r.want("save", code, body, 200, "id")
	code, body = r.api(c, "GET", "/settings", nil)
	var out struct{ Arrs []arr.Instance }
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Arrs) != 1 || strings.Contains(body, "hidden") {
		t.Fatal(body)
	}
	saved := out.Arrs[0]
	if saved.Provider != "torbox" || saved.CachedOnly == nil || *saved.CachedOnly {
		t.Fatal("lost overrides", saved)
	}
	in["id"], in["provider"], in["cachedOnly"], in["apiKey"] = saved.ID, "", nil, ""
	code, body = r.api(c, "POST", "/arrs", in)
	r.want("inherit", code, body, 200, saved.ID)
	if got := r.eng.Config.Get().Arrs[0]; got.Provider != "" || got.CachedOnly != nil || got.APIKey != "hidden" {
		t.Fatal("failed to restore default")
	}
	in["provider"] = "unknown"
	code, body = r.api(c, "POST", "/arrs", in)
	r.want("invalid provider", code, body, 400, "débrideur")
}

func TestSendPrivateTorrent(t *testing.T) {
	r := testRig(t, &fakedebrid.Server{Dir: t.TempDir()}, false)
	c := client()
	r.api(c, "POST", "/setup", map[string]string{"username": "me", "password": "long enough"})
	if err := r.eng.SetDebrid(t.Context(), "torbox", "box", "42", true); err != nil {
		t.Fatal(err)
	}
	h, err := r.eng.Add(engine.AddRequest{File: []byte("d4:infod6:lengthi100000e4:name8:Film.mkv12:piece lengthi262144e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1eee"), Paused: true, Provider: "debridlink"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/items/" + h + "/send"
	code, body := r.api(c, "POST", path, map[string]any{"provider": "torbox"})
	r.want("unconfirmed", code, body, 400, "privé")
	code, body = r.api(c, "POST", path, map[string]any{"provider": "torbox", "confirmed": true})
	r.want("confirmed", code, body, 200, `"ok":true`)
	if got, _ := r.eng.Item(h); got.Provider != "torbox" || !got.Paused {
		t.Fatal(got)
	}
}
