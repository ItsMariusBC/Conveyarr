package alldebrid

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func client(t *testing.T, h http.HandlerFunc) debrid.Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || r.URL.Query().Get("agent") != "Conveyarr" || strings.Contains(r.RequestURI, "secret") {
			t.Error("wrong authentication or agent")
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return New(s.URL).ForAccount("secret")
}

const empty = `{"status":"success","data":{"magnets":[]}}`

func TestAccount(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v4/user":
			fmt.Fprintf(w, `{"status":"success","data":{"user":{"username":"alice","isPremium":true,"premiumUntil":%d}}}`, time.Now().Add(49*time.Hour).Unix())
		case "POST /v4.1/magnet/status":
			fmt.Fprint(w, empty)
		default:
			t.Error(r.URL.Path)
		}
	})
	a, err := c.Account(t.Context())
	if err != nil || a.Username != "alice" || a.Identity() == "" || a.AccountType != 1 || a.PremiumLeft/86400 != 2 {
		t.Error(a, err)
	}
	if _, err := c.Limits(t.Context()); err != nil {
		t.Error(err)
	}
	if _, err := c.WithKey("").Account(t.Context()); debrid.Code(err) != "badToken" {
		t.Error(err)
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		status     int
		code, want string
	}{
		{401, "AUTH_BAD_APIKEY", "badToken"}, {200, "AUTH_BLOCKED", "access_denied"},
		{403, "MAGNET_MUST_BE_PREMIUM", "access_denied"}, {200, "MAGNET_NO_SERVER", "access_denied"},
		{429, "MAGNET_TOO_MANY_ACTIVE", "maxTransfer"}, {200, "MAGNET_TOO_MANY", "maxTorrent"},
		{200, "MAGNET_INVALID_ID", "badId"}, {200, "MAGNET_TOO_LARGE", "torrentTooBig"},
		{200, "MAGNET_INVALID_URI", "badTorrentFile"}, {200, "LINK_HOST_LIMIT_REACHED", "maxData"},
		{500, "MAGNET_INVALID_URI", "internalError"}, {200, "MAINTENANCE", "internalError"},
		{200, "secret", "internalError"}, {200, "", "internalError"},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprintf(w, `{"status":"error","error":{"code":%q,"message":"https://host/?apikey=secret"}}`, tc.code)
		})
		if _, err := c.Account(t.Context()); debrid.Code(err) != tc.want || strings.Contains(err.Error(), "secret") {
			t.Errorf("%d %s: %v", tc.status, tc.code, err)
		}
	}
}

func TestRateLimit(t *testing.T) {
	for _, status := range []int{429, 503} {
		calls := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Retry-After", "90")
			http.Error(w, "secret", status)
		})
		var saved map[string]time.Time
		c.TrackBlocks(map[string]time.Time{}, func(b map[string]time.Time) { saved = b })
		_, err := c.Account(t.Context())
		if debrid.Code(err) != "floodDetected" || time.Until(err.(*debrid.Error).RetryAt) < 85*time.Second {
			t.Fatal(err)
		}
		restored := c.ForAccount("secret")
		restored.TrackBlocks(saved, nil)
		for _, blocked := range []debrid.Client{c.WithKey("new"), restored} {
			if _, err := blocked.Seedbox(t.Context()); debrid.Code(err) != "floodDetected" || calls != 1 {
				t.Error("block not shared or restored", err, calls)
			}
		}
		c.ForAccount("secret").Account(t.Context())
		if calls != 2 {
			t.Error("blocked another account")
		}
	}
}

func TestAdd(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v4.1/magnet/status":
			fmt.Fprint(w, empty)
		case "POST /v4/magnet/upload":
			if r.FormValue("magnets[]") != "magnet:?xt=a&dn=Film" {
				t.Error("missing magnet")
			}
			fmt.Fprint(w, `{"status":"success","data":{"magnets":[{"id":42,"hash":"abc","ready":true,"size":45,"name":"Film"}]}}`)
		case "POST /v4/magnet/upload/file":
			f, h, err := r.FormFile("files[]")
			if err != nil {
				t.Error(err)
				return
			}
			raw, _ := io.ReadAll(f)
			f.Close()
			if h.Filename != "Film.torrent" || string(raw) != "d4:infoe" {
				t.Error("wrong torrent file")
			}
			fmt.Fprint(w, `{"status":"success","data":{"files":[{"id":43,"hash":"def","ready":false}]}}`)
		case "POST /v4/magnet/files":
			fmt.Fprint(w, `{"status":"success","data":{"magnets":[{"id":"42","files":[{"n":"Film.mkv","s":45,"l":"https://example.org/f/a"}]}]}}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	got, err := c.Add(t.Context(), debrid.Request{Magnet: "magnet:?xt=a&dn=Film", Hash: "abc", CachedOnly: true})
	if err != nil || got.ID != "42" || got.Percent != 100 || !got.Cached || len(got.Nodes) != 1 {
		t.Fatal(got, err)
	}
	got, err = c.Add(t.Context(), debrid.Request{File: []byte("d4:infoe"), Name: "Film"})
	if err != nil || got.ID != "43" || got.Hash != "def" || got.Percent != 0 || got.Nodes != nil {
		t.Fatal(got, err)
	}
}

func TestCacheMiss(t *testing.T) {
	for _, existing := range []bool{false, true} {
		var deleted []string
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v4.1/magnet/status":
				if existing {
					fmt.Fprint(w, `{"status":"success","data":{"magnets":[{"id":4,"hash":"abc","statusCode":1}]}}`)
				} else {
					fmt.Fprint(w, empty)
				}
			case "/v4/magnet/upload/file":
				fmt.Fprint(w, `{"status":"success","data":{"files":[{"id":4,"ready":false,"hash":"abc"}]}}`)
			case "/v4/magnet/delete":
				deleted = append(deleted, r.FormValue("id"))
				fmt.Fprint(w, `{"status":"success","data":{"message":"Magnet was successfully deleted"}}`)
			default:
				t.Error(r.URL.Path)
			}
		})
		_, err := c.Add(t.Context(), debrid.Request{Hash: "abc", File: []byte("d"), CachedOnly: true})
		if debrid.Code(err) != "notAddTorrent" || existing && len(deleted) != 0 || !existing && !slices.Equal(deleted, []string{"4"}) {
			t.Error(existing, deleted, err)
		}
	}
}

func TestUploadErrors(t *testing.T) {
	for _, tc := range []struct{ data, code string }{
		{`{"files":[{"error":{"code":"MAGNET_INVALID_FILE","message":"secret"}}]}`, "badTorrentFile"},
		{`{"files":[{"error":{"code":"MAGNET_TOO_MANY_ACTIVE"}}]}`, "maxTransfer"},
		{`{"files":[{"ready":true}]}`, "internalError"},
		{`{"files":[]}`, "internalError"},
		{`null`, "internalError"},
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"status":"success","data":%s}`, tc.data)
		})
		if _, err := c.Add(t.Context(), debrid.Request{File: []byte("d")}); debrid.Code(err) != tc.code || strings.Contains(err.Error(), "secret") {
			t.Error(tc.data, err)
		}
	}
}

func TestList(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v4.1/magnet/status":
			fmt.Fprint(w, `{"status":"success","data":{"magnets":[
				{"id":9,"hash":"ABC","filename":"Film","statusCode":4,"size":15,"uploadDate":100},
				{"id":12,"hash":"def","statusCode":1,"downloaded":5,"size":20,"downloadSpeed":40,"seeders":3},
				{"id":13,"statusCode":4},{"id":14,"statusCode":4}]}}`)
		case "/v4/magnet/files":
			r.ParseForm()
			if !slices.Equal(r.PostForm["id[]"], []string{"9", "13", "14"}) {
				t.Error("wrong batch", r.PostForm)
			}
			fmt.Fprint(w, `{"status":"success","data":{"magnets":[
				{"id":13,"error":{"code":"MAGNET_INVALID_ID"}},
				{"id":"9","files":[{"n":"Film","e":[{"n":"a.mkv","s":10,"l":"https://example.org/f/1"},{"n":"Subs","e":[{"n":"b.srt","s":5,"l":"https://example.org/f/2"}]}]}]},
				{"id":14,"files":[]}]}}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	if all, err := c.Seedbox(t.Context()); err != nil || all["9"] != "abc" || len(all) != 4 {
		t.Fatal(all, err)
	}
	if a, err := c.Activity(t.Context(), []string{"12", "45"}); debrid.Code(err) != "badId" || len(a) != 1 || a["12"].Percent != 25 || a["12"].Peers != 3 || a["12"].Speed != 40 {
		t.Fatal(a, err)
	}
	ts, err := c.List(t.Context(), []string{"9", "12", "13", "14"})
	if debrid.Code(err) != "badId" || len(ts) != 3 || ts["9"].Created != 100 || ts["9"].Status != debrid.StatusFinished || ts["9"].Percent != 100 || ts["12"].Nodes != nil || ts["14"].Nodes != nil {
		t.Fatal(ts, err)
	}
	fs, _ := ts["9"].Files()
	if len(fs) != 2 || fs[0].Path != "Film/a.mkv" || fs[1].Path != "Film/Subs/b.srt" || fs[1].Percent != 100 || fs[1].URL != "https://example.org/f/2" || fs[0].ID == fs[1].ID || strings.Contains(fs[0].ID, "https") {
		t.Error(fs)
	}
}

func TestStates(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"success","data":{"magnets":[`)
		for i := range 17 {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"id":%d,"statusCode":%d,"size":10,"downloaded":10}`, i+1, i)
		}
		fmt.Fprint(w, `]}}`)
	})
	ts, err := c.Torrents(t.Context())
	if err != nil || len(ts) != 17 {
		t.Fatal(ts, err)
	}
	for i, tor := range ts {
		if tor.Failed != (i >= 5 && i <= 15) || (tor.Percent == 100) != (i == 4) || i == 0 && tor.Status != debrid.StatusQueued || i == 1 && tor.Status != debrid.StatusDownloading || (i == 2 || i == 3) && tor.Status != debrid.StatusVerifying {
			t.Error(i, tor)
		}
	}
}

func TestRemove(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v4/magnet/delete" {
			t.Error(r.URL.Path)
		}
		if r.FormValue("id") == "2" {
			fmt.Fprint(w, `{"status":"error","error":{"code":"MAGNET_INVALID_ID"}}`)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{"message":"Magnet was successfully deleted"}}`)
	})
	if gone, err := c.Remove(t.Context(), "1", "2", "3"); debrid.Code(err) != "badId" || !slices.Equal(gone, []string{"1", "3"}) {
		t.Error(gone, err)
	}
}

func TestLink(t *testing.T) {
	for _, link := range []string{"https://cdn.example/film", "file:///secret", "https://cdn.example/film?key=secret"} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/v4/link/unlock" || r.FormValue("link") != "https://example.org/f/1" {
				t.Error(r.URL.Path)
			}
			fmt.Fprintf(w, `{"status":"success","data":{"link":%q}}`, link)
		})
		got, err := c.Link(t.Context(), "https://example.org/f/1")
		if strings.Contains(link, "secret") {
			if err == nil || got != "" || strings.Contains(err.Error(), "secret") {
				t.Error("exposed link")
			}
		} else if err != nil || got != link {
			t.Error(got, err)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDelayedLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("").ForAccount("secret").(*Client)
		previous := time.Now()
		polls, unlocks := 0, 0
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			body := `{"delayed":123}`
			switch r.URL.Path {
			case "/v4/link/unlock":
				unlocks++
			case "/v4/link/delayed":
				if r.FormValue("id") != "123" || time.Since(previous) < 5*time.Second {
					t.Error("invalid delayed request")
				}
				previous = time.Now()
				polls++
				body = `{"status":1,"time_left":45}`
				if polls == 4 {
					body = `{"status":2,"link":"https://cdn.example/film"}`
				}
			default:
				t.Error(r.URL.Path)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":` + body + `}`))}, nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		if _, err := c.Link(ctx, "x"); err == nil {
			t.Error("ignored cancellation")
		}
		if link, err := c.Link(t.Context(), "x"); err != nil || link != "https://cdn.example/film" || polls != 4 || unlocks != 1 {
			t.Error(link, err, polls, unlocks)
		}
	})
}

func TestNoSharing(t *testing.T) {
	c := New("")
	ctx := t.Context()
	if a := c.Actions(); a == nil || len(a) > 0 {
		t.Fatal(a)
	}
	_, export := c.Export(ctx, "1")
	_, zip := c.Zip(ctx, "1")
	_, stats := c.Stats(ctx)
	for _, err := range []error{c.Do(ctx, "1", debrid.Stop), c.Edit(ctx, "1", debrid.Edit{}), c.Choose(ctx, "1", nil), export, zip, stats} {
		if err != debrid.ErrUnsupported {
			t.Error(err)
		}
	}
}

func TestRequestWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("").ForAccount("secret").(*Client)
		start := time.Now()
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(empty))}, nil
		})
		for i := range 601 {
			_, err := c.WithKey("secret").Seedbox(t.Context())
			if err != nil || i == 12 && time.Since(start) < time.Second || i == 600 && time.Since(start) < time.Minute {
				t.Fatalf("request %d after %v: %v", i+1, time.Since(start), err)
			}
		}
	})
}

func TestIncompleteFiles(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v4.1/magnet/status" {
			fmt.Fprint(w, `{"status":"success","data":{"magnets":[{"id":42,"statusCode":4}]}}`)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{}}`)
	})
	if _, err := c.List(t.Context(), []string{"42"}); debrid.Code(err) != "internalError" {
		t.Error(err)
	}
}

func TestDelayedLinkFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("").ForAccount("secret").(*Client)
		for _, data := range []string{`{"status":3}`, `{"status":2}`} {
			c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
				body := data
				if r.URL.Path == "/v4/link/unlock" {
					body = `{"delayed":123,"link":"https://example.org/pending"}`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":` + body + `}`))}, nil
			})
			if link, err := c.Link(t.Context(), "file"); link != "" || err == nil {
				t.Error(data, link, err)
			}
		}
	})
}
