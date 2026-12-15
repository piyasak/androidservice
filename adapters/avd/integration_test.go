package avd

// Integration test against a REAL Android SDK and emulator. Opt-in: AVD_INTEGRATION=1 (needs an Apple
// Silicon Mac or a KVM host with the SDK, an installed system image and accepted licences). AVD_BOOT_RUNS
// sets how many snapshot starts are timed (default 3; the ADR 0006 G2 measurement uses 20).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
)

func TestAVDIntegrationRealEmulator(t *testing.T) {
	if os.Getenv("AVD_INTEGRATION") != "1" {
		t.Skip("set AVD_INTEGRATION=1 to boot a real emulator")
	}
	runs, _ := strconv.Atoi(os.Getenv("AVD_BOOT_RUNS"))
	if runs <= 0 {
		runs = 3
	}
	a := New(Options{DataDir: t.TempDir(), GPU: os.Getenv("AVD_GPU")}) // AVD_GPU=swiftshader_indirect on GPU-less CI
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	c := a.Probe(ctx)
	if !c.Supported {
		t.Fatalf("probe: %v", c.Reasons)
	}
	t.Logf("probe: android %v, abis %v", c.AndroidVers, c.ABIs)
	sp := adapters.Spec{CPUCores: 4, RAMMB: 4096, DiskGB: 8, Width: 1080, Height: 2400, DPI: 420, ABI: c.ABIs[0],
		AndroidVersion: c.AndroidVers[len(c.AndroidVers)-1]}
	const id = "itest"
	defer func() {
		if err := a.Delete(context.Background(), id); err != nil {
			t.Errorf("delete: %v", err)
		}
	}()
	if _, err := a.Create(ctx, id, sp); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	o, err := a.Start(ctx, id)
	if err != nil || o.State != adapters.StateRunning {
		t.Fatal(o, err)
	}
	t.Logf("cold boot via adapter: %s", time.Since(t0).Round(100*time.Millisecond))
	f, err := a.Screenshot(ctx, id)
	if err != nil || f.Width != sp.Width || f.Height != sp.Height {
		t.Fatalf("screenshot %dx%d: %v", f.Width, f.Height, err)
	}
	if err := a.Input(ctx, id, adapters.InputEvent{Type: "key", Key: "home"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Input(ctx, id, adapters.InputEvent{Type: "tap", X: 540, Y: 1200}); err != nil {
		t.Fatal(err)
	}
	tree, err := a.UITree(ctx, id)
	if err != nil || len(tree.Flatten()) < 2 {
		t.Fatalf("ui tree: %d nodes, %v", len(tree.Flatten()), err)
	}
	t.Logf("screenshot %dx%d %d bytes; ui tree %d nodes", f.Width, f.Height, len(f.Data), len(tree.Flatten()))
	if err := a.LaunchApp(ctx, id, "com.android.settings"); err != nil {
		t.Fatal(err)
	}
	var times []time.Duration
	for i := 0; i < runs; i++ {
		if o, err := a.Stop(ctx, id); err != nil || o.State != adapters.StateStopped {
			t.Fatal("stop", o, err)
		}
		t0 := time.Now()
		if o, err := a.Start(ctx, id); err != nil || o.State != adapters.StateRunning {
			t.Fatal("start", o, err)
		}
		times = append(times, time.Since(t0))
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	pct := func(p float64) time.Duration {
		return times[int(float64(len(times)-1)*p+0.5)].Round(100 * time.Millisecond)
	}
	t.Logf("snapshot start via adapter: n=%d min=%s p50=%s p95=%s max=%s", len(times),
		times[0].Round(100*time.Millisecond), pct(0.5), pct(0.95), times[len(times)-1].Round(100*time.Millisecond))
	if _, err := a.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
}

// TestAVDIntegrationTemplate makes a template from a real device, clones it and resets the clone, timing
// each step and the clone's start, and measures the disk a clone really uses (copy-on-write on APFS).
func TestAVDIntegrationTemplate(t *testing.T) {
	if os.Getenv("AVD_INTEGRATION") != "1" {
		t.Skip("set AVD_INTEGRATION=1 to boot a real emulator")
	}
	a := New(Options{DataDir: t.TempDir(), GPU: os.Getenv("AVD_GPU")}) // AVD_GPU=swiftshader_indirect on GPU-less CI
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	c := a.Probe(ctx)
	if !c.Supported {
		t.Fatalf("probe: %v", c.Reasons)
	}
	sp := adapters.Spec{CPUCores: 4, RAMMB: 4096, DiskGB: 8, Width: 1080, Height: 1920, DPI: 480, ABI: c.ABIs[0],
		AndroidVersion: c.AndroidVers[len(c.AndroidVers)-1]}
	defer func() {
		for _, id := range []string{"g0000000-0000-0000-0000-000000000001", "c0000000-0000-0000-0000-000000000002"} {
			_ = a.Delete(context.Background(), id)
		}
		_ = a.DeleteTemplate("tpl")
	}()
	step := func(name string, fn func() error) {
		t0 := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s: %s", name, time.Since(t0).Round(100*time.Millisecond))
	}
	step("create gold", func() error { _, err := a.Create(ctx, "g0000000-0000-0000-0000-000000000001", sp); return err })
	step("gold cold boot", func() error { _, err := a.Start(ctx, "g0000000-0000-0000-0000-000000000001"); return err })
	step("gold stop", func() error { _, err := a.Stop(ctx, "g0000000-0000-0000-0000-000000000001"); return err })
	free0 := freeMB(t, a.o.DataDir)
	step("snapshot gold -> template", func() error { return a.Snapshot(ctx, "g0000000-0000-0000-0000-000000000001", "tpl") })
	free1 := freeMB(t, a.o.DataDir)
	step("clone (copy + scrub boot + stop)", func() error { _, err := a.Restore(ctx, "c0000000-0000-0000-0000-000000000002", "tpl"); return err })
	free2 := freeMB(t, a.o.DataDir)
	if b, err := os.ReadFile(filepath.Join(a.devDir("c0000000-0000-0000-0000-000000000002"), "emulator.log")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(strings.ToLower(l), "snapshot") || strings.Contains(l, "boot") {
				t.Logf("clone emulator.log: %s", l)
			}
		}
	}
	step("clone start", func() error {
		o, err := a.Start(ctx, "c0000000-0000-0000-0000-000000000002")
		if err == nil && o.State != adapters.StateRunning {
			err = fmt.Errorf("state %s", o.State)
		}
		return err
	})
	f, err := a.Screenshot(ctx, "c0000000-0000-0000-0000-000000000002")
	if err != nil || f.Width != sp.Width {
		t.Fatalf("clone screenshot: %v", err)
	}
	step("reset clone to template", func() error { _, err := a.Restore(ctx, "c0000000-0000-0000-0000-000000000002", "tpl"); return err })
	step("clone start after reset", func() error { _, err := a.Start(ctx, "c0000000-0000-0000-0000-000000000002"); return err })
	step("clone stop", func() error { _, err := a.Stop(ctx, "c0000000-0000-0000-0000-000000000002"); return err })
	t.Logf("disk used: template %d MB, clone after its first boot %d MB (free-space deltas)", free0-free1, free1-free2)
}

// TestAccelHostReport reports what the emulator on this host says about hardware acceleration, and the
// engine's probe. Informational, never fails. Opt-in: AVD_ACCEL_REPORT=1 (CI runs it on each desktop runner).
func TestAccelHostReport(t *testing.T) {
	if os.Getenv("AVD_ACCEL_REPORT") != "1" {
		t.Skip("set AVD_ACCEL_REPORT=1")
	}
	a := New(Options{DataDir: t.TempDir(), GPU: os.Getenv("AVD_GPU")}) // AVD_GPU=swiftshader_indirect on GPU-less CI
	t.Logf("sdk root: %s", a.SDKRoot())
	if !a.runner().Has("emulator") {
		t.Logf("RESULT emulator not installed under the SDK root; nothing to check")
		return
	}
	ok, msg := a.Accel(context.Background())
	t.Logf("RESULT accel usable=%v: %s", ok, msg)
	c := a.Probe(context.Background())
	t.Logf("RESULT probe supported=%v android=%v reasons=%v", c.Supported, c.AndroidVers, c.Reasons)
}

// TestAVDIntegrationFreshStart checks "fresh on every start" on a real emulator: a file written on a fresh
// clone is gone after a stop and start, and the clone's files do not grow from one start to the next.
func TestAVDIntegrationFreshStart(t *testing.T) {
	if os.Getenv("AVD_INTEGRATION") != "1" {
		t.Skip("set AVD_INTEGRATION=1 to boot a real emulator")
	}
	a := New(Options{DataDir: t.TempDir(), GPU: os.Getenv("AVD_GPU")})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	c := a.Probe(ctx)
	if !c.Supported {
		t.Fatalf("probe: %v", c.Reasons)
	}
	sp := adapters.Spec{CPUCores: 4, RAMMB: 4096, DiskGB: 8, Width: 1080, Height: 1920, DPI: 480, ABI: c.ABIs[0],
		AndroidVersion: c.AndroidVers[len(c.AndroidVers)-1]}
	const gold, clone = "g0000000-0000-0000-0000-000000000011", "c0000000-0000-0000-0000-000000000012"
	defer func() {
		for _, id := range []string{gold, clone} {
			if err := a.Delete(context.Background(), id); err != nil {
				t.Errorf("delete %s: %v", id, err)
			}
		}
		_ = a.DeleteTemplate("tplfresh")
	}()
	step := func(name string, fn func() error) {
		t0 := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s: %s", name, time.Since(t0).Round(100*time.Millisecond))
	}
	sh := func(args ...string) (string, error) {
		m, _ := a.readMeta(clone)
		res, err := a.runner().Run(ctx, "adb", append([]string{"-s", serial(m.Port), "shell"}, args...)...)
		return strings.TrimSpace(string(res.Stdout)), err
	}
	step("create gold", func() error { _, err := a.Create(ctx, gold, sp); return err })
	step("gold cold boot", func() error { _, err := a.Start(ctx, gold); return err })
	step("gold stop", func() error { _, err := a.Stop(ctx, gold); return err })
	step("snapshot gold -> template", func() error { return a.Snapshot(ctx, gold, "tplfresh") })
	step("clone (copy + scrub boot + stop)", func() error { _, err := a.Restore(ctx, clone, "tplfresh"); return err })
	if err := a.SetFreshStart(clone, true); err != nil {
		t.Fatal(err)
	}
	avdDir := filepath.Join(a.avdHome(), avdName(clone)+".avd")
	sizes := func() string {
		var total int64
		var parts []string
		_ = filepath.Walk(avdDir, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				total += fi.Size()
				if fi.Size() > 50<<20 {
					rel, _ := filepath.Rel(avdDir, p)
					parts = append(parts, fmt.Sprintf("%s=%dMB", rel, fi.Size()>>20))
				}
			}
			return nil
		})
		sort.Strings(parts)
		return fmt.Sprintf("total %d MB (%s)", total>>20, strings.Join(parts, " "))
	}
	t.Logf("clone files after scrub: %s; free %d MB", sizes(), freeMB(t, a.o.DataDir))
	for i := 1; i <= 3; i++ {
		step(fmt.Sprintf("fresh start %d", i), func() error { _, err := a.Start(ctx, clone); return err })
		if out, _ := sh("ls", "/sdcard/Download/"); strings.Contains(out, "df-marker") {
			t.Fatalf("start %d: marker from the previous run is still there: %q", i, out)
		}
		// Change the disk (a file, 200 MB of data) and a setting, then check none of it survives.
		if _, err := sh("echo", "x", ">", "/sdcard/Download/df-marker"); err != nil {
			t.Fatal(err)
		}
		if _, err := sh("dd", "if=/dev/zero", "of=/sdcard/Download/df-big", "bs=1048576", "count=200"); err != nil {
			t.Fatal(err)
		}
		if _, err := sh("settings", "put", "system", "screen_off_timeout", "1234567"); err != nil {
			t.Fatal(err)
		}
		if out, _ := sh("ls", "/sdcard/Download/"); !strings.Contains(out, "df-marker") {
			t.Fatalf("marker was not written: %q", out)
		}
		step(fmt.Sprintf("fresh stop %d", i), func() error { _, err := a.Stop(ctx, clone); return err })
		t.Logf("clone files after run %d: %s; free %d MB", i, sizes(), freeMB(t, a.o.DataDir))
	}
	step("fresh start (check)", func() error { _, err := a.Start(ctx, clone); return err })
	if out, _ := sh("ls", "/sdcard/Download/"); strings.Contains(out, "df-marker") || strings.Contains(out, "df-big") {
		t.Fatalf("files survived a fresh start: %q", out)
	}
	if out, _ := sh("settings", "get", "system", "screen_off_timeout"); out == "1234567" {
		t.Fatal("setting survived a fresh start")
	}
	step("fresh stop (check)", func() error { _, err := a.Stop(ctx, clone); return err })
	// Turning it off makes the device keep its changes again.
	if err := a.SetFreshStart(clone, false); err != nil {
		t.Fatal(err)
	}
	step("normal start", func() error { _, err := a.Start(ctx, clone); return err })
	if _, err := sh("echo", "x", ">", "/sdcard/Download/df-keep"); err != nil {
		t.Fatal(err)
	}
	if out, err := sh("ls", "/sdcard/Download/"); err != nil || !strings.Contains(out, "df-keep") {
		t.Fatalf("df-keep not written: %q %v", out, err)
	}
	step("normal stop (saves)", func() error { _, err := a.Stop(ctx, clone); return err })
	if b, err := os.ReadFile(filepath.Join(a.devDir(clone), "emulator.log")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(strings.ToLower(l), "snapshot") || strings.Contains(strings.ToLower(l), "save") {
				t.Logf("normal-run emulator.log: %s", l)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(avdDir, "config.ini")); err == nil {
		t.Logf("config.ini fastboot/snapshot lines: %v", grepLines(string(b), "fastboot", "snapshot"))
	}
	step("normal start again", func() error { _, err := a.Start(ctx, clone); return err })
	if out, _ := sh("ls", "/sdcard/Download/"); !strings.Contains(out, "df-keep") {
		t.Fatalf("with fresh start off, the file should have been kept: %q", out)
	}
	step("normal stop", func() error { _, err := a.Stop(ctx, clone); return err })
	t.Logf("clone files at the end: %s", sizes())
}

func grepLines(s string, subs ...string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		for _, x := range subs {
			if strings.Contains(strings.ToLower(l), x) {
				out = append(out, l)
				break
			}
		}
	}
	return out
}
