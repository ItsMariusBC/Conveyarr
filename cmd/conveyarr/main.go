// Conveyarr replaces qBittorrent for Radarr, Sonarr and Prowlarr: torrents go
// through Debrid-Link and files come back with aria2.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/server"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
)

var version = "dev"

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	port := env("CONVEYARR_PORT", "8585")
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
			res, err := c.Get("http://127.0.0.1:" + port + "/health")
			if err != nil || res.StatusCode != 200 {
				os.Exit(1)
			}
			return
		case "version":
			fmt.Println(version)
			return
		default:
			fmt.Fprintln(os.Stderr, "usage : conveyarr [healthcheck|version]")
			os.Exit(2)
		}
	}
	level := slog.LevelInfo
	if os.Getenv("CONVEYARR_DEBUG") != "" {
		level = slog.LevelDebug
	}
	logs := server.NewLogs(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(slog.New(logs))
	if err := run(port, logs); err != nil {
		slog.Error("arrêt", "err", err)
		os.Exit(1)
	}
}

func run(port string, logs *server.Logs) error {
	var proxy netip.Addr
	if v := os.Getenv("CONVEYARR_TRUSTED_PROXY"); v != "" {
		ip, err := netip.ParseAddr(v)
		if err != nil {
			return fmt.Errorf("CONVEYARR_TRUSTED_PROXY : %w", err)
		}
		proxy = ip.Unmap()
	}

	config, err := filepath.Abs(env("CONVEYARR_CONFIG", "config"))
	if err != nil {
		return err
	}
	downloads, err := filepath.Abs(env("CONVEYARR_DOWNLOADS", "downloads"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(downloads, 0o777); err != nil {
		return err
	}
	if f, err := os.CreateTemp(downloads, ".conveyarr-*"); err != nil {
		return fmt.Errorf("le dossier de téléchargement n'est pas accessible en écriture (PUID/PGID ?) : %w", err)
	} else {
		f.Close()
		os.Remove(f.Name())
	}

	db, err := store.Open(filepath.Join(config, "conveyarr.db"))
	if err != nil {
		return fmt.Errorf("ouverture de la base impossible : %w", err)
	}
	defer db.Close()
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		return fmt.Errorf("réglages illisibles : %w", err)
	}
	if err := cfg.Update(func(s *engine.Settings) error {
		if s.DebridKey == "" {
			s.DebridKey = os.Getenv("DEBRIDLINK_API_KEY")
		}
		if os.Getenv("CONVEYARR_RESET_LOGIN") != "" {
			s.Username, s.PasswordHash, s.SessionSecret = "", "", ""
			slog.Warn("identifiants effacés : ouvre l'interface pour en créer de nouveaux, puis retire CONVEYARR_RESET_LOGIN")
		}
		return nil
	}); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var aria *aria2.Client
	if url := os.Getenv("ARIA2_RPC_URL"); url != "" {
		aria = aria2.Remote(ctx, url, os.Getenv("ARIA2_RPC_SECRET"), downloads)
	} else if aria, err = aria2.Spawn(ctx, env("ARIA2_BIN", "aria2c"), config, downloads, func() aria2.Tuning { return cfg.Get().Tuning() }); err != nil {
		return err
	}
	dl := debridlink.New(os.Getenv("DEBRIDLINK_API_URL"), func() string { return cfg.Get().DebridKey })
	eng, err := engine.New(db, cfg, dl, aria, downloads)
	if err != nil {
		return err
	}
	eng.Start(ctx)

	web := &server.Server{Engine: eng, DB: db, Logs: logs, Version: version, TrustedProxy: proxy}
	srv := &http.Server{Addr: env("CONVEYARR_BIND", "") + ":" + port, Handler: web.Handler(), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	slog.Info("Conveyarr démarré", "version", version, "port", port, "téléchargements", downloads)

	select {
	case err = <-failed:
	case <-ctx.Done():
		slog.Info("arrêt en cours")
	}
	stop()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
	eng.Wait()
	return err
}
