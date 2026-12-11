// Command worker runs a DroidFleet worker agent on a Linux or macOS host.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/adb"
	"github.com/piyasak/androidservice/adapters/avd"
	"github.com/piyasak/androidservice/adapters/cuttlefish"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/adapters/redroid"
	"github.com/piyasak/androidservice/services/worker/agent"
)

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func atoi(k string, def int) int {
	if v, err := strconv.Atoi(env(k, "")); err == nil {
		return v
	}
	return def
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	dataDir := env("DATA_DIR", "./data/worker")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		slog.Error("data dir", "err", err)
		os.Exit(1)
	}
	tok := env("ENROLL_TOKEN", "")
	if f := env("ENROLL_TOKEN_FILE", ""); tok == "" && f != "" {
		if b, err := os.ReadFile(f); err == nil {
			tok = strings.TrimSpace(string(b))
		}
	}
	host, _ := os.Hostname()
	cfg := agent.Config{
		ControlPlane: env("CONTROL_PLANE_URL", "http://127.0.0.1:8080"), Name: env("WORKER_NAME", "worker-"+strings.Split(host, ".")[0]),
		EnrollToken: tok, CredentialFile: env("CREDENTIAL_FILE", filepath.Join(dataDir, "credential.json")), DataDir: dataDir,
		ReservePct: atoi("RESERVE_PCT", 20), Concurrency: atoi("WORKER_CONCURRENCY", 8),
		HeartbeatEvery: time.Duration(atoi("HEARTBEAT_SECONDS", 5)) * time.Second,
	}
	runtimes := map[string]adapters.Runtime{}
	for _, e := range strings.Split(env("ENGINES", "mock"), ",") {
		switch strings.TrimSpace(e) {
		case adapters.EngineMock:
			runtimes[e] = mock.New(mock.Options{BootDelay: time.Duration(atoi("MOCK_BOOT_MS", 300)) * time.Millisecond,
				StatePath: filepath.Join(dataDir, "mock-state.json"), MaxDevices: atoi("MOCK_MAX_DEVICES", 500)})
		case adapters.EngineRedroid:
			runtimes[e] = redroid.New(redroid.Options{DataDir: filepath.Join(dataDir, "redroid")})
		case adapters.EngineCuttlefish:
			runtimes[e] = cuttlefish.New(cuttlefish.Options{HomeDir: filepath.Join(dataDir, "cuttlefish")})
		case adapters.EngineAVD:
			runtimes[e] = avd.New(avd.Options{DataDir: filepath.Join(dataDir, "avd"), SDKRoot: env("ANDROID_SDK_ROOT", "")})
		case adapters.EngineADB:
			runtimes[e] = adb.New(adb.Options{AllowedSerials: strings.Split(env("ADB_ALLOWED_SERIALS", ""), ",")})
		case "":
		default:
			slog.Error("unknown engine", "engine", e)
			os.Exit(2)
		}
	}
	a := agent.New(cfg, runtimes, atoi("MOCK_CAPACITY_MB", 65536))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := a.Enroll(ctx); err != nil {
		slog.Error("enrollment failed", "err", err)
		os.Exit(1)
	}
	if err := a.Run(ctx); err != nil {
		slog.Error("worker stopped", "err", err)
		os.Exit(1)
	}
}
