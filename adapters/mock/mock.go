// Package mock is a fully simulated runtime. It performs no virtualization and is always labeled MOCK.
package mock

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/piyasak/androidservice/adapters"
)

type device struct {
	ID         string               `json:"id"`
	State      string               `json:"state"`
	Spec       adapters.Spec        `json:"spec"`
	Installed  map[string]string    `json:"installed"` // package -> sha256
	Apps       map[string]*appState `json:"apps"`
	Foreground string               `json:"foreground"`
	Starts     int                  `json:"starts"`
	// Conditions are the runtime conditions set since the device last started (simulated: only recorded).
	Conditions adapters.Conditions `json:"conditions"`
}

func (d *device) sortedApps() []string {
	out := make([]string, 0, len(d.Installed))
	for k := range d.Installed {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (d *device) clone() *device {
	b, _ := json.Marshal(d)
	var c device
	_ = json.Unmarshal(b, &c)
	return &c
}

// Options configure the simulator.
type Options struct {
	BootDelay  time.Duration // simulated boot latency
	StatePath  string        // optional JSON file so devices survive worker restarts
	CapacityMB int           // simulated schedulable RAM reported to the control plane
	MaxDevices int
}

// Adapter is the mock runtime.
type Adapter struct {
	mu        sync.Mutex
	opts      Options
	devices   map[string]*device
	snapshots map[string]*device
}

// New creates a mock adapter, restoring persisted state when StatePath is set.
func New(opts Options) *Adapter {
	if opts.CapacityMB == 0 {
		opts.CapacityMB = 65536
	}
	if opts.MaxDevices == 0 {
		opts.MaxDevices = 500
	}
	a := &Adapter{opts: opts, devices: map[string]*device{}, snapshots: map[string]*device{}}
	if opts.StatePath != "" {
		if b, err := os.ReadFile(opts.StatePath); err == nil {
			var st struct {
				Devices   map[string]*device `json:"devices"`
				Snapshots map[string]*device `json:"snapshots"`
			}
			if json.Unmarshal(b, &st) == nil {
				if st.Devices != nil {
					a.devices = st.Devices
				}
				if st.Snapshots != nil {
					a.snapshots = st.Snapshots
				}
			}
		}
	}
	return a
}

func (a *Adapter) persist() {
	if a.opts.StatePath == "" {
		return
	}
	b, _ := json.Marshal(map[string]any{"devices": a.devices, "snapshots": a.snapshots})
	tmp := a.opts.StatePath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, a.opts.StatePath)
	}
}

func (a *Adapter) Engine() string { return adapters.EngineMock }

func (a *Adapter) Probe(ctx context.Context) adapters.Capabilities {
	return adapters.Capabilities{
		Engine: adapters.EngineMock, Supported: true, Simulated: true,
		Reasons: []string{"simulated runtime: no Android OS is executed"},
		ABIs:    []string{"x86_64", "arm64-v8a"},
		MaxCPU:  16, MaxRAMMB: 16384, MaxWidth: 2160, MaxHeight: 3840,
		Snapshot: true, StreamJPEG: true, WebRTC: false, UITree: true, ImageMatch: false,
		AndroidVers: []string{"12", "13", "14", "15"},
		// Simulated: the values are recorded and reported, which is what a mock device can offer.
		Honors:     append([]string{adapters.HWCPU, adapters.HWRAM, adapters.HWDisk, adapters.HWDisplay}, adapters.PeripheralDimensions()...),
		Conditions: []string{adapters.CondNetwork, adapters.CondBattery, adapters.CondLocation, adapters.CondOrientation},
	}
}

// CapacityMB is the simulated schedulable memory.
func (a *Adapter) CapacityMB() int { return a.opts.CapacityMB }

func (a *Adapter) get(op, id string) (*device, error) {
	if err := adapters.ValidID(op, id); err != nil {
		return nil, err
	}
	d, ok := a.devices[id]
	if !ok {
		return nil, adapters.Errf(adapters.CodeNotFound, op, "device %s not found", id)
	}
	return d, nil
}

func obs(d *device) adapters.Observed {
	return adapters.Observed{ID: d.ID, State: d.State, Spec: d.Spec, Message: "mock"}
}

func (a *Adapter) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return adapters.Errf(adapters.CodeTimeout, "mock", "deadline exceeded")
	case <-t.C:
		return nil
	}
}

// Create is idempotent: creating an existing device returns its observed state.
func (a *Adapter) Create(ctx context.Context, id string, spec adapters.Spec) (adapters.Observed, error) {
	if errs := spec.Validate(a.Probe(ctx)); len(errs) > 0 {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInvalid, "create", "%v", errs)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := adapters.ValidID("create", id); err != nil {
		return adapters.Observed{}, err
	}
	if d, ok := a.devices[id]; ok {
		return obs(d), nil
	}
	if len(a.devices) >= a.opts.MaxDevices {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "create", "mock device limit %d reached", a.opts.MaxDevices)
	}
	d := &device{ID: id, State: adapters.StateStopped, Spec: spec, Installed: map[string]string{LauncherPackage: ""}, Foreground: LauncherPackage}
	a.devices[id] = d
	a.persist()
	return obs(d), nil
}

func (a *Adapter) Start(ctx context.Context, id string) (adapters.Observed, error) {
	a.mu.Lock()
	d, err := a.get("start", id)
	if err != nil {
		a.mu.Unlock()
		return adapters.Observed{}, err
	}
	if d.State == adapters.StateRunning {
		a.mu.Unlock()
		return obs(d), nil
	}
	fail := d.Spec.Labels["mock.fail_start"]
	d.State = adapters.StateStarting
	a.mu.Unlock()
	if err := a.sleep(ctx, a.opts.BootDelay); err != nil {
		return adapters.Observed{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d.Starts++
	if fail == "always" || (fail == "once" && d.Starts == 1) {
		d.State = adapters.StateError
		a.persist()
		return obs(d), adapters.Errf(adapters.CodeUnavailable, "start", "injected boot failure (mock.fail_start=%s)", fail)
	}
	d.State = adapters.StateRunning
	d.Foreground = LauncherPackage
	a.persist()
	return obs(d), nil
}

func (a *Adapter) Stop(ctx context.Context, id string) (adapters.Observed, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.get("stop", id)
	if err != nil {
		return adapters.Observed{}, err
	}
	d.State = adapters.StateStopped
	d.Foreground = LauncherPackage
	d.Conditions = adapters.Conditions{}
	a.persist()
	return obs(d), nil
}

// SetConditions records a change to a running device's conditions.
func (a *Adapter) SetConditions(ctx context.Context, id string, c adapters.Conditions) error {
	if errs := c.Validate(); len(errs) > 0 {
		return adapters.Errf(adapters.CodeInvalid, "conditions", "%s", strings.Join(errs, "; "))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.running("conditions", id)
	if err != nil {
		return err
	}
	d.Conditions = d.Conditions.Merge(c)
	a.persist()
	return nil
}

// ConditionsOf returns the conditions recorded for a device (tests and the simulated UI).
func (a *Adapter) ConditionsOf(id string) adapters.Conditions {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d := a.devices[id]; d != nil {
		return d.Conditions
	}
	return adapters.Conditions{}
}

// Delete is idempotent: deleting a missing device succeeds.
func (a *Adapter) Delete(ctx context.Context, id string) error {
	if err := adapters.ValidID("delete", id); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.devices, id)
	a.persist()
	return nil
}

func (a *Adapter) Inspect(ctx context.Context, id string) (adapters.Observed, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.get("inspect", id)
	if err != nil {
		return adapters.Observed{}, err
	}
	return obs(d), nil
}

func (a *Adapter) List(ctx context.Context) ([]adapters.Observed, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]adapters.Observed, 0, len(a.devices))
	for _, d := range a.devices {
		out = append(out, obs(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (a *Adapter) running(op, id string) (*device, error) {
	d, err := a.get(op, id)
	if err != nil {
		return nil, err
	}
	if d.State != adapters.StateRunning {
		return nil, adapters.Errf(adapters.CodeConflict, op, "device is %s, not running", d.State)
	}
	return d, nil
}

func (a *Adapter) InstallApp(ctx context.Context, id string, app adapters.AppRef) error {
	if err := adapters.ValidPackage("install", app.PackageName); err != nil {
		return err
	}
	if err := adapters.ValidSHA256("install", app.SHA256); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.running("install", id)
	if err != nil {
		return err
	}
	d.Installed[app.PackageName] = app.SHA256
	a.persist()
	return nil
}

func (a *Adapter) LaunchApp(ctx context.Context, id, pkg string) error {
	if err := adapters.ValidPackage("launch", pkg); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.running("launch", id)
	if err != nil {
		return err
	}
	if _, ok := d.Installed[pkg]; !ok {
		return adapters.Errf(adapters.CodeNotFound, "launch", "package %s not installed", pkg)
	}
	d.Foreground = pkg
	d.ensureApp(pkg)
	return nil
}

func (a *Adapter) StopApp(ctx context.Context, id, pkg string) error {
	if err := adapters.ValidPackage("stop_app", pkg); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.running("stop_app", id)
	if err != nil {
		return err
	}
	delete(d.Apps, pkg)
	if d.Foreground == pkg {
		d.Foreground = LauncherPackage
	}
	return nil
}

func toLogical(d *device, x, y int) (int, int) {
	w, h := d.Spec.Width, d.Spec.Height
	if w <= 0 || h <= 0 {
		return x, y
	}
	return x * logicalW / w, y * logicalH / h
}

func (a *Adapter) Input(ctx context.Context, id string, ev adapters.InputEvent) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.running("input", id)
	if err != nil {
		return err
	}
	switch ev.Type {
	case "tap":
		lx, ly := toLogical(d, ev.X, ev.Y)
		d.tap(lx, ly)
	case "swipe":
		// The synthetic app has no scrollable content; swipes are accepted and ignored.
	case "text":
		d.typeText(ev.Text)
	case "key":
		d.key(ev.Key)
	}
	return nil
}

func scaleTree(n adapters.UINode, w, h int) adapters.UINode {
	if w <= 0 || h <= 0 {
		return n
	}
	n.Bounds = [4]int{n.Bounds[0] * w / logicalW, n.Bounds[1] * h / logicalH, n.Bounds[2] * w / logicalW, n.Bounds[3] * h / logicalH}
	for i := range n.Children {
		n.Children[i] = scaleTree(n.Children[i], w, h)
	}
	return n
}

func (a *Adapter) UITree(ctx context.Context, id string) (adapters.UINode, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.running("ui_tree", id)
	if err != nil {
		return adapters.UINode{}, err
	}
	return scaleTree(d.tree(), d.Spec.Width, d.Spec.Height), nil
}

func (a *Adapter) Screenshot(ctx context.Context, id string) (adapters.Frame, error) {
	a.mu.Lock()
	d, err := a.running("screenshot", id)
	if err != nil {
		a.mu.Unlock()
		return adapters.Frame{}, err
	}
	tree := d.tree()
	dark := false
	if st := d.Apps[SyntheticPackage]; st != nil && d.Foreground == SyntheticPackage {
		dark = st.Dark
	}
	w, h := d.Spec.Width, d.Spec.Height
	a.mu.Unlock()
	data, err := render(tree, dark)
	if err != nil {
		return adapters.Frame{}, adapters.Errf(adapters.CodeInternal, "screenshot", "render: %v", err)
	}
	return adapters.Frame{ContentType: "image/jpeg", Data: data, Width: w, Height: h}, nil
}

func (a *Adapter) Stream(ctx context.Context, id string, fps int, out chan<- adapters.Frame) error {
	return adapters.PollStream(ctx, a, id, fps, out)
}

func (a *Adapter) Snapshot(ctx context.Context, id, snapshotID string) error {
	if err := adapters.ValidID("snapshot", snapshotID); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := a.get("snapshot", id)
	if err != nil {
		return err
	}
	if d.State == adapters.StateRunning {
		return adapters.Errf(adapters.CodeConflict, "snapshot", "stop the device before taking a snapshot")
	}
	a.snapshots[snapshotID] = d.clone()
	a.persist()
	return nil
}

// Restore replaces (or creates) device id from the snapshot. App sessions are cleared so no
// signed-in state is copied (PRD F11: no copied credentials).
func (a *Adapter) Restore(ctx context.Context, id, snapshotID string) (adapters.Observed, error) {
	if err := adapters.ValidID("restore", id); err != nil {
		return adapters.Observed{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.snapshots[snapshotID]
	if !ok {
		return adapters.Observed{}, adapters.Errf(adapters.CodeNotFound, "restore", "snapshot %s not found", snapshotID)
	}
	c := s.clone()
	c.ID, c.State, c.Foreground, c.Apps, c.Starts = id, adapters.StateStopped, LauncherPackage, nil, 0
	if old, ok := a.devices[id]; ok && old.Spec.Width > 0 {
		c.Spec = old.Spec
	}
	a.devices[id] = c
	a.persist()
	return obs(c), nil
}

var _ adapters.Runtime = (*Adapter)(nil)

// SetFreshStart records "fresh on every start" for a device. The mock only records it (it shows up in the
// device's spec); it does not simulate the discard.
func (a *Adapter) SetFreshStart(id string, on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, ok := a.devices[id]
	if !ok {
		return adapters.Errf(adapters.CodeNotFound, "fresh_start", "device %s not found", id)
	}
	d.Spec.FreshStart = on
	a.persist()
	return nil
}
