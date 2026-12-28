package aria2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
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
		return `{"result":[{"code":1,"message":"GID a is not found"},{"code":1,"message":"Unauthorized"},[],[{"status":"invalid"}],[{"status":"active"}]]}`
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
			// aria2 starts jobs at the head while the queue is paged.
			var offset, n int
			json.Unmarshal(args[1], &offset)
			json.Unmarshal(args[2], &n)
			if offset == -1 {
				return `{"result":[` + strings.Repeat(`{"gid":"other","dir":"/elsewhere"},`, n-1) + `{"gid":"other","dir":"/elsewhere"}]}`
			}
			if offset == -1-n && !removed {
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

func TestRetryConfiguration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		config := filepath.Join(dir, "config")
		conf := filepath.Join(config, "aria2.conf")
		bin := filepath.Join(dir, "test-aria2")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		c, err := Spawn(ctx, bin, config, dir, func() Tuning { return Tuning{} })
		if err != nil {
			t.Fatal(err)
		}
		defer func() { cancel(); c.Wait() }()
		synctest.Wait()
		if err := os.Mkdir(config, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(conf, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(bin); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		st, err := os.Stat(conf)
		if err != nil || st.Mode().Perm() != 0o600 || st.Size() == 0 {
			t.Fatalf("private configuration not restored: %v %v", st, err)
		}
	})
}

func TestWaitForRemote(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"result":{"version":"1.37.0"}}`) }))
	defer s.Close()
	c := Remote(ctx, s.URL, "test", t.TempDir())
	cancel()
	c.Wait()
	if c.done == nil || c.Ready() {
		t.Fatal("remote watcher still active")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestSlowStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		c := Client{url: "http://test", http: &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
			if time.Since(start) < 12*time.Second {
				return nil, errors.New("starting")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"version":"test"}}`))}, nil
		})}}
		c.waitReady(t.Context())
		if !c.Ready() {
			t.Fatal("stopped checking too early")
		}
	})
}

func TestPreviousAriaMustStop(t *testing.T) {
	c := rpcClient(t, func(string, []json.RawMessage) string { return `{"error":{"code":1,"message":"busy"}}` })
	conf := filepath.Join(t.TempDir(), "aria2.conf")
	port := strings.TrimPrefix(c.url, "http://127.0.0.1:")
	if err := os.WriteFile(conf, []byte("rpc-listen-port="+port+"\nrpc-secret=test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stopPrevious(t.Context(), conf) == nil {
		t.Fatal("ignored a refused shutdown")
	}
}

func TestStaleConfigurationDoesNotBlock(t *testing.T) {
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	conf := filepath.Join(t.TempDir(), "aria2.conf")
	port := strings.TrimPrefix(other.URL, "http://127.0.0.1:")
	if err := os.WriteFile(conf, []byte("rpc-listen-port="+port+"\nrpc-secret=test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stopPrevious(t.Context(), conf); err != nil {
		t.Error("another program took the port:", err)
	}
	if err := os.Chmod(conf, 0); err != nil {
		t.Fatal(err)
	}
	if err := stopPrevious(t.Context(), conf); err != nil {
		t.Error("file from another user:", err)
	}
}

func TestDecimalRate(t *testing.T) {
	c := rpcClient(t, func(method string, args []json.RawMessage) string {
		if method != "aria2.changeGlobalOption" || !strings.Contains(string(args[1]), `"max-overall-download-limit":"1000000"`) {
			t.Errorf("%s: %s", method, args)
		}
		return `{"result":"OK"}`
	})
	tuning := Tuning{LimitKB: 1000}
	if !strings.Contains(c.config(1, "/data", tuning), "max-overall-download-limit=1000000\n") {
		t.Error("startup rate is not in bytes/s")
	}
	if err := c.ApplyTuning(t.Context(), tuning); err != nil {
		t.Fatal(err)
	}
}
