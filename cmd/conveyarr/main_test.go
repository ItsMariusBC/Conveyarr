package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/server"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

func TestInvalidProxy(t *testing.T) {
	t.Setenv("CONVEYARR_TRUSTED_PROXY", "example.org")
	t.Setenv("CONVEYARR_CONFIG", t.TempDir())
	t.Setenv("CONVEYARR_DOWNLOADS", t.TempDir())
	t.Setenv("ARIA2_BIN", "missing-test-binary")
	t.Setenv("ARIA2_RPC_URL", "")
	if err := run("0", server.NewLogs(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "CONVEYARR_TRUSTED_PROXY") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestResetLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONVEYARR_CONFIG", dir)
	t.Setenv("CONVEYARR_DOWNLOADS", t.TempDir())
	t.Setenv("CONVEYARR_TRUSTED_PROXY", "")
	t.Setenv("ARIA2_RPC_URL", "")
	t.Setenv("ARIA2_BIN", "missing-test-binary")
	t.Setenv("DEBRIDLINK_API_KEY", "")
	t.Setenv("CONVEYARR_RESET_LOGIN", "1")
	path := filepath.Join(dir, "conveyarr.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutMeta("settings", engine.Settings{Username: "test", PasswordHash: "hash", SessionSecret: "old", OIDC: engine.OIDC{Issuer: "https://example.org", Subject: "test"}}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := run("0", server.NewLogs(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "aria2c") {
		t.Fatalf("unexpected startup result: %v", err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	if set := cfg.Get(); set.Username != "" || set.PasswordHash != "" || set.SessionSecret == "old" || set.OIDC != (engine.OIDC{}) {
		t.Error("login not fully reset")
	}
}

func TestOccupiedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	t.Setenv("CONVEYARR_BIND", "127.0.0.1")
	t.Setenv("CONVEYARR_CONFIG", t.TempDir())
	t.Setenv("CONVEYARR_DOWNLOADS", t.TempDir())
	t.Setenv("CONVEYARR_TRUSTED_PROXY", "")
	t.Setenv("DEBRIDLINK_API_KEY", "")
	t.Setenv("ARIA2_RPC_URL", "http://127.0.0.1:0/jsonrpc")
	var out bytes.Buffer
	logs := server.NewLogs(slog.NewTextHandler(&out, nil))
	prev := slog.Default()
	slog.SetDefault(slog.New(logs))
	defer slog.SetDefault(prev)
	if err := run(port, logs); err == nil || strings.Contains(out.String(), "Conveyarr démarré") {
		t.Errorf("startup: %v, %s", err, out.String())
	}
}

func TestAddress(t *testing.T) {
	for _, tc := range []struct{ bind, listen, probe string }{
		{"", ":1234", "127.0.0.1:1234"},
		{"0.0.0.0", "0.0.0.0:1234", "127.0.0.1:1234"},
		{"127.0.0.2", "127.0.0.2:1234", "127.0.0.2:1234"},
		{"::", "[::]:1234", "[::1]:1234"},
		{"::1", "[::1]:1234", "[::1]:1234"},
		{"[::1]", "[::1]:1234", "[::1]:1234"},
	} {
		t.Setenv("CONVEYARR_BIND", tc.bind)
		if a, b := address("1234", false), address("1234", true); a != tc.listen || b != tc.probe {
			t.Errorf("%s: listen %s, probe %s", tc.bind, a, b)
		}
	}
}

func TestHTTPShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, ended := make(chan struct{}), make(chan struct{})
	srv := httpServer(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(ended)
	}))
	if srv.ReadTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatal("missing HTTP timeouts")
	}
	host := httptest.NewUnstartedServer(nil)
	host.Config = srv
	host.Start()
	defer host.Close()
	go func() {
		res, err := host.Client().Get(host.URL)
		if err == nil {
			res.Body.Close()
		}
	}()
	<-started
	srv.RegisterOnShutdown(cancel)
	err := shutdown(srv, func() error {
		select {
		case <-ended:
		default:
			t.Error("engine stopped during request")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blocked := make(chan struct{})
		defer close(blocked)
		start := time.Now()
		err := shutdown(&http.Server{}, func() error { <-blocked; return nil })
		if err == nil || time.Since(start) >= 10*time.Second {
			t.Errorf("shutdown took %s: %v", time.Since(start), err)
		}
	})
}
