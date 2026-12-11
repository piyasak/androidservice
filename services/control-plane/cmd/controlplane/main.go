// Command controlplane runs the DroidFleet control plane.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/piyasak/androidservice/services/control-plane/internal/bus"
	"github.com/piyasak/androidservice/services/control-plane/internal/config"
	"github.com/piyasak/androidservice/services/control-plane/internal/dbx"
	"github.com/piyasak/androidservice/services/control-plane/internal/server"
)

type options struct {
	migrateOnly bool
	boot        server.BootstrapRequest
}

func main() {
	var o options
	flag.BoolVar(&o.migrateOnly, "migrate-only", false, "apply migrations and exit")
	flag.StringVar(&o.boot.Email, "bootstrap-owner", "", "create the first tenant with this owner email, then exit "+
		"(AUTH_MODE=local reads the owner password from stdin)")
	flag.StringVar(&o.boot.TenantName, "tenant-name", "", "with -bootstrap-owner: tenant display name")
	flag.StringVar(&o.boot.TenantSlug, "tenant-slug", "", "with -bootstrap-owner: tenant slug (lowercase, digits, hyphens)")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err := run(o); err != nil {
		slog.Error("control plane exited", "err", err)
		os.Exit(1)
	}
}

func run(o options) error {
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
	if o.migrateOnly {
		return nil
	}
	if o.boot.Email != "" {
		return bootstrap(ctx, cfg, db, o.boot)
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

// bootstrap creates the first tenant and owner. The password (AUTH_MODE=local only) comes from the first line of
// stdin, never from a flag, so it stays out of shell history and the process list.
func bootstrap(ctx context.Context, cfg *config.Config, db *dbx.DB, req server.BootstrapRequest) error {
	if cfg.AuthMode == "local" {
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4096)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read owner password from stdin: %w", err)
		}
		req.Password = strings.TrimRight(line, "\r\n")
	}
	srv, err := server.New(cfg, db, bus.NewMemory())
	if err != nil {
		return err
	}
	res, err := srv.BootstrapOwner(ctx, req)
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	next := "sign in with that email and password"
	if cfg.AuthMode == "supabase" {
		next = "sign in through Supabase with that email address (it must be confirmed there)"
	}
	slog.Info("bootstrap complete: "+next, "tenant_id", res.TenantID, "tenant_slug", req.TenantSlug, "owner", req.Email, "user_id", res.UserID)
	return nil
}
