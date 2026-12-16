// Package agent is the worker process: enrollment, heartbeats, job claims, adapters and the data-plane link.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/packages/contracts/workflow"
	"github.com/piyasak/androidservice/services/worker/executor"
	"github.com/piyasak/androidservice/services/worker/hostinfo"
)

// Version of the worker.
const Version = "0.5.0"

// Config for the agent.
type Config struct {
	ControlPlane   string
	Name           string
	EnrollToken    string
	CredentialFile string
	DataDir        string
	ReservePct     int
	Concurrency    int
	HeartbeatEvery time.Duration
	Labels         map[string]string
	// HTTPClient overrides the transport to the control plane (the desktop core uses an in-memory one).
	HTTPClient *http.Client
}

// Agent is a running worker.
type Agent struct {
	cfg      Config
	c        *Client
	runtimes map[string]adapters.Runtime
	caps     map[string]adapters.Capabilities
	simCapMB int // simulated capacity when only the mock engine is supported

	mu       sync.Mutex
	draining bool
	runs     map[string]context.CancelFunc // run id -> cancel
	link     *link
	reprobe  chan struct{}
}

// New builds an agent with the given runtimes (engine -> adapter).
func New(cfg Config, runtimes map[string]adapters.Runtime, simulatedCapacityMB int) *Agent {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 8
	}
	if cfg.HeartbeatEvery <= 0 {
		cfg.HeartbeatEvery = 5 * time.Second
	}
	if cfg.ReservePct <= 0 {
		cfg.ReservePct = 20
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = newHTTP()
	}
	return &Agent{cfg: cfg, c: &Client{Base: cfg.ControlPlane, HTTP: hc}, runtimes: runtimes, simCapMB: simulatedCapacityMB,
		caps: map[string]adapters.Capabilities{}, runs: map[string]context.CancelFunc{}, reprobe: make(chan struct{}, 1)}
}

// Reprobe asks the running agent to probe its engines and report them now, instead of at the next
// five-minute probe (for example after the desktop app installed the Android SDK).
func (a *Agent) Reprobe() {
	select {
	case a.reprobe <- struct{}{}:
	default:
	}
}

type credFile struct {
	WorkerID   string    `json:"worker_id"`
	TenantID   string    `json:"tenant_id"`
	Credential string    `json:"credential"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Enroll loads a stored credential or exchanges the enrollment token for one (stored 0600).
func (a *Agent) Enroll(ctx context.Context) error {
	if b, err := os.ReadFile(a.cfg.CredentialFile); err == nil {
		var cf credFile
		if json.Unmarshal(b, &cf) == nil && cf.Credential != "" && time.Now().Before(cf.ExpiresAt) {
			a.c.Credential = cf.Credential
			slog.Info("using stored worker credential", "worker_id", cf.WorkerID)
			return nil
		}
	}
	tok := strings.TrimSpace(a.cfg.EnrollToken)
	if tok == "" {
		return errors.New("no stored credential and no enrollment token (set ENROLL_TOKEN or ENROLL_TOKEN_FILE)")
	}
	host, _ := os.Hostname()
	var resp contracts.EnrollResponse
	err := a.c.post(ctx, "/api/v1/worker/enroll", contracts.EnrollRequest{Token: tok, Name: a.cfg.Name, Hostname: host, OS: runtime.GOOS,
		Arch: runtime.GOARCH, Version: Version, Labels: a.cfg.Labels}, &resp)
	if err != nil {
		return fmt.Errorf("enroll: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(a.cfg.CredentialFile), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(credFile{WorkerID: resp.WorkerID, TenantID: resp.TenantID, Credential: resp.Credential, ExpiresAt: resp.ExpiresAt})
	if err := os.WriteFile(a.cfg.CredentialFile, b, 0o600); err != nil {
		return err
	}
	a.c.Credential = resp.Credential
	slog.Info("enrolled worker", "worker_id", resp.WorkerID)
	return nil
}

// Run blocks until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	a.probe(ctx)
	if err := a.heartbeat(ctx); err != nil {
		if errors.Is(err, ErrUnauthorized) {
			return err
		}
		slog.Warn("initial heartbeat failed", "err", err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(a.cfg.HeartbeatEvery)
		defer t.Stop()
		probeT := time.NewTicker(5 * time.Minute)
		defer probeT.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-probeT.C:
				a.probe(ctx)
			case <-a.reprobe:
				a.probe(ctx)
				if err := a.heartbeat(ctx); err != nil {
					slog.Warn("heartbeat after reprobe failed", "err", err)
				}
			case <-t.C:
				if err := a.heartbeat(ctx); err != nil {
					if errors.Is(err, ErrUnauthorized) {
						select {
						case errCh <- err:
						default:
						}
						return
					}
					slog.Warn("heartbeat failed", "err", err)
				}
			}
		}
	}()
	a.link = newLink(a)
	wg.Add(1)
	go func() { defer wg.Done(); a.link.run(ctx) }()
	for i := 0; i < a.cfg.Concurrency; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.claimLoop(ctx) }()
	}
	select {
	case <-ctx.Done():
	case err := <-errCh:
		wg.Wait()
		return err
	}
	wg.Wait()
	return nil
}

func (a *Agent) probe(ctx context.Context) {
	for name, rt := range a.runtimes {
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		c := rt.Probe(pctx)
		cancel()
		a.mu.Lock()
		a.caps[name] = c
		a.mu.Unlock()
		slog.Info("engine probe", "engine", name, "supported", c.Supported, "reasons", c.Reasons)
	}
}

func (a *Agent) heartbeat(ctx context.Context) error {
	req := contracts.HeartbeatRequest{Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH}
	req.Hostname, _ = os.Hostname()
	req.Resources = hostinfo.Measure(a.cfg.DataDir, a.cfg.ReservePct)
	realSupported := false
	a.mu.Lock()
	for name, c := range a.caps {
		req.Capabilities = append(req.Capabilities, c)
		if c.Supported && name != adapters.EngineMock {
			realSupported = true
		}
	}
	a.mu.Unlock()
	if !realSupported && a.simCapMB > 0 {
		// Only the simulator can run here: report simulated capacity, clearly flagged.
		req.Resources.Simulated = true
		req.Resources.SchedulableMemMB = a.simCapMB
	}
	for name, rt := range a.runtimes {
		if c := a.caps[name]; !c.Supported {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		list, err := rt.List(lctx)
		cancel()
		if err != nil {
			continue
		}
		for _, o := range list {
			req.Inventory = append(req.Inventory, contracts.InventoryItem{DeviceID: o.ID, Engine: name, Observed: o})
		}
	}
	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var resp contracts.HeartbeatResponse
	if err := a.c.post(hctx, "/api/v1/worker/heartbeat", req, &resp); err != nil {
		return err
	}
	a.mu.Lock()
	a.draining = resp.Draining
	a.mu.Unlock()
	return nil
}

func (a *Agent) claimLoop(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		var resp struct {
			Operation *contracts.Operation `json:"operation"`
		}
		cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		status, err := a.c.do(cctx, http.MethodPost, "/api/v1/worker/operations/claim?wait=20", struct{}{}, &resp)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("claim failed", "err", err)
			time.Sleep(backoff)
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		if status == http.StatusNoContent || resp.Operation == nil {
			continue
		}
		a.handle(ctx, *resp.Operation)
	}
}

func (a *Agent) runtimeFor(engine string) (adapters.Runtime, error) {
	rt, ok := a.runtimes[engine]
	if !ok {
		return nil, adapters.Unsupported(engine, "dispatch", "engine not enabled on this worker")
	}
	if c := a.caps[engine]; !c.Supported {
		return nil, adapters.Unsupported(engine, "dispatch", strings.Join(c.Reasons, "; "))
	}
	return rt, nil
}

// handle executes one operation and reports completion with its fencing token.
func (a *Agent) handle(ctx context.Context, op contracts.Operation) {
	log := slog.With("operation_id", op.ID, "kind", op.Kind, "device_id", op.DeviceID, "correlation_id", op.CorrelationID)
	timeout := 5 * time.Minute
	if op.Kind == contracts.OpRunExecute {
		timeout = 6 * time.Hour
	}
	octx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res := contracts.CompleteRequest{FencingToken: op.FencingToken, Status: "succeeded"}
	result, observed, err := a.execute(octx, op)
	if err != nil {
		res.Status = "failed"
		res.ErrorCode = string(adapters.CodeOf(err))
		if errors.Is(err, executor.ErrCancelled) {
			res.ErrorCode = "cancelled"
		}
		res.ErrorMessage = err.Error()
		log.Warn("operation failed", "err", err)
	} else {
		log.Info("operation succeeded")
	}
	res.Observed = observed
	if result != nil {
		res.Result, _ = json.Marshal(result)
	}
	// Completion is retried briefly; a stale fencing token (409) means another claim owns it now.
	for i := 0; i < 5; i++ {
		cctx, c2 := context.WithTimeout(context.Background(), 15*time.Second)
		err := a.c.post(cctx, "/api/v1/worker/operations/"+op.ID+"/complete", res, nil)
		c2()
		var ae *APIError
		if err == nil || (errors.As(err, &ae) && ae.Status < 500) {
			if err != nil {
				log.Warn("completion rejected", "err", err)
			}
			return
		}
		time.Sleep(time.Duration(i+1) * time.Second)
	}
}

func (a *Agent) execute(ctx context.Context, op contracts.Operation) (any, *adapters.Observed, error) {
	rt, err := a.runtimeFor(op.Engine)
	if err != nil {
		return nil, nil, err
	}
	dev := op.DeviceID
	obsOf := func(o adapters.Observed, err error) (any, *adapters.Observed, error) {
		if err != nil {
			return nil, nil, err
		}
		return nil, &o, nil
	}
	switch op.Kind {
	case contracts.OpDeviceCreate:
		var p contracts.DevicePayload
		if err := json.Unmarshal(op.Payload, &p); err != nil {
			return nil, nil, adapters.Errf(adapters.CodeInvalid, "create", "bad payload")
		}
		return obsOf(rt.Create(ctx, dev, p.Spec))
	case contracts.OpDeviceStart:
		return obsOf(rt.Start(ctx, dev))
	case contracts.OpDeviceRestart:
		if _, err := rt.Stop(ctx, dev); err != nil && adapters.CodeOf(err) != adapters.CodeNotFound {
			return nil, nil, err
		}
		return obsOf(rt.Start(ctx, dev))
	case contracts.OpDeviceStop:
		return obsOf(rt.Stop(ctx, dev))
	case contracts.OpDeviceDelete:
		return nil, nil, rt.Delete(ctx, dev)
	case contracts.OpSnapshot:
		var p struct {
			SnapshotID string `json:"snapshot_id"`
		}
		_ = json.Unmarshal(op.Payload, &p)
		return nil, nil, rt.Snapshot(ctx, dev, p.SnapshotID)
	case contracts.OpRestore:
		var p contracts.DevicePayload
		_ = json.Unmarshal(op.Payload, &p)
		if fs, ok := rt.(adapters.FreshStarter); !ok && p.Spec.FreshStart {
			return nil, nil, adapters.Errf(adapters.CodeInvalid, "restore", "engine %s cannot start devices fresh", rt.Engine())
		} else if o, err := rt.Restore(ctx, dev, p.SnapshotID); err != nil || !ok {
			return obsOf(o, err)
		} else if err := fs.SetFreshStart(dev, p.Spec.FreshStart); err != nil {
			return nil, nil, err
		} else {
			return obsOf(o, nil)
		}
	case contracts.OpAppInstall:
		var p contracts.AppPayload
		if err := json.Unmarshal(op.Payload, &p); err != nil {
			return nil, nil, adapters.Errf(adapters.CodeInvalid, "install", "bad payload")
		}
		path, err := a.download(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		defer os.Remove(path)
		return nil, nil, rt.InstallApp(ctx, dev, adapters.AppRef{PackageName: p.PackageName, SHA256: p.SHA256, Path: path})
	case contracts.OpAppLaunch, contracts.OpAppStop:
		var p contracts.AppPayload
		_ = json.Unmarshal(op.Payload, &p)
		if op.Kind == contracts.OpAppLaunch {
			return nil, nil, rt.LaunchApp(ctx, dev, p.PackageName)
		}
		return nil, nil, rt.StopApp(ctx, dev, p.PackageName)
	case contracts.OpInspectScreen:
		tree, err := rt.UITree(ctx, dev)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"tree": tree}, nil, nil
	case contracts.OpInput:
		var p contracts.InputPayload
		_ = json.Unmarshal(op.Payload, &p)
		return nil, nil, rt.Input(ctx, dev, p.Event)
	case contracts.OpRunExecute:
		return nil, nil, a.runWorkflow(ctx, rt, op)
	case contracts.OpSetConditions:
		cr, ok := rt.(adapters.Conditioner)
		if !ok {
			return nil, nil, adapters.Unsupported(op.Engine, op.Kind, "this engine cannot change device conditions")
		}
		var p contracts.ConditionsPayload
		if err := json.Unmarshal(op.Payload, &p); err != nil {
			return nil, nil, adapters.Errf(adapters.CodeInvalid, op.Kind, "bad payload: %v", err)
		}
		return nil, nil, cr.SetConditions(ctx, dev, p.Conditions)
	}
	return nil, nil, adapters.Unsupported(op.Engine, op.Kind, "operation kind not supported by this worker version")
}

// download fetches an approved APK from the control plane and verifies its SHA-256 before use.
func (a *Agent) download(ctx context.Context, p contracts.AppPayload) (string, error) {
	if err := adapters.ValidSHA256("install", p.SHA256); err != nil {
		return "", err
	}
	if !strings.HasPrefix(p.DownloadURL, "/api/v1/worker/apps/") {
		return "", adapters.Errf(adapters.CodeInvalid, "install", "downloads only from the control plane are allowed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.c.Base, "/")+p.DownloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Worker "+a.c.Credential)
	resp, err := a.c.HTTP.Do(req)
	if err != nil {
		return "", adapters.Errf(adapters.CodeUnavailable, "install", "download: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", adapters.Errf(adapters.CodeNotFound, "install", "download status %d", resp.StatusCode)
	}
	dir := filepath.Join(a.cfg.DataDir, "apk")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "app-*.apk")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 1<<30))
	f.Close()
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != p.SHA256 {
		os.Remove(f.Name())
		return "", adapters.Errf(adapters.CodeHashMismatch, "install", "sha256 mismatch: approved %s, downloaded %s", p.SHA256, got)
	}
	return f.Name(), nil
}

// runReporter implements executor.Reporter against the worker API, scoped to one claimed operation.
type runReporter struct {
	a  *Agent
	op contracts.Operation
}

func (r *runReporter) Step(ctx context.Context, s contracts.StepReport) (contracts.StepReportResponse, error) {
	s.OperationID, s.FencingToken = r.op.ID, r.op.FencingToken
	var out contracts.StepReportResponse
	var err error
	for i := 0; i < 3; i++ { // step reports are idempotent (unique run_device/seq/attempt)
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = r.a.c.post(cctx, "/api/v1/worker/steps", s, &out)
		cancel()
		var ae *APIError
		if err == nil || (errors.As(err, &ae) && ae.Status < 500) {
			break
		}
		time.Sleep(time.Duration(i+1) * 500 * time.Millisecond)
	}
	return out, err
}

func (r *runReporter) StepStatus(ctx context.Context, id string) (contracts.StepReportResponse, error) {
	var out contracts.StepReportResponse
	_, err := r.a.c.do(ctx, http.MethodGet, "/api/v1/worker/steps/"+id, nil, &out)
	return out, err
}

func (r *runReporter) Secret(ctx context.Context, name string) (string, error) {
	var out struct {
		Value string `json:"value"`
	}
	err := r.a.c.post(ctx, "/api/v1/worker/secrets/resolve", map[string]any{"operation_id": r.op.ID, "fencing_token": r.op.FencingToken, "name": name}, &out)
	return out.Value, err
}

func (r *runReporter) Upload(ctx context.Context, kind, ct string, data []byte) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := r.a.c.upload(ctx, fmt.Sprintf("/api/v1/worker/artifacts?operation_id=%s&fencing_token=%d&kind=%s", r.op.ID, r.op.FencingToken, kind), ct, data, &out)
	return out.ID, err
}

func (r *runReporter) Integration(ctx context.Context, integration, method, path, body string) (map[string]any, error) {
	out := map[string]any{}
	err := r.a.c.post(ctx, "/api/v1/worker/integrations/call", map[string]any{"operation_id": r.op.ID, "fencing_token": r.op.FencingToken,
		"integration": integration, "method": method, "path": path, "body": body}, &out)
	return out, err
}

func (a *Agent) runWorkflow(ctx context.Context, rt adapters.Runtime, op contracts.Operation) error {
	var p contracts.RunPayload
	if err := json.Unmarshal(op.Payload, &p); err != nil {
		return adapters.Errf(adapters.CodeInvalid, "run", "bad payload")
	}
	g, err := workflow.Parse(p.Graph)
	if err != nil {
		return adapters.Errf(adapters.CodeInvalid, "run", "graph: %v", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.mu.Lock()
	a.runs[p.RunID] = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.runs, p.RunID); a.mu.Unlock() }()
	// Keep the operation lease alive; a lost lease (409) or a cancel flag stops execution.
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				var out struct {
					Cancel bool `json:"cancel"`
				}
				ectx, c2 := context.WithTimeout(ctx, 10*time.Second)
				err := a.c.post(ectx, "/api/v1/worker/operations/"+op.ID+"/extend", map[string]any{"fencing_token": op.FencingToken}, &out)
				c2()
				var ae *APIError
				if (errors.As(err, &ae) && ae.Status == 409) || out.Cancel {
					cancel()
					return
				}
			}
		}
	}()
	approved := map[string]bool{}
	for _, pkg := range p.ApprovedApps {
		approved[pkg] = true
	}
	e := &executor.Executor{RT: rt, DeviceID: op.DeviceID, RunDeviceID: p.RunDeviceID, Graph: g, Inputs: p.Inputs, ApprovedApps: approved,
		Rep: &runReporter{a: a, op: op}}
	return e.Run(ctx)
}

func (a *Agent) cancelRun(runID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.runs[runID]; ok {
		c()
	}
}
