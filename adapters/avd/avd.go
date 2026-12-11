// Package avd runs real Android devices with the official Android Emulator (ADR 0006 phase 2). On Apple
// Silicon it uses native arm64 system images on Hypervisor.framework; on Linux it needs /dev/kvm.
//
// The SDK, emulator and system images are not bundled: they live under SDKRoot, installed by the owner
// after accepting Google's licences. Each device is an AVD named df-<id> stored under DataDir/avd, so the
// adapter never touches the user's own AVDs. The adapter writes the AVD files itself, so neither
// avdmanager nor Java is needed at run time. The emulator binds its console and ADB ports to loopback; no
// gRPC port is opened. Device I/O goes through adbx with the serial emulator-<port>.
package avd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/adbx"
	"github.com/piyasak/androidservice/adapters/execx"
)

// Options configure the adapter.
type Options struct {
	SDKRoot  string        // Android SDK root (default $ANDROID_SDK_ROOT, $ANDROID_HOME or ~/Library/Android/sdk)
	DataDir  string        // adapter state: DataDir/avd holds the AVDs, DataDir/devices the metadata and logs
	Runner   *execx.Runner // tests inject fake emulator/adb
	BootWait time.Duration // default 4 minutes (a first cold boot is slow)
	GPU      string        // emulator -gpu mode (default "host"; "swiftshader_indirect" is the software fallback)
	GOOS     string        // runtime.GOOS (tests override)
	GOARCH   string        // runtime.GOARCH (tests override)
	DevRoot  string        // "/dev" (Linux KVM check)
	// Ports is the first emulator console port; each device uses an even console port and the next odd
	// one for ADB. The emulator accepts 5554..5682.
	Ports int
}

// meta is what the adapter remembers about a device between restarts.
type meta struct {
	ID    string        `json:"id"`
	Port  int           `json:"port"`
	Spec  adapters.Spec `json:"spec"`
	Image string        `json:"image"` // sdkmanager package id of the system image
}

// Adapter implements adapters.Runtime with the Android Emulator.
type Adapter struct {
	o    Options
	mu   sync.Mutex
	proc map[string]*execx.Process // running emulators started by this adapter
}

var (
	// sdkmanager package id of an allowed system image: no path tricks, known ABIs only.
	reImage = regexp.MustCompile(`^system-images;android-([0-9]{2});([a-z0-9_]{1,40});(arm64-v8a|x86_64)$`)
	reSnap  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	// Android version -> API level for the images we offer.
	apiLevels = map[string]string{"12": "31", "13": "33", "14": "34", "15": "35", "16": "36"}
)

// DefaultSDKRoot returns the SDK location the adapter uses when Options.SDKRoot is empty.
func DefaultSDKRoot() string {
	for _, k := range []string{"ANDROID_SDK_ROOT", "ANDROID_HOME"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Android", "sdk")
	}
	return filepath.Join(home, "Android", "Sdk")
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// New creates the adapter.
func New(o Options) *Adapter {
	if o.SDKRoot == "" {
		o.SDKRoot = DefaultSDKRoot()
	}
	if o.DataDir == "" {
		home, _ := os.UserHomeDir()
		o.DataDir = filepath.Join(home, ".droidfleet", "avd")
	}
	if o.BootWait == 0 {
		o.BootWait = 4 * time.Minute
	}
	if o.GPU == "" {
		o.GPU = "host"
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.DevRoot == "" {
		o.DevRoot = "/dev"
	}
	if o.Ports == 0 {
		o.Ports = 5580
	}
	if o.Runner == nil {
		o.Runner = execx.NewRunner([]string{"emulator", "adb"}, map[string]string{
			"emulator": existing(filepath.Join(o.SDKRoot, "emulator", exe("emulator"))),
			"adb":      existing(filepath.Join(o.SDKRoot, "platform-tools", exe("adb"))),
		})
		o.Runner.Timeout = 2 * time.Minute
	}
	o.Runner.Env = append(o.Runner.Env, "ANDROID_SDK_ROOT="+o.SDKRoot, "ANDROID_HOME="+o.SDKRoot,
		"ANDROID_AVD_HOME="+filepath.Join(o.DataDir, "avd"))
	return &Adapter{o: o, proc: map[string]*execx.Process{}}
}

// existing returns p if it is a file, so a missing SDK binary falls back to PATH lookup.
func existing(p string) string {
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return ""
}

func (a *Adapter) Engine() string { return adapters.EngineAVD }

func (a *Adapter) abis() []string {
	switch a.o.GOARCH {
	case "arm64":
		return []string{"arm64-v8a"}
	case "amd64":
		return []string{"x86_64"}
	}
	return nil
}

// installedImages lists system images present under SDKRoot as sdkmanager package ids.
func (a *Adapter) installedImages() []string {
	var out []string
	dirs, _ := filepath.Glob(filepath.Join(a.o.SDKRoot, "system-images", "android-*", "*", "*"))
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, "system.img")); err != nil {
			continue
		}
		rel, _ := filepath.Rel(filepath.Join(a.o.SDKRoot), d)
		id := strings.ReplaceAll(filepath.ToSlash(rel), "/", ";")
		if reImage.MatchString(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// Probe reports every missing prerequisite. Supported only when the host, tools and an image are present.
func (a *Adapter) Probe(ctx context.Context) adapters.Capabilities {
	c := adapters.Capabilities{Engine: adapters.EngineAVD, ABIs: a.abis(), MaxCPU: runtime.NumCPU(), MaxRAMMB: 8192,
		MaxWidth: 2160, MaxHeight: 3840, Snapshot: true, StreamJPEG: true, UITree: true}
	var reasons []string
	switch a.o.GOOS {
	case "darwin":
		if a.o.GOARCH != "arm64" {
			reasons = append(reasons, "only Apple Silicon (arm64) macOS hosts are targeted")
		}
	case "linux":
		if _, err := os.Stat(filepath.Join(a.o.DevRoot, "kvm")); err != nil {
			reasons = append(reasons, "/dev/kvm not present (emulator acceleration unavailable)")
		}
	case "windows":
		// WHPX/AEHD detection is phase 2b; the emulator reports a missing hypervisor at start.
	default:
		reasons = append(reasons, "unsupported host OS "+a.o.GOOS)
	}
	for _, b := range []string{"emulator", "adb"} {
		if !a.o.Runner.Has(b) {
			reasons = append(reasons, b+" not found (install the Android SDK packages emulator and platform-tools)")
		}
	}
	vers := map[string]bool{}
	for _, img := range a.installedImages() {
		m := reImage.FindStringSubmatch(img)
		for v, api := range apiLevels {
			if api == m[1] && contains(c.ABIs, m[3]) {
				vers[v] = true
			}
		}
	}
	for v := range vers {
		c.AndroidVers = append(c.AndroidVers, v)
	}
	sort.Strings(c.AndroidVers)
	if len(c.AndroidVers) == 0 {
		reasons = append(reasons, "no system image for this CPU installed under "+a.o.SDKRoot+"/system-images")
	}
	c.Supported = len(reasons) == 0
	if c.Supported {
		reasons = []string{"Android Emulator with hardware acceleration; real Android OS"}
	}
	c.Reasons = reasons
	return c
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// image picks the system image for a spec: an explicit, installed ImageRef, or the best installed image for
// the requested version (Play Store first, then Google APIs, then anything else).
func (a *Adapter) image(spec adapters.Spec) (string, error) {
	installed := a.installedImages()
	if strings.HasPrefix(spec.ImageRef, "system-images/") {
		// Catalog form: system-images/android-35/<tag>/<abi> (the catalog does not allow ';').
		spec.ImageRef = strings.ReplaceAll(strings.TrimSuffix(spec.ImageRef, "/"), "/", ";")
	}
	if spec.ImageRef != "" {
		if !reImage.MatchString(spec.ImageRef) {
			return "", adapters.Errf(adapters.CodeInvalid, "create", "invalid system image id")
		}
		if !contains(installed, spec.ImageRef) {
			return "", adapters.Errf(adapters.CodeUnsupported, "create", "system image %s is not installed", spec.ImageRef)
		}
		return spec.ImageRef, nil
	}
	api, ok := apiLevels[spec.AndroidVersion]
	if !ok {
		return "", adapters.Errf(adapters.CodeInvalid, "create", "android_version %q not offered", spec.AndroidVersion)
	}
	for _, tag := range []string{"google_apis_playstore", "google_apis", ""} {
		for _, img := range installed {
			m := reImage.FindStringSubmatch(img)
			if m[1] == api && m[3] == spec.ABI && (tag == "" || m[2] == tag) {
				return img, nil
			}
		}
	}
	return "", adapters.Errf(adapters.CodeUnsupported, "create", "no installed image for Android %s (%s)", spec.AndroidVersion, spec.ABI)
}

func avdName(id string) string             { return "df-" + id }
func (a *Adapter) avdHome() string         { return filepath.Join(a.o.DataDir, "avd") }
func (a *Adapter) devDir(id string) string { return filepath.Join(a.o.DataDir, "devices", id) }
func serial(port int) string               { return "emulator-" + strconv.Itoa(port) }

func (a *Adapter) readMeta(id string) (meta, error) {
	var m meta
	b, err := os.ReadFile(filepath.Join(a.devDir(id), "meta.json"))
	if err != nil {
		return m, adapters.Errf(adapters.CodeNotFound, "inspect", "device %s not found", id)
	}
	if err := json.Unmarshal(b, &m); err != nil || m.ID != id {
		return m, adapters.Errf(adapters.CodeInternal, "inspect", "corrupt metadata for %s", id)
	}
	return m, nil
}

func (a *Adapter) writeMeta(m meta) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	tmp := filepath.Join(a.devDir(m.ID), "meta.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(a.devDir(m.ID), "meta.json"))
}

// allocPort returns the lowest even console port not used by another device of this adapter.
func (a *Adapter) allocPort() (int, error) {
	used := map[int]bool{}
	ms, _ := a.all()
	for _, m := range ms {
		used[m.Port] = true
	}
	for p := a.o.Ports; p <= 5682; p += 2 {
		if !used[p] {
			return p, nil
		}
	}
	return 0, adapters.Errf(adapters.CodeUnavailable, "create", "no free emulator port")
}

func (a *Adapter) all() ([]meta, error) {
	ents, err := os.ReadDir(filepath.Join(a.o.DataDir, "devices"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []meta
	for _, e := range ents {
		if m, err := a.readMeta(e.Name()); err == nil {
			out = append(out, m)
		}
	}
	return out, nil
}

// Create defines the AVD (it does not boot it). Idempotent: an existing device is inspected.
func (a *Adapter) Create(ctx context.Context, id string, spec adapters.Spec) (adapters.Observed, error) {
	if err := adapters.ValidID("create", id); err != nil {
		return adapters.Observed{}, err
	}
	if o, err := a.Inspect(ctx, id); err == nil {
		return o, nil
	}
	if errs := spec.Validate(a.Probe(ctx)); len(errs) > 0 {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnsupported, "create", "%s", strings.Join(errs, "; "))
	}
	if spec.Width < 320 || spec.Height < 320 || spec.DPI < 120 || spec.DPI > 640 || spec.RAMMB < 1024 || spec.CPUCores < 1 {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInvalid, "create", "display, dpi, ram_mb or cpu_cores out of range")
	}
	img, err := a.image(spec)
	if err != nil {
		return adapters.Observed{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	port, err := a.allocPort()
	if err != nil {
		return adapters.Observed{}, err
	}
	if err := os.MkdirAll(a.devDir(id), 0o700); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "create", "data dir: %v", err)
	}
	if err := os.MkdirAll(a.avdHome(), 0o700); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "create", "avd dir: %v", err)
	}
	if err := a.writeAVD(id, img, spec); err != nil {
		_ = os.RemoveAll(a.devDir(id))
		a.removeAVD(id)
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "create", "avd files: %v", err)
	}
	m := meta{ID: id, Port: port, Spec: spec, Image: img}
	if err := a.writeMeta(m); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "create", "metadata: %v", err)
	}
	return adapters.Observed{ID: id, State: adapters.StateStopped, Spec: spec, Endpoint: serial(port)}, nil
}

// writeAVD writes <AVD home>/df-<id>.ini and df-<id>.avd/config.ini, as avdmanager would. Every value
// is either a number formatted here or a part of an image id that reImage already validated.
func (a *Adapter) writeAVD(id, img string, s adapters.Spec) error {
	m := reImage.FindStringSubmatch(img)
	api, tag, abi := m[1], m[2], m[3]
	dir := filepath.Join(a.avdHome(), avdName(id)+".avd")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	arch := map[string]string{"arm64-v8a": "arm64", "x86_64": "x86_64"}[abi]
	playStore := "no"
	if strings.Contains(tag, "playstore") {
		playStore = "yes"
	}
	cfg := map[string]string{
		"AvdId": avdName(id), "avd.ini.displayname": avdName(id), "avd.ini.encoding": "UTF-8",
		"abi.type": abi, "hw.cpu.arch": arch, "target": "android-" + api,
		"image.sysdir.1": "system-images/android-" + api + "/" + tag + "/" + abi + "/",
		"tag.id":         tag, "tag.ids": tag, "PlayStore.enabled": playStore,
		"hw.ramSize": strconv.Itoa(s.RAMMB), "hw.cpu.ncore": strconv.Itoa(s.CPUCores),
		"hw.lcd.width": strconv.Itoa(s.Width), "hw.lcd.height": strconv.Itoa(s.Height), "hw.lcd.density": strconv.Itoa(s.DPI),
		"hw.initialOrientation": "portrait", "hw.mainKeys": "no", "hw.keyboard": "yes",
		"hw.audioInput": "no", "hw.audioOutput": "no", "hw.camera.back": "none", "hw.camera.front": "none",
		"hw.gpu.enabled": "yes", "hw.gpu.mode": "auto", "hw.sdCard": "no", "showDeviceFrame": "no",
		"fastboot.forceColdBoot": "no", "fastboot.forceFastBoot": "yes", "firstboot.saveToLocalSnapshot": "yes",
		"disk.dataPartition.size": "8G",
	}
	if s.DiskGB > 0 {
		cfg["disk.dataPartition.size"] = strconv.Itoa(s.DiskGB) + "G"
	}
	if err := writeINI(filepath.Join(dir, "config.ini"), cfg); err != nil {
		return err
	}
	return writeINI(filepath.Join(a.avdHome(), avdName(id)+".ini"),
		map[string]string{"avd.ini.encoding": "UTF-8", "path": dir, "target": "android-" + api})
}

func writeINI(path string, kv map[string]string) error {
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + kv[k] + "\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *Adapter) removeAVD(id string) {
	_ = os.RemoveAll(filepath.Join(a.avdHome(), avdName(id)+".avd"))
	_ = os.Remove(filepath.Join(a.avdHome(), avdName(id)+".ini"))
}

// online reports whether adb sees the device as attached.
func (a *Adapter) online(ctx context.Context, port int) bool {
	devs, err := adbx.Devices(ctx, a.o.Runner)
	return err == nil && devs[serial(port)] == "device"
}

func (a *Adapter) running(id string) *execx.Process {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.proc[id]
	if p == nil {
		return nil
	}
	select {
	case <-p.Done():
		delete(a.proc, id)
		return nil
	default:
		return p
	}
}

// Inspect reports the device state from its metadata, the emulator process and adb.
func (a *Adapter) Inspect(ctx context.Context, id string) (adapters.Observed, error) {
	if err := adapters.ValidID("inspect", id); err != nil {
		return adapters.Observed{}, err
	}
	m, err := a.readMeta(id)
	if err != nil {
		return adapters.Observed{}, err
	}
	o := adapters.Observed{ID: id, Spec: m.Spec, Endpoint: serial(m.Port), State: adapters.StateStopped}
	p := a.running(id)
	switch {
	case a.online(ctx, m.Port):
		o.State = adapters.StateRunning
		if p == nil {
			o.Message = "emulator was started outside this worker session"
		}
	case p != nil:
		o.State = adapters.StateStarting
	}
	return o, nil
}

// List returns every device this adapter created.
func (a *Adapter) List(ctx context.Context) ([]adapters.Observed, error) {
	ms, err := a.all()
	if err != nil {
		return nil, adapters.Errf(adapters.CodeInternal, "list", "%v", err)
	}
	out := make([]adapters.Observed, 0, len(ms))
	for _, m := range ms {
		if o, err := a.Inspect(ctx, m.ID); err == nil {
			out = append(out, o)
		}
	}
	return out, nil
}

// Start boots the emulator headless (snapshot quick boot when one exists) and waits for Android to finish
// booting.
func (a *Adapter) Start(ctx context.Context, id string) (adapters.Observed, error) {
	o, err := a.Inspect(ctx, id)
	if err != nil || o.State == adapters.StateRunning {
		return o, err
	}
	m, _ := a.readMeta(id)
	if a.running(id) == nil {
		args := []string{"-avd", avdName(id), "-port", strconv.Itoa(m.Port), "-no-window", "-no-audio", "-no-boot-anim",
			"-gpu", a.o.GPU, "-no-metrics"}
		p, err := a.o.Runner.Start("emulator", filepath.Join(a.devDir(id), "emulator.log"), args...)
		if err != nil {
			return o, adapters.Errf(adapters.CodeUnavailable, "start", "%v", err)
		}
		a.mu.Lock()
		a.proc[id] = p
		a.mu.Unlock()
	}
	p := a.running(id)
	bctx, cancel := context.WithTimeout(ctx, a.o.BootWait)
	defer cancel()
	dev := &adbx.ADB{R: a.o.Runner, Serial: serial(m.Port)}
	for !(a.online(bctx, m.Port) && dev.Booted(bctx)) {
		select {
		case <-bctx.Done():
			return a.inspectOr(ctx, id, adapters.Errf(adapters.CodeTimeout, "start", "boot did not complete within %s", a.o.BootWait))
		case <-doneOf(p):
			return a.inspectOr(ctx, id, adapters.Errf(adapters.CodeUnavailable, "start", "emulator exited during boot (see %s)",
				filepath.Join(a.devDir(id), "emulator.log")))
		case <-time.After(time.Second):
		}
	}
	return a.Inspect(ctx, id)
}

func doneOf(p *execx.Process) <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.Done()
}

func (a *Adapter) inspectOr(ctx context.Context, id string, err error) (adapters.Observed, error) {
	o, _ := a.Inspect(ctx, id)
	return o, err
}

// Stop shuts the emulator down through its console (which saves the quick-boot snapshot), and kills it if it
// does not exit in time.
func (a *Adapter) Stop(ctx context.Context, id string) (adapters.Observed, error) {
	m, err := a.readMeta(id)
	if err != nil {
		return adapters.Observed{}, err
	}
	p := a.running(id)
	if a.online(ctx, m.Port) {
		_, _ = a.o.Runner.Run(ctx, "adb", "-s", serial(m.Port), "emu", "kill")
	}
	if p != nil {
		select {
		case <-p.Done():
		case <-time.After(60 * time.Second):
			_ = p.Kill()
			<-p.Done()
		case <-ctx.Done():
			_ = p.Kill()
			return adapters.Observed{}, adapters.Errf(adapters.CodeTimeout, "stop", "deadline exceeded; emulator killed")
		}
	} else {
		deadline := time.Now().Add(60 * time.Second)
		for a.online(ctx, m.Port) && time.Now().Before(deadline) {
			time.Sleep(time.Second)
		}
	}
	return a.Inspect(ctx, id)
}

// Delete stops the device and removes its AVD and metadata.
func (a *Adapter) Delete(ctx context.Context, id string) error {
	if err := adapters.ValidID("delete", id); err != nil {
		return err
	}
	if _, err := a.readMeta(id); err != nil {
		return nil // already gone
	}
	if _, err := a.Stop(ctx, id); err != nil {
		return err
	}
	a.removeAVD(id)
	if err := os.RemoveAll(a.devDir(id)); err != nil {
		return adapters.Errf(adapters.CodeInternal, "delete", "%v", err)
	}
	return nil
}

func (a *Adapter) adb(ctx context.Context, op, id string) (*adbx.ADB, error) {
	o, err := a.Inspect(ctx, id)
	if err != nil {
		return nil, err
	}
	if o.State != adapters.StateRunning {
		return nil, adapters.Errf(adapters.CodeConflict, op, "device is %s, not running", o.State)
	}
	return &adbx.ADB{R: a.o.Runner, Serial: o.Endpoint}, nil
}

func (a *Adapter) InstallApp(ctx context.Context, id string, app adapters.AppRef) error {
	if err := adapters.ValidPackage("install", app.PackageName); err != nil {
		return err
	}
	d, err := a.adb(ctx, "install", id)
	if err != nil {
		return err
	}
	return d.Install(ctx, app.Path)
}

func (a *Adapter) LaunchApp(ctx context.Context, id, pkg string) error {
	if err := adapters.ValidPackage("launch", pkg); err != nil {
		return err
	}
	d, err := a.adb(ctx, "launch", id)
	if err != nil {
		return err
	}
	return d.Launch(ctx, pkg)
}

func (a *Adapter) StopApp(ctx context.Context, id, pkg string) error {
	if err := adapters.ValidPackage("stop_app", pkg); err != nil {
		return err
	}
	d, err := a.adb(ctx, "stop_app", id)
	if err != nil {
		return err
	}
	return d.ForceStop(ctx, pkg)
}

func (a *Adapter) Input(ctx context.Context, id string, ev adapters.InputEvent) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	d, err := a.adb(ctx, "input", id)
	if err != nil {
		return err
	}
	return d.Input(ctx, ev)
}

func (a *Adapter) Screenshot(ctx context.Context, id string) (adapters.Frame, error) {
	d, err := a.adb(ctx, "screenshot", id)
	if err != nil {
		return adapters.Frame{}, err
	}
	return d.Screenshot(ctx)
}

func (a *Adapter) UITree(ctx context.Context, id string) (adapters.UINode, error) {
	d, err := a.adb(ctx, "ui_tree", id)
	if err != nil {
		return adapters.UINode{}, err
	}
	return d.UITree(ctx)
}

// Stream polls screenshots; the emulator gRPC frame path is a later step (ADR 0006 §3.3).
func (a *Adapter) Stream(ctx context.Context, id string, fps int, out chan<- adapters.Frame) error {
	return adapters.PollStream(ctx, a, id, fps, out)
}

// Snapshot saves a named emulator snapshot of a running device.
func (a *Adapter) Snapshot(ctx context.Context, id, snapshotID string) error {
	if !reSnap.MatchString(snapshotID) {
		return adapters.Errf(adapters.CodeInvalid, "snapshot", "invalid snapshot id")
	}
	d, err := a.adb(ctx, "snapshot", id)
	if err != nil {
		return err
	}
	res, err := a.o.Runner.Run(ctx, "adb", "-s", d.Serial, "emu", "avd", "snapshot", "save", snapshotID)
	if err != nil || strings.Contains(string(res.Stdout), "KO") {
		return adapters.Errf(adapters.CodeUnavailable, "snapshot", "save failed: %v %s", err, strings.TrimSpace(string(res.Stdout)))
	}
	return nil
}

// Restore loads a named snapshot into a running device.
func (a *Adapter) Restore(ctx context.Context, id, snapshotID string) (adapters.Observed, error) {
	if !reSnap.MatchString(snapshotID) {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInvalid, "restore", "invalid snapshot id")
	}
	d, err := a.adb(ctx, "restore", id)
	if err != nil {
		return adapters.Observed{}, err
	}
	res, err := a.o.Runner.Run(ctx, "adb", "-s", d.Serial, "emu", "avd", "snapshot", "load", snapshotID)
	if err != nil || strings.Contains(string(res.Stdout), "KO") {
		return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "restore", "load failed: %v %s", err, strings.TrimSpace(string(res.Stdout)))
	}
	return a.Inspect(ctx, id)
}

// StopAll stops every emulator this adapter started (for example when the desktop app quits).
func (a *Adapter) StopAll(ctx context.Context) {
	a.mu.Lock()
	ids := make([]string, 0, len(a.proc))
	for id := range a.proc {
		ids = append(ids, id)
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, _ = a.Stop(ctx, id)
		}(id)
	}
	wg.Wait()
}

// String describes the adapter for logs.
func (a *Adapter) String() string { return fmt.Sprintf("avd(sdk=%s)", a.o.SDKRoot) }

var _ adapters.Runtime = (*Adapter)(nil)
