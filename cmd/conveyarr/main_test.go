package main

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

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
	if err := db.PutMeta("settings", engine.Settings{Username: "test", PasswordHash: "hash", SessionSecret: "old"}); err != nil {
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
	if set := cfg.Get(); set.Username != "" || set.PasswordHash != "" || set.SessionSecret == "old" {
		t.Error("login not fully reset")
	}
}
