package redroid

// Contract tests with FAKE docker/adb executables. They verify argv construction, state parsing, the
// loopback-only ADB policy and input sanitisation. They do NOT prove that Redroid boots on a real host.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/execx"
)

const fakeDocker = `#!/bin/sh
echo "docker $*" >> "$LOG"
case "$1" in
  info) echo "29.0"; exit 0 ;;
  inspect)
    [ -f "$STATE/created" ] || exit 1
    if [ -f "$STATE/running" ]; then echo "running|$(cat $STATE/port)"; else echo "exited|$(cat $STATE/port)"; fi ;;
  create)
    for a in "$@"; do case "$a" in 127.0.0.1:*:5555) echo "$a" | cut -d: -f2 > "$STATE/port";; esac; done
    touch "$STATE/created"; echo "cid" ;;
  start) touch "$STATE/running" ;;
  stop) rm -f "$STATE/running" ;;
  rm) rm -f "$STATE/created" "$STATE/running" ;;
  ps) [ -f "$STATE/created" ] && echo "dev1|$( [ -f $STATE/running ] && echo running || echo exited)" ;;
esac
`

const fakeADB = `#!/bin/sh
echo "adb $*" >> "$LOG"
case "$*" in
  connect*) echo "connected to $2" ;;
  *getprop*) echo "1" ;;
  *screencap*) cat "$STATE/screen.png" ;;
  *uiautomator*) echo 'UI hierchary dumped to: /dev/tty'; echo '<?xml version="1.0"?><hierarchy rotation="0"><node class="android.widget.FrameLayout" bounds="[0,0][720,1280]"><node resource-id="app:id/ok" text="OK" class="android.widget.Button" clickable="true" password="false" bounds="[10,20][110,70]"/></node></hierarchy>' ;;
  *install*) echo "Success" ;;
esac
exit 0
`

func setup(t *testing.T) (*Adapter, string, string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	_ = os.MkdirAll(state, 0o755)
	logf := filepath.Join(dir, "log")
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		// execx strips the parent environment, so paths are baked into the fake scripts.
		body = strings.ReplaceAll(strings.ReplaceAll(body, "$LOG", logf), "$STATE", state)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	img := image.NewRGBA(image.Rect(0, 0, 72, 128))
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	_ = os.WriteFile(filepath.Join(state, "screen.png"), buf.Bytes(), 0o644)
	proc := filepath.Join(dir, "proc")
	_ = os.MkdirAll(proc, 0o755)
	_ = os.WriteFile(filepath.Join(proc, "filesystems"), []byte("nodev\tbinder\n"), 0o644)
	r := &execx.Runner{Paths: map[string]string{"docker": write("docker", fakeDocker), "adb": write("adb", fakeADB)}, Timeout: 10 * time.Second}
	// Forward the fake's env variables.
	a := New(Options{DataDir: filepath.Join(dir, "data"), Runner: r, BootWait: 5 * time.Second, ProcRoot: proc, DevRoot: filepath.Join(dir, "dev"), GOOS: "linux"})
	return a, logf, state
}

func TestMain(m *testing.M) {
	// The fakes stand in for a Linux host, so the spec asks for this CPU's ABI.
	if a := abi(); len(a) > 0 {
		spec.ABI = a[0]
	}
	os.Exit(m.Run())
}

var spec = adapters.Spec{CPUCores: 2, RAMMB: 2048, DiskGB: 8, Width: 720, Height: 1280, DPI: 320, ABI: "x86_64", AndroidVersion: "14", ImageRef: "redroid/redroid:14.0.0-latest"}

func TestRedroidLifecycleContract(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	a, logf, _ := setup(t)
	ctx := context.Background()
	if c := a.Probe(ctx); !c.Supported && strings.Contains(strings.Join(c.Reasons, ";"), "binder") {
		t.Fatalf("binder detection failed: %v", c.Reasons)
	}
	if _, err := a.Create(ctx, "dev1", spec); err != nil {
		t.Fatal(err)
	}
	o, err := a.Start(ctx, "dev1")
	if err != nil || o.State != adapters.StateRunning {
		t.Fatal(o, err)
	}
	if !strings.HasPrefix(o.Endpoint, "127.0.0.1:") {
		t.Fatalf("adb endpoint must be loopback: %s", o.Endpoint)
	}
	if err := a.Input(ctx, "dev1", adapters.InputEvent{Type: "text", Text: "hello world"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Input(ctx, "dev1", adapters.InputEvent{Type: "text", Text: "x; reboot"}); !errors.Is(err, adapters.ErrUnsupported) {
		t.Fatalf("shell metacharacters must be refused, got %v", err)
	}
	tree, err := a.UITree(ctx, "dev1")
	if err != nil || len(tree.Flatten()) < 3 || tree.Flatten()[2].ResourceID != "app:id/ok" {
		t.Fatalf("ui tree parse: %v %+v", err, tree)
	}
	f, err := a.Screenshot(ctx, "dev1")
	if err != nil || f.Width != 72 || f.ContentType != "image/png" {
		t.Fatal(err, f.Width)
	}
	if err := a.InstallApp(ctx, "dev1", adapters.AppRef{Path: "/tmp/x.apk; rm -rf /"}); err == nil {
		t.Fatal("unsafe apk path accepted")
	}
	if err := a.Snapshot(ctx, "dev1", "s1"); !errors.Is(err, adapters.ErrUnsupported) {
		t.Fatal("snapshot must be explicitly unsupported")
	}
	if l, err := a.List(ctx); err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if _, err := a.Stop(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(logf)
	s := string(log)
	for _, want := range []string{"docker create --name df-dev1 --privileged", "-p 127.0.0.1:", "--memory 2048m --cpus 2", "androidboot.redroid_width=720",
		"adb -s 127.0.0.1:", "shell input text hello%sworld", "docker rm -f -v df-dev1"} {
		if !strings.Contains(s, want) {
			t.Errorf("expected command fragment %q in log:\n%s", want, s)
		}
	}
	if strings.Contains(s, "0.0.0.0") {
		t.Fatal("ADB must never be published on all interfaces")
	}
}

func TestRedroidRejectsBadInputs(t *testing.T) {
	a, _, _ := setup(t)
	bad := spec
	bad.ImageRef = "evil; rm -rf /"
	if _, err := a.Create(context.Background(), "dev2", bad); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatalf("expected invalid image ref, got %v", err)
	}
	if _, err := a.Create(context.Background(), "--privileged", spec); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatal("flag-like ids must be rejected")
	}
}

func TestProbeReportsMissingBinder(t *testing.T) {
	a, _, _ := setup(t)
	_ = os.WriteFile(filepath.Join(a.o.ProcRoot, "filesystems"), []byte("nodev\tproc\n"), 0o644)
	c := a.Probe(context.Background())
	if c.Supported || !strings.Contains(strings.Join(c.Reasons, ";"), "binder") {
		t.Fatalf("expected unsupported due to binder: %+v", c)
	}
}

func TestProbeRejectsNonLinuxHost(t *testing.T) {
	a, _, _ := setup(t)
	a.o.GOOS = "darwin"
	c := a.Probe(context.Background())
	if c.Supported || !strings.Contains(strings.Join(c.Reasons, ";"), "Linux host kernel") {
		t.Fatalf("expected unsupported on a non-Linux host: %+v", c)
	}
}

// Every built-in hardware preset maps onto the container: vCPUs and memory as docker limits, the screen as
// redroid boot arguments.
func TestRedroidAppliesHardwarePresets(t *testing.T) {
	ctx := context.Background()
	for _, p := range adapters.HardwarePresets {
		t.Run(p.ID, func(t *testing.T) {
			if p.CPUCores > runtime.NumCPU() {
				t.Skipf("preset needs %d vCPUs, this host has %d", p.CPUCores, runtime.NumCPU())
			}
			a, logf, _ := setup(t)
			s := spec
			s.CPUCores, s.RAMMB, s.DiskGB, s.Width, s.Height, s.DPI = p.CPUCores, p.RAMMB, p.DiskGB, p.Width, p.Height, p.DPI
			if _, err := a.Create(ctx, "dev1", s); err != nil {
				t.Fatal(err)
			}
			log, _ := os.ReadFile(logf)
			for _, want := range []string{
				fmt.Sprintf("--memory %dm", p.RAMMB), fmt.Sprintf("--cpus %d", p.CPUCores),
				fmt.Sprintf("androidboot.redroid_width=%d", p.Width), fmt.Sprintf("androidboot.redroid_height=%d", p.Height),
				fmt.Sprintf("androidboot.redroid_dpi=%d", p.DPI),
			} {
				if !strings.Contains(string(log), want) {
					t.Errorf("docker create lacks %q:\n%s", want, log)
				}
			}
		})
	}
	if c := New(Options{GOOS: "linux"}).Probe(ctx); slices.Contains(c.Honors, adapters.HWDisk) {
		t.Fatal("redroid must not claim to enforce disk size: /data is a host directory")
	}
}

// Refresh rate is a boot argument; orientation and navigation are set over adb after boot; a device without
// peripherals gets none of them.
func TestRedroidAppliesPeripherals(t *testing.T) {
	ctx := context.Background()
	a, logf, _ := setup(t)
	tab, _ := adapters.PresetByID("tablet-10")
	s := spec
	hw := tab.Peripherals
	hw.RefreshHz = 90
	s.Hardware = &hw
	if _, err := a.Create(ctx, "dev1", s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Start(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(logf)
	for _, want := range []string{"androidboot.redroid_fps=90", "settings put system accelerometer_rotation 0", "settings put system user_rotation 1",
		"overlay enable-exclusive --category com.android.internal.systemui.navbar.gestural"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if !strings.Contains(string(log), "dumpsys battery reset") {
		t.Errorf("start must clear an earlier battery override:\n%s", log)
	}
	// Conditions: battery and rotation work through adb; network shaping and location need an emulator console.
	if err := a.SetConditions(ctx, "dev1", adapters.Conditions{Battery: &adapters.BatteryCondition{Level: 20, Charging: true}}); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(logf); !strings.Contains(string(log), "dumpsys battery set level 20") {
		t.Errorf("battery condition not applied:\n%s", log)
	}
	if err := a.SetConditions(ctx, "dev1", adapters.Conditions{Network: "offline"}); adapters.CodeOf(err) != adapters.CodeUnsupported {
		t.Fatalf("redroid must refuse network conditions: %v", err)
	}
	if err := a.Delete(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.hardwarePath("dev1")); !os.IsNotExist(err) {
		t.Fatalf("hardware file left behind: %v", err)
	}
	b, l2, _ := setup(t)
	if _, err := b.Create(ctx, "dev2", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Start(ctx, "dev2"); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(l2); strings.Contains(string(log), "redroid_fps") || strings.Contains(string(log), "overlay") || strings.Contains(string(log), "user_rotation") {
		t.Fatalf("a device without peripherals got screen settings:\n%s", log)
	}
	c := New(Options{GOOS: "linux"}).Probe(ctx)
	if got := hw.Unhonored(c); !slices.Equal(got, []string{"cameras", "sensors", "gps", "battery", "audio", "keyboard", "cutout"}) {
		t.Fatalf("redroid unhonored peripherals: %v", got)
	}
}
