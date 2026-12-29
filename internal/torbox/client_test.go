package torbox

import (
	"encoding/json"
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
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL).ForAccount("secret")
}

const nothing = `{"success":true,"error":"ITEM_NOT_FOUND","detail":"nothing","data":null}`

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, code string
	}{
		{401, `{"success":false,"error":"BAD_TOKEN","detail":"d"}`, "badToken"},
		{403, `{"success":false,"error":"PLAN_RESTRICTED_FEATURE","detail":"d"}`, "access_denied"},
		{429, `{"success":false,"error":"MONTHLY_LIMIT","detail":"d"}`, "maxTorrent"},
		{429, `{"success":false,"error":"ACTIVE_LIMIT","detail":"d"}`, "maxTransfer"},
		{429, `{"success":false,"error":"RATE_LIMIT_EXCEEDED","detail":"d"}`, "floodDetected"},
		{429, `slow down`, "floodDetected"},
		{400, `{"success":false,"error":"BOZO_TORRENT","detail":"d"}`, "badTorrentFile"},
		{400, `{"success":false,"error":"SOMETHING_NEW","detail":"explained"}`, "SOMETHING_NEW"},
		{500, `{"success":false,"error":"DATABASE_ERROR","detail":"d"}`, "internalError"},
		{503, `<html>`, "internalError"},
		{200, `{"success":true,"data":null}`, "internalError"},
		{404, nothing, "badId"},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		})
		_, err := c.Account(t.Context())
		if debrid.Code(err) != tc.code || !strings.HasPrefix(err.Error(), "TorBox : ") {
			t.Errorf("%s: got %v", tc.body, err)
		}
		if tc.code == "SOMETHING_NEW" && !strings.Contains(err.Error(), "explained") {
			t.Error("lost the explanation", err)
		}
		if tc.code == "floodDetected" {
			if wait := time.Until(err.(*debrid.Error).RetryAt); wait < 110*time.Second || wait > 120*time.Second {
				t.Error("wrong delay", wait)
			}
		}
	}
}

// The key is in the URL of the links: nothing may repeat or forward it.
func TestLinkKeepsTheKey(t *testing.T) {
	forwarded := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { forwarded = true }))
	defer other.Close()
	for name, h := range map[string]http.HandlerFunc{
		"cut": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"?"+r.URL.RawQuery, http.StatusTemporaryRedirect)
		},
		"not http": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"success":true,"data":"file:///secret"}`)
		},
	} {
		_, err := client(t, h).Link(t.Context(), "12/3")
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if forwarded {
		t.Error("the key was sent to another host")
	}
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("torrent_id") != "12" || q.Get("file_id") != "3" || q.Get("token") != "secret" {
			t.Error("wrong request", q)
		}
		fmt.Fprint(w, `{"success":true,"data":"https://cdn.example/film"}`)
	})
	if link, err := c.Link(t.Context(), "12/3"); err != nil || link != "https://cdn.example/film" {
		t.Error(link, err)
	}
}

func TestProgress(t *testing.T) {
	for _, tc := range []struct {
		row     string
		status  int
		percent float64
	}{
		{`{"download_state":"downloading","progress":0.25}`, debrid.StatusDownloading, 25},
		{`{"download_state":"metaDL"}`, debrid.StatusDownloading, 0},
		{`{"download_state":"stalled (no seeds)","progress":0.5}`, debrid.StatusDownloading, 50},
		{`{"download_state":"failed (Aborted)","progress":1}`, debrid.StatusDownloading, 99.9},
		{`{"download_state":"queuedDL"}`, debrid.StatusQueued, 0},
		{`{"download_state":"checkingResumeData","progress":0.5}`, debrid.StatusVerifying, 50},
		{`{"download_state":"paused","progress":0.5}`, debrid.StatusPaused, 50},
		{`{"download_state":"completed","progress":1}`, debrid.StatusVerifying, 99.9},
		{`{"download_state":"uploading","progress":1,"download_finished":true}`, debrid.StatusVerifying, 99.9},
		{`{"download_state":"uploading","progress":1,"download_finished":true,"download_present":true}`, debrid.StatusSeeding, 100},
	} {
		var r row
		if err := json.Unmarshal([]byte(tc.row), &r); err != nil {
			t.Fatal(err)
		}
		if status, percent := r.progress(); status != tc.status || percent != tc.percent {
			t.Errorf("%s: got %d, %v", tc.row, status, percent)
		}
		if r.torrent().Nodes != nil {
			t.Error("an unknown list looks like an empty one", tc.row)
		}
	}
}

func TestListAndQueue(t *testing.T) {
	queue := `{"success":true,"data":[{"id":7,"hash":"AAAA","name":"a"}]}`
	list := `{"success":true,"data":[{"id":1,"hash":"bbbb","progress":0.5,"download_state":"downloading"}]}`
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/queued/getqueued":
			fmt.Fprint(w, queue)
		case "/v1/api/torrents/mylist":
			fmt.Fprint(w, list)
		case "/v1/api/torrents/myitem":
			fmt.Fprint(w, `{"success":true,"data":{"id":9,"hash":"aaaa","size":30,"progress":1,"download_finished":true,"download_present":true,
				"files":[{"id":4,"name":"Film/a.mkv","size":10},{"id":2,"name":"Film/b.srt","size":20}]}}`)
		default:
			t.Error("unexpected", r.URL)
		}
	})
	if all, err := c.Seedbox(t.Context()); err != nil || len(all) != 2 || all["q7:aaaa"] != "aaaa" || all["1"] != "bbbb" {
		t.Fatal(all, err)
	}
	ts, err := c.List(t.Context(), []string{"q7:aaaa", "1"})
	if err != nil || ts["q7:aaaa"].Status != debrid.StatusQueued || ts["1"].Percent != 50 {
		t.Fatal(ts, err)
	}
	// It starts: the ID asked for now leads to another one.
	queue, list = nothing, `{"success":true,"data":[{"id":9,"hash":"aaaa","progress":1,"download_finished":true,"download_present":true}]}`
	ts, err = c.List(t.Context(), []string{"q7:aaaa", "1"})
	if debrid.Code(err) != "badId" || len(ts) != 1 || ts["q7:aaaa"].ID != "9" {
		t.Fatal(ts, err)
	}
	fs, ordered := ts["q7:aaaa"].Files()
	want := []debrid.File{{ID: "9/4", URL: "9/4", Path: "Film/a.mkv", Size: 10, Percent: 100}, {ID: "9/2", URL: "9/2", Path: "Film/b.srt", Size: 20, Percent: 100}}
	if !ordered || !slices.Equal(fs, want) {
		t.Error(fs, ordered)
	}
}

func TestPages(t *testing.T) {
	const total = 2300
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		var offset, limit int
		fmt.Sscan(r.URL.Query().Get("offset"), &offset)
		fmt.Sscan(r.URL.Query().Get("limit"), &limit)
		if strings.HasSuffix(r.URL.Path, "getqueued") || offset >= total {
			w.WriteHeader(404)
			fmt.Fprint(w, nothing)
			return
		}
		rows := []map[string]any{}
		for i := offset; i < min(total, offset+limit); i++ {
			rows = append(rows, map[string]any{"id": i + 1, "hash": fmt.Sprint("h", i+1)})
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "data": rows})
	})
	if all, err := c.Seedbox(t.Context()); err != nil || len(all) != total {
		t.Error(len(all), err)
	}
}

func TestAdd(t *testing.T) {
	var reply string
	var got map[string]string
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/torrents/createtorrent":
			got = map[string]string{}
			r.ParseMultipartForm(1 << 20)
			for k, v := range r.MultipartForm.Value {
				got[k] = v[0]
			}
			for k, f := range r.MultipartForm.File {
				got[k] = f[0].Filename
			}
			fmt.Fprint(w, reply)
		case "/v1/api/queued/getqueued":
			fmt.Fprint(w, nothing)
		case "/v1/api/torrents/mylist":
			fmt.Fprint(w, `{"success":true,"data":[{"id":5,"hash":"aaaa"}]}`)
		}
	})
	for _, tc := range []struct{ reply, id string }{
		{`{"success":true,"data":{"hash":"aaaa","torrent_id":3}}`, "3"},
		{`{"success":true,"data":{"hash":"aaaa","torrent_id":3,"details":{"id":3,"hash":"aaaa","progress":0.5}}}`, "3"},
		{`{"success":true,"data":{"hash":"AAAA","queued_id":8}}`, "q8:aaaa"},
		{`{"success":true,"data":{"id":6}}`, "6"},
		{`{"success":true,"data":[{"id":7}]}`, "7"},
		{`{"success":true,"data":[{"hash":"bbbb","id":9},{"hash":"AAAA","id":4}]}`, "4"},
		{`{"success":true,"data":[{"hash":"bbbb","id":9},{"hash":"aaaa","queued_id":8}]}`, "q8:aaaa"},
		{`{"success":true,"data":[{"queued_id":8}]}`, "q8:aaaa"},
		{`{"success":true,"data":[{"hash":"bbbb","id":9},{"id":4}]}`, ""},
		{`{"success":true,"data":[]}`, ""},
		{`{"success":false,"error":"DUPLICATE_ITEM"}`, "5"},
		{`{"success":true,"data":{"hash":"aaaa"}}`, ""},
	} {
		reply = tc.reply
		tor, err := c.Add(t.Context(), debrid.Request{Hash: "aaaa", Magnet: "magnet:?x", CachedOnly: true})
		if tor.ID != tc.id || (err != nil) != (tc.id == "") {
			t.Errorf("%s: got %q, %v", tc.reply, tor.ID, err)
		}
	}
	if got["magnet"] != "magnet:?x" || got["allow_zip"] != "false" || got["add_only_if_cached"] != "true" || got["seed"] != "" {
		t.Error("wrong form", got)
	}
	c.Add(t.Context(), debrid.Request{Hash: "aaaa", Name: "é", File: []byte("d"), Seed: true})
	if got["file"] != "é.torrent" || got["magnet"] != "" || got["add_only_if_cached"] != "false" || got["seed"] != "2" {
		t.Error("wrong form", got)
	}
	if c.Add(t.Context(), debrid.Request{Hash: "aaaa", Magnet: "magnet:?x", Seed: true, NoSeed: true}); got["seed"] != "3" {
		t.Error("wrong form", got)
	}
}

func TestRemove(t *testing.T) {
	var calls []string
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, fmt.Sprint(r.URL.Path, body))
		if body["torrent_id"] == 2.0 {
			w.WriteHeader(409)
			fmt.Fprint(w, `{"success":false,"error":"NOT_OWNER"}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":null}`)
	})
	done, err := c.Remove(t.Context(), "1", "2", "q3:aaaa")
	if debrid.Code(err) != "badId" || !slices.Equal(done, []string{"1", "q3:aaaa"}) {
		t.Error(done, err)
	}
	if len(calls) != 3 || calls[2] != "/v1/api/queued/controlqueuedmap[operation:delete queued_id:3]" {
		t.Error(calls)
	}
}

func TestAccount(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("no key")
		}
		if r.URL.Path == "/v1/api/torrents/mylist" {
			w.WriteHeader(404)
			fmt.Fprint(w, nothing)
			return
		}
		fmt.Fprintf(w, `{"success":true,"data":{"id":42,"email":"a@b.c","plan":3,"premium_expires_at":%q}}`, time.Now().Add(49*time.Hour).Format(time.RFC3339))
	})
	a, err := c.Account(t.Context())
	if err != nil || a.Identity() != "42" || a.Username != "a@b.c" || a.AccountType != 1 || a.PremiumLeft/86400 != 2 {
		t.Error(a, err)
	}
	if limits, err := c.Limits(t.Context()); err != nil || limits != nil {
		t.Error("an account without torrents is valid", limits, err)
	}
}

// The API replaces every field at once, so an edit sends back what it keeps.
func TestEdit(t *testing.T) {
	var got string
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/api/torrents/myitem" {
			fmt.Fprint(w, `{"success":true,"data":{"id":5,"hash":"aaaa","name":"Old","tags":["one"],"alternative_hashes":["bbbb"],"airlocked":true}}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(raw)
		fmt.Fprint(w, `{"success":true,"data":null}`)
	})
	name, free := "New", false
	for _, tc := range []struct {
		edit debrid.Edit
		want string
	}{
		{debrid.Edit{Name: &name}, `{"airlocked":true,"alternative_hashes":["bbbb"],"name":"New","tags":["one"],"torrent_id":5}`},
		{debrid.Edit{Tags: &[]string{}, Protected: &free}, `{"airlocked":false,"alternative_hashes":["bbbb"],"name":"Old","tags":[],"torrent_id":5}`},
	} {
		if err := c.Edit(t.Context(), "5", tc.edit); err != nil || got != "PUT /v1/api/torrents/edittorrent "+tc.want {
			t.Error(got, err)
		}
	}
	got = ""
	if err := c.Edit(t.Context(), "q5:aaaa", debrid.Edit{Name: &name}); err == nil || got != "" {
		t.Error("edited a queued torrent", got, err)
	}
}

func TestDo(t *testing.T) {
	var got string
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(raw)
		fmt.Fprint(w, `{"success":true,"data":null}`)
	})
	for _, tc := range []struct{ id, action, want string }{
		{"5", debrid.Reannounce, `POST /v1/api/torrents/controltorrent {"operation":"reannounce","torrent_id":5}`},
		{"5", debrid.Resume, `POST /v1/api/torrents/controltorrent {"operation":"resume","torrent_id":5}`},
		{"q5:aaaa", debrid.Start, `POST /v1/api/queued/controlqueued {"operation":"start","queued_id":5}`},
		{"5", debrid.Start, ""}, {"q5:aaaa", debrid.Resume, ""}, {"5", "delete", ""}, {"x", debrid.Resume, ""},
	} {
		got = ""
		if err := c.Do(t.Context(), tc.id, tc.action); got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s %s: got %q, %v", tc.action, tc.id, got, err)
		}
	}
}

func TestExportZipAndStats(t *testing.T) {
	link := "https://cdn/a.zip"
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v1/api/torrents/exportdata":
			if q.Get("torrent_id") == "6" {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"success":false,"error":"ITEM_NOT_FOUND"}`)
				return
			}
			fmt.Fprint(w, "d4:infode")
		case "/v1/api/torrents/requestdl":
			if q.Get("zip_link") != "true" || q.Get("torrent_id") != "5" || q.Has("file_id") {
				t.Error("wrong query", r.URL.Path)
			}
			fmt.Fprintf(w, `{"success":true,"data":%q}`, link)
		case "/v1/api/user/stats":
			fmt.Fprint(w, `{"success":true,"data":{"general":{"total_downloaded":10,"total_uploaded":25,"ratio":2.5,"total_items_downloaded":3}}}`)
		}
	})
	if file, err := c.Export(t.Context(), "5"); err != nil || string(file) != "d4:infode" {
		t.Errorf("%q, %v", file, err)
	}
	if file, err := c.Export(t.Context(), "6"); err == nil || file != nil {
		t.Errorf("%q, %v", file, err)
	}
	if got, err := c.Zip(t.Context(), "5"); err != nil || got != link {
		t.Error(got, err)
	}
	if s, err := c.Stats(t.Context()); err != nil || s != (debrid.Stats{Torrents: 3, Downloaded: 10, Uploaded: 25, Ratio: 2.5}) {
		t.Error(s, err)
	}
}

func TestTorrents(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/api/queued/getqueued" {
			fmt.Fprint(w, `{"success":true,"data":[{"id":8,"hash":"BBBB","name":"Queued"}]}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":[
			{"id":1,"hash":"aaaa","name":"A","size":100,"download_state":"uploading","progress":1,"download_present":true,"download_finished":true,"ratio":1.5,"upload_speed":7,"total_uploaded":150,
			 "seeds":2,"peers":3,"created_at":"2026-01-02T03:04:05Z","expires_at":null,"private":true,"airlocked":true,"tags":["x"],"tracker":"udp://t","tracker_message":"ok","magnet":"magnet:?m"},
			{"id":2,"hash":"cccc","name":"C","download_state":"failed (Aborted)"}]}`)
	})
	ts, err := c.Torrents(t.Context())
	if err != nil || len(ts) != 3 {
		t.Fatal(ts, err)
	}
	a := ts[slices.IndexFunc(ts, func(t debrid.Torrent) bool { return t.ID == "1" })]
	if a.Ratio != 1.5 || a.UpSpeed != 7 || a.Uploaded != 150 || a.Seeds != 2 || a.Peers != 5 || a.Created != 1767323045 || a.Expires != 0 || !a.Private || !a.Protected || a.Failed ||
		!slices.Equal(a.Tags, []string{"x"}) || a.Tracker != "udp://t" || a.TrackerMessage != "ok" || a.Magnet != "magnet:?m" || a.Status != debrid.StatusSeeding {
		t.Errorf("%+v", a)
	}
	if !slices.ContainsFunc(ts, func(t debrid.Torrent) bool { return t.ID == "2" && t.Failed }) || !slices.ContainsFunc(ts, func(t debrid.Torrent) bool { return t.ID == "q8:bbbb" }) {
		t.Error(ts)
	}
}

func TestCooldown(t *testing.T) {
	until := time.Now().Add(13 * time.Hour).Truncate(time.Second)
	date := until.Format(time.RFC3339)
	for _, tc := range []struct {
		code, reply, account string
		want                 time.Time
	}{
		{"COOLDOWN_LIMIT", date, "", until},
		{"COOLDOWN_LIMIT", "", date, until},
		{"COOLDOWN_LIMIT", "bad", "2020-01-01T00:00:00Z", time.Time{}},
		{"COOLDOWN_LIMIT", "", "", time.Time{}},
		{"MONTHLY_LIMIT", date, date, time.Time{}},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/api/user/me" {
				if tc.account == "" {
					w.WriteHeader(503)
					return
				}
				fmt.Fprintf(w, `{"success":true,"data":{"id":42,"cooldown_until":%q}}`, tc.account)
				return
			}
			w.WriteHeader(429)
			fmt.Fprintf(w, `{"success":false,"error":%q,"data":{"cooldown_until":%q}}`, tc.code, tc.reply)
		})
		_, err := c.Add(t.Context(), debrid.Request{Magnet: "magnet:?x"})
		if debrid.Code(err) != "maxTorrent" || !err.(*debrid.Error).RetryAt.Equal(tc.want) {
			t.Errorf("%+v: got %#v", tc, err)
		}
	}
}
