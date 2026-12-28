package main

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/server"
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
