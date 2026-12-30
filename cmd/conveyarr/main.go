// Conveyarr replaces qBittorrent for Radarr, Sonarr and Prowlarr: torrents go
// through a debrid service and files come back with aria2.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ItsMariusBC/Conveyarr/internal/alldebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/aria2"
	"github.com/ItsMariusBC/Conveyarr/internal/debrid"
	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
	"github.com/ItsMariusBC/Conveyarr/internal/engine"
	"github.com/ItsMariusBC/Conveyarr/internal/premiumize"
	"github.com/ItsMariusBC/Conveyarr/internal/realdebrid"
	"github.com/ItsMariusBC/Conveyarr/internal/server"
	"github.com/ItsMariusBC/Conveyarr/internal/store"
	"github.com/ItsMariusBC/Conveyarr/internal/torbox"
)

var version = "dev"

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func address(port string, probe bool) string {
	host := strings.TrimSuffix(strings.TrimPrefix(os.Getenv("CONVEYARR_BIND"), "["), "]")
	if probe {
		ip := net.ParseIP(host)
		switch {
		case host == "" || ip.IsUnspecified() && ip.To4() != nil:
			host = "127.0.0.1"
		case ip.IsUnspecified():
			host = "::1"
		}
	}
	return net.JoinHostPort(host, port)
}

func main() {
	port := env("CONVEYARR_PORT", "8585")
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
			res, err := c.Get("http://" + address(port, true) + "/health")
			if err != nil {
				os.Exit(1)
			}
			res.Body.Close()
			if res.StatusCode != 200 {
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

	ln, err := net.Listen("tcp", address(port, false))
	if err != nil {
		return err
	}
	defer ln.Close()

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
	saveLogs := logs.Keep(db)
	serving := false
	defer func() {
		if !serving {
			saveLogs()
			db.Close()
		}
	}()
	cfg, err := engine.LoadConfig(db)
	if err != nil {
		return fmt.Errorf("réglages illisibles : %w", err)
	}
	if err := cfg.Update(func(s *engine.Settings) error {
		if s.DebridKey == "" {
			s.DebridKey = os.Getenv("DEBRIDLINK_API_KEY")
		}
		if os.Getenv("CONVEYARR_RESET_LOGIN") != "" {
			s.Username, s.PasswordHash, s.SessionSecret, s.OIDC = "", "", "", engine.OIDC{}
			slog.Warn("identifiants effacés : ouvre l'interface pour en créer de nouveaux, puis retire CONVEYARR_RESET_LOGIN")
		}
		return nil
	}); err != nil {
		return err
	}

	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var aria *aria2.Client
	if url := os.Getenv("ARIA2_RPC_URL"); url != "" {
		aria = aria2.Remote(ctx, url, os.Getenv("ARIA2_RPC_SECRET"), downloads)
	} else if aria, err = aria2.Spawn(ctx, env("ARIA2_BIN", "aria2c"), config, downloads, func() aria2.Tuning { return cfg.Get().Tuning() }); err != nil {
		return err
	}
	services := []debrid.Client{
		debridlink.New(os.Getenv("DEBRIDLINK_API_URL"), func() string { return "" }),
		torbox.New(os.Getenv("TORBOX_API_URL")),
		alldebrid.New(os.Getenv("ALLDEBRID_API_URL")),
		realdebrid.New(os.Getenv("REALDEBRID_API_URL")),
		premiumize.New(os.Getenv("PREMIUMIZE_API_URL")),
	}
	eng, err := engine.New(db, cfg, services, aria, downloads)
	if err != nil {
		cancel()
		aria.Wait()
		return err
	}
	eng.Start(ctx)

	web := &server.Server{Engine: eng, DB: db, Logs: logs, Version: version, TrustedProxy: proxy}
	srv := httpServer(signals, web.Handler())
	serving = true
	var watchers sync.WaitGroup
	watchers.Go(func() { web.WatchAria(ctx) })
	watchers.Go(func() { web.WatchUpdates(ctx) })
	failed := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	slog.Info("Conveyarr démarré", "version", version, "adresse", ln.Addr(), "téléchargements", downloads)

	select {
	case err = <-failed:
	case <-signals.Done():
		slog.Info("arrêt en cours")
	}
	stop()
	return errors.Join(err, shutdown(srv, func() error {
		cancel()
		watchers.Wait()
		eng.Wait()
		saveLogs()
		return db.Close()
	}))
}

func httpServer(ctx context.Context, h http.Handler) *http.Server {
	return &http.Server{
		Handler: h, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: time.Minute,
	}
}

// Drain handlers before stopping the engine. A blocked disk must not keep the
// process alive or cause the database to close under a running operation.
func shutdown(srv *http.Server, finish func() error) error {
	done := make(chan error, 1)
	go func() {
		err := srv.Shutdown(context.Background())
		done <- errors.Join(err, finish())
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(9 * time.Second):
		return errors.New("arrêt incomplet après 9 secondes")
	}
}
