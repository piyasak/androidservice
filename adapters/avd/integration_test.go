package avd

// Integration test against a REAL Android SDK and emulator. Opt-in: AVD_INTEGRATION=1 (needs an Apple
// Silicon Mac or a KVM host with the SDK, an installed system image and accepted licences). AVD_BOOT_RUNS
// sets how many snapshot starts are timed (default 3; the ADR 0006 G2 measurement uses 20).

import (
	"context"
	"os"
	"sort"
	"strconv"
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
	a := New(Options{DataDir: t.TempDir()})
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
	defer func() { _ = a.Delete(context.Background(), id) }()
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
