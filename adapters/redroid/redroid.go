// Package redroid runs Android in Docker containers (Redroid) on Linux hosts with binder support.
// Redroid shares the host kernel and needs --privileged: it is NOT a hostile multi-tenant boundary.
// ADB is published on 127.0.0.1 only.
package redroid

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/adbx"
	"github.com/piyasak/androidservice/adapters/execx"
)

// Options configure the adapter.
type Options struct {
	DataDir  string
	Runner   *execx.Runner // tests inject fake docker/adb
	BootWait time.Duration
	ProcRoot string // "/proc" (tests override)
	DevRoot  string // "/dev"
	GOOS     string // runtime.GOOS (contract tests on non-Linux hosts override)
}

// Adapter implements adapters.Runtime with Docker + ADB.
type Adapter struct{ o Options }

var reImage = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,200}(:[a-zA-Z0-9._-]{1,128})?(@sha256:[a-f0-9]{64})?$`)

// New creates the adapter.
func New(o Options) *Adapter {
	if o.Runner == nil {
		o.Runner = execx.NewRunner([]string{"docker", "adb"}, nil)
	}
	if o.BootWait == 0 {
		o.BootWait = 3 * time.Minute
	}
	if o.ProcRoot == "" {
		o.ProcRoot = "/proc"
	}
	if o.DevRoot == "" {
		o.DevRoot = "/dev"
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	return &Adapter{o: o}
}

func (a *Adapter) Engine() string { return adapters.EngineRedroid }

func abi() []string {
	switch runtime.GOARCH {
	case "amd64":
		return []string{"x86_64"}
	case "arm64":
		return []string{"arm64-v8a"}
	}
	return nil
}

// Probe checks every prerequisite and reports each missing one as a reason.
func (a *Adapter) Probe(ctx context.Context) adapters.Capabilities {
	c := adapters.Capabilities{Engine: adapters.EngineRedroid, ABIs: abi(), MaxCPU: runtime.NumCPU(), MaxRAMMB: 16384, MaxWidth: 2160, MaxHeight: 3840,
		StreamJPEG: true, UITree: true, AndroidVers: []string{"11", "12", "13", "14", "15"},
		// docker --cpus/--memory and the redroid display boot arguments. /data is a host directory, so its
		// size is bounded by the host disk, not by the profile.
		// Orientation and navigation are Android settings applied over adb after boot; refresh is the
		// redroid_fps boot argument. Cameras, sensors, GPS and battery need hardware HALs redroid lacks.
		Honors:     []string{adapters.HWCPU, adapters.HWRAM, adapters.HWDisplay, adapters.HWRefresh, adapters.HWOrientation, adapters.HWNavigation},
		Conditions: redroidConditions}
	var reasons []string
	if a.o.GOOS != "linux" {
		reasons = append(reasons, "redroid requires a Linux host kernel")
	}
	if !a.o.Runner.Has("docker") {
		reasons = append(reasons, "docker CLI not found in PATH")
	} else if _, err := a.o.Runner.Run(ctx, "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
		reasons = append(reasons, "docker daemon unreachable (start dockerd; requires administrator)")
	}
	if !a.o.Runner.Has("adb") {
		reasons = append(reasons, "adb not found in PATH (install Android platform-tools)")
	}
	fs, _ := os.ReadFile(filepath.Join(a.o.ProcRoot, "filesystems"))
	_, errB := os.Stat(filepath.Join(a.o.DevRoot, "binder"))
	_, errBfs := os.Stat(filepath.Join(a.o.DevRoot, "binderfs"))
	if !strings.Contains(string(fs), "binder") && errB != nil && errBfs != nil {
		reasons = append(reasons, "kernel binder support missing (needs CONFIG_ANDROID_BINDER_IPC / binder_linux module; administrator action: see docs/runbooks/worker-host-setup.md)")
	}
	if len(abi()) == 0 {
		reasons = append(reasons, "unsupported CPU architecture "+runtime.GOARCH)
	}
	c.Supported = len(reasons) == 0
	if c.Supported {
		reasons = []string{"prerequisites present; Redroid shares the host kernel (not a hostile-tenant boundary)"}
	}
	c.Reasons = reasons
	return c
}

func name(id string) string { return "df-" + id }

func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (a *Adapter) dataPath(id string) string { return filepath.Join(a.o.DataDir, id) }

// Create creates (but does not start) the container. Idempotent: an existing container is inspected.
func (a *Adapter) Create(ctx context.Context, id string, spec adapters.Spec) (adapters.Observed, error) {
	if err := adapters.ValidID("create", id); err != nil {
		return adapters.Observed{}, err
	}
	if errs := spec.Validate(a.Probe(ctx)); len(errs) > 0 {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnsupported, "create", "%s", strings.Join(errs, "; "))
	}
	if !reImage.MatchString(spec.ImageRef) {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInvalid, "create", "invalid image reference")
	}
	if o, err := a.Inspect(ctx, id); err == nil {
		return o, nil
	}
	port, err := freeLoopbackPort()
	if err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "create", "no free port: %v", err)
	}
	if err := os.MkdirAll(a.dataPath(id), 0o700); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "create", "data dir: %v", err)
	}
	args := []string{"create", "--name", name(id), "--privileged",
		"--label", "df.device=" + id, "--label", "df.adb_port=" + strconv.Itoa(port),
		"-p", "127.0.0.1:" + strconv.Itoa(port) + ":5555",
		"--memory", strconv.Itoa(spec.RAMMB) + "m", "--cpus", strconv.Itoa(spec.CPUCores),
		"-v", a.dataPath(id) + ":/data",
		spec.ImageRef,
		"androidboot.redroid_width=" + strconv.Itoa(spec.Width), "androidboot.redroid_height=" + strconv.Itoa(spec.Height),
		"androidboot.redroid_dpi=" + strconv.Itoa(spec.DPI), "androidboot.redroid_gpu_mode=guest"}
	if spec.Hardware != nil {
		args = append(args, "androidboot.redroid_fps="+strconv.Itoa(spec.Hardware.RefreshHz))
	}
	if err := a.writeHardware(id, spec.Hardware); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "create", "hardware: %v", err)
	}
	if _, err := a.o.Runner.Run(ctx, "docker", args...); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "create", "%v", err)
	}
	return adapters.Observed{ID: id, State: adapters.StateStopped, Spec: spec, Endpoint: fmt.Sprintf("127.0.0.1:%d", port)}, nil
}

// Inspect reads container state and its loopback ADB port.
func (a *Adapter) Inspect(ctx context.Context, id string) (adapters.Observed, error) {
	if err := adapters.ValidID("inspect", id); err != nil {
		return adapters.Observed{}, err
	}
	res, err := a.o.Runner.Run(ctx, "docker", "inspect", "--format", `{{.State.Status}}|{{index .Config.Labels "df.adb_port"}}`, name(id))
	if err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeNotFound, "inspect", "container %s not found", name(id))
	}
	status, port, _ := strings.Cut(strings.TrimSpace(string(res.Stdout)), "|")
	st := adapters.StateStopped
	switch status {
	case "running":
		st = adapters.StateRunning
	case "restarting":
		st = adapters.StateStarting
	case "dead":
		st = adapters.StateError
	}
	return adapters.Observed{ID: id, State: st, Endpoint: "127.0.0.1:" + port}, nil
}

func (a *Adapter) adb(ctx context.Context, id string) (*adbx.ADB, adapters.Observed, error) {
	o, err := a.Inspect(ctx, id)
	if err != nil {
		return nil, o, err
	}
	if o.State != adapters.StateRunning {
		return nil, o, adapters.Errf(adapters.CodeConflict, "adb", "device is %s, not running", o.State)
	}
	return &adbx.ADB{R: a.o.Runner, Serial: o.Endpoint}, o, nil
}

func (a *Adapter) Start(ctx context.Context, id string) (adapters.Observed, error) {
	o, err := a.Inspect(ctx, id)
	if err != nil {
		return o, err
	}
	if o.State != adapters.StateRunning {
		if _, err := a.o.Runner.Run(ctx, "docker", "start", name(id)); err != nil {
			return o, adapters.Errf(adapters.CodeUnavailable, "start", "%v", err)
		}
	}
	bctx, cancel := context.WithTimeout(ctx, a.o.BootWait)
	defer cancel()
	for {
		if err := adbx.Connect(bctx, a.o.Runner, o.Endpoint); err == nil {
			break
		}
		select {
		case <-bctx.Done():
			return o, adapters.Errf(adapters.CodeTimeout, "start", "adb did not connect before deadline")
		case <-time.After(2 * time.Second):
		}
	}
	d := &adbx.ADB{R: a.o.Runner, Serial: o.Endpoint}
	if err := d.WaitBoot(bctx); err != nil {
		return o, err
	}
	// Screen settings Android keeps in /data; applied at every start.
	if hw := a.readHardware(id); hw != nil {
		if err := d.SetRotation(bctx, hw.Orientation); err != nil {
			return o, adapters.Errf(adapters.CodeUnavailable, "start", "set orientation: %v", err)
		}
		if err := d.SetNavigation(bctx, hw.Navigation); err != nil {
			return o, adapters.Errf(adapters.CodeUnavailable, "start", "set navigation: %v", err)
		}
	}
	// A battery override set during an earlier run ends when the device stops.
	if err := d.SetBattery(bctx, adapters.BatteryCondition{Reset: true}); err != nil {
		return o, adapters.Errf(adapters.CodeUnavailable, "start", "reset battery: %v", err)
	}
	o.State = adapters.StateRunning
	return o, nil
}

// SetConditions changes a running container's battery or rotation. Redroid has no emulator console, so it
// cannot shape the network or set a location.
func (a *Adapter) SetConditions(ctx context.Context, id string, c adapters.Conditions) error {
	if u := c.Unsupported(adapters.Capabilities{Conditions: redroidConditions}); len(u) > 0 {
		return adapters.Unsupported(adapters.EngineRedroid, "conditions", "cannot set "+strings.Join(u, ", "))
	}
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return err
	}
	return d.ApplyConditions(ctx, c, false)
}

var redroidConditions = []string{adapters.CondBattery, adapters.CondOrientation}

// The template's peripherals are kept next to (not inside) the device's /data directory.
func (a *Adapter) hardwarePath(id string) string {
	return filepath.Join(a.o.DataDir, id+".hardware.json")
}

func (a *Adapter) writeHardware(id string, hw *adapters.Peripherals) error {
	if hw == nil {
		return nil
	}
	b, err := json.Marshal(hw)
	if err != nil {
		return err
	}
	return os.WriteFile(a.hardwarePath(id), b, 0o600)
}

func (a *Adapter) readHardware(id string) *adapters.Peripherals {
	b, err := os.ReadFile(a.hardwarePath(id))
	if err != nil {
		return nil
	}
	var hw adapters.Peripherals
	if json.Unmarshal(b, &hw) != nil || len(hw.Validate()) > 0 {
		return nil
	}
	return &hw
}

func (a *Adapter) Stop(ctx context.Context, id string) (adapters.Observed, error) {
	if err := adapters.ValidID("stop", id); err != nil {
		return adapters.Observed{}, err
	}
	if _, err := a.o.Runner.Run(ctx, "docker", "stop", "-t", "15", name(id)); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "stop", "%v", err)
	}
	return a.Inspect(ctx, id)
}

// Delete removes the container and its data directory (idempotent).
func (a *Adapter) Delete(ctx context.Context, id string) error {
	if err := adapters.ValidID("delete", id); err != nil {
		return err
	}
	if _, err := a.Inspect(ctx, id); err == nil {
		if _, err := a.o.Runner.Run(ctx, "docker", "rm", "-f", "-v", name(id)); err != nil {
			return adapters.Errf(adapters.CodeUnavailable, "delete", "%v", err)
		}
	}
	p := a.dataPath(id)
	if a.o.DataDir != "" && strings.HasPrefix(p, filepath.Clean(a.o.DataDir)+string(os.PathSeparator)) {
		_ = os.RemoveAll(p)
		_ = os.Remove(a.hardwarePath(id))
	}
	return nil
}

func (a *Adapter) List(ctx context.Context) ([]adapters.Observed, error) {
	res, err := a.o.Runner.Run(ctx, "docker", "ps", "-a", "--filter", "label=df.device", "--format", `{{.Label "df.device"}}|{{.State}}`)
	if err != nil {
		return nil, adapters.Errf(adapters.CodeUnavailable, "list", "%v", err)
	}
	var out []adapters.Observed
	for _, line := range strings.Split(strings.TrimSpace(string(res.Stdout)), "\n") {
		id, st, ok := strings.Cut(line, "|")
		if !ok || adapters.ValidID("list", id) != nil {
			continue
		}
		s := adapters.StateStopped
		if st == "running" {
			s = adapters.StateRunning
		}
		out = append(out, adapters.Observed{ID: id, State: s})
	}
	return out, nil
}

func (a *Adapter) InstallApp(ctx context.Context, id string, app adapters.AppRef) error {
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return err
	}
	return d.Install(ctx, app.Path)
}

func (a *Adapter) LaunchApp(ctx context.Context, id, pkg string) error {
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return err
	}
	return d.Launch(ctx, pkg)
}

func (a *Adapter) StopApp(ctx context.Context, id, pkg string) error {
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return err
	}
	return d.ForceStop(ctx, pkg)
}

func (a *Adapter) Input(ctx context.Context, id string, ev adapters.InputEvent) error {
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return err
	}
	return d.Input(ctx, ev)
}

func (a *Adapter) Screenshot(ctx context.Context, id string) (adapters.Frame, error) {
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return adapters.Frame{}, err
	}
	return d.Screenshot(ctx)
}

func (a *Adapter) UITree(ctx context.Context, id string) (adapters.UINode, error) {
	d, _, err := a.adb(ctx, id)
	if err != nil {
		return adapters.UINode{}, err
	}
	return d.UITree(ctx)
}

func (a *Adapter) Stream(ctx context.Context, id string, fps int, out chan<- adapters.Frame) error {
	return adapters.PollStream(ctx, a, id, fps, out)
}

func (a *Adapter) Snapshot(ctx context.Context, id, snapshotID string) error {
	return adapters.Unsupported(adapters.EngineRedroid, "snapshot", "snapshots are not implemented for redroid in this release")
}

func (a *Adapter) Restore(ctx context.Context, id, snapshotID string) (adapters.Observed, error) {
	return adapters.Observed{}, adapters.Unsupported(adapters.EngineRedroid, "restore", "snapshots are not implemented for redroid in this release")
}

var _ adapters.Runtime = (*Adapter)(nil)
