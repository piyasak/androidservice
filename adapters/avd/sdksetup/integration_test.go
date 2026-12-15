package sdksetup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestRealRepository plans an install against Google's SDK repository (network). Opt-in: SDKSETUP_REAL=1.
//
// With SDKSETUP_INSTALL_TO=<empty folder> it also downloads and installs into that folder. That needs licence
// acceptance, which this test never gives on anyone's behalf: it proceeds only for licences the owner already
// accepted with sdkmanager in their own SDK (a file named after the licence in $ANDROID_SDK_ROOT/licenses),
// and records that reason in the acceptance it passes.
func TestRealRepository(t *testing.T) {
	if os.Getenv("SDKSETUP_REAL") != "1" {
		t.Skip("set SDKSETUP_REAL=1 to read Google's SDK repository")
	}
	dst := os.Getenv("SDKSETUP_INSTALL_TO")
	if dst == "" {
		dst = t.TempDir()
	}
	// SDKSETUP_GOOS/SDKSETUP_GOARCH plan for another host (planning only, e.g. windows/amd64 from a Mac).
	o := Options{SDKRoot: dst, GOOS: os.Getenv("SDKSETUP_GOOS"), GOARCH: os.Getenv("SDKSETUP_GOARCH")}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	p, err := FetchPlan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	for _, pk := range p.Packages {
		t.Logf("package %s %s (%s) %d bytes, licence %s", pk.Path, pk.Revision, pk.Display, pk.Size, pk.License)
	}
	for _, l := range p.Licenses {
		t.Logf("licence %s: %d chars", l.ID, len(l.Text))
	}
	t.Logf("total download %.2f GB", float64(p.Bytes)/1e9)
	if out := os.Getenv("SDKSETUP_MANIFEST_OUT"); out != "" {
		for i, pk := range p.Packages {
			_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("%d.xml", i)), pk.Manifest, 0o600)
		}
	}
	if len(p.Packages) != 3 {
		t.Fatalf("want 3 packages for an empty SDK, got %d", len(p.Packages))
	}
	if os.Getenv("SDKSETUP_INSTALL_TO") == "" {
		return
	}
	owner := os.Getenv("ANDROID_SDK_ROOT")
	var acc []Acceptance
	for _, l := range p.Licenses {
		if _, err := os.Stat(filepath.Join(owner, "licenses", l.ID)); err != nil {
			t.Skipf("licence %s was not accepted by the owner in %s; accept it in the app instead", l.ID, owner)
		}
		acc = append(acc, Acceptance{ID: l.ID, SHA256: l.SHA256, AcceptedAt: time.Now()})
	}
	t0 := time.Now()
	lastPhase := ""
	if err := Install(ctx, o, p, acc, func(pr Progress) {
		if pr.Phase+pr.Package != lastPhase {
			t.Logf("%6.1fs %s %s (%d/%d MB)", time.Since(t0).Seconds(), pr.Phase, pr.Package, pr.Done>>20, pr.Total>>20)
			lastPhase = pr.Phase + pr.Package
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("installed in %s", time.Since(t0).Round(time.Second))
	if m := Missing(dst, runtime.GOOS, runtime.GOARCH); len(m) != 0 {
		t.Fatalf("still missing %v", m)
	}
}
