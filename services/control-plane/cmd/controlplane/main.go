// Command controlplane runs the DroidFleet control plane.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/piyasak/androidservice/services/control-plane/internal/bus"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
	"github.com/piyasak/androidservice/services/control-plane/internal/server"
)

func main() {
	migrateOnly := flag.Bool("migrate-only", false, "apply migrations and exit")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err := run(*migrateOnly); err != nil {
		slog.Error("control plane exited", "err", err)
		os.Exit(1)
	}
}

func run(migrateOnly bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	db, err := dbx.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	applied, err := db.Migrate(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	slog.Info("migrations applied", "count", len(applied), "versions", applied)
	if migrateOnly {
		return nil
	}
	var b bus.Bus
	if cfg.NATSURL == "memory" {
		b = bus.NewMemory()
		slog.Warn("using in-memory bus: single replica only")
	} else {
		n, err := bus.ConnectNATS(ctx, cfg.NATSURL, cfg.NATSDataDir)
		if err != nil {
			return err
		}
		b = n
	}
	defer b.Close()
	srv, err := server.New(cfg, db, b)
	if err != nil {
		return err
	}
	if cfg.SeedDemo {
		if err := srv.Seed(ctx); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
	}
	if err := srv.Start(ctx); err != nil {
		return err
	}
	hs := &http.Server{Addr: cfg.ListenAddr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10}
	errCh := make(chan error, 1)
	go func() { errCh <- hs.ListenAndServe() }()
	slog.Info("control plane listening", "addr", cfg.ListenAddr, "version", server.Version, "nats", cfg.NATSURL, "auth_mode", cfg.AuthMode)
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	shCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = hs.Shutdown(shCtx)
	srv.Shutdown()
	return nil
}
