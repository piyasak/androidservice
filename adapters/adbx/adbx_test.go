package adbx

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters/execx"
)

func TestEncodeText(t *testing.T) {
	if s, err := EncodeText("demo user@x.com"); err != nil || s != "demo%suser@x.com" {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"a;b", "$(id)", "a`b`", "a|b", "a&b", "a\"b", "a'b", "a>b", "a\\b"} {
		if _, err := EncodeText(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestConnectRefusesNonLoopback(t *testing.T) {
	r := &execx.Runner{Paths: map[string]string{"adb": "/bin/true"}}
	for _, ep := range []string{"0.0.0.0:5555", "10.0.0.5:5555", "example.com:5555"} {
		if err := Connect(context.Background(), r, ep); err == nil {
			t.Errorf("%s must be refused", ep)
		}
	}
}

func TestParseHierarchy(t *testing.T) {
	x := `junk<?xml version='1.0'?><hierarchy><node text="Pay now" resource-id="a:id/pay" clickable="true" password="false" bounds="[0,10][100,60]"><node text="" password="true" bounds="[1,2][3,4]"/></node></hierarchy>trailer`
	n, err := ParseHierarchy([]byte(x))
	if err != nil {
		t.Fatal(err)
	}
	f := n.Flatten()
	if len(f) != 3 || f[1].Text != "Pay now" || f[1].Bounds != [4]int{0, 10, 100, 60} || !f[2].Password {
		t.Fatalf("%+v", f)
	}
}

// TestUITreeRetriesWithoutHierarchy: uiautomator sometimes answers with an error right after boot.
func TestUITreeRetriesWithoutHierarchy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake")
	}
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	script := "#!/bin/sh\nn=$(cat " + count + " 2>/dev/null || echo 0); n=$((n+1)); echo $n > " + count + "\n" +
		"if [ $n -lt 3 ]; then echo 'ERROR: could not get idle state.'; else echo '<?xml version=\"1.0\"?><hierarchy><node class=\"a\" bounds=\"[0,0][1,1]\"/></hierarchy>'; fi\n"
	p := filepath.Join(dir, "adb")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	d := &ADB{R: &execx.Runner{Paths: map[string]string{"adb": p}, Timeout: 10 * time.Second}, Serial: "emulator-5580"}
	n, err := d.UITree(context.Background())
	if err != nil || len(n.Children) != 1 {
		t.Fatalf("third attempt should succeed: %+v %v", n, err)
	}
	_ = os.Remove(count)
	_ = os.WriteFile(count, []byte("-10"), 0o644) // never reaches a hierarchy within three attempts
	if _, err := d.UITree(context.Background()); err == nil || !strings.Contains(err.Error(), "could not get idle state") {
		t.Fatalf("error should carry uiautomator's message: %v", err)
	}
}

func TestScreenBehaviourCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	p := filepath.Join(dir, "adb")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho \"$@\" >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := &ADB{R: &execx.Runner{Paths: map[string]string{"adb": p}, Timeout: 10 * time.Second}, Serial: "emulator-5580"}
	ctx := context.Background()
	run := func(f func() error) string {
		_ = os.WriteFile(log, nil, 0o644)
		if err := f(); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(log)
		return string(b)
	}
	// A notch is the centred "tall" overlay (the "corner" overlay is a corner cutout).
	if got := run(func() error { return d.SetCutout(ctx, "notch") }); !strings.Contains(got, "cutout.emulation.tall") {
		t.Fatalf("notch: %s", got)
	}
	if got := run(func() error { return d.SetCutout(ctx, "corner") }); !strings.Contains(got, "cutout.emulation.corner") {
		t.Fatalf("corner: %s", got)
	}
	if got := run(func() error { return d.SetCutout(ctx, "none") }); strings.Count(got, "overlay disable") != 5 {
		t.Fatalf("none must turn every cutout overlay off: %s", got)
	}
	if got := run(func() error { return d.SetRotation(ctx, "landscape") }); !strings.Contains(got, "user_rotation 1") || !strings.Contains(got, "fixed-to-user-rotation enabled") {
		t.Fatalf("landscape: %s", got)
	}
	if got := run(func() error { return d.SetRotation(ctx, "portrait") }); !strings.Contains(got, "user_rotation 0") || !strings.Contains(got, "fixed-to-user-rotation default") {
		t.Fatalf("portrait: %s", got)
	}
	if err := d.SetCutout(ctx, "tall"); err == nil {
		t.Fatal("unknown cutout kind accepted")
	}
}
