package arr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const key = "0123456789abcdef"

func serve(t *testing.T, kind string, routes map[string]http.HandlerFunc) Instance {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h := routes[r.Method+" "+r.URL.Path]
		if h == nil {
			t.Errorf("unexpected call: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return Instance{ID: "a", Kind: kind, Name: "Mon app", URL: srv.URL + "/base/", APIKey: key, Category: "films"}
}

func body(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, s) }
}

func TestAppCheck(t *testing.T) {
	ctx := context.Background()
	i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/system/status": body(`{"appName":"Radarr","version":"7.1"}`)})
	if v, err := i.Test(ctx); err != nil || v != "7.1" {
		t.Errorf("got %q, %v", v, err)
	}
	for name, c := range map[string]struct {
		app  Instance
		want string
	}{
		"other application": {serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/system/status": body(`{"appName":"Sonarr"}`)}), "celle de Sonarr"},
		"login page": {serve(t, Prowlarr, map[string]http.HandlerFunc{"GET /base/api/v1/system/status": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/login", http.StatusFound)
		}}), "URL Base"},
		"web page": {serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/system/status": body(`<html>`)}), "vérifie l'adresse"},
	} {
		if _, err := c.app.Test(ctx); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	i.APIKey = "wrong"
	if _, err := i.Test(ctx); err == nil || !strings.Contains(err.Error(), "clé API refusée") {
		t.Errorf("wrong key: %v", err)
	}
}

const schema = `[{"implementation":"Deluge","fields":[]},
 {"implementation":"QBittorrent","protocol":"torrent","fields":[{"name":"host"},{"name":"port"},{"name":"useSsl"},{"name":"urlBase"},
  {"name":"username"},{"name":"password"},{"name":"movieCategory","value":"radarr"},{"name":"sequentialOrder","value":false}]}]`

func fields(c map[string]any) map[string]any {
	out := map[string]any{}
	for _, f := range c["fields"].([]any) {
		m := f.(map[string]any)
		out[m["name"].(string)] = m["value"]
	}
	return out
}

func TestConnectCreatesTheClient(t *testing.T) {
	var got map[string]any
	i := serve(t, Radarr, map[string]http.HandlerFunc{
		"GET /base/api/v3/downloadclient": body(`[{"id":1,"name":"qBittorrent","enable":true,"protocol":"torrent"},
			{"id":2,"name":"SABnzbd","enable":true,"protocol":"usenet"},{"id":3,"name":"Old","enable":false,"protocol":"torrent"}]`),
		"GET /base/api/v3/downloadclient/schema": body(schema),
		"POST /base/api/v3/downloadclient": func(w http.ResponseWriter, r *http.Request) {
			json.NewDecoder(r.Body).Decode(&got)
			got["id"] = 8
			json.NewEncoder(w).Encode(got)
		},
	})
	result, err := i.Connect(context.Background(), Endpoint{URL: "https://box.lan/conveyarr", Username: "u", Password: "p"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.ID != 8 || !slices.Equal(result.Others, []string{"qBittorrent"}) {
		t.Errorf("other torrent clients: %v", result.Others)
	}
	f := fields(got)
	want := map[string]any{"host": "box.lan", "port": 443.0, "useSsl": true, "urlBase": "conveyarr", "username": "u", "password": "p", "movieCategory": "films", "sequentialOrder": false}
	for k, v := range want {
		if f[k] != v {
			t.Errorf("%s = %v, want %v", k, f[k], v)
		}
	}
	if got["name"] != ClientName || got["enable"] != true || got["removeCompletedDownloads"] != true {
		t.Errorf("got %v", got)
	}
}

// Connecting again must keep what the user changed in the application, and a
// mere warning must not block it.
func TestConnectUpdatesTheClient(t *testing.T) {
	var got map[string]any
	calls := 0
	i := serve(t, Sonarr, map[string]http.HandlerFunc{
		"GET /base/api/v3/downloadclient": body(`[{"id":7,"name":"Conveyarr","implementation":"QBittorrent","enable":false,"protocol":"torrent","priority":4,"removeCompletedDownloads":false,
			"fields":[{"name":"host","value":"old"},{"name":"port"},{"name":"useSsl"},{"name":"username"},{"name":"tvCategory","value":"old"},{"name":"tvImportedCategory","value":"mine"}]}]`),
		"PUT /base/api/v3/downloadclient/7": func(w http.ResponseWriter, r *http.Request) {
			if calls++; r.URL.Query().Get("forceSave") != "true" {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `[{"propertyName":"Host","errorMessage":"attention","isWarning":true}]`)
				return
			}
			json.NewDecoder(r.Body).Decode(&got)
			json.NewEncoder(w).Encode(got)
		},
	})
	i.ClientID = 7
	result, err := i.Connect(context.Background(), Endpoint{URL: "http://conveyarr:8585"}, "")
	if err != nil || result.ID != 7 || result.Warning != "attention" || result.Others == nil || len(result.Others) != 0 || calls != 2 {
		t.Fatalf("others %v, %d calls, %v", result.Others, calls, err)
	}
	f := fields(got)
	if got["priority"] != 4.0 || got["removeCompletedDownloads"] != false || f["tvImportedCategory"] != "mine" {
		t.Errorf("the user's choices were lost: %v", got)
	}
	if got["enable"] != true || f["host"] != "conveyarr" || f["tvCategory"] != "films" {
		t.Errorf("not updated: %v", got)
	}
}

func TestConnectReportsARefusal(t *testing.T) {
	i := serve(t, Radarr, map[string]http.HandlerFunc{
		"GET /base/api/v3/downloadclient":        body(`[]`),
		"GET /base/api/v3/downloadclient/schema": body(schema),
		"POST /base/api/v3/downloadclient": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Has("forceSave") {
				t.Error("a real error was forced")
			}
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `[{"propertyName":"Host","errorMessage":"Unable to connect","severity":"error"}]`)
		},
	})
	_, err := i.Connect(context.Background(), Endpoint{URL: "http://nowhere:1", Password: "s3cret"}, "")
	if err == nil || !strings.Contains(err.Error(), "Unable to connect") || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("got %v", err)
	}
	for _, bad := range []string{"", "conveyarr:8585", "ftp://x", "http://"} {
		if _, err := i.Connect(context.Background(), Endpoint{URL: bad}, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestQueue(t *testing.T) {
	i := serve(t, Sonarr, map[string]http.HandlerFunc{"GET /base/api/v3/queue": func(w http.ResponseWriter, r *http.Request) {
		// 501 records: a season pack of 500 episodes, then another download.
		var recs []map[string]any
		if r.URL.Query().Get("page") == "1" {
			for n := range 500 {
				recs = append(recs, map[string]any{"id": n + 1, "downloadId": "AAAA"})
			}
		} else {
			recs = append(recs, map[string]any{"id": 900, "downloadId": "BBBB", "trackedDownloadState": "importPending",
				"statusMessages": []any{map[string]any{"messages": []string{"x", "y"}}, map[string]any{"messages": []string{"x"}}}})
		}
		json.NewEncoder(w).Encode(map[string]any{"totalRecords": 501, "records": recs})
	}})
	q, err := i.Queue(context.Background())
	if err != nil || len(q) != 2 || q["aaaa"].ID != 1 || q["bbbb"].ID != 900 {
		t.Fatalf("got %v, %v", q, err)
	}
	if r := q["bbbb"].Reasons(); !slices.Equal(r, []string{"x", "y"}) {
		t.Errorf("reasons: %v", r)
	}
}

func TestImportedIgnoresOlderDownloads(t *testing.T) {
	now := time.Now()
	event := func(kind string, at time.Time) string {
		return fmt.Sprintf(`{"id":%d,"downloadId":"ABCD","eventType":%q,"date":%q}`, len(kind), kind, at.UTC().Format(time.RFC3339))
	}
	for _, c := range []struct {
		records string
		want    bool
	}{
		{event("grabbed", now), false},
		{event("downloadFolderImported", now.Add(-time.Hour-2*time.Minute)), false},
		{event("downloadFolderImported", now.Add(-time.Minute)) + "," + event("grabbed", now), false},
		{event("grabbed", now) + "," + event("downloadFolderImported", now), true},
	} {
		i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/history": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("downloadId") != "ABCD" {
				t.Error("the applications store the hash in upper case")
			}
			fmt.Fprintf(w, `{"totalRecords":%d,"records":[%s]}`, strings.Count(c.records, "eventType"), c.records)
		}})
		if got, err := i.Imported(context.Background(), "abcd", now.Add(-time.Hour)); err != nil || got != c.want {
			t.Errorf("%s: got %v, %v", c.records, got, err)
		}
	}
}

func TestUnexpectedAcknowledgement(t *testing.T) {
	i := serve(t, Radarr, map[string]http.HandlerFunc{
		"DELETE /base/api/v3/queue/1": body("<html>sign in</html>"),
		"POST /base/api/v3/command":   body("<html>sign in</html>"),
	})
	if i.Blocklist(t.Context(), 1) == nil || i.Refresh(t.Context()) == nil {
		t.Error("accepted a web page as confirmation")
	}
}

func TestBlocklistAndSearch(t *testing.T) {
	i := serve(t, Radarr, map[string]http.HandlerFunc{"DELETE /base/api/v3/queue/12": func(_ http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("blocklist") != "true" || q.Get("removeFromClient") != "true" || q.Get("skipRedownload") != "false" {
			t.Errorf("got %s", r.URL.RawQuery)
		}
	}})
	if err := i.Blocklist(context.Background(), 12); err != nil {
		t.Error(err)
	}
	p := serve(t, Prowlarr, map[string]http.HandlerFunc{"GET /base/api/v1/search": func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("query") != "le film & co" || !slices.Equal(q["categories"], []string{"2000", "5000"}) {
			t.Errorf("got %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `[{"title":"a","protocol":"torrent","magnetUrl":"magnet:?"},{"title":"b","protocol":"usenet","downloadUrl":"http://x"},{"title":"c","protocol":"torrent"}]`)
	}})
	got, err := p.Search(context.Background(), "le film & co", []string{"2000", "5000"}, false)
	if err != nil || len(got) != 1 || got[0].Title != "a" {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestUnreachableDoesNotLeakTheKey(t *testing.T) {
	i := Instance{Kind: Radarr, Name: "Radarr", URL: "http://127.0.0.1:1", APIKey: key}
	if _, err := i.Test(context.Background()); err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "injoignable") {
		t.Errorf("got %v", err)
	}
}

func TestQueuePack(t *testing.T) {
	i := serve(t, Sonarr, map[string]http.HandlerFunc{"GET /base/api/v3/queue": body(`{"totalRecords":3,"records":[
		{"id":1,"downloadId":"AA","trackedDownloadState":"imported"},
		{"id":2,"downloadId":"AA","trackedDownloadState":"importBlocked","statusMessages":[{"title":"Missing episode","messages":[]}]},
		{"id":3,"downloadId":"AA","trackedDownloadState":"importBlocked","statusMessages":[{"title":"Missing episode"},{"title":"E03.mkv","messages":["Unsupported"]}]}
	]}`)})
	q, err := i.Queue(t.Context())
	if err != nil || q["aa"].State != "importBlocked" || !slices.Equal(q["aa"].Reasons(), []string{"Missing episode", "E03.mkv : Unsupported"}) {
		t.Fatalf("got %+v, %v", q, err)
	}
}

func TestQueuePages(t *testing.T) {
	for _, broken := range []bool{false, true} {
		i := serve(t, Sonarr, map[string]http.HandlerFunc{"GET /base/api/v3/queue": func(w http.ResponseWriter, r *http.Request) {
			n := r.URL.Query().Get("page")
			if broken && n == "2" {
				fmt.Fprint(w, `{"totalRecords":21,"records":[]}`)
				return
			}
			fmt.Fprintf(w, `{"page":%s,"pageSize":1,"totalRecords":21,"records":[{"id":%s,"downloadId":%q}]}`, n, n, n)
		}})
		q, err := i.Queue(t.Context())
		if broken != (err != nil) || !broken && q["21"].ID != 21 {
			t.Errorf("broken=%v: got %d entries, %v", broken, len(q), err)
		}
	}
}

func TestSeasonHistory(t *testing.T) {
	done := time.Unix(1000000, 0).UTC()
	for _, tc := range []struct {
		name, last string
		want       bool
	}{
		{"missing episode", "grabbed", false},
		{"complete", "downloadFolderImported", true},
		{"failed", "downloadFailed", false},
		{"missing page", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := serve(t, Sonarr, map[string]http.HandlerFunc{"GET /base/api/v3/history": func(w http.ResponseWriter, r *http.Request) {
				page := r.URL.Query().Get("page")
				var events []string
				event := func(id, episode int, kind string, offset time.Duration) {
					events = append(events, fmt.Sprintf(`{"id":%d,"episodeId":%d,"downloadId":"ABC","eventType":%q,"date":%q}`, id, episode, kind, done.Add(offset).Format(time.RFC3339)))
				}
				if page == "1" {
					event(5, 1, "downloadFolderImported", time.Hour)
					event(3, 2, tc.last, 2*time.Hour)
				} else if page == "2" {
					event(4, 2, "downloadFolderImported", -time.Second)
					event(2, 1, "grabbed", -time.Minute)
				} else if tc.last != "" {
					event(1, 2, "grabbed", -time.Minute)
				}
				fmt.Fprintf(w, `{"page":%s,"pageSize":2,"totalRecords":5,"records":[%s]}`, page, strings.Join(events, ","))
			}})
			got, err := i.Imported(t.Context(), "abc", done.Add(-5*time.Minute))
			if got != tc.want || tc.want && err != nil || tc.last == "" && err == nil {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

func TestConnectLeavesNamesakesAlone(t *testing.T) {
	for _, kind := range []string{Radarr, Sonarr, Prowlarr} {
		for _, impl := range []string{"Transmission", "QBittorrent"} {
			t.Run(kind+"/"+impl, func(t *testing.T) {
				path := "/base/api/v3/downloadclient"
				if kind == Prowlarr {
					path = "/base/api/v1/downloadclient"
				}
				i := serve(t, kind, map[string]http.HandlerFunc{
					"GET " + path: body(fmt.Sprintf(`[{"id":7,"name":"Conveyarr","implementation":%q,"enable":true,"protocol":"torrent","fields":[{"name":"host","value":"other"}]}]`, impl)),
				})
				if _, err := i.Connect(t.Context(), Endpoint{URL: "http://conveyarr:8585"}, ""); err == nil || !strings.Contains(err.Error(), "enomme") {
					t.Errorf("namesake: %v", err)
				}
			})
		}
	}
}

func TestConnectionNeedsProof(t *testing.T) {
	for _, reply := range []string{`{}`, `{"appName":"Radarr","version":"?"}`} {
		i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/system/status": body(reply)})
		if _, err := i.Test(t.Context()); err == nil {
			t.Errorf("accepted status %s", reply)
		}
	}
	for _, reply := range []string{`<html>`, `{}`, `{"id":42,"implementation":"QBittorrent","name":"Conveyarr","enable":true,"protocol":"torrent","fields":[]}`} {
		i := serve(t, Radarr, map[string]http.HandlerFunc{
			"GET /base/api/v3/downloadclient":        body(`[]`),
			"GET /base/api/v3/downloadclient/schema": body(schema),
			"POST /base/api/v3/downloadclient":       body(reply),
		})
		if _, err := i.Connect(t.Context(), Endpoint{URL: "http://conveyarr:8585"}, ""); err == nil {
			t.Errorf("accepted write %s", reply)
		}
	}
}

func TestClientStatus(t *testing.T) {
	ep := Endpoint{URL: "https://[2001:db8::1]:9443/base", Username: "conveyarr"}
	client := `[{"id":7,"name":"Conveyarr","implementation":"QBittorrent","enable":true,"protocol":"torrent","fields":[
		{"name":"host","value":"[2001:db8::1]"},{"name":"port","value":9443},{"name":"urlBase","value":"/base"},
		{"name":"useSsl","value":true},{"name":"username","value":"conveyarr"},{"name":"movieCategory","value":"films"}]}]`
	for _, change := range []string{"", "films", "[2001:db8::1]", "9443", "/base", "useSsl", "enable"} {
		value := client
		if change != "" {
			value = strings.Replace(client, change, "0", 1)
		}
		i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/downloadclient": body(value)})
		i.ClientID = 7
		_, name, connected, err := i.ClientStatus(t.Context(), ep)
		if err != nil || name != "Conveyarr" || connected != (change == "") {
			t.Errorf("%s: client %q, connected %v, err %v", change, name, connected, err)
		}
	}
}

func TestSeesFileRequiresListing(t *testing.T) {
	i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/filesystem": body(`{}`)})
	if found, err := i.SeesFile(t.Context(), "/movies", "file"); found || err == nil {
		t.Errorf("invalid listing: %v, %v", found, err)
	}
}

func TestOwnClient(t *testing.T) {
	const at = `{"id":%d,"name":%q,"implementation":"QBittorrent","enable":true,"protocol":"torrent","fields":[
		{"name":"host","value":%q},{"name":"port","value":8585},{"name":"useSsl","value":false},{"name":"movieCategory","value":"films"}]}`
	ep := Endpoint{URL: "http://conveyarr:8585", Username: "conveyarr"}
	for name, c := range map[string]struct {
		clients, want string
		refused       bool
	}{
		"renamed":                  {fmt.Sprintf(at, 7, "Debrid", "conveyarr"), "Debrid", false},
		"after a new installation": {fmt.Sprintf(at, 9, "Conveyarr", "conveyarr"), "Conveyarr", false},
		"reused ID":                {fmt.Sprintf(at, 7, "Seedbox", "elsewhere"), "", false},
		"namesake":                 {fmt.Sprintf(at, 9, "Conveyarr", "elsewhere"), "", true},
		"renamed and namesake":     {fmt.Sprintf(at, 7, "Debrid", "conveyarr") + "," + fmt.Sprintf(at, 9, "conveyarr", "elsewhere"), "", true},
	} {
		i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/downloadclient": body("[" + c.clients + "]")})
		i.ClientID = 7
		_, got, connected, err := i.ClientStatus(t.Context(), ep)
		if got != c.want || connected != (c.want != "") || (err != nil) != c.refused {
			t.Errorf("%s: client %q, connected %v, %v", name, got, connected, err)
		}
	}
}

func TestMedia(t *testing.T) {
	for reply, want := range map[string]Media{
		`{"parsedMovieInfo":{"quality":{"quality":{"name":"WEBDL-1080p"}}},"movie":{"title":"Dune","year":2021,"tmdbId":1,"images":[{"coverType":"fanart","remoteUrl":"https://a/f.jpg"},{"coverType":"poster","url":"/MediaCover/1/poster.jpg","remoteUrl":"https://image.tmdb.org/t/p/original/p.jpg"}]}}`: {
			Title: "Dune (2021)", Quality: "WEBDL-1080p", Poster: "https://image.tmdb.org/t/p/w500/p.jpg", Link: "https://www.themoviedb.org/movie/1"},
		`{"series":{"title":"Dark","year":2017,"images":[{"coverType":"poster","remoteUrl":"/local.jpg"}]},"episodes":[{"seasonNumber":1,"episodeNumber":3,"title":"Past"}]}`: {
			Title: "Dark", Episode: "S01E03, Past"},
		`{"series":{"title":"Dark","tmdbId":2},"episodes":[{"seasonNumber":2,"episodeNumber":1},{"seasonNumber":2,"episodeNumber":2}]}`: {
			Title: "Dark", Episode: "Saison 2, 2 épisodes", Link: "https://www.themoviedb.org/tv/2"},
		`{"series":{"title":"Dark"},"episodes":[{"seasonNumber":1,"episodeNumber":1},{"seasonNumber":2,"episodeNumber":2}]}`: {
			Title: "Dark", Episode: "2 épisodes"},
		`{"title":"nothing","parsedMovieInfo":{"quality":{"quality":{"name":"Unknown"}}}}`: {},
	} {
		i := serve(t, Radarr, map[string]http.HandlerFunc{"GET /base/api/v3/parse": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("title") != "A & B" {
				t.Error("unexpected", r.URL)
			}
			fmt.Fprint(w, reply)
		}})
		got, err := i.Media(t.Context(), "A & B")
		if err != nil || got != want {
			t.Errorf("%+v instead of %+v, %v", got, want, err)
		}
	}
}
