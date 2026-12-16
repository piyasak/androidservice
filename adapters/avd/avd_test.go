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
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/execx"
)

const fakeEmulator = `#!/bin/sh
echo "emulator $*" >> "$LOG"
if [ "$1" = "-accel-check" ]; then
  code=$(cat "$STATE/accel-code" 2>/dev/null || echo 0)
  printf 'accel:\n%s\n%s\naccel\n' "$code" "$(cat "$STATE/accel-msg" 2>/dev/null || echo 'WHPX(10.0.26100) is installed and usable.')"
  exit "$code"
fi
port=""
while [ $# -gt 0 ]; do [ "$1" = "-port" ] && port=$2; shift; done
touch "$STATE/online-$port"
while [ -f "$STATE/online-$port" ] && [ ! -f "$STATE/killed-$port" ]; do sleep 0.1; done
rm -f "$STATE/killed-$port"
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
  "emu kill")
    if [ -f "$STATE/slowkill" ]; then
      # Windows: the launcher returns at once; the VM stays listed while it saves its snapshot.
      touch "$STATE/killed-$port"; (sleep 1.5; rm -f "$STATE/online-$port") >/dev/null 2>&1 &
    else
      rm -f "$STATE/online-$port"
    fi
    echo OK ;;
  "shell dumpsys account") echo "User UserInfo{0:Owner:c13} running:"; echo "  Accounts: $(cat "$STATE/accounts" 2>/dev/null || echo 0)" ;;
  "shell pm list packages -3") echo "package:com.example.shop" ;;
  "shell pm clear "*) echo Success ;;
  *getprop*) echo 1 ;;
  "emu avd snapshot"*) if [ -f "$STATE/savefail" ]; then echo "KO: not enough disk space"; else echo OK; fi ;;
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
		"adb -s emulator-5580 emu kill", "adb -s emulator-5580 shell dumpsys account"} {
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

func TestAVDTemplateCloneAndReset(t *testing.T) {
	e := setup(t, playImg)
	ctx := context.Background()
	if _, err := e.a.Create(ctx, "gold", spec); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Snapshot(ctx, "gold", "tpl1"); adapters.CodeOf(err) != adapters.CodeConflict {
		t.Fatal("a device never checked for accounts must not become a template", err)
	}
	if _, err := e.a.Start(ctx, "gold"); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Snapshot(ctx, "gold", "tpl1"); adapters.CodeOf(err) != adapters.CodeConflict {
		t.Fatal("snapshot of a running device must conflict", err)
	}
	if _, err := e.a.Stop(ctx, "gold"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(e.a.avdHome(), "df-gold.avd", "userdata-qemu.img.qcow2"), []byte("apps installed"), 0o600)
	if err := e.a.Snapshot(ctx, "gold", "tpl1"); err != nil {
		t.Fatal(err)
	}
	if err := e.a.Snapshot(ctx, "gold", "tpl1"); err != nil {
		t.Fatal("snapshot must be idempotent", err)
	}
	// The template survives its source device.
	if err := e.a.Delete(ctx, "gold"); err != nil {
		t.Fatal(err)
	}
	o, err := e.a.Restore(ctx, "c1", "tpl1")
	if err != nil || o.State != adapters.StateStopped || o.Spec.Width != spec.Width {
		t.Fatal("clone", o, err)
	}
	data, _ := os.ReadFile(filepath.Join(e.a.avdHome(), "df-c1.avd", "userdata-qemu.img.qcow2"))
	if string(data) != "apps installed" {
		t.Fatalf("clone must carry the template's data, got %q", data)
	}
	ini, _ := os.ReadFile(filepath.Join(e.a.avdHome(), "df-c1.avd", "config.ini"))
	if !strings.Contains(string(ini), "AvdId=df-c1\n") {
		t.Fatalf("clone config must name the clone:\n%s", ini)
	}
	log, _ := os.ReadFile(e.log)
	if !strings.Contains(string(log), "-s "+o.Endpoint+" shell pm clear com.example.shop") {
		t.Fatalf("clone must clear user app data on first boot:\n%s", log)
	}
	// Reset: changes since the clone are discarded; the device keeps its id and port.
	_ = os.WriteFile(filepath.Join(e.a.avdHome(), "df-c1.avd", "userdata-qemu.img.qcow2"), []byte("used"), 0o600)
	o2, err := e.a.Restore(ctx, "c1", "tpl1")
	if err != nil || o2.Endpoint != o.Endpoint {
		t.Fatal("reset", o2, err)
	}
	data, _ = os.ReadFile(filepath.Join(e.a.avdHome(), "df-c1.avd", "userdata-qemu.img.qcow2"))
	if string(data) != "apps installed" {
		t.Fatalf("reset must restore the template's data, got %q", data)
	}
	if _, err := e.a.Restore(ctx, "c2", "missing"); !errors.Is(err, adapters.ErrNotFound) {
		t.Fatal("unknown template must be not_found", err)
	}
	if err := e.a.DeleteTemplate("tpl1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Restore(ctx, "c3", "tpl1"); !errors.Is(err, adapters.ErrNotFound) {
		t.Fatal("deleted template must be not_found", err)
	}
}

func TestAVDTemplateRefusesSignedInDevice(t *testing.T) {
	e := setup(t, playImg)
	ctx := context.Background()
	_ = os.WriteFile(filepath.Join(e.state, "accounts"), []byte("1"), 0o644)
	if _, err := e.a.Create(ctx, "acct", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Start(ctx, "acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Stop(ctx, "acct"); err != nil {
		t.Fatal(err)
	}
	err := e.a.Snapshot(ctx, "acct", "tpl")
	if adapters.CodeOf(err) != adapters.CodeConflict || !strings.Contains(err.Error(), "account") {
		t.Fatal("a signed-in device must not become a template", err)
	}
	_ = os.WriteFile(filepath.Join(e.state, "accounts"), []byte("0"), 0o644)
	_, _ = e.a.Start(ctx, "acct")
	_, _ = e.a.Stop(ctx, "acct")
	if err := e.a.Snapshot(ctx, "acct", "tpl"); err != nil {
		t.Fatal("after signing out the device may become a template", err)
	}
}

func TestCopyTreeRefusesSymlinksAndSkipsLocks(t *testing.T) {
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "snapshots", "default_boot"), 0o700)
	_ = os.WriteFile(filepath.Join(src, "snapshots", "default_boot", "ram.bin"), []byte("ram"), 0o600)
	_ = os.MkdirAll(filepath.Join(src, "hardware-qemu.ini.lock"), 0o700)
	dst := filepath.Join(t.TempDir(), "out")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "snapshots", "default_boot", "ram.bin")); string(b) != "ram" {
		t.Fatal("file not copied")
	}
	if _, err := os.Stat(filepath.Join(dst, "hardware-qemu.ini.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lock directories must be skipped")
	}
	_ = os.Symlink("/etc/passwd", filepath.Join(src, "evil"))
	if err := copyTree(src, filepath.Join(t.TempDir(), "out2")); err == nil {
		t.Fatal("symlinks must be refused")
	}
}

func TestRetargetSnapshotsKeepsLengths(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "snapshots", "default_boot")
	_ = os.MkdirAll(snap, 0o700)
	from, to := "df-aaaaaaaa-0000-0000-0000-000000000001", "df-bbbbbbbb-0000-0000-0000-000000000002"
	pb := append([]byte{0x0a, byte(len("/x/" + from + ".avd/userdata-qemu.img"))}, []byte("/x/"+from+".avd/userdata-qemu.img")...)
	_ = os.WriteFile(filepath.Join(snap, "snapshot.pb"), pb, 0o600)
	_ = os.WriteFile(filepath.Join(snap, "hardware.ini"), []byte("avd.name = "+from+"\n"), 0o600)
	if err := retargetSnapshots(dir, from, to); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(snap, "snapshot.pb"))
	if len(got) != len(pb) || int(got[1]) != len(got)-2 || !bytes.Contains(got, []byte(to)) || bytes.Contains(got, []byte(from)) {
		t.Fatalf("snapshot.pb not retargeted in place: %q", got)
	}
	if ini, _ := os.ReadFile(filepath.Join(snap, "hardware.ini")); string(ini) != "avd.name = "+to+"\n" {
		t.Fatalf("hardware.ini: %q", ini)
	}
	// Different lengths would corrupt the protobuf: left untouched.
	if err := retargetSnapshots(dir, to, "df-short"); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(filepath.Join(snap, "snapshot.pb")); !bytes.Equal(again, got) {
		t.Fatal("unequal-length names must not be rewritten")
	}
}

// TestProbeSeesToolsInstalledLater: tools put into the SDK while the app runs (first-launch setup) are picked
// up by the next probe, without a new adapter.
func TestProbeSeesToolsInstalledLater(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	sdk := t.TempDir()
	t.Setenv("PATH", t.TempDir()) // no emulator or adb on PATH
	a := New(Options{SDKRoot: sdk, DataDir: t.TempDir(), GOOS: "darwin", GOARCH: "arm64"})
	if c := a.Probe(context.Background()); c.Supported {
		t.Fatalf("empty SDK supported: %v", c.Reasons)
	}
	for _, p := range []string{"emulator/emulator", "platform-tools/adb"} {
		f := filepath.Join(sdk, p)
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	img := filepath.Join(sdk, "system-images", "android-35", "google_apis_playstore", "arm64-v8a")
	_ = os.MkdirAll(img, 0o755)
	_ = os.WriteFile(filepath.Join(img, "system.img"), []byte("x"), 0o644)
	if c := a.Probe(context.Background()); !c.Supported || len(c.AndroidVers) != 1 || c.AndroidVers[0] != "15" {
		t.Fatalf("after install: %+v", c)
	}
}

func TestParseAccel(t *testing.T) {
	cases := []struct {
		out  string
		ok   bool
		want string
	}{
		{"accel:\n0\nHypervisor.Framework OS X Version 26.5\naccel\n", true, "Hypervisor.Framework OS X Version 26.5"},
		{"accel:\r\n0\r\nWHPX(10.0.26100) is installed and usable.\r\naccel\r\n", true, "WHPX(10.0.26100) is installed and usable."},
		{"accel:\n7\nWHPX is not installed or enabled.\naccel\n", false, "WHPX is not installed or enabled."},
		{"garbage", false, "garbage"},
	}
	for _, c := range cases {
		ok, msg := parseAccel(c.out)
		if ok != c.ok || msg != c.want {
			t.Errorf("%q: got %v %q", c.out, ok, msg)
		}
	}
}

// TestProbeWindowsAcceleration: on Windows the emulator's own check decides, and the owner is told what to do.
func TestProbeWindowsAcceleration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	img := "system-images;android-35;google_apis_playstore;x86_64"
	e := setup(t, img)
	e.a.o.GOOS, e.a.o.GOARCH = "windows", "amd64"
	if c := e.a.Probe(context.Background()); !c.Supported || len(c.AndroidVers) != 1 {
		t.Fatalf("usable WHPX: %+v", c)
	}
	e = setup(t, img)
	e.a.o.GOOS, e.a.o.GOARCH = "windows", "amd64"
	_ = os.WriteFile(filepath.Join(e.state, "accel-code"), []byte("7"), 0o644)
	_ = os.WriteFile(filepath.Join(e.state, "accel-msg"), []byte("WHPX is not installed or enabled."), 0o644)
	c := e.a.Probe(context.Background())
	r := strings.Join(c.Reasons, ";")
	if c.Supported || !strings.Contains(r, "WHPX is not installed") || !strings.Contains(r, "Windows Hypervisor Platform") {
		t.Fatalf("missing WHPX must be explained: %+v", c)
	}
	// The result is cached, and a refresh (new emulator) checks again.
	_ = os.Remove(filepath.Join(e.state, "accel-code"))
	if c := e.a.Probe(context.Background()); c.Supported {
		t.Fatal("cached result expected")
	}
	e.a.accelMu.Lock()
	e.a.accelAt = time.Time{}
	e.a.accelMu.Unlock()
	if c := e.a.Probe(context.Background()); !c.Supported {
		t.Fatalf("after re-check: %+v", c)
	}
}

// TestStopWaitsForTheVMNotTheLauncher: on Windows emulator.exe returns as soon as it is told to quit while
// the VM is still saving its snapshot (seen on a hosted Windows runner). Stop must report stopped only once
// the VM is gone, and a start right after must not collide with it.
func TestStopWaitsForTheVMNotTheLauncher(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	e := setup(t, playImg)
	ctx := context.Background()
	if _, err := e.a.Create(ctx, "d1", spec); err != nil {
		t.Fatal(err)
	}
	if o, err := e.a.Start(ctx, "d1"); err != nil || o.State != adapters.StateRunning {
		t.Fatal(o, err)
	}
	_ = os.WriteFile(filepath.Join(e.state, "slowkill"), nil, 0o644)
	t0 := time.Now()
	o, err := e.a.Stop(ctx, "d1")
	if err != nil || o.State != adapters.StateStopped {
		t.Fatalf("stop: %+v %v", o, err)
	}
	if d := time.Since(t0); d < time.Second {
		t.Fatalf("stop returned after %s, before the VM left", d)
	}
	if o, err := e.a.Start(ctx, "d1"); err != nil || o.State != adapters.StateRunning {
		t.Fatal("restart", o, err)
	}
	_, _ = e.a.Stop(ctx, "d1")
}

// TestFreshStartAndExplicitSave: a normal stop saves the snapshot through the console (the emulator's own
// save on exit is skipped after a short run); a fresh device starts with -no-snapshot-save and is not saved;
// a forced save (the scrub after a clone) that fails is an error.
func TestFreshStartAndExplicitSave(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	e := setup(t, playImg)
	ctx := context.Background()
	if _, err := e.a.Create(ctx, "d1", spec); err != nil {
		t.Fatal(err)
	}
	logOf := func() string {
		b, _ := os.ReadFile(e.log)
		_ = os.WriteFile(e.log, nil, 0o644)
		return string(b)
	}
	const save = "adb -s emulator-5580 emu avd snapshot save default_boot"
	if _, err := e.a.Start(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Stop(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if l := logOf(); !strings.Contains(l, save) || strings.Contains(l, "-no-snapshot-save") {
		t.Fatalf("normal device: want an explicit save and no -no-snapshot-save:\n%s", l)
	}
	if err := e.a.SetFreshStart("d1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Start(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Stop(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if l := logOf(); strings.Contains(l, save) || !strings.Contains(l, "-no-snapshot-save") {
		t.Fatalf("fresh device: want -no-snapshot-save and no save:\n%s", l)
	}
	// The scrub path saves even a fresh device, and a failed save there is an error.
	if _, err := e.a.start(ctx, "d1", true); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(e.state, "savefail"), nil, 0o644)
	o, err := e.a.stop(ctx, "d1", true)
	if err == nil || !strings.Contains(err.Error(), "not enough disk space") || o.State != adapters.StateStopped {
		t.Fatalf("forced save failure: %+v %v", o, err)
	}
	if l := logOf(); !strings.Contains(l, save) || strings.Contains(l, "-no-snapshot-save") {
		t.Fatalf("scrub: want a save and no -no-snapshot-save:\n%s", l)
	}
	// An ordinary stop still stops when the save fails (the device keeps its previous snapshot).
	if err := e.a.SetFreshStart("d1", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Start(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if o, err := e.a.Stop(ctx, "d1"); err != nil || o.State != adapters.StateStopped {
		t.Fatalf("normal stop with a failed save: %+v %v", o, err)
	}
	if err := e.a.SetFreshStart("nope", true); !errors.Is(err, adapters.ErrNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
}

// A template's peripherals reach config.ini; navigation and cutout are set through adb after every boot.
func TestAVDAppliesPeripherals(t *testing.T) {
	e := setup(t, playImg)
	ctx := context.Background()
	flag, _ := adapters.PresetByID("phone-flagship")
	s := spec
	hw := flag.Peripherals
	hw.CameraFront, hw.Keyboard, hw.Orientation = "none", true, "landscape"
	s.Hardware = &hw
	if _, err := e.a.Create(ctx, "dev1", s); err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(filepath.Join(e.a.avdHome(), "df-dev1.avd", "config.ini"))
	for _, want := range []string{"hw.camera.back=emulated", "hw.camera.front=none", "hw.gps=yes", "hw.battery=yes", "hw.keyboard=yes",
		"hw.audioInput=yes", "hw.initialOrientation=landscape", "hw.lcd.vsync=120", "hw.accelerometer=yes", "hw.gyroscope=yes",
		"hw.sensors.pressure=yes", "hw.sensors.humidity=no", "hw.sensors.temperature=no"} {
		if !strings.Contains(string(cfg), want+"\n") {
			t.Errorf("config.ini missing %q", want)
		}
	}
	if _, err := e.a.Start(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(e.log)
	for _, want := range []string{"overlay enable-exclusive --category com.android.internal.systemui.navbar.gestural",
		"overlay enable-exclusive --category com.android.internal.display.cutout.emulation.hole",
		"settings put system user_rotation 1", "window fixed-to-user-rotation enabled"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("adb log lacks %q", want)
		}
	}
	for _, want := range []string{"airplane-mode disable", "dumpsys battery reset"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("start must clear earlier conditions, adb log lacks %q", want)
		}
	}
	if err := e.a.SetConditions(ctx, "dev1", adapters.Conditions{Network: "edge", Location: &adapters.Location{Lat: 13.75, Lon: 100.5}}); err != nil {
		t.Fatal(err)
	}
	log, _ = os.ReadFile(e.log)
	for _, want := range []string{"emu network speed edge", "emu geo fix 100.500000 13.750000"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("adb log lacks %q", want)
		}
	}
	// Without peripherals (older devices) nothing is changed after boot.
	if _, err := e.a.Create(ctx, "dev2", spec); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(e.log, nil, 0o644)
	if _, err := e.a.Start(ctx, "dev2"); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(e.log); strings.Contains(string(log), "overlay") {
		t.Fatalf("a device without peripherals got overlay changes:\n%s", log)
	}
}
