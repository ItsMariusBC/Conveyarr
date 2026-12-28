package aria2

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResumeOnlyFromControl(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Params []json.RawMessage }
		json.NewDecoder(r.Body).Decode(&req)
		var options map[string]string
		json.Unmarshal(req.Params[2], &options)
		if options["continue"] != "false" || options["allow-overwrite"] != "true" {
			t.Error("aria2 could treat a sparse file as a valid prefix")
		}
		fmt.Fprint(w, `{"result":"1234567890abcdef"}`)
	}))
	defer s.Close()
	c := Client{url: s.URL, http: s.Client()}
	if err := c.Add(t.Context(), "1234567890abcdef", "http://test/file", "dir", "file", Tuning{}); err != nil {
		t.Fatal(err)
	}
}

func rpcClient(t *testing.T, reply func(string, []json.RawMessage) string) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		json.NewDecoder(r.Body).Decode(&req)
		fmt.Fprint(w, reply(req.Method, req.Params))
	}))
	t.Cleanup(s.Close)
	return &Client{url: s.URL, http: s.Client()}
}

func TestStatusesDistinguishMissing(t *testing.T) {
	c := rpcClient(t, func(string, []json.RawMessage) string {
		return `{"result":[{"code":1,"message":"GID a is not found"},{"code":1,"message":"file not found"},[],[{"status":"invalid"}],[{"status":"active"}]]}`
	})
	got, err := c.Statuses(t.Context(), []string{"a", "b", "c", "d", "e"})
	if err == nil || len(got) != 2 || !got["a"].Missing || got["e"].State != "active" {
		t.Fatalf("ambiguous status: %v %v", got, err)
	}
}

func TestIncompleteStatuses(t *testing.T) {
	c := rpcClient(t, func(string, []json.RawMessage) string {
		return `{"result":[[{"gid":"b","status":"complete"}]]}`
	})
	got, err := c.Statuses(t.Context(), []string{"a", "b"})
	if err == nil || len(got) != 1 || got["b"].State != "complete" {
		t.Fatalf("lost or misassigned a result: %v %v", got, err)
	}
}

func TestPurgeAllPages(t *testing.T) {
	removed := false
	c := rpcClient(t, func(method string, args []json.RawMessage) string {
		switch method {
		case "aria2.tellWaiting":
			if string(args[1]) == "0" {
				var n int
				json.Unmarshal(args[2], &n)
				return `{"result":[` + strings.Repeat(`{"gid":"other","dir":"/elsewhere"},`, n-1) + `{"gid":"other","dir":"/elsewhere"}]}`
			}
			if !removed {
				return `{"result":[{"gid":"ours","dir":"/work/item"}]}`
			}
		case "aria2.forceRemove":
			if string(args[1]) != `"ours"` {
				t.Error("other item removed")
			}
			removed = true
		case "system.multicall":
			return `{"result":[[{"status":"removed"}]]}`
		}
		return `{"result":[]}`
	})
	if err := c.PurgeUnder(t.Context(), "/work"); err != nil {
		t.Fatal(err)
	}
	if !removed {
		t.Error("missed the second page")
	}
}

func TestRemoveKeepsUnconfirmedResult(t *testing.T) {
	c := rpcClient(t, func(method string, args []json.RawMessage) string {
		if method == "aria2.removeDownloadResult" {
			t.Error("forgot an unconfirmed download")
		}
		if method == "system.multicall" {
			return `{"result":[{"code":1,"message":"busy"}]}`
		}
		return `{"error":{"code":1,"message":"busy"}}`
	})
	if err := c.Remove(t.Context(), "a"); err == nil {
		t.Error("removal succeeded without confirmation")
	}
}
