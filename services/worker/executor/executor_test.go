package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
)

type fakeRep struct {
	mu        sync.Mutex
	steps     []contracts.StepReport
	cancelAt  int
	decision  string
	uploads   int
	secretReq []string
}

func (f *fakeRep) Step(ctx context.Context, r contracts.StepReport) (contracts.StepReportResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, r)
	return contracts.StepReportResponse{StepID: "s", Cancel: f.cancelAt > 0 && len(f.steps) >= f.cancelAt, Decision: "pending"}, nil
}
func (f *fakeRep) StepStatus(ctx context.Context, id string) (contracts.StepReportResponse, error) {
	return contracts.StepReportResponse{StepID: id, Decision: f.decision}, nil
}
func (f *fakeRep) Secret(ctx context.Context, name string) (string, error) {
	f.secretReq = append(f.secretReq, name)
	return "synthetic-pass", nil
}
func (f *fakeRep) Upload(ctx context.Context, kind, ct string, data []byte) (string, error) {
	f.uploads++
	return "11111111-1111-1111-1111-111111111111", nil
}
func (f *fakeRep) Integration(ctx context.Context, i, m, p, b string) (map[string]any, error) {
	return map[string]any{"status": 200.0}, nil
}

func setup(t *testing.T) (*mock.Adapter, string) {
	t.Helper()
	ctx := context.Background()
	a := mock.New(mock.Options{})
	spec := adapters.Spec{CPUCores: 2, RAMMB: 2048, DiskGB: 8, Width: 720, Height: 1280, DPI: 320, ABI: "x86_64", AndroidVersion: "14"}
	if _, err := a.Create(ctx, "dev1", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Start(ctx, "dev1"); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(mock.SyntheticAPK)
	if err := a.InstallApp(ctx, "dev1", adapters.AppRef{PackageName: mock.SyntheticPackage, SHA256: hex.EncodeToString(h[:])}); err != nil {
		t.Fatal(err)
	}
	return a, "dev1"
}

func newExec(t *testing.T, a adapters.Runtime, graph string, rep Reporter) *Executor {
	g, err := workflow.Parse([]byte(graph))
	if err != nil {
		t.Fatal(err)
	}
	given := map[string]any{}
	if len(g.Inputs) > 0 {
		given["username"] = "qa-bot"
	}
	in, issues := workflow.ResolveInputs(g, given)
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	return &Executor{RT: a, DeviceID: "dev1", RunDeviceID: "rd1", Graph: g, Inputs: in, ApprovedApps: map[string]bool{mock.SyntheticPackage: true},
		Rep: rep, PollInterval: 5 * time.Millisecond}
}

// TestSyntheticDemoEndToEnd runs the seeded demo workflow against the mock synthetic app.
func TestSyntheticDemoEndToEnd(t *testing.T) {
	a, _ := setup(t)
	rep := &fakeRep{}
	e := newExec(t, a, workflow.SyntheticDemo, rep)
	if err := e.Run(context.Background()); err != nil {
		t.Fatalf("run failed: %v (steps=%+v)", err, rep.steps)
	}
	if len(rep.secretReq) != 1 || rep.secretReq[0] != "synthetic-app-password" {
		t.Fatal("secret must be resolved exactly once by reference", rep.secretReq)
	}
	if rep.uploads != 1 {
		t.Fatal("screenshot must be uploaded")
	}
	adds := 0
	for _, s := range rep.steps {
		if s.Status != "succeeded" {
			t.Fatalf("unexpected step status %+v", s)
		}
		if s.NodeID == "add" {
			adds++
		}
		for _, v := range s.Output {
			if str, ok := v.(string); ok && strings.Contains(str, "synthetic-pass") {
				t.Fatal("secret value leaked into step output")
			}
		}
	}
	if adds != 3 {
		t.Fatalf("bounded loop should run body 3 times, ran %d", adds)
	}
}

func TestAssertionFailureAndNoUnsafeRetry(t *testing.T) {
	a, _ := setup(t)
	g := `{"schema_version":1,"nodes":[{"id":"t","type":"trigger_manual"},
	 {"id":"o","type":"open_app","params":{"package":"com.droidfleet.synthetic"}},
	 {"id":"tap","type":"tap","params":{"selector":{"by":"id","value":"does-not-exist"}},"retry":{"max_attempts":3,"backoff_ms":1,"retry_safe":true}},
	 {"id":"x","type":"report","params":{"message":"never"}}],
	 "edges":[{"from":"t","to":"o"},{"from":"o","to":"tap"},{"from":"tap","to":"x"}]}`
	rep := &fakeRep{}
	err := newExec(t, a, g, rep).Run(context.Background())
	var se *StepError
	if !errors.As(err, &se) || se.NodeID != "tap" {
		t.Fatalf("expected step error at tap, got %v", err)
	}
	attempts := 0
	for _, s := range rep.steps {
		if s.NodeID == "tap" {
			attempts++
		}
	}
	if attempts != 3 {
		t.Fatalf("retry_safe tap should be attempted 3 times, got %d", attempts)
	}
}

func TestCancellationViaReportResponse(t *testing.T) {
	a, _ := setup(t)
	rep := &fakeRep{cancelAt: 3}
	err := newExec(t, a, workflow.SyntheticDemo, rep).Run(context.Background())
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if len(rep.steps) > 3 {
		t.Fatalf("executor continued after cancel: %d steps", len(rep.steps))
	}
}

func TestContextCancellation(t *testing.T) {
	a, _ := setup(t)
	g := `{"schema_version":1,"nodes":[{"id":"t","type":"trigger_manual"},{"id":"d","type":"delay","params":{"ms":60000}}],"edges":[{"from":"t","to":"d"}]}`
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := newExec(t, a, g, &fakeRep{}).Run(ctx); !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected cancel, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("cancellation not prompt")
	}
}

func TestHumanApprovalAndConditionBranches(t *testing.T) {
	a, _ := setup(t)
	g := `{"schema_version":1,"nodes":[{"id":"t","type":"trigger_manual"},
	 {"id":"o","type":"open_app","params":{"package":"com.droidfleet.synthetic"}},
	 {"id":"c","type":"condition","params":{"selector":{"by":"id","value":"com.droidfleet.synthetic:id/login"}}},
	 {"id":"ok","type":"human_approval","params":{"message":"proceed?"}},
	 {"id":"no","type":"report","params":{"message":"not on login"}},
	 {"id":"after","type":"report","params":{"message":"approved"}}],
	 "edges":[{"from":"t","to":"o"},{"from":"o","to":"c"},{"from":"c","to":"ok","label":"true"},{"from":"c","to":"no","label":"false"},{"from":"ok","to":"after","label":"approved"}]}`
	rep := &fakeRep{decision: "approved"}
	if err := newExec(t, a, g, rep).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var visited []string
	for _, s := range rep.steps {
		visited = append(visited, s.NodeID+":"+s.Status)
	}
	got := strings.Join(visited, ",")
	if !strings.Contains(got, "ok:waiting_approval") || !strings.Contains(got, "after:succeeded") || strings.Contains(got, "no:") {
		t.Fatalf("unexpected path %s", got)
	}
	rep2 := &fakeRep{decision: "rejected"}
	if err := newExec(t, a, g, rep2).Run(context.Background()); err == nil {
		t.Fatal("rejection without a rejected edge must fail the run")
	}
}

func TestUnapprovedAppBlocked(t *testing.T) {
	a, _ := setup(t)
	e := newExec(t, a, workflow.SyntheticDemo, &fakeRep{})
	e.ApprovedApps = map[string]bool{}
	if err := e.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "not an approved app") {
		t.Fatalf("expected approval error, got %v", err)
	}
}

func TestConditionStepsReachTheAdapter(t *testing.T) {
	a, _ := setup(t)
	g := `{"schema_version":1,"nodes":[{"id":"t","type":"trigger_manual"},
		{"id":"n","type":"set_network","params":{"profile":"edge"}},
		{"id":"b","type":"set_battery","params":{"level":7,"charging":true}},
		{"id":"l","type":"set_location","params":{"lat":13.7563,"lon":100.5018}},
		{"id":"r","type":"rotate","params":{"orientation":"landscape"}}],
		"edges":[{"from":"t","to":"n"},{"from":"n","to":"b"},{"from":"b","to":"l"},{"from":"l","to":"r"}]}`
	if err := newExec(t, a, g, &fakeRep{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := a.ConditionsOf("dev1")
	if c.Network != "edge" || c.Battery == nil || c.Battery.Level != 7 || !c.Battery.Charging || c.Location == nil || c.Location.Lon != 100.5018 || c.Orientation != "landscape" {
		t.Fatalf("conditions: %+v", c)
	}
}
