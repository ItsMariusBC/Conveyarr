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
		var e *Error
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
	if _, err := New("http://127.0.0.1:1", func() string { return "" }).Account(ctx); Code(err) != "badToken" {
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
		if Code(err) != c.code || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: got %v", c.body, err)
		}
	}
	// A cut connection is not an answer of the API, and tells no address.
	cl := client(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	if _, err := cl.List(ctx, []string{"private-id"}); err == nil || Code(err) != "" || strings.Contains(err.Error(), "private-id") {
		t.Errorf("got %v", err)
	}
}

func TestFilesFollowTheActivityOrder(t *testing.T) {
	parse := func(files string) (out []string) {
		var tor Torrent
		if err := json.Unmarshal([]byte(`{"files":`+files+`}`), &tor); err != nil {
			t.Fatal(err)
		}
		for _, f := range tor.Files() {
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
	if err := c.Remove(ctx, "a", "b"); err != nil {
		t.Error(err)
	}
	if err := c.Remove(ctx); err != nil {
		t.Error("nothing to remove is not an error:", err)
	}
	if m, err := c.Activity(ctx, []string{"a"}); err != nil || len(m) != 0 {
		t.Errorf("activity: %v, %v", m, err)
	}
}
