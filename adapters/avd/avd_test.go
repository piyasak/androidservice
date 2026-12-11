package avd

// Contract tests with FAKE emulator/adb executables. They verify argv construction, state
// tracking, port allocation, config.ini writing and input validation. They do NOT prove that an emulator
// boots; the spike and the integration test on a real host do that.

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/execx"
)

const fakeEmulator = `#!/bin/sh
echo "emulator $*" >> "$LOG"
port=""
while [ $# -gt 0 ]; do [ "$1" = "-port" ] && port=$2; shift; done
touch "$STATE/online-$port"
while [ -f "$STATE/online-$port" ]; do sleep 0.1; done
`

const fakeADB = `#!/bin/sh
echo "adb $*" >> "$LOG"
if [ "$1" = devices ]; then
  echo "List of devices attached"
  for f in "$STATE"/online-*; do [ -f "$f" ] && printf 'emulator-%s\tdevice\n' "${f##*online-}"; done
  exit 0
fi
port=${2#emulator-}; shift 2
case "$*" in
  "emu kill") rm -f "$STATE/online-$port"; echo OK ;;
  *getprop*) echo 1 ;;
  "emu avd snapshot"*) echo OK ;;
  *screencap*) cat "$STATE/screen.png" ;;
  install*) echo Success ;;
esac
exit 0
`

type env struct {
	a     *Adapter
	log   string
	state string
	sdk   string
}

func setup(t *testing.T, images ...string) env {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	logf := filepath.Join(dir, "log")
	sdk := filepath.Join(dir, "sdk")
	_ = os.MkdirAll(state, 0o755)
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		// execx strips the parent environment, so paths are baked into the fake scripts.
		body = strings.ReplaceAll(strings.ReplaceAll(body, "$LOG", logf), "$STATE", state)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, img := range images {
		d := filepath.Join(append([]string{sdk}, strings.Split(img, ";")...)...)
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "system.img"), []byte("x"), 0o644)
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 108, 240)))
	_ = os.WriteFile(filepath.Join(state, "screen.png"), buf.Bytes(), 0o644)
	r := &execx.Runner{Paths: map[string]string{"emulator": write("emulator", fakeEmulator), "adb": write("adb", fakeADB)}, Timeout: 10 * time.Second}
	a := New(Options{SDKRoot: sdk, DataDir: filepath.Join(dir, "data"), Runner: r, BootWait: 10 * time.Second, GOOS: "darwin", GOARCH: "arm64"})
	return env{a: a, log: logf, state: state, sdk: sdk}
}

const playImg = "system-images;android-35;google_apis_playstore;arm64-v8a"

var spec = adapters.Spec{CPUCores: 4, RAMMB: 4096, DiskGB: 8, Width: 1080, Height: 2400, DPI: 420, ABI: "arm64-v8a", AndroidVersion: "15"}

func TestAVDLifecycleContract(t *testing.T) {
	e := setup(t, playImg)
	ctx := context.Background()
	c := e.a.Probe(ctx)
	if !c.Supported || len(c.AndroidVers) != 1 || c.AndroidVers[0] != "15" || c.Simulated {
		t.Fatalf("probe: %+v", c)
	}
	o, err := e.a.Create(ctx, "dev1", spec)
	if err != nil || o.State != adapters.StateStopped || o.Endpoint != "emulator-5580" {
		t.Fatal(o, err)
	}
	cfg, _ := os.ReadFile(filepath.Join(e.a.avdHome(), "df-dev1.avd", "config.ini"))
	for _, want := range []string{"hw.ramSize=4096", "hw.cpu.ncore=4", "hw.lcd.width=1080", "hw.lcd.height=2400", "hw.lcd.density=420",
		"image.sysdir.1=system-images/android-35/google_apis_playstore/arm64-v8a/", "PlayStore.enabled=yes", "hw.cpu.arch=arm64", "target=android-35"} {
		if !strings.Contains(string(cfg), want+"\n") {
			t.Fatalf("config.ini missing %q:\n%s", want, cfg)
		}
	}
	ini, _ := os.ReadFile(filepath.Join(e.a.avdHome(), "df-dev1.ini"))
	if !strings.Contains(string(ini), "path="+filepath.Join(e.a.avdHome(), "df-dev1.avd")+"\n") {
		t.Fatalf("df-dev1.ini: %s", ini)
	}
	if o2, err := e.a.Create(ctx, "dev1", spec); err != nil || o2.Endpoint != o.Endpoint {
		t.Fatal("create must be idempotent", o2, err)
	}
	if o, err = e.a.Start(ctx, "dev1"); err != nil || o.State != adapters.StateRunning {
		t.Fatal(o, err)
	}
	if f, err := e.a.Screenshot(ctx, "dev1"); err != nil || f.Width != 108 || f.Height != 240 {
		t.Fatal(f.Width, f.Height, err)
	}
	if err := e.a.Input(ctx, "dev1", adapters.InputEvent{Type: "tap", X: 10, Y: 20}); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Snapshot(ctx, "dev1", "golden"); err != nil {
		t.Fatal(err)
	}
	o2, err := e.a.Create(ctx, "dev2", spec)
	if err != nil || o2.Endpoint != "emulator-5582" {
		t.Fatal("second device must get the next even port", o2, err)
	}
	if l, _ := e.a.List(ctx); len(l) != 2 {
		t.Fatalf("list: %+v", l)
	}
	if o, err = e.a.Stop(ctx, "dev1"); err != nil || o.State != adapters.StateStopped {
		t.Fatal(o, err)
	}
	if err := e.a.Delete(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Inspect(ctx, "dev1"); !errors.Is(err, adapters.ErrNotFound) {
		t.Fatal("deleted device must be not_found", err)
	}
	if _, err := os.Stat(filepath.Join(e.a.avdHome(), "df-dev1.avd")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("delete must remove the AVD files")
	}
	b, _ := os.ReadFile(e.log)
	s := string(b)
	for _, want := range []string{"emulator -avd df-dev1 -port 5580 -no-window -no-audio -no-boot-anim -gpu host -no-metrics",
		"adb -s emulator-5580 emu kill", "adb -s emulator-5580 emu avd snapshot save golden"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "-grpc") || strings.Contains(s, "0.0.0.0") {
		t.Fatal("no gRPC port and nothing on all interfaces")
	}
}

func TestAVDImageSelection(t *testing.T) {
	e := setup(t, "system-images;android-35;google_apis;arm64-v8a", playImg, "system-images;android-34;google_apis;arm64-v8a")
	if img, err := e.a.image(spec); err != nil || img != playImg {
		t.Fatalf("Play Store image preferred, got %q %v", img, err)
	}
	s14 := spec
	s14.AndroidVersion = "14"
	if img, _ := e.a.image(s14); img != "system-images;android-34;google_apis;arm64-v8a" {
		t.Fatalf("android 14: %q", img)
	}
	cat := spec
	cat.ImageRef = "system-images/android-35/google_apis/arm64-v8a" // catalog form
	if img, err := e.a.image(cat); err != nil || img != "system-images;android-35;google_apis;arm64-v8a" {
		t.Fatalf("catalog form: %q %v", img, err)
	}
	cat.ImageRef = "system-images/android-35/../../etc/arm64-v8a"
	if _, err := e.a.image(cat); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatalf("path tricks in the catalog form must be invalid: %v", err)
	}
	if got := e.a.Probe(context.Background()).AndroidVers; strings.Join(got, ",") != "14,15" {
		t.Fatalf("versions: %v", got)
	}
}

func TestAVDRejectsBadInputs(t *testing.T) {
	e := setup(t, playImg)
	ctx := context.Background()
	for _, ref := range []string{"evil; rm -rf /", "system-images;android-35;../../x;arm64-v8a", "system-images;android-35;google_apis;mips"} {
		bad := spec
		bad.ImageRef = ref
		if _, err := e.a.Create(ctx, "dev2", bad); !errors.Is(err, adapters.ErrInvalid) {
			t.Fatalf("image %q: expected invalid, got %v", ref, err)
		}
	}
	notInstalled := spec
	notInstalled.ImageRef = "system-images;android-34;google_apis;arm64-v8a"
	if _, err := e.a.Create(ctx, "dev2", notInstalled); !errors.Is(err, adapters.ErrUnsupported) {
		t.Fatalf("image not installed: %v", err)
	}
	if _, err := e.a.Create(ctx, "--privileged", spec); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatal("flag-like ids must be rejected")
	}
	tiny := spec
	tiny.RAMMB = 128
	if _, err := e.a.Create(ctx, "dev3", tiny); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatal("out-of-range ram must be rejected", err)
	}
	if _, err := e.a.Create(ctx, "dev4", spec); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Snapshot(ctx, "dev4", "x;reboot"); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatal("snapshot ids are validated", err)
	}
	if err := e.a.Input(ctx, "dev4", adapters.InputEvent{Type: "tap", X: 1, Y: 1}); adapters.CodeOf(err) != adapters.CodeConflict {
		t.Fatal("input on a stopped device must conflict", err)
	}
}

func TestAVDProbeReasons(t *testing.T) {
	e := setup(t) // no images
	c := e.a.Probe(context.Background())
	if c.Supported || !strings.Contains(strings.Join(c.Reasons, ";"), "no system image") {
		t.Fatalf("expected missing image: %+v", c)
	}
	e = setup(t, playImg)
	e.a.o.GOARCH = "amd64"
	if c := e.a.Probe(context.Background()); c.Supported || !strings.Contains(strings.Join(c.Reasons, ";"), "Apple Silicon") {
		t.Fatalf("intel mac must be refused: %+v", c)
	}
	e = setup(t, playImg)
	delete(e.a.o.Runner.Paths, "emulator")
	if c := e.a.Probe(context.Background()); c.Supported || !strings.Contains(strings.Join(c.Reasons, ";"), "emulator not found") {
		t.Fatalf("missing emulator must be reported: %+v", c)
	}
}
