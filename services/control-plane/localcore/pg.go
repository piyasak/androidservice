package localcore

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters/execx"
)

// pgVersion matches the PostgreSQL major used by the server product and CI (16).
const pgVersion = embeddedpostgres.V16

// embeddedPG is the app-private PostgreSQL (ADR 0006 §3.4). It listens on 127.0.0.1 only, on a port chosen
// at each launch, with no Unix socket, password authentication, and a superuser that only this process knows.
// The control plane connects as a separate NOSUPERUSER NOBYPASSRLS role so row-level security still applies.
type embeddedPG struct {
	ep       *embeddedpostgres.EmbeddedPostgres
	port     uint32
	binDir   string
	dataDir  string
	superURL string
	appURL   string
}

func pgPaths(dir string) (bin, data, run, cache string) {
	root := filepath.Join(dir, "postgres")
	return filepath.Join(root, "bin"), filepath.Join(root, "data"), filepath.Join(root, "run"), filepath.Join(root, "cache")
}

func pgCtl(binDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(binDir, "bin", "pg_ctl.exe")
	}
	return filepath.Join(binDir, "bin", "pg_ctl")
}

// stopStale stops a server left running by a previous launch that did not shut down cleanly.
func stopStale(ctx context.Context, binDir, dataDir string) {
	if _, err := os.Stat(filepath.Join(dataDir, "postmaster.pid")); err != nil {
		return
	}
	ctl := pgCtl(binDir)
	if _, err := os.Stat(ctl); err != nil {
		return
	}
	r := execx.NewRunner([]string{"pg_ctl"}, map[string]string{"pg_ctl": ctl})
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, _ = r.Run(cctx, "pg_ctl", "stop", "-D", dataDir, "-m", "fast", "-w") // "no server running" is fine
}

func freeLoopbackPort() (uint32, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return uint32(l.Addr().(*net.TCPAddr).Port), nil
}

func startPG(ctx context.Context, dir string, sec *localSecrets, logw io.Writer) (*embeddedPG, error) {
	bin, data, run, cache := pgPaths(dir)
	for _, d := range []string{bin, filepath.Dir(data), cache} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	stopStale(ctx, bin, data)
	port, err := freeLoopbackPort()
	if err != nil {
		return nil, fmt.Errorf("pick database port: %w", err)
	}
	cfg := embeddedpostgres.DefaultConfig().
		Version(pgVersion).Port(port).
		Username("postgres").Password(sec.PGSuperPassword).Database("postgres").
		BinariesPath(bin).DataPath(data).RuntimePath(run).CachePath(cache).
		Logger(logw).StartTimeout(90 * time.Second).
		StartParameters(map[string]string{
			"listen_addresses":        "127.0.0.1",
			"unix_socket_directories": "",
			"max_connections":         "40",
			"shared_buffers":          "32MB",
		})
	ep := embeddedpostgres.NewDatabase(cfg)
	if err := ep.Start(); err != nil {
		return nil, fmt.Errorf("start embedded PostgreSQL: %w", err)
	}
	p := &embeddedPG{ep: ep, port: port, binDir: bin, dataDir: data,
		superURL: fmt.Sprintf("postgres://postgres:%s@127.0.0.1:%d/postgres?sslmode=disable", sec.PGSuperPassword, port),
		appURL:   fmt.Sprintf("postgres://droidfleet:%s@127.0.0.1:%d/droidfleet?sslmode=disable", sec.PGAppPassword, port),
	}
	if err := p.ensureAppRole(ctx, sec.PGAppPassword); err != nil {
		_ = ep.Stop()
		return nil, err
	}
	return p, nil
}

// ensureAppRole creates the non-superuser application role and its database on first launch.
func (p *embeddedPG) ensureAppRole(ctx context.Context, appPassword string) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(cctx, p.superURL)
	if err != nil {
		return fmt.Errorf("connect as embedded superuser: %w", err)
	}
	defer conn.Close(context.Background())
	var exists bool
	if err := conn.QueryRow(cctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='droidfleet')`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		// format(%L) quotes the password literal server-side; DDL cannot take bind parameters.
		var ddl string
		if err := conn.QueryRow(cctx, `SELECT format('CREATE ROLE droidfleet LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE PASSWORD %L', $1::text)`,
			appPassword).Scan(&ddl); err != nil {
			return err
		}
		if _, err := conn.Exec(cctx, ddl); err != nil {
			return fmt.Errorf("create application role: %w", err)
		}
	}
	if err := conn.QueryRow(cctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname='droidfleet')`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := conn.Exec(cctx, `CREATE DATABASE droidfleet OWNER droidfleet`); err != nil {
			return fmt.Errorf("create application database: %w", err)
		}
	}
	return nil
}

func (p *embeddedPG) stop() error { return p.ep.Stop() }
