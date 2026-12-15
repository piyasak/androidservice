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
