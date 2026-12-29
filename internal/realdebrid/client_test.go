package realdebrid

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func client(t *testing.T, h http.HandlerFunc) debrid.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || strings.Contains(r.URL.String(), "secret") {
			t.Error("wrong authentication")
		}
		http.StripPrefix("/rest/1.0", h).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL).ForAccount("secret")
}

func TestAccount(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			fmt.Fprint(w, `{"id":42,"username":"Marie","type":"premium","premium":86400}`)
		case "/torrents/activeCount":
			fmt.Fprint(w, `{"nb":3,"limit":5}`)
		default:
			t.Error(r.URL)
		}
	})
	a, err := c.Account(t.Context())
	if err != nil || a.Identity() != "42" || a.Username != "Marie" || a.AccountType != 1 || a.PremiumLeft != 86400 {
		t.Error(a, err)
	}
	if limits, err := c.Limits(t.Context()); err != nil || limits["activeTransferCount"] != (debrid.Limit{Current: 3, Value: 5}) {
		t.Error(limits, err)
	}
	if !slices.Equal(c.Actions(), []string{debrid.ActionChoose}) {
		t.Error(c.Actions())
	}
	_, export := c.Export(t.Context(), "a")
	_, zip := c.Zip(t.Context(), "a")
	_, stats := c.Stats(t.Context())
	for _, err := range []error{export, zip, stats, c.Do(t.Context(), "a", debrid.Stop), c.Edit(t.Context(), "a", debrid.Edit{})} {
		if err != debrid.ErrUnsupported {
			t.Error(err)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		status, number int
		code           string
	}{
		{401, 8, "badToken"},
		{403, 9, "access_denied"},
		{403, 22, "access_denied"},
		{403, 35, "infringingFile"},
		{400, 29, "torrentTooBig"},
		{400, 30, "badTorrentFile"},
		{404, 7, "badId"},
		{509, 21, "maxTransfer"},
		{403, 36, "maxData"},
		{429, 0, "floodDetected"},
		{403, 5, "floodDetected"},
		{400, 34, "floodDetected"},
		{503, -1, "internalError"},
		{200, 0, "internalError"},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(tc.status)
			if tc.number == 0 {
				fmt.Fprint(w, "<html>secret</html>")
				return
			}
			fmt.Fprintf(w, `{"error_code":%d,"error":"https://host/secret"}`, tc.number)
		})
		_, err := c.Account(t.Context())
		if debrid.Code(err) != tc.code || strings.Contains(err.Error(), "secret") {
			t.Errorf("%+v: %v", tc, err)
		}
		if tc.number == 35 && !strings.Contains(err.Error(), "légales") {
			t.Error(err)
		}
		if tc.code == "floodDetected" {
			var de *debrid.Error
			if !errors.As(err, &de) || time.Until(de.RetryAt) < 119*time.Second {
				t.Error(err)
			}
		}
	}
}

func TestAccountBlock(t *testing.T) {
	calls := 0
	c := client(t, func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(429) })
	saved := map[string]time.Time{}
	c.TrackBlocks(map[string]time.Time{}, func(blocks map[string]time.Time) { saved = blocks })
	c.Account(t.Context())
	fresh := c.ForAccount("secret")
	fresh.TrackBlocks(saved, nil)
	for _, same := range []debrid.Client{c.WithKey("new"), fresh} {
		if _, err := same.Link(t.Context(), "link"); debrid.Code(err) != "floodDetected" {
			t.Error(err)
		}
	}
	c.ForAccount("secret").Account(t.Context())
	if calls != 2 {
		t.Error(calls)
	}
}

func TestLink(t *testing.T) {
	for _, link := range []string{"https://cdn/file", "file:///etc", "https://cdn/?token=secret", ""} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/unrestrict/link" || r.PostFormValue("link") != "https://host/d/abc?x=1&y=2" {
				t.Error(r.URL)
			}
			fmt.Fprintf(w, `{"download":%q}`, link)
		})
		got, err := c.Link(t.Context(), "https://host/d/abc?x=1&y=2")
		if link == "https://cdn/file" {
			if err != nil || got != link {
				t.Error(got, err)
			}
		} else if err == nil || got != "" || strings.Contains(err.Error(), "secret") {
			t.Error(got, err)
		}
	}
}

func TestStates(t *testing.T) {
	for _, tc := range []struct {
		state  string
		status int
		failed bool
	}{
		{"downloaded", debrid.StatusFinished, false},
		{"downloading", debrid.StatusDownloading, false},
		{"magnet_conversion", debrid.StatusVerifying, false},
		{"waiting_files_selection", debrid.StatusPaused, false},
		{"queued", debrid.StatusQueued, false},
		{"uploading", debrid.StatusVerifying, false},
		{"compressing", debrid.StatusVerifying, false},
		{"future", debrid.StatusVerifying, false},
		{"magnet_error", debrid.StatusDownloading, true},
		{"virus", debrid.StatusDownloading, true},
		{"error", debrid.StatusDownloading, true},
		{"dead", debrid.StatusDownloading, true},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"id":"a","filename":"Film","status":%q,"progress":100}]`, tc.state)
		})
		ts, err := c.Torrents(t.Context())
		if err != nil || len(ts) != 1 {
			t.Fatal(ts, err)
		}
		x := ts[0]
		if x.Status != tc.status || x.Failed != tc.failed || x.Waiting != (tc.state == "waiting_files_selection") || (x.Percent == 100) != (tc.state == "downloaded") || x.Failed && x.ErrorString == "" {
			t.Error(tc, x)
		}
	}
}

func TestPages(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/torrents" {
			t.Error(r.URL)
		}
		w.Header().Set("X-Total-Count", "2")
		switch r.URL.Query().Get("offset") {
		case "0":
			fmt.Fprint(w, `[{"id":"a","hash":"ABC","filename":"Film","status":"downloading","progress":53.2,"speed":56,"seeders":7,"bytes":1200}]`)
		case "1":
			fmt.Fprint(w, `[{"id":"b","hash":"DEF","status":"downloaded"}]`)
		default:
			t.Error(r.URL)
		}
	})
	all, err := c.Seedbox(t.Context())
	if err != nil || len(all) != 2 || all["a"] != "abc" || all["b"] != "def" {
		t.Error(all, err)
	}
	acts, err := c.Activity(t.Context(), []string{"a", "c"})
	if debrid.Code(err) != "badId" || len(acts) != 1 || acts["a"].Percent != 53.2 || acts["a"].Peers != 7 || acts["a"].Speed != 56 || acts["a"].Size != 1200 {
		t.Error(acts, err)
	}
}

const files = `"files":[{"id":9,"path":"/Film/Sample.mkv","bytes":3,"selected":0},{"id":3,"path":"/Film/Film.MKV","bytes":100,"selected":1},{"id":5,"path":"/Film/Subs/fr.srt","bytes":2,"selected":1}]`

func TestChoose(t *testing.T) {
	var selection string
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "PUT /torrents/addTorrent":
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != "torrent bytes" {
				t.Error(raw)
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":"ABC"}`)
		case "GET /torrents/info/ABC":
			if selection == "" {
				fmt.Fprint(w, `{"id":"ABC","status":"waiting_files_selection","original_bytes":105,`+files+`}`)
			} else {
				fmt.Fprint(w, `{"id":"ABC","status":"downloaded","bytes":102,"links":["video","subs"],`+files+`}`)
			}
		case "POST /torrents/selectFiles/ABC":
			selection = r.PostFormValue("files")
			w.WriteHeader(204)
		default:
			t.Error(r.URL)
		}
	})
	tor, err := c.Add(t.Context(), debrid.Request{File: []byte("torrent bytes"), Wait: true})
	if err != nil || !tor.Waiting || len(tor.Nodes) != 3 || tor.TotalSize != 105 || selection != "" {
		t.Fatal(tor, err)
	}
	if err := c.Choose(t.Context(), tor.ID, []string{"9", "3", "5"}); err == nil || selection != "" {
		t.Error(selection, err)
	}
	if err := c.Choose(t.Context(), tor.ID, []string{"9"}); err != nil || selection != "3,5" {
		t.Fatal(selection, err)
	}
	ts, err := c.List(t.Context(), []string{tor.ID})
	fs, _ := ts[tor.ID].Files()
	want := []debrid.File{{ID: "3", Path: "Film/Film.MKV", Size: 100, URL: "video", Percent: 100}, {ID: "5", Path: "Film/Subs/fr.srt", Size: 2, URL: "subs", Percent: 100}}
	if err != nil || !slices.Equal(fs, want) {
		t.Error(fs, err)
	}
}

func TestAdd(t *testing.T) {
	for _, tc := range []struct {
		state, code string
		only, queue bool
	}{
		{"downloaded", "", true, false},
		{"magnet_conversion", "notAddTorrent", true, false},
		{"downloading", "notAddTorrent", true, false},
		{"queued", "maxTransfer", false, true},
		{"downloading", "", false, false},
		{"blocked", "infringingFile", false, false},
	} {
		t.Run(tc.state+tc.code, func(t *testing.T) {
			t.Parallel()
			selected, deleted := false, false
			c := client(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /torrents/addMagnet":
					if r.PostFormValue("magnet") != "magnet:?xt=a&dn=Film" {
						t.Error("wrong magnet")
					}
					w.WriteHeader(201)
					fmt.Fprint(w, `{"id":"a"}`)
				case "GET /torrents/info/a":
					state := tc.state
					if !selected && state != "magnet_conversion" {
						state = "waiting_files_selection"
					}
					fmt.Fprintf(w, `{"id":"a","status":%q,"links":["video","subs"],%s}`, state, files)
				case "POST /torrents/selectFiles/a":
					if tc.state == "blocked" {
						w.WriteHeader(403)
						fmt.Fprint(w, `{"error_code":35}`)
						return
					}
					selected = r.PostFormValue("files") == "all"
					w.WriteHeader(204)
				case "DELETE /torrents/delete/a":
					deleted = true
					w.WriteHeader(204)
				default:
					t.Error(r.URL)
				}
			})
			tor, err := c.Add(t.Context(), debrid.Request{Magnet: "magnet:?xt=a&dn=Film", CachedOnly: tc.only, NoQueue: tc.queue})
			if debrid.Code(err) != tc.code || deleted != (tc.code != "") || tc.code == "" && (!selected || tor.ID != "a" || tc.only && tor.Percent != 100) {
				t.Error(tor, err, deleted)
			}
		})
	}
}

func TestArchive(t *testing.T) {
	for _, mode := range []string{"separate", "still packed", "already selected"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var choices []string
			c := client(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/torrents/addMagnet":
					w.WriteHeader(201)
					fmt.Fprint(w, `{"id":"a"}`)
				case "/torrents/info/a":
					if len(choices) == 0 {
						fmt.Fprint(w, `{"id":"a","status":"waiting_files_selection"}`)
						return
					}
					if len(choices) > 1 && mode == "separate" {
						fmt.Fprint(w, `{"id":"a","status":"downloaded","links":["video","subs"],`+files+`}`)
						return
					}
					fmt.Fprint(w, `{"id":"a","status":"downloaded","links":["rar"],`+files[:len(files)-1]+`,{"id":6,"path":"/Film/doc.txt","bytes":20,"selected":1}]}`)
				case "/torrents/selectFiles/a":
					choices = append(choices, r.PostFormValue("files"))
					if len(choices) > 1 && mode == "already selected" {
						w.WriteHeader(202)
						fmt.Fprint(w, `{"error_code":31}`)
						return
					}
					w.WriteHeader(204)
				case "/torrents/delete/a":
					w.WriteHeader(204)
				default:
					t.Error(r.URL)
				}
			})
			tor, err := c.Add(t.Context(), debrid.Request{Magnet: "magnet:?xt=a"})
			if !slices.Equal(choices, []string{"all", "3,5"}) {
				t.Error(choices)
			}
			if mode == "separate" {
				if err != nil || len(tor.Nodes) != 2 || tor.Nodes[0].URL != "video" {
					t.Error(tor, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "RAR") {
				t.Error(tor, err)
			}
		})
	}
}

func TestRemove(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "DELETE /torrents/delete/gone":
			w.WriteHeader(404)
		case "DELETE /torrents/delete/ok":
			w.WriteHeader(204)
		default:
			w.WriteHeader(503)
		}
	})
	gone, err := c.Remove(t.Context(), "gone", "ok")
	if debrid.Code(err) != "badId" || !slices.Equal(gone, []string{"ok"}) {
		t.Error(gone, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if gone, err := c.Remove(ctx, "later"); err == nil || len(gone) != 0 {
		t.Error(gone, err)
	}
}

func TestEmptyAccount(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	if ts, err := c.Seedbox(t.Context()); err != nil || len(ts) != 0 {
		t.Error(ts, err)
	}
	if _, err := c.Account(t.Context()); err == nil {
		t.Error("empty user")
	}
}

func TestRefusedWithoutDetails(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(451) })
	if _, err := c.Add(t.Context(), debrid.Request{Magnet: "magnet:?xt=a"}); debrid.Code(err) != "infringingFile" || !strings.Contains(err.Error(), "légales") {
		t.Error(err)
	}
}

func TestLinkDoesNotForwardKey(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/unrestrict/link" {
			t.Error("followed redirect")
			return
		}
		http.Redirect(w, r, "/rest/1.0/user?key=secret", http.StatusTemporaryRedirect)
	})
	if link, err := c.Link(t.Context(), "link"); err == nil || link != "" || strings.Contains(err.Error(), "secret") {
		t.Error(link, err)
	}
}

func TestAlreadyActive(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/torrents/addMagnet":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error_code":33}`)
		case "/torrents":
			fmt.Fprint(w, `[{"id":"a","hash":"ABC","status":"downloading"}]`)
		case "/torrents/info/a":
			fmt.Fprint(w, `{"id":"a","hash":"ABC","status":"downloading"}`)
		default:
			t.Error("changed an existing torrent", r.URL.Path)
		}
	})
	req := debrid.Request{Magnet: "magnet:?xt=abc", Hash: "abc", CachedOnly: true}
	if _, err := c.Add(t.Context(), req); debrid.Code(err) != "notAddTorrent" {
		t.Error(err)
	}
	req.CachedOnly = false
	if tor, err := c.Add(t.Context(), req); err != nil || tor.ID != "a" || !tor.Existing {
		t.Error(tor, err)
	}
}

func TestPacing(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"id":123,"type":"premium"}`) })
	start := time.Now()
	for range 3 {
		if _, err := c.WithKey("secret").Account(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 2*time.Minute/250 {
		t.Error("requests too close", elapsed)
	}
}
