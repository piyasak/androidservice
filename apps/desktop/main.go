// Command droidfleet-desktop is DroidFleet Desktop (ADR 0006): a local VM-style manager for Android instances.
//
// Phase 1: Wails shell, one-process core (embedded PostgreSQL, control plane in local mode, in-memory bus,
// in-process worker) and the mock engine. The UI is served in-process through the webview's asset server;
// no TCP port is opened for it.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/piyasak/androidservice/services/control-plane/localcore"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// The production web UI (apps/web `vite build`) is copied here by `make desktop-web`.
//
//go:embed all:frontend/dist
var assets embed.FS

var logDir string

func defaultDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "DroidFleet")
}

func main() {
	dataDir := flag.String("data-dir", defaultDataDir(), "directory for the local database, artifacts and logs")
	selftestOut := flag.String("selftest", "", "run the UI self-test, write the JSON report to this file and exit")
	flag.Parse()
	os.Exit(run(*dataDir, *selftestOut))
}

func run(dataDir, selftestOut string) int {
	logDir = filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "cannot create data directory:", err)
		return 1
	}
	lf, err := os.OpenFile(filepath.Join(logDir, "desktop.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open log file:", err)
		return 1
	}
	defer lf.Close()
	slog.SetDefault(slog.New(slog.NewJSONHandler(lf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	web, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if _, err := fs.Stat(web, "index.html"); err != nil {
		fmt.Fprintln(os.Stderr, "this build has no UI: run `make desktop-web` before building")
		return 1
	}

	sh := newShell()
	app := &App{shell: sh}
	if selftestOut != "" {
		app.selftest = newSelfTest(selftestOut)
	}
	opts := &options.App{
		Title:            "DroidFleet",
		Width:            1360,
		Height:           860,
		MinWidth:         960,
		MinHeight:        600,
		BackgroundColour: &options.RGBA{R: 15, G: 23, B: 42, A: 255},
		AssetServer:      &assetserver.Options{Handler: sh},
		LogLevel:         logger.WARNING,
		OnStartup: func(ctx context.Context) {
			app.ctx = ctx
			go sh.start(context.Background(), localcore.Options{DataDir: dataDir, WebFS: web})
			if app.selftest != nil {
				go app.selftest.watchdog(ctx)
			}
		},
		OnDomReady: app.domReady,
		OnShutdown: func(context.Context) { sh.close() },
		Bind:       []interface{}{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "dev.droidfleet.desktop",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if app.ctx != nil {
					runtime.WindowUnminimise(app.ctx)
					runtime.Show(app.ctx)
				}
			},
		},
		Mac:     &mac.Options{About: &mac.AboutInfo{Title: "DroidFleet", Message: "Android fleet on your Mac. Preview: real Android through the Android Emulator, plus the mock engine."}},
		Windows: &windows.Options{WebviewUserDataPath: filepath.Join(dataDir, "webview2")},
		Linux:   &linux.Options{ProgramName: "droidfleet"},
	}
	if app.selftest != nil {
		// The self-test uses its own data directory, so it must not hand over to a copy the user has open.
		opts.SingleInstanceLock = nil
	}
	err = wails.Run(opts)
	if err != nil {
		slog.Error("wails", "err", err)
		fmt.Fprintln(os.Stderr, "DroidFleet:", err)
		return 1
	}
	if app.selftest != nil {
		return app.selftest.exitCode()
	}
	return 0
}

// App holds the window context; its exported methods are bound to the frontend.
type App struct {
	ctx      context.Context
	shell    *shell
	selftest *selfTest
}

func (a *App) domReady(ctx context.Context) {
	if a.selftest == nil {
		return
	}
	if _, err, done := a.shell.state(); done && err == nil {
		runtime.WindowExecJS(ctx, selftestJS)
	} else if done && err != nil {
		a.selftest.fail(ctx, "core failed to start: "+err.Error())
	}
}

// SelfTestReport receives the result of the in-page self-test (only used with --selftest).
func (a *App) SelfTestReport(report string) {
	if a.selftest != nil {
		a.selftest.report(a.ctx, a.shell, report)
	}
}
