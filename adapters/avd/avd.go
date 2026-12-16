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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	// Accounts is how many accounts (Google or any app's) Android reported when the device was last stopped
	// by this adapter; AccountsChecked is false until that has happened once. Templates need 0.
	Accounts        int  `json:"accounts"`
	AccountsChecked bool `json:"accounts_checked"`
	// Template is the snapshot this device was cloned or reset from.
	Template string `json:"template,omitempty"`
	// Fresh devices boot from their saved state every time and never save over it, so whatever is done
	// on them is gone at the next start.
	Fresh bool `json:"fresh,omitempty"`
}

// template is a clean copy of a stopped device, independent of the device it was taken from.
type template struct {
	ID     string        `json:"id"`
	Source string        `json:"source"`
	Spec   adapters.Spec `json:"spec"`
	Image  string        `json:"image"`
}

// Adapter implements adapters.Runtime with the Android Emulator.
type Adapter struct {
	o         Options
	ownRunner bool         // the runner was built from SDKRoot here, so Refresh may rebuild it
	rmu       sync.RWMutex // guards o.Runner

	accelMu  sync.Mutex
	accelAt  time.Time
	accelOK  bool
	accelMsg string
	mu       sync.Mutex
	proc     map[string]*execx.Process // running emulators started by this adapter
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
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Android", "sdk")
	case "windows":
		// Where Android Studio puts it, so an existing SDK is found.
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "Android", "Sdk")
		}
		return filepath.Join(home, "AppData", "Local", "Android", "Sdk")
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
	own := o.Runner == nil
	if own {
		o.Runner = sdkRunner(o.SDKRoot)
	}
	o.Runner.Env = append(o.Runner.Env, toolEnv(o)...)
	return &Adapter{o: o, ownRunner: own, proc: map[string]*execx.Process{}}
}

func sdkRunner(root string) *execx.Runner {
	r := execx.NewRunner([]string{"emulator", "adb"}, map[string]string{
		"emulator": existing(filepath.Join(root, "emulator", exe("emulator"))),
		"adb":      existing(filepath.Join(root, "platform-tools", exe("adb"))),
	})
	r.Timeout = 2 * time.Minute
	return r
}

func toolEnv(o Options) []string {
	return []string{"ANDROID_SDK_ROOT=" + o.SDKRoot, "ANDROID_HOME=" + o.SDKRoot,
		"ANDROID_AVD_HOME=" + filepath.Join(o.DataDir, "avd")}
}

// SDKRoot is the Android SDK folder the adapter uses.
func (a *Adapter) SDKRoot() string { return a.o.SDKRoot }

func (a *Adapter) runner() *execx.Runner {
	a.rmu.RLock()
	defer a.rmu.RUnlock()
	return a.o.Runner
}

// Refresh looks for the SDK tools again, so tools installed while the app runs (first-launch setup) are used
// without a restart. It does nothing when the caller supplied its own Runner.
func (a *Adapter) Refresh() {
	if !a.ownRunner {
		return
	}
	r := sdkRunner(a.o.SDKRoot)
	r.Env = toolEnv(a.o)
	a.rmu.Lock()
	a.o.Runner = r
	a.rmu.Unlock()
	a.accelMu.Lock()
	a.accelAt = time.Time{} // a new emulator: check acceleration again
	a.accelMu.Unlock()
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
		MaxWidth: 2160, MaxHeight: 3840, Snapshot: true, StreamJPEG: true, UITree: true,
		// Checked on an Android 15 emulator: hw.gps=no keeps the gps location provider and hw.audioOutput=no keeps
		// the speaker, so GPS and audio are written to config.ini but not claimed. Sensors turned off disappear,
		// though the emulator still lists their uncalibrated variants.
		Honors: []string{adapters.HWCPU, adapters.HWRAM, adapters.HWDisk, adapters.HWDisplay, adapters.HWCameras, adapters.HWSensors,
			adapters.HWBattery, adapters.HWKeyboard, adapters.HWOrientation, adapters.HWNavigation,
			adapters.HWCutout, adapters.HWRefresh},
		Conditions: []string{adapters.CondNetwork, adapters.CondBattery, adapters.CondLocation, adapters.CondOrientation}}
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
		// Checked below once the emulator is installed: it reports WHPX or AEHD itself.
	default:
		reasons = append(reasons, "unsupported host OS "+a.o.GOOS)
	}
	if !a.runner().Has("emulator") || !a.runner().Has("adb") {
		a.Refresh()
	}
	for _, b := range []string{"emulator", "adb"} {
		if !a.runner().Has(b) {
			reasons = append(reasons, b+" not found (install the Android SDK packages emulator and platform-tools)")
		}
	}
	if a.o.GOOS == "windows" && a.runner().Has("emulator") {
		if ok, msg := a.Accel(ctx); !ok {
			reasons = append(reasons, "hardware acceleration unavailable: "+msg+". "+WindowsAccelHelp)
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

// WindowsAccelHelp is what a Windows owner does when the emulator has no hypervisor. These are admin steps;
// the app never changes them itself.
const WindowsAccelHelp = "Turn on \"Windows Hypervisor Platform\" in Windows Features (Control Panel > Programs > " +
	"Turn Windows features on or off) and restart; if the PC has no Hyper-V, install the Android Emulator " +
	"hypervisor driver (AEHD) instead. Virtualization must also be enabled in the PC's firmware (BIOS/UEFI)"

// Accel runs `emulator -accel-check` and reports whether hardware acceleration is usable, with the
// emulator's own message. Results are kept for a minute: the check takes about a second.
func (a *Adapter) Accel(ctx context.Context) (bool, string) {
	a.accelMu.Lock()
	defer a.accelMu.Unlock()
	if !a.accelAt.IsZero() && time.Since(a.accelAt) < time.Minute {
		return a.accelOK, a.accelMsg
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := a.runner().Run(cctx, "emulator", "-accel-check")
	ok, msg := parseAccel(string(res.Stdout) + string(res.Stderr))
	if msg == "" && err != nil {
		msg = err.Error()
	}
	if err != nil && res.ExitCode == 0 {
		ok = false // could not run the check at all
	}
	a.accelAt, a.accelOK, a.accelMsg = time.Now(), ok, msg
	return ok, msg
}

// parseAccel reads the emulator's "accel:\n<code>\n<message>\naccel" block. Code 0 means usable.
func parseAccel(out string) (bool, string) {
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "accel:" || i+1 >= len(lines) {
			continue
		}
		code, err := strconv.Atoi(strings.TrimSpace(lines[i+1]))
		if err != nil {
			break
		}
		var msg []string
		for _, m := range lines[i+2:] {
			if strings.TrimSpace(m) == "accel" {
				break
			}
			if t := strings.TrimSpace(m); t != "" {
				msg = append(msg, t)
			}
		}
		return code == 0, strings.Join(msg, " ")
	}
	return false, strings.TrimSpace(out)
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
		_ = a.removeAVD(id)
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
	if hw := s.Hardware; hw != nil {
		// Every value here is one of the enumerations Peripherals.Validate accepts, or a yes/no.
		yn := func(b bool) string {
			if b {
				return "yes"
			}
			return "no"
		}
		cfg["hw.camera.back"], cfg["hw.camera.front"] = hw.CameraBack, hw.CameraFront
		cfg["hw.gps"], cfg["hw.battery"], cfg["hw.keyboard"] = yn(hw.GPS), yn(hw.Battery), yn(hw.Keyboard)
		cfg["hw.audioInput"], cfg["hw.audioOutput"] = yn(hw.Audio), yn(hw.Audio)
		cfg["hw.initialOrientation"] = hw.Orientation
		cfg["hw.lcd.vsync"] = strconv.Itoa(hw.RefreshHz)
		for sensor, keys := range avdSensorKeys {
			for _, k := range keys {
				cfg[k] = yn(hw.HasSensor(sensor))
			}
		}
	}
	if err := writeINI(filepath.Join(dir, "config.ini"), cfg); err != nil {
		return err
	}
	return writeINI(filepath.Join(a.avdHome(), avdName(id)+".ini"),
		map[string]string{"avd.ini.encoding": "UTF-8", "path": dir, "target": "android-" + api})
}

// avdSensorKeys maps template sensors to the emulator's hardware properties.
var avdSensorKeys = map[string][]string{
	"accelerometer": {"hw.accelerometer", "hw.sensors.orientation"},
	"gyroscope":     {"hw.gyroscope"},
	"proximity":     {"hw.sensors.proximity"},
	"magnetometer":  {"hw.sensors.magnetic_field"},
	"light":         {"hw.sensors.light"},
	"pressure":      {"hw.sensors.pressure"},
	"humidity":      {"hw.sensors.humidity"},
	"temperature":   {"hw.sensors.temperature"},
}

// renameAVD writes the <AVD home>/df-<id>.ini pointer for a copied AVD and renames it inside config.ini.
func (a *Adapter) renameAVD(id, img, dir string) error {
	api := reImage.FindStringSubmatch(img)[1]
	cfg := filepath.Join(dir, "config.ini")
	b, err := os.ReadFile(cfg)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	for i, l := range lines {
		switch k, _, _ := strings.Cut(l, "="); k {
		case "AvdId", "avd.ini.displayname":
			lines[i] = k + "=" + avdName(id)
		}
	}
	if err := os.WriteFile(cfg, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return writeINI(filepath.Join(a.avdHome(), avdName(id)+".ini"),
		map[string]string{"avd.ini.encoding": "UTF-8", "path": dir, "target": "android-" + api})
}

// retargetSnapshots rewrites the AVD name (and so its folder path) recorded in each quick-boot snapshot of
// a copied AVD, so the emulator accepts the snapshot instead of cold booting. snapshot.pb is a protobuf whose
// strings carry length prefixes, so this is done only when the names have the same length, which holds for
// DroidFleet device ids (UUIDs). Otherwise nothing changes and the copy cold boots once.
func retargetSnapshots(avdDir, from, to string) error {
	if len(from) != len(to) || from == to {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(avdDir, "snapshots", "*", "hardware.ini"))
	pbs, _ := filepath.Glob(filepath.Join(avdDir, "snapshots", "*", "snapshot.pb"))
	for _, f := range append(files, pbs...) {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		// Write a new file: the old one may share blocks with the template (copy-on-write clone).
		tmp := f + ".tmp"
		if err := os.WriteFile(tmp, bytes.ReplaceAll(b, []byte(from), []byte(to)), 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, f); err != nil {
			return err
		}
	}
	return nil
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

func (a *Adapter) removeAVD(id string) error {
	if err := removeAll(filepath.Join(a.avdHome(), avdName(id)+".avd")); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(a.avdHome(), avdName(id)+".ini")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// removeAll removes path, retrying for up to 30 seconds. Windows refuses to delete a file another process
// still has open, and an emulator's helper processes can keep its files open for a moment after it stopped
// (seen on a hosted Windows runner); elsewhere the first attempt succeeds.
func removeAll(path string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := os.RemoveAll(path)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// online reports whether adb sees the device as attached.
func (a *Adapter) online(ctx context.Context, port int) bool {
	devs, err := adbx.Devices(ctx, a.runner())
	return err == nil && devs[serial(port)] == "device"
}

// waitGone waits until the emulator on port has really exited: adb no longer lists it, in any state, and its
// console port is closed. On Windows emulator.exe is a launcher that returns as soon as it is told to quit,
// while the VM process goes on saving its quick-boot snapshot, so the launcher exiting is not enough.
func (a *Adapter) waitGone(ctx context.Context, port int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		devs, err := adbx.Devices(ctx, a.runner())
		_, listed := devs[serial(port)]
		if err == nil && !listed && !consoleOpen(port) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// consoleOpen reports whether something listens on the emulator console port (loopback only).
func consoleOpen(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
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
	return a.start(ctx, id, false)
}

// SetFreshStart turns "fresh on every start" on or off for a device. It applies from the next start.
func (a *Adapter) SetFreshStart(id string, on bool) error {
	if err := adapters.ValidID("fresh_start", id); err != nil {
		return err
	}
	m, err := a.readMeta(id)
	if err != nil {
		return err
	}
	if m.Fresh == on {
		return nil
	}
	m.Fresh = on
	if err := a.writeMeta(m); err != nil {
		return adapters.Errf(adapters.CodeInternal, "fresh_start", "metadata: %v", err)
	}
	return nil
}

// start boots the device. A fresh device is started with -no-snapshot-save, so its quick-boot snapshot (and
// with it the disk state it points at) stays as it was, unless save is set (the scrub after a clone or reset
// must keep its result).
func (a *Adapter) start(ctx context.Context, id string, save bool) (adapters.Observed, error) {
	o, err := a.Inspect(ctx, id)
	if err != nil || o.State == adapters.StateRunning {
		return o, err
	}
	m, _ := a.readMeta(id)
	if a.running(id) == nil {
		// The device's previous VM may still be exiting (Windows: after its launcher returned).
		a.waitGone(ctx, m.Port, 90*time.Second)
		args := []string{"-avd", avdName(id), "-port", strconv.Itoa(m.Port), "-no-window", "-no-audio", "-no-boot-anim",
			"-gpu", a.o.GPU, "-no-metrics"}
		if m.Fresh && !save {
			args = append(args, "-no-snapshot-save")
		}
		p, err := a.runner().Start("emulator", filepath.Join(a.devDir(id), "emulator.log"), args...)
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
	dev := &adbx.ADB{R: a.runner(), Serial: serial(m.Port)}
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
	if err := applyScreen(bctx, dev, m.Spec.Hardware); err != nil {
		return a.inspectOr(ctx, id, err)
	}
	// Conditions set during an earlier run end when the device stops.
	if err := dev.ResetConditions(bctx); err != nil {
		return a.inspectOr(ctx, id, adapters.Errf(adapters.CodeUnavailable, "start", "reset conditions: %v", err))
	}
	return a.Inspect(ctx, id)
}

// SetConditions changes a running emulator's network, battery, location or rotation.
func (a *Adapter) SetConditions(ctx context.Context, id string, c adapters.Conditions) error {
	d, err := a.adb(ctx, "conditions", id)
	if err != nil {
		return err
	}
	return d.ApplyConditions(ctx, c, true)
}

// applyScreen sets what the emulator's config cannot: the navigation mode and the display cutout. Both are
// Android overlay settings, applied at every start (a fresh device forgets them).
func applyScreen(ctx context.Context, dev *adbx.ADB, hw *adapters.Peripherals) error {
	if hw == nil {
		return nil
	}
	if err := dev.SetNavigation(ctx, hw.Navigation); err != nil {
		return adapters.Errf(adapters.CodeUnavailable, "start", "set navigation: %v", err)
	}
	if err := dev.SetCutout(ctx, hw.Cutout); err != nil {
		return adapters.Errf(adapters.CodeUnavailable, "start", "set display cutout: %v", err)
	}
	// hw.initialOrientation alone leaves the screen in portrait.
	if err := dev.SetRotation(ctx, hw.Orientation); err != nil {
		return adapters.Errf(adapters.CodeUnavailable, "start", "set orientation: %v", err)
	}
	return nil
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

// Stop saves the device's quick-boot snapshot (not for a fresh device), shuts the emulator down through its
// console, and kills it if it does not exit in time.
func (a *Adapter) Stop(ctx context.Context, id string) (adapters.Observed, error) {
	return a.stop(ctx, id, false)
}

// stop: forceSave saves even a fresh device (the scrub after a clone or reset), and makes a failed save an
// error. The emulator's own save on exit is not enough: it is skipped without an error when the emulator ran
// only a few seconds ("Not saving state: emulator ran for just N ms"), which a snapshot start makes common.
func (a *Adapter) stop(ctx context.Context, id string, forceSave bool) (adapters.Observed, error) {
	m, err := a.readMeta(id)
	if err != nil {
		return adapters.Observed{}, err
	}
	p := a.running(id)
	var saveErr error
	if a.online(ctx, m.Port) {
		// Record signed-in accounts while Android is still up: a device with accounts cannot be a template.
		if n, err := a.accounts(ctx, m.Port); err == nil {
			m.Accounts, m.AccountsChecked = n, true
			_ = a.writeMeta(m)
		}
		if !m.Fresh || forceSave {
			saveErr = a.saveSnapshot(ctx, m.Port)
		}
		_, _ = a.runner().Run(ctx, "adb", "-s", serial(m.Port), "emu", "kill")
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
	}
	a.waitGone(ctx, m.Port, 90*time.Second)
	if saveErr != nil && forceSave {
		return a.inspectOr(ctx, id, adapters.Errf(adapters.CodeUnavailable, "stop", "save snapshot: %v", saveErr))
	}
	return a.Inspect(ctx, id)
}

// saveSnapshot saves the running emulator's state as its quick-boot snapshot. The console answers "OK", or
// "KO: <reason>".
func (a *Adapter) saveSnapshot(ctx context.Context, port int) error {
	sctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, err := a.runner().Run(sctx, "adb", "-s", serial(port), "emu", "avd", "snapshot", "save", "default_boot")
	if err != nil {
		return err
	}
	if out := strings.TrimSpace(string(res.Stdout)); strings.Contains(out, "KO") {
		return fmt.Errorf("%s", out)
	}
	return nil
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
	if err := a.removeAVD(id); err != nil {
		return adapters.Errf(adapters.CodeInternal, "delete", "%v", err)
	}
	if err := removeAll(a.devDir(id)); err != nil {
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
	return &adbx.ADB{R: a.runner(), Serial: o.Endpoint}, nil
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

var reAccounts = regexp.MustCompile(`(?m)^\s*Accounts:\s*([0-9]+)`)

// accounts returns how many accounts Android's account manager holds (for every user).
func (a *Adapter) accounts(ctx context.Context, port int) (int, error) {
	res, err := a.runner().Run(ctx, "adb", "-s", serial(port), "shell", "dumpsys", "account")
	if err != nil {
		return 0, err
	}
	ms := reAccounts.FindAllStringSubmatch(string(res.Stdout), -1)
	if len(ms) == 0 {
		return 0, fmt.Errorf("no account count in dumpsys output")
	}
	n := 0
	for _, m := range ms {
		v, _ := strconv.Atoi(m[1])
		n += v
	}
	return n, nil
}

func (a *Adapter) templateDir(snapID string) string {
	return filepath.Join(a.o.DataDir, "templates", snapID)
}

// Snapshot saves stopped device id as template snapID: a copy-on-write copy of its AVD (apps, settings and
// the quick-boot state) that stays valid if the device is deleted. Only clean devices qualify: no accounts
// signed in when it was last stopped here (PRD F11, no copied credentials).
func (a *Adapter) Snapshot(ctx context.Context, id, snapID string) error {
	if err := adapters.ValidID("snapshot", snapID); err != nil {
		return err
	}
	o, err := a.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if o.State != adapters.StateStopped {
		return adapters.Errf(adapters.CodeConflict, "snapshot", "stop the device before taking a snapshot")
	}
	m, _ := a.readMeta(id)
	if !m.AccountsChecked {
		return adapters.Errf(adapters.CodeConflict, "snapshot", "start and stop the device once in DroidFleet so it can be checked for signed-in accounts")
	}
	if m.Accounts > 0 {
		return adapters.Errf(adapters.CodeConflict, "snapshot",
			"the device is signed in to %d account(s) (for example Google): remove them in Android Settings before making a template, so no credentials are copied", m.Accounts)
	}
	dir := a.templateDir(snapID)
	if _, err := os.Stat(filepath.Join(dir, "template.json")); err == nil {
		return nil // idempotent
	}
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return adapters.Errf(adapters.CodeInternal, "snapshot", "%v", err)
	}
	if err := copyTree(filepath.Join(a.avdHome(), avdName(id)+".avd"), filepath.Join(dir, "avd")); err != nil {
		_ = os.RemoveAll(dir)
		return adapters.Errf(adapters.CodeInternal, "snapshot", "copy: %v", err)
	}
	b, _ := json.Marshal(template{ID: snapID, Source: id, Spec: m.Spec, Image: m.Image})
	if err := os.WriteFile(filepath.Join(dir, "template.json"), b, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return adapters.Errf(adapters.CodeInternal, "snapshot", "%v", err)
	}
	return nil
}

// Restore makes device id a fresh copy of template snapID: a new device (clone) or, for an existing one,
// a reset that discards everything since. The copy boots once so every user-installed app's data is
// cleared (apps stay installed, sessions do not carry over), then stops. The device ends stopped.
func (a *Adapter) Restore(ctx context.Context, id, snapID string) (adapters.Observed, error) {
	if err := adapters.ValidID("restore", id); err != nil {
		return adapters.Observed{}, err
	}
	if err := adapters.ValidID("restore", snapID); err != nil {
		return adapters.Observed{}, err
	}
	var t template
	b, err := os.ReadFile(filepath.Join(a.templateDir(snapID), "template.json"))
	if err != nil || json.Unmarshal(b, &t) != nil || t.ID != snapID {
		return adapters.Observed{}, adapters.Errf(adapters.CodeNotFound, "restore", "template %s not found on this worker", snapID)
	}
	m, err := a.readMeta(id)
	switch {
	case err == nil: // reset an existing device
		if o, _ := a.Inspect(ctx, id); o.State != adapters.StateStopped {
			if _, err := a.Stop(ctx, id); err != nil {
				return adapters.Observed{}, err
			}
		}
		if err := a.removeAVD(id); err != nil {
			return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "restore", "remove old files: %v", err)
		}
	default: // clone into a new device
		a.mu.Lock()
		port, perr := a.allocPort()
		if perr == nil {
			perr = os.MkdirAll(a.devDir(id), 0o700)
		}
		a.mu.Unlock()
		if perr != nil {
			return adapters.Observed{}, adapters.Errf(adapters.CodeUnavailable, "restore", "%v", perr)
		}
		m = meta{ID: id, Port: port}
	}
	m.Spec, m.Image, m.Template = t.Spec, t.Image, snapID
	m.Accounts, m.AccountsChecked = 0, false
	dir := filepath.Join(a.avdHome(), avdName(id)+".avd")
	if err := copyTree(filepath.Join(a.templateDir(snapID), "avd"), dir); err != nil {
		_ = a.removeAVD(id)
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "restore", "copy: %v", err)
	}
	// Point the copy at its own name. Only the name lines of config.ini change: rewriting the hardware
	// settings would invalidate the copied quick-boot snapshot and force a cold boot.
	if err := a.renameAVD(id, t.Image, dir); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "restore", "avd files: %v", err)
	}
	if err := retargetSnapshots(dir, avdName(t.Source), avdName(id)); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "restore", "snapshots: %v", err)
	}
	if err := a.writeMeta(m); err != nil {
		return adapters.Observed{}, adapters.Errf(adapters.CodeInternal, "restore", "metadata: %v", err)
	}
	if err := a.scrub(ctx, id); err != nil {
		return a.inspectOr(ctx, id, err)
	}
	return a.Inspect(ctx, id)
}

// scrub boots a fresh copy once and clears the data of every user-installed app, then stops it (which also
// records its account count). Without this, app sign-ins in the template would be copied to every clone.
func (a *Adapter) scrub(ctx context.Context, id string) error {
	if _, err := a.start(ctx, id, true); err != nil {
		return err
	}
	m, _ := a.readMeta(id)
	res, err := a.runner().Run(ctx, "adb", "-s", serial(m.Port), "shell", "pm", "list", "packages", "-3")
	if err != nil {
		_, _ = a.stop(ctx, id, true)
		return adapters.Errf(adapters.CodeUnavailable, "restore", "list apps: %v", err)
	}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		pkg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "package:"))
		if pkg == "" || adapters.ValidPackage("restore", pkg) != nil {
			continue
		}
		if _, err := a.runner().Run(ctx, "adb", "-s", serial(m.Port), "shell", "pm", "clear", pkg); err != nil {
			_, _ = a.stop(ctx, id, true)
			return adapters.Errf(adapters.CodeUnavailable, "restore", "clear %s: %v", pkg, err)
		}
	}
	_, err = a.stop(ctx, id, true)
	return err
}

// DeleteTemplate removes a template's files.
func (a *Adapter) DeleteTemplate(snapID string) error {
	if err := adapters.ValidID("delete_template", snapID); err != nil {
		return err
	}
	return removeAll(a.templateDir(snapID))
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
