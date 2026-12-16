package mock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
)

var spec = adapters.Spec{CPUCores: 2, RAMMB: 2048, DiskGB: 8, Width: 720, Height: 1280, DPI: 320, ABI: "x86_64", AndroidVersion: "14"}

func synthSHA() string { h := sha256.Sum256(SyntheticAPK); return hex.EncodeToString(h[:]) }

func find(t *testing.T, a *Adapter, id, rid string) adapters.UINode {
	t.Helper()
	tree, err := a.UITree(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range tree.Flatten() {
		if n.ResourceID == rid {
			return n
		}
	}
	t.Fatalf("node %s not found", rid)
	return adapters.UINode{}
}

func tapNode(t *testing.T, a *Adapter, id, rid string) {
	x, y := find(t, a, id, rid).Center()
	if err := a.Input(context.Background(), id, adapters.InputEvent{Type: "tap", X: x, Y: y}); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleAndSyntheticApp(t *testing.T) {
	ctx := context.Background()
	a := New(Options{})
	if _, err := a.Create(ctx, "d1", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(ctx, "d1", spec); err != nil {
		t.Fatal("create must be idempotent", err)
	}
	if err := a.LaunchApp(ctx, "d1", SyntheticPackage); err == nil {
		t.Fatal("launch on stopped device must fail")
	}
	if o, err := a.Start(ctx, "d1"); err != nil || o.State != adapters.StateRunning {
		t.Fatal(o, err)
	}
	if err := a.LaunchApp(ctx, "d1", SyntheticPackage); !errors.Is(err, adapters.ErrNotFound) {
		t.Fatalf("launch of uninstalled app should be not_found, got %v", err)
	}
	if err := a.InstallApp(ctx, "d1", adapters.AppRef{PackageName: SyntheticPackage, SHA256: synthSHA()}); err != nil {
		t.Fatal(err)
	}
	if err := a.LaunchApp(ctx, "d1", SyntheticPackage); err != nil {
		t.Fatal(err)
	}
	rid := func(s string) string { return SyntheticPackage + ":id/" + s }
	tapNode(t, a, "d1", rid("login"))
	if n := find(t, a, "d1", rid("error")); n.Text != "Invalid credentials" {
		t.Fatal(n.Text)
	}
	tapNode(t, a, "d1", rid("username"))
	_ = a.Input(ctx, "d1", adapters.InputEvent{Type: "text", Text: "alice"})
	tapNode(t, a, "d1", rid("password"))
	_ = a.Input(ctx, "d1", adapters.InputEvent{Type: "text", Text: "s3cret!"})
	if n := find(t, a, "d1", rid("password")); n.Text != "*******" || !n.Password {
		t.Fatalf("password must be masked: %+v", n)
	}
	tapNode(t, a, "d1", rid("login"))
	if n := find(t, a, "d1", rid("welcome")); n.Text != "Welcome, alice" {
		t.Fatal(n.Text)
	}
	tapNode(t, a, "d1", rid("add"))
	tapNode(t, a, "d1", rid("add"))
	if n := find(t, a, "d1", rid("counter")); n.Text != "Items: 2" {
		t.Fatal(n.Text)
	}
	f, err := a.Screenshot(ctx, "d1")
	if err != nil || f.ContentType != "image/jpeg" || len(f.Data) < 1000 || f.Width != 720 {
		t.Fatalf("bad frame %v %d", err, len(f.Data))
	}
	if _, err := a.Stop(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "d1"); err != nil {
		t.Fatal("delete must be idempotent")
	}
	if _, err := a.Inspect(ctx, "d1"); !errors.Is(err, adapters.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRejectsUnsupportedSpecAndBadInput(t *testing.T) {
	a := New(Options{})
	bad := spec
	bad.ABI = "mips"
	bad.RAMMB = 999999
	_, err := a.Create(context.Background(), "x", bad)
	if !errors.Is(err, adapters.ErrInvalid) {
		t.Fatalf("expected invalid, got %v", err)
	}
	if _, err := a.Create(context.Background(), "../etc", spec); !errors.Is(err, adapters.ErrInvalid) {
		t.Fatal("path-like id must be rejected")
	}
	if err := (adapters.InputEvent{Type: "key", Key: "power"}).Validate(); err == nil {
		t.Fatal("power key must not be allowed")
	}
}

func TestFailureInjectionAndTimeout(t *testing.T) {
	a := New(Options{BootDelay: 50 * time.Millisecond})
	s := spec
	s.Labels = map[string]string{"mock.fail_start": "once"}
	ctx := context.Background()
	_, _ = a.Create(ctx, "f1", s)
	if _, err := a.Start(ctx, "f1"); err == nil {
		t.Fatal("expected injected failure")
	}
	if o, err := a.Start(ctx, "f1"); err != nil || o.State != adapters.StateRunning {
		t.Fatal("second start should succeed", err)
	}
	_, _ = a.Create(ctx, "f2", spec)
	tctx, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
	defer cancel()
	if _, err := a.Start(tctx, "f2"); adapters.CodeOf(err) != adapters.CodeTimeout {
		t.Fatalf("expected timeout, got %v", err)
	}
}

func TestSnapshotRestoreDropsSessionsAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "mock.json")
	a := New(Options{StatePath: path})
	_, _ = a.Create(ctx, "t1", spec)
	_, _ = a.Start(ctx, "t1")
	_ = a.InstallApp(ctx, "t1", adapters.AppRef{PackageName: SyntheticPackage, SHA256: synthSHA()})
	_ = a.LaunchApp(ctx, "t1", SyntheticPackage)
	if err := a.Snapshot(ctx, "t1", "s1"); err == nil {
		t.Fatal("snapshot of running device must be refused")
	}
	_, _ = a.Stop(ctx, "t1")
	if err := a.Snapshot(ctx, "t1", "s1"); err != nil {
		t.Fatal(err)
	}
	b := New(Options{StatePath: path}) // simulate worker restart
	if _, err := b.Inspect(ctx, "t1"); err != nil {
		t.Fatal("state not persisted", err)
	}
	o, err := b.Restore(ctx, "c1", "s1")
	if err != nil || o.State != adapters.StateStopped {
		t.Fatal(err)
	}
	_, _ = b.Start(ctx, "c1")
	if err := b.LaunchApp(ctx, "c1", SyntheticPackage); err != nil {
		t.Fatal("installed apps should be cloned", err)
	}
	if n := find(t, b, "c1", SyntheticPackage+":id/login"); n.Text != "Sign in" {
		t.Fatal("restored clone must start signed out")
	}
}

func TestConditionsRecordedUntilStop(t *testing.T) {
	ctx := context.Background()
	a := New(Options{})
	if _, err := a.Create(ctx, "d1", spec); err != nil {
		t.Fatal(err)
	}
	if err := a.SetConditions(ctx, "d1", adapters.Conditions{Network: "edge"}); adapters.CodeOf(err) != adapters.CodeConflict {
		t.Fatalf("a stopped device takes no conditions: %v", err)
	}
	if _, err := a.Start(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetConditions(ctx, "d1", adapters.Conditions{Network: "edge"}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetConditions(ctx, "d1", adapters.Conditions{Battery: &adapters.BatteryCondition{Level: 9}}); err != nil {
		t.Fatal(err)
	}
	if c := a.ConditionsOf("d1"); c.Network != "edge" || c.Battery == nil || c.Battery.Level != 9 {
		t.Fatalf("conditions: %+v", c)
	}
	if err := a.SetConditions(ctx, "d1", adapters.Conditions{Network: "6g"}); adapters.CodeOf(err) != adapters.CodeInvalid {
		t.Fatalf("bad network: %v", err)
	}
	if _, err := a.Stop(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if c := a.ConditionsOf("d1"); len(c.Dimensions()) != 0 {
		t.Fatalf("stop must clear conditions: %+v", c)
	}
}
