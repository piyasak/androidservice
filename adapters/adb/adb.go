// Package adb manages explicitly authorized physical devices over ADB. Only serials listed in
// ADB_ALLOWED_SERIALS can be bound; devices cannot be powered on/off or created remotely.
package adb

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/adbx"
	"github.com/piyasak/androidservice/adapters/execx"
)

// Options configure the adapter.
type Options struct {
	AllowedSerials []string
	Runner         *execx.Runner
	StatePath      string
}

// Adapter binds device ids to authorized serials.
type Adapter struct {
	o     Options
	mu    sync.Mutex
	binds map[string]string // device id -> serial
	allow map[string]bool
}

// New creates the adapter.
func New(o Options) *Adapter {
	if o.Runner == nil {
		o.Runner = execx.NewRunner([]string{"adb"}, nil)
	}
	a := &Adapter{o: o, binds: map[string]string{}, allow: map[string]bool{}}
	for _, s := range o.AllowedSerials {
		if adbx.ValidSerial(s) {
			a.allow[s] = true
		}
	}
	if o.StatePath != "" {
		if b, err := os.ReadFile(o.StatePath); err == nil {
			_ = json.Unmarshal(b, &a.binds)
		}
	}
	return a
}

func (a *Adapter) persist() {
	if a.o.StatePath == "" {
		return
	}
	b, _ := json.Marshal(a.binds)
	_ = os.MkdirAll(filepath.Dir(a.o.StatePath), 0o700)
	_ = os.WriteFile(a.o.StatePath, b, 0o600)
}

func (a *Adapter) Engine() string { return adapters.EngineADB }

func (a *Adapter) Probe(ctx context.Context) adapters.Capabilities {
	c := adapters.Capabilities{Engine: adapters.EngineADB, ABIs: []string{"arm64-v8a", "x86_64"}, StreamJPEG: true, UITree: true, MaxWidth: 7680, MaxHeight: 7680}
	var reasons []string
	if !a.o.Runner.Has("adb") {
		reasons = append(reasons, "adb not found in PATH")
	}
	if len(a.allow) == 0 {
		reasons = append(reasons, "no authorized serials configured (ADB_ALLOWED_SERIALS)")
	}
	c.Supported = len(reasons) == 0
	if c.Supported {
		reasons = []string{"physical devices: start/stop/snapshot are not available remotely"}
	}
	c.Reasons = reasons
	return c
}

func (a *Adapter) dev(op, id string) (*adbx.ADB, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.binds[id]
	if !ok {
		return nil, adapters.Errf(adapters.CodeNotFound, op, "device not bound")
	}
	return &adbx.ADB{R: a.o.Runner, Serial: s}, nil
}

// Create binds the device id to the serial in spec.Labels["adb.serial"], which must be authorized and attached.
func (a *Adapter) Create(ctx context.Context, id string, spec adapters.Spec) (adapters.Observed, error) {
	if err := adapters.ValidID("create", id); err != nil {
		return adapters.Observed{}, err
	}
	serial := spec.Labels["adb.serial"]
	if !a.allow[serial] {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInvalid, "create", "serial is not in the authorized list")
	}
	devs, err := adbx.Devices(ctx, a.o.Runner)
	if err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "create", "%v", err)
	}
	if devs[serial] != "device" {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "create", "device %s not attached or not authorized (state %q)", serial, devs[serial])
	}
	a.mu.Lock()
	a.binds[id] = serial
	a.persist()
	a.mu.Unlock()
	return adapters.Observed{ID: id, State: adapters.StateRunning, Spec: spec, Message: "physical device"}, nil
}

func (a *Adapter) Inspect(ctx context.Context, id string) (adapters.Observed, error) {
	d, err := a.dev("inspect", id)
	if err != nil {
		return adapters.Observed{}, err
	}
	devs, err := adbx.Devices(ctx, a.o.Runner)
	if err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "inspect", "%v", err)
	}
	st := adapters.StateError
	if devs[d.Serial] == "device" {
		st = adapters.StateRunning
	}
	return adapters.Observed{ID: id, State: st, Message: "physical device"}, nil
}

func (a *Adapter) Start(ctx context.Context, id string) (adapters.Observed, error) {
	o, err := a.Inspect(ctx, id)
	if err == nil && o.State != adapters.StateRunning {
		err = adapters.Errf(adapters.CodeUnavailable, "start", "physical device not connected; reconnect it manually")
	}
	return o, err
}

func (a *Adapter) Stop(ctx context.Context, id string) (adapters.Observed, error) {
	return adapters.Observed{}, adapters.Unsupported(adapters.EngineADB, "stop", "physical devices cannot be powered off remotely")
}

func (a *Adapter) Delete(ctx context.Context, id string) error {
	a.mu.Lock()
	delete(a.binds, id)
	a.persist()
	a.mu.Unlock()
	return nil
}

func (a *Adapter) List(ctx context.Context) ([]adapters.Observed, error) {
	devs, err := adbx.Devices(ctx, a.o.Runner)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []adapters.Observed
	for id, s := range a.binds {
		st := adapters.StateError
		if devs[s] == "device" {
			st = adapters.StateRunning
		}
		out = append(out, adapters.Observed{ID: id, State: st})
	}
	return out, nil
}

func (a *Adapter) InstallApp(ctx context.Context, id string, app adapters.AppRef) error {
	d, err := a.dev("install", id)
	if err != nil {
		return err
	}
	return d.Install(ctx, app.Path)
}
func (a *Adapter) LaunchApp(ctx context.Context, id, pkg string) error {
	d, err := a.dev("launch", id)
	if err != nil {
		return err
	}
	return d.Launch(ctx, pkg)
}
func (a *Adapter) StopApp(ctx context.Context, id, pkg string) error {
	d, err := a.dev("stop_app", id)
	if err != nil {
		return err
	}
	return d.ForceStop(ctx, pkg)
}
func (a *Adapter) Input(ctx context.Context, id string, ev adapters.InputEvent) error {
	d, err := a.dev("input", id)
	if err != nil {
		return err
	}
	return d.Input(ctx, ev)
}
func (a *Adapter) Screenshot(ctx context.Context, id string) (adapters.Frame, error) {
	d, err := a.dev("screenshot", id)
	if err != nil {
		return adapters.Frame{}, err
	}
	return d.Screenshot(ctx)
}
func (a *Adapter) UITree(ctx context.Context, id string) (adapters.UINode, error) {
	d, err := a.dev("ui_tree", id)
	if err != nil {
		return adapters.UINode{}, err
	}
	return d.UITree(ctx)
}
func (a *Adapter) Stream(ctx context.Context, id string, fps int, out chan<- adapters.Frame) error {
	return adapters.PollStream(ctx, a, id, fps, out)
}
func (a *Adapter) Snapshot(ctx context.Context, id, s string) error {
	return adapters.Unsupported(adapters.EngineADB, "snapshot", "physical devices cannot be snapshotted")
}
func (a *Adapter) Restore(ctx context.Context, id, s string) (adapters.Observed, error) {
	return adapters.Observed{}, adapters.Unsupported(adapters.EngineADB, "restore", "physical devices cannot be restored")
}

var _ adapters.Runtime = (*Adapter)(nil)
