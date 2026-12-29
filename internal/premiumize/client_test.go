package premiumize

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || strings.Contains(r.URL.String(), "secret") {
			t.Error("wrong authentication")
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL).ForAccount("secret").(*Client)
}

func TestAccount(t *testing.T) {
	until := fmt.Sprint(time.Now().Add(49 * time.Hour).Unix())
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/account/info" {
			t.Error(r.Method, r.URL)
		}
		fmt.Fprintf(w, `{"status":"success","customer_id":"42","premium_until":%s,"limit_used":0.42}`, until)
	})
	a, err := c.Account(t.Context())
	if err != nil || a.Identity() != "42" || a.Username == "" || a.AccountType != 1 || a.PremiumLeft/86400 != 2 {
		t.Error(a, err)
	}
	if l, err := c.Limits(t.Context()); err != nil || l["usagePercent"] != (debrid.Limit{Current: 42, Value: 100}) {
		t.Error(l, err)
	}
	until = "null"
	if a, err := c.Account(t.Context()); err != nil || a.AccountType != 0 || a.PremiumLeft != 0 {
		t.Error(a, err)
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		status    int
		api, want string
	}{
		{200, "authentication_failed", "badToken"},
		{200, "permission_denied", "access_denied"},
		{200, "not_found", "badId"},
		{200, "rate_limit_reached", "floodDetected"},
		{200, "account_limit_reached", "maxData"},
		{200, "service_limit_reached", "maxData"},
		{200, "service_unsupported", "notAddTorrent"},
		{200, "invalid_request", "badArguments"},
		{200, "link_generation_failed", "internalError"},
		{200, "unknown-secret", "internalError"},
		{503, "not_found", "internalError"},
		{401, "", "badToken"},
		{403, "", "access_denied"},
		{429, "", "floodDetected"},
		{502, "", "internalError"},
	} {
		calls := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(tc.status)
			if tc.api != "" {
				fmt.Fprintf(w, `{"status":"error","code":%q,"message":"https://host/?apikey=secret"}`, tc.api)
			} else {
				fmt.Fprint(w, "secret")
			}
		})
		_, err := c.Account(t.Context())
		if debrid.Code(err) != tc.want || strings.Contains(err.Error(), "secret") {
			t.Errorf("%+v: %v", tc, err)
		}
		if tc.want == "floodDetected" {
			_, err = c.WithKey("secret").Account(t.Context())
			if calls != 1 || debrid.Code(err) != tc.want || time.Until(err.(*debrid.Error).RetryAt) < 80*time.Second {
				t.Fatal(calls, err)
			}
			c.ForAccount("secret").Account(t.Context())
			if calls != 2 {
				t.Error("blocked another account")
			}
		}
	}
}

const hash = "abcdef0123456789abcdef0123456789abcdef01"
const magnet = "magnet:?xt=urn:btih:" + hash

func TestCached(t *testing.T) {
	var hashes []string
	for i := range 102 {
		hashes = append(hashes, fmt.Sprintf("%040x", i))
	}
	calls := 0
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		items := r.PostForm["items[]"]
		if r.Method != "POST" || r.URL.Path != "/api/cache/check" || len(items) > 100 || items[0] != "magnet:?xt=urn:btih:"+hashes[calls*100] {
			t.Error(r.URL, items)
		}
		calls++
		if calls == 1 {
			fmt.Fprintf(w, `{"status":"success","response":[%strue]}`, strings.Repeat("false,", 99))
		} else {
			fmt.Fprint(w, `{"status":"success","response":[null,true]}`)
		}
	})
	got, err := c.Cached(t.Context(), hashes)
	_, unknown := got[hashes[100]]
	if err != nil || calls != 2 || len(got) != 101 || unknown || !got[hashes[99]] || !got[hashes[101]] {
		t.Fatal(got, err)
	}
}

func TestAdd(t *testing.T) {
	reply := "false"
	var created []string
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/cache/check":
			if r.FormValue("items[]") != magnet {
				t.Error(r.Form)
			}
			fmt.Fprintf(w, `{"status":"success","response":[%s]}`, reply)
		case "POST /api/transfer/create":
			if file, header, err := r.FormFile("src"); err == nil {
				data, _ := io.ReadAll(file)
				file.Close()
				created = append(created, header.Filename+"="+string(data))
			} else {
				created = append(created, r.FormValue("src"))
			}
			fmt.Fprint(w, `{"status":"success","id":"abc","name":"Film"}`)
		case "GET /api/transfer/list":
			fmt.Fprint(w, `{"status":"success","transfers":[{"id":"abc","status":"queued"},{"id":"other","status":"running"}]}`)
		default:
			t.Error(r.Method, r.URL)
		}
	})
	for _, req := range []debrid.Request{
		{Hash: hash, Magnet: magnet + "&dn=Film", CachedOnly: true},
		{Hash: hash, Name: "Été", File: []byte("data"), CachedOnly: true},
	} {
		n := len(created)
		for _, answer := range []string{"false", "", "null", "true,false"} {
			reply = answer
			if _, err := c.Add(t.Context(), req); err == nil || (debrid.Code(err) == "notAddTorrent") != (reply == "false") || len(created) != n {
				t.Fatal(answer, created, err)
			}
		}
		reply = "true"
		if tor, err := c.Add(t.Context(), req); err != nil || tor.ID != "abc" || tor.Hash != hash {
			t.Fatal(tor, err)
		}
	}
	if !slices.Equal(created, []string{magnet + "&dn=Film", "Été.torrent=data"}) {
		t.Error(created)
	}
	if inventory, err := c.Seedbox(t.Context()); err != nil || !maps.Equal(inventory, map[string]string{"abc": hash, "other": ""}) {
		t.Error(inventory, err)
	}
	if other, _ := c.ForAccount("secret").Seedbox(t.Context()); other["abc"] != "" {
		t.Error("hash leaked to another account")
	}
}

func TestDuplicate(t *testing.T) {
	for _, tc := range []struct {
		name, rows, want string
	}{
		{"magnet", `{"id":"other","name":"Film"},{"id":"old","name":"Renamed","src":"` + magnet + `&tr=secret"}`, "old"},
		{"known", `{"id":"saved","name":"Renamed"}`, "saved"},
		{"conflicting", `{"id":"saved","src":"magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, ""},
		{"name only", `{"id":"other","name":"Film","src":"https://host/api/job/src?id=secret"}`, ""},
		{"hash outside xt", `{"id":"other","src":"magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&dn=` + hash + `"}`, ""},
		{"ambiguous", `{"id":"one","src":"` + magnet + `"},{"id":"two","src":"` + magnet + `"}`, ""},
		{"missing", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := client(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/transfer/create":
					fmt.Fprint(w, `{"status":"error","message":"You already added this job."}`)
				case "/api/transfer/list":
					fmt.Fprintf(w, `{"status":"success","transfers":[%s]}`, tc.rows)
				default:
					t.Error("unexpected request", r.URL.Path)
				}
			})
			c.RememberHash("saved", hash)
			got, err := c.Add(t.Context(), debrid.Request{Hash: hash, Magnet: magnet, Name: "Film"})
			if tc.want == "" {
				if got.ID != "" || err == nil || !strings.Contains(err.Error(), "déjà") || strings.Contains(err.Error(), "secret") {
					t.Fatal(got, err)
				}
			} else if err != nil || got.ID != tc.want || got.Hash != hash || got.Magnet != "" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestList(t *testing.T) {
	links := 0
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/api/transfer/list":
			fmt.Fprint(w, `{"status":"success","transfers":[
				{"id":"a","status":"seeding","folder_id":"abc+","created_at":1700000000},
				{"id":"b","status":"finished","folder_id":"parent","file_id":"f"},
				{"id":"c","status":"running","progress":0.25,"message":"error secret"},
				{"id":"d","status":"queued"},
				{"id":"e","status":"error","message":"secret"},
				{"id":"g","status":"new_state","progress":1},
				{"id":"h","status":"finished","file_id":null,"folder_id":null}
			]}`)
		case "/api/folder/list?id=abc%2B":
			fmt.Fprint(w, `{"status":"success","content":[{"type":"file","name":"film.mkv","id":"m","size":10,"link":"https://expired"},{"type":"folder","id":"sub","name":"Subs"}]}`)
		case "/api/folder/list?id=sub":
			fmt.Fprint(w, `{"status":"success","content":[{"type":"file","name":"fr.srt","id":"s","size":2}]}`)
		case "/api/item/details?id=f":
			fmt.Fprint(w, `{"status":"success","name":"seul.mkv","id":"f","size":20,"link":"https://expired"}`)
		case "/api/item/details?id=m":
			links++
			fmt.Fprintf(w, `{"status":"success","id":"m","link":"https://cdn/%d"}`, links)
		case "/api/zip/generate":
			if r.Method != "POST" || r.FormValue("folders[]") != "abc+" {
				t.Error(r.Method, r.Form)
			}
			fmt.Fprint(w, `{"status":"success","location":"https://cdn/a.zip"}`)
		default:
			t.Error("unexpected", r.URL)
		}
	})
	ctx := t.Context()
	acts, err := c.Activity(ctx, []string{"a", "c", "d"})
	if err != nil || acts["a"].Percent != 100 || acts["c"].Percent != 25 || acts["d"].Status != debrid.StatusQueued {
		t.Fatal(acts, err)
	}
	ts, err := c.List(ctx, []string{"a", "b", "c", "d", "e", "g", "h", "missing"})
	if debrid.Code(err) != "badId" || len(ts) != 7 || ts["a"].Status != debrid.StatusSeeding || ts["a"].Created != 1700000000 || ts["b"].Status != debrid.StatusFinished || ts["c"].Status != debrid.StatusDownloading || ts["g"].Percent >= 100 || ts["h"].Nodes != nil {
		t.Fatal(ts, err)
	}
	for id, tor := range ts {
		if tor.Failed != (id == "e") || strings.Contains(tor.ErrorString, "secret") {
			t.Error(tor)
		}
	}
	files, _ := ts["a"].Files()
	single, _ := ts["b"].Files()
	if ts["a"].TotalSize != 12 || len(files) != 2 || files[0].URL != "m" || files[1].Path != "Subs/fr.srt" || len(single) != 1 || single[0].URL != "f" || links != 0 {
		t.Fatal(files, single)
	}
	for i := 1; i <= 2; i++ {
		if link, err := c.Link(ctx, files[0].URL); err != nil || link != fmt.Sprintf("https://cdn/%d", i) {
			t.Error(link, err)
		}
	}
	if link, err := c.Zip(ctx, "a"); err != nil || link != "https://cdn/a.zip" {
		t.Error(link, err)
	}
}

func TestLinkKeepsTheKey(t *testing.T) {
	for _, reply := range []string{"file:///secret", "https://cdn/?apikey=secret", "", "https://%zz"} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"status":"success","link":%q}`, reply)
		})
		if link, err := c.Link(t.Context(), "x"); err == nil || link != "" || strings.Contains(err.Error(), "secret") {
			t.Error(link, err)
		}
	}
}

func TestRemoveAndActions(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/transfer/delete" {
			t.Error(r.Method, r.URL)
		}
		switch r.FormValue("id") {
		case "2":
			fmt.Fprint(w, `{"status":"error","code":"not_found"}`)
		case "1", "3":
			fmt.Fprint(w, `{"status":"success"}`)
		default:
			t.Error(r.Form)
		}
	})
	ctx := t.Context()
	done, err := c.Remove(ctx, "1", "2", "3")
	if debrid.Code(err) != "badId" || !slices.Equal(done, []string{"1", "3"}) {
		t.Error(done, err)
	}
	_, export := c.Export(ctx, "1")
	_, stats := c.Stats(ctx)
	if c.Actions() == nil || len(c.Actions()) != 0 || c.Do(ctx, "1", debrid.Stop) != debrid.ErrUnsupported || c.Edit(ctx, "1", debrid.Edit{}) != debrid.ErrUnsupported || c.Choose(ctx, "1", nil) != debrid.ErrUnsupported || export != debrid.ErrUnsupported || stats != debrid.ErrUnsupported {
		t.Error("unsupported actions")
	}
}

func TestIncompleteResponses(t *testing.T) {
	for _, body := range []string{
		`{"status":"success"}`,
		`{"status":"success","transfers":[{}]}`,
		`{"status":"success","transfers":null}`,
	} {
		c := client(t, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, body)
		})
		if _, err := c.Seedbox(t.Context()); err == nil {
			t.Error("unconfirmed inventory", body)
		}
	}
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/transfer/list":
			fmt.Fprint(w, `{"status":"success","transfers":[{"id":"a","status":"finished","folder_id":"folder"}]}`)
		case "/api/folder/list":
			fmt.Fprint(w, `{"status":"success","content":[{"type":"file","name":"video","id":"f","size":10},{"type":"folder","name":"sub","id":"folder"}]}`)
		}
	})
	if ts, err := c.List(t.Context(), []string{"a"}); err == nil || ts["a"].Nodes != nil {
		t.Fatal("accepted a partial list", ts, err)
	}
}

func TestRedirect(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/item/details" {
			t.Error("forwarded the key")
		}
		http.Redirect(w, r, "/other?apikey=secret", http.StatusFound)
	})
	if _, err := c.Link(t.Context(), "a"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error(err)
	}
}
