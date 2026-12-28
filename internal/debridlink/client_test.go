package debridlink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
)

func client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL+"/", func() string { return "secret" })
}

func TestFloodBlocksOneEndpointOnly(t *testing.T) {
	calls := map[string]int{}
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		if r.URL.Path == "/seedbox/activity" {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"success":false,"error":"floodDetected"}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[]}`)
	})
	ctx := context.Background()
	for range 3 {
		_, err := c.Activity(ctx, []string{"a"})
		var e *debrid.Error
		if !errors.As(err, &e) || e.Code != "floodDetected" || time.Until(e.RetryAt) < 50*time.Minute {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := c.List(ctx, []string{"a"}); err != nil {
		t.Error("the other endpoint must still work:", err)
	}
	if calls["/seedbox/activity"] != 1 {
		t.Errorf("a blocked endpoint was called %d times", calls["/seedbox/activity"])
	}
	c.ResetBlocks()
	c.Activity(ctx, []string{"a"})
	if calls["/seedbox/activity"] != 2 {
		t.Error("a new key must lift the block")
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := New("http://127.0.0.1:1", func() string { return "" }).Account(ctx); debrid.Code(err) != "badToken" {
		t.Errorf("no key: %v", err)
	}
	for _, c := range []struct{ body, code, text string }{
		{`<html>502 Bad Gateway</html>`, "internalError", "HTTP 502"},
		{`{"success":false,"error":"badToken"}`, "badToken", "clé API invalide"},
		{`{"success":false,"error":"new_code","error_description":"something new"}`, "new_code", "something new"},
		{`{"success":false}`, "internalError", ""},
	} {
		cl := client(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502); fmt.Fprint(w, c.body) })
		_, err := cl.Account(ctx)
		if debrid.Code(err) != c.code || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: got %v", c.body, err)
		}
	}
	// A cut connection is not an answer of the API, and tells no address.
	cl := client(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	if _, err := cl.List(ctx, []string{"private-id"}); err == nil || debrid.Code(err) != "" || strings.Contains(err.Error(), "private-id") {
		t.Errorf("got %v", err)
	}
}

func TestFilesFollowTheActivityOrder(t *testing.T) {
	parse := func(files string) (out []string) {
		var tor debrid.Torrent
		if err := json.Unmarshal([]byte(`{"files":`+files+`}`), &tor); err != nil {
			t.Fatal(err)
		}
		fs, _ := tor.Files()
		for _, f := range fs {
			out = append(out, f.Path)
		}
		return out
	}
	got := parse(`[{"type":"folder","name":"S","files":[{"type":"file","name":"b","i":2},{"type":"folder","name":"x","files":[{"type":"file","name":"c","i":0}]}]},{"type":"file","name":"a","i":1}]`)
	if strings.Join(got, " ") != "S/x/c a S/b" {
		t.Errorf("got %v", got)
	}
	// Unusable indexes: keep the order of the tree, and every file.
	if got = parse(`[{"type":"file","name":"a","i":5},{"type":"file","name":"b","i":5}]`); strings.Join(got, " ") != "a b" {
		t.Errorf("got %v", got)
	}
}

func TestLongLists(t *testing.T) {
	ctx := context.Background()
	calls := 0
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		out := []map[string]any{}
		if ids := q.Get("ids"); ids != "" {
			list := strings.Split(ids, ",")
			if len(list) > MaxIDs {
				t.Errorf("%d ids at once", len(list))
			}
			for _, id := range list {
				out = append(out, map[string]any{"id": id})
			}
		} else {
			n := map[string]int{"0": MaxIDs, "1": 3}[q.Get("page")]
			for i := range n {
				out = append(out, map[string]any{"id": q.Get("page") + "-" + fmt.Sprint(i), "hashString": "ABC"})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "value": out})
	})
	ids := make([]string, MaxIDs+20)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
	}
	if m, err := c.List(ctx, ids); err != nil || len(m) != len(ids) || calls != 2 {
		t.Errorf("list: %d torrents, %d calls, %v", len(m), calls, err)
	}
	if m, err := c.Seedbox(ctx); err != nil || len(m) != MaxIDs+3 || m["1-2"] != "abc" {
		t.Errorf("seedbox: %d torrents, %v", len(m), err)
	}
}

func TestRequests(t *testing.T) {
	ctx := context.Background()
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("no key")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /seedbox/add":
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(f)
			if h.Filename != "é.torrent" || string(data) != "d4:infoe" || r.FormValue("structureType") != "tree" {
				t.Errorf("got %q %q", h.Filename, data)
			}
			fmt.Fprint(w, `{"success":true,"value":{"id":"new"}}`)
		case "DELETE /seedbox/a,b/remove":
			fmt.Fprint(w, `{"success":true,"value":["a","b"]}`)
		case "GET /seedbox/activity":
			fmt.Fprint(w, `{"success":true,"value":[]}`) // the API's empty object
		default:
			t.Errorf("unexpected call: %s %s", r.Method, r.URL)
		}
	})
	if tor, err := c.AddFile(ctx, "é.torrent", []byte("d4:infoe")); err != nil || tor.ID != "new" {
		t.Errorf("add: %v, %v", tor, err)
	}
	if _, err := c.Remove(ctx, "a", "b"); err != nil {
		t.Error(err)
	}
	if _, err := c.Remove(ctx); err != nil {
		t.Error("nothing to remove is not an error:", err)
	}
	if m, err := c.Activity(ctx, []string{"a"}); err != nil || len(m) != 0 {
		t.Errorf("activity: %v, %v", m, err)
	}
}

func TestInvalidSuccess(t *testing.T) {
	for _, value := range []string{"null", "{}", `{"id":" "}`, `{"id":"a,b"}`, `{"id":"a"}`} {
		c := client(t, func(w http.ResponseWriter, _ *http.Request) {
			if value == `{"id":"a"}` {
				w.WriteHeader(503)
			}
			fmt.Fprintf(w, `{"success":true,"value":%s}`, value)
		})
		if _, err := c.AddURL(t.Context(), "test"); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
	for _, value := range []string{"null", "[{}]", `{"a":null}`, `{"a":{}}`} {
		c := client(t, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"success":true,"value":%s}`, value)
		})
		if _, err := c.Activity(t.Context(), []string{"a"}); err == nil {
			t.Errorf("accepted activity %s", value)
		}
	}
}

func TestPagination(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		id, next := "a", 3
		if r.URL.Query().Get("page") == "3" {
			id, next = "b", -1
		}
		value := fmt.Sprintf(`[{"id":%q}]`, id)
		if r.URL.Path == "/seedbox/activity" {
			value = fmt.Sprintf(`{%q:{"status":4,"downloadPercent":30}}`, id)
		}
		fmt.Fprintf(w, `{"success":true,"value":%s,"pagination":{"next":%d}}`, value, next)
	})
	ids := []string{"a", "b"}
	if got, err := c.Seedbox(t.Context()); err != nil || len(got) != 2 {
		t.Error(got, err)
	}
	if got, err := c.List(t.Context(), ids); err != nil || len(got) != 2 {
		t.Error(got, err)
	}
	if got, err := c.Activity(t.Context(), ids); err != nil || len(got) != 2 {
		t.Error(got, err)
	}
	loop := client(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":[],"pagination":{"next":0}}`)
	})
	if _, err := loop.Seedbox(t.Context()); err == nil {
		t.Error("accepted a loop")
	}
}

func TestRequestSize(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if len(r.RequestURI) > 8000 {
			t.Errorf("URL too long (%d)", len(r.RequestURI))
		}
		if len(r.RequestURI) > 2000 {
			w.WriteHeader(414)
			return
		}
		ids := strings.Split(r.URL.Query().Get("ids"), ",")
		if r.Method == "DELETE" {
			ids = strings.Split(strings.Split(r.URL.Path, "/")[2], ",")
			json.NewEncoder(w).Encode(map[string]any{"success": true, "value": ids})
			return
		}
		rows := []debrid.Torrent{}
		act := map[string]debrid.Activity{}
		for _, id := range ids {
			rows = append(rows, debrid.Torrent{ID: id})
			act[id] = debrid.Activity{Status: 4}
		}
		if r.URL.Path == "/seedbox/activity" {
			json.NewEncoder(w).Encode(map[string]any{"success": true, "value": act})
		} else {
			json.NewEncoder(w).Encode(map[string]any{"success": true, "value": rows})
		}
	})
	ids := make([]string, MaxIDs+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("%019d", i)
	}
	if got, err := c.List(t.Context(), ids); err != nil || len(got) != len(ids) {
		t.Error("list", len(got), err)
	}
	if got, err := c.Activity(t.Context(), ids); err != nil || len(got) != len(ids) {
		t.Error("activity", len(got), err)
	}
	if _, err := c.Remove(t.Context(), ids...); err != nil {
		t.Error(err)
	}
}

func TestPartialRemoval(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"success":true,"value":["a"]}`)
	})
	if got, err := c.Remove(t.Context(), "a", "b"); err != nil || strings.Join(got, ",") != "a" {
		t.Fatal("an unconfirmed deletion was acknowledged")
	}
}

func TestRetryAfterWithoutEnvelope(t *testing.T) {
	for _, header := range []string{"120", time.Now().UTC().Add(2 * time.Minute).Format(http.TimeFormat)} {
		calls := 0
		c := client(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.Header().Set("Retry-After", header)
			http.Error(w, "too many requests", 429)
		})
		for range 2 {
			_, err := c.AddURL(t.Context(), "test")
			var de *debrid.Error
			if !errors.As(err, &de) || de.Code != "floodDetected" || time.Until(de.RetryAt) < 115*time.Second || time.Until(de.RetryAt) > 121*time.Second {
				t.Errorf("%v", err)
			}
		}
		if calls != 1 {
			t.Error("ignored Retry-After", calls)
		}
	}
}

func TestSmallerInventoryPages(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("perPage") == "500" {
			w.WriteHeader(413)
			return
		}
		fmt.Fprint(w, `{"success":true,"value":[{"id":"s"}],"pagination":{"next":-1}}`)
	})
	if got, err := c.Seedbox(t.Context()); err != nil || len(got) != 1 {
		t.Error(got, err)
	}
}

func TestIncompleteAccountPages(t *testing.T) {
	for _, broken := range []string{
		`{"success":true,"value":[],"pagination":{"page":0,"pages":2,"next":-1}}`,
		`{"success":true,"value":[],"pagination":{"page":1,"pages":3,"next":-1}}`,
		`{"success":true,"value":[{"id":"a"}],"pagination":{"page":1,"pages":2,"next":-1}}`,
	} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "0" {
				fmt.Fprint(w, `{"success":true,"value":[{"id":"a"}],"pagination":{"page":0,"pages":2,"next":1}}`)
				return
			}
			fmt.Fprint(w, broken)
		})
		if _, err := c.Seedbox(t.Context()); err == nil {
			t.Error("accepted a partial account", broken)
		}
	}
}
