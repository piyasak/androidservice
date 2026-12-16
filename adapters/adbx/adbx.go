// Package adbx implements device I/O over ADB for real adapters. Every argument is validated because
// `adb shell` joins arguments into a command line interpreted by the device's shell.
package adbx

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/png" // decode screencap dimensions
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/execx"
)

// ADB wraps the adb binary for one serial.
type ADB struct {
	R      *execx.Runner
	Serial string
}

var (
	reSerial   = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,64}$`)
	reSafeText = regexp.MustCompile(`^[a-zA-Z0-9._@,+=-]*$`)
	keycodes   = map[string]string{"back": "KEYCODE_BACK", "home": "KEYCODE_HOME", "enter": "KEYCODE_ENTER", "recent": "KEYCODE_APP_SWITCH", "del": "KEYCODE_DEL"}
)

// ValidSerial validates an ADB serial (host:port or device serial).
func ValidSerial(s string) bool { return reSerial.MatchString(s) }

func (a *ADB) run(ctx context.Context, args ...string) ([]byte, error) {
	if !ValidSerial(a.Serial) {
		return nil, adapters.Errf(adapters.CodeInvalid, "adb", "invalid serial")
	}
	res, err := a.R.Run(ctx, "adb", append([]string{"-s", a.Serial}, args...)...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, adapters.Errf(adapters.CodeTimeout, "adb", "deadline exceeded")
		}
		return res.Stdout, adapters.Errf(adapters.CodeUnavailable, "adb", "%v", err)
	}
	return res.Stdout, nil
}

// EncodeText converts text for `input text`. Spaces become %s; characters that the remote shell could
// interpret are rejected explicitly rather than escaped.
func EncodeText(s string) (string, error) {
	parts := strings.Split(s, " ")
	for _, p := range parts {
		if !reSafeText.MatchString(p) {
			return "", adapters.Errf(adapters.CodeUnsupported, "input", "text contains characters not supported by adb input (allowed: letters, digits, space and ._@,+=-)")
		}
	}
	return strings.Join(parts, "%s"), nil
}

// Input sends an input event.
func (a *ADB) Input(ctx context.Context, ev adapters.InputEvent) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	var err error
	switch ev.Type {
	case "tap":
		_, err = a.run(ctx, "shell", "input", "tap", strconv.Itoa(ev.X), strconv.Itoa(ev.Y))
	case "swipe":
		_, err = a.run(ctx, "shell", "input", "swipe", strconv.Itoa(ev.X), strconv.Itoa(ev.Y), strconv.Itoa(ev.X2), strconv.Itoa(ev.Y2), strconv.Itoa(ev.DurationMS))
	case "text":
		t, e := EncodeText(ev.Text)
		if e != nil {
			return e
		}
		_, err = a.run(ctx, "shell", "input", "text", t)
	case "key":
		_, err = a.run(ctx, "shell", "input", "keyevent", keycodes[ev.Key])
	}
	return err
}

// Screenshot captures a PNG via exec-out (binary-safe).
func (a *ADB) Screenshot(ctx context.Context) (adapters.Frame, error) {
	b, err := a.run(ctx, "exec-out", "screencap", "-p")
	if err != nil {
		return adapters.Frame{}, err
	}
	cfg, _, derr := image.DecodeConfig(bytes.NewReader(b))
	if derr != nil {
		return adapters.Frame{}, adapters.Errf(adapters.CodeInternal, "screenshot", "invalid PNG from device")
	}
	return adapters.Frame{ContentType: "image/png", Data: b, Width: cfg.Width, Height: cfg.Height}, nil
}

type xmlNode struct {
	ResourceID  string    `xml:"resource-id,attr"`
	Text        string    `xml:"text,attr"`
	ContentDesc string    `xml:"content-desc,attr"`
	Class       string    `xml:"class,attr"`
	Bounds      string    `xml:"bounds,attr"`
	Clickable   string    `xml:"clickable,attr"`
	Password    string    `xml:"password,attr"`
	Enabled     string    `xml:"enabled,attr"`
	Nodes       []xmlNode `xml:"node"`
}

var reBounds = regexp.MustCompile(`^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$`)

func convert(x xmlNode) adapters.UINode {
	n := adapters.UINode{ResourceID: x.ResourceID, Text: x.Text, ContentDesc: x.ContentDesc, Class: x.Class,
		Clickable: x.Clickable == "true", Password: x.Password == "true", Enabled: x.Enabled != "false"}
	if m := reBounds.FindStringSubmatch(x.Bounds); m != nil {
		for i := 0; i < 4; i++ {
			n.Bounds[i], _ = strconv.Atoi(m[i+1])
		}
	}
	for _, c := range x.Nodes {
		n.Children = append(n.Children, convert(c))
	}
	return n
}

// ParseHierarchy parses `uiautomator dump` XML.
func ParseHierarchy(b []byte) (adapters.UINode, error) {
	i := bytes.Index(b, []byte("<?xml"))
	if i < 0 {
		i = bytes.Index(b, []byte("<hierarchy"))
	}
	if i < 0 {
		return adapters.UINode{}, adapters.Errf(adapters.CodeInternal, "ui_tree", "no hierarchy in uiautomator output")
	}
	b = b[i:]
	if j := bytes.LastIndex(b, []byte("</hierarchy>")); j >= 0 {
		b = b[:j+len("</hierarchy>")]
	}
	var h struct {
		Nodes []xmlNode `xml:"node"`
	}
	if err := xml.Unmarshal(b, &h); err != nil {
		return adapters.UINode{}, adapters.Errf(adapters.CodeInternal, "ui_tree", "parse: %v", err)
	}
	root := adapters.UINode{Class: "hierarchy", Enabled: true}
	for _, n := range h.Nodes {
		root.Children = append(root.Children, convert(n))
	}
	return root, nil
}

// UITree dumps the accessibility hierarchy. Right after boot uiautomator sometimes prints an error instead
// of a hierarchy (for example while the UI is not yet idle; seen in 2 of 6 boots on a real emulator), so a
// dump without a hierarchy is tried again, up to three times in all.
func (a *ADB) UITree(ctx context.Context) (adapters.UINode, error) {
	var last []byte
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return adapters.UINode{}, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		b, err := a.run(ctx, "exec-out", "uiautomator", "dump", "/dev/tty")
		if err != nil {
			return adapters.UINode{}, err
		}
		if bytes.Contains(b, []byte("<hierarchy")) {
			return ParseHierarchy(b)
		}
		last = b
	}
	msg := strings.TrimSpace(string(last))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return adapters.UINode{}, adapters.Errf(adapters.CodeInternal, "ui_tree", "no hierarchy in uiautomator output: %q", msg)
}

// Install installs a verified local APK.
func (a *ADB) Install(ctx context.Context, path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, " ;&|$`\\\"'") || !strings.HasSuffix(path, ".apk") {
		return adapters.Errf(adapters.CodeInvalid, "install", "invalid apk path")
	}
	out, err := a.run(ctx, "install", "-r", path)
	if err != nil {
		return err
	}
	if !bytes.Contains(out, []byte("Success")) {
		return adapters.Errf(adapters.CodeUnavailable, "install", "adb install did not report success")
	}
	return nil
}

// Launch starts the package's launcher activity.
func (a *ADB) Launch(ctx context.Context, pkg string) error {
	if err := adapters.ValidPackage("launch", pkg); err != nil {
		return err
	}
	_, err := a.run(ctx, "shell", "monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1")
	return err
}

// ForceStop stops a package.
func (a *ADB) ForceStop(ctx context.Context, pkg string) error {
	if err := adapters.ValidPackage("stop_app", pkg); err != nil {
		return err
	}
	_, err := a.run(ctx, "shell", "am", "force-stop", pkg)
	return err
}

// Booted reports sys.boot_completed.
func (a *ADB) Booted(ctx context.Context) bool {
	out, err := a.run(ctx, "shell", "getprop", "sys.boot_completed")
	return err == nil && strings.TrimSpace(string(out)) == "1"
}

// WaitBoot polls until boot completes or ctx ends.
func (a *ADB) WaitBoot(ctx context.Context) error {
	for {
		if a.Booted(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return adapters.Errf(adapters.CodeTimeout, "start", "device did not finish booting before deadline")
		case <-time.After(2 * time.Second):
		}
	}
}

// Connect attaches adb to a loopback TCP endpoint. Non-loopback endpoints are refused (no public ADB).
func Connect(ctx context.Context, r *execx.Runner, endpoint string) error {
	host, _, ok := strings.Cut(endpoint, ":")
	if !ok || host != "127.0.0.1" || !ValidSerial(endpoint) {
		return adapters.Errf(adapters.CodeInvalid, "connect", "adb endpoints must be on 127.0.0.1")
	}
	res, err := r.Run(ctx, "adb", "connect", endpoint)
	if err != nil {
		return adapters.Errf(adapters.CodeUnavailable, "connect", "%v", err)
	}
	if !bytes.Contains(res.Stdout, []byte("connected")) {
		return adapters.Errf(adapters.CodeUnavailable, "connect", "adb connect failed: %s", strings.TrimSpace(string(res.Stdout)))
	}
	return nil
}

// Devices lists `adb devices` serial -> state.
func Devices(ctx context.Context, r *execx.Runner) (map[string]string, error) {
	res, err := r.Run(ctx, "adb", "devices")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(res.Stdout), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) >= 2 && ValidSerial(f[0]) {
			out[f[0]] = f[1]
		}
	}
	return out, nil
}

var _ = fmt.Sprintf

// Display-cutout emulation overlays shipped with Android, by template cutout kind. Shapes checked on an
// Android 15 emulator: "tall" is a centred 96x48 dp notch, "hole" a punch hole, "corner" a top-right corner.
var cutoutOverlays = map[string]string{
	"notch":      "com.android.internal.display.cutout.emulation.tall",
	"punch_hole": "com.android.internal.display.cutout.emulation.hole",
	"corner":     "com.android.internal.display.cutout.emulation.corner",
}

// Every overlay in Android's display-cutout emulation category ("none" turns them all off).
var allCutoutOverlays = []string{"corner", "double", "hole", "tall", "waterfall"}

// SetNavigation selects gesture or 3-button system navigation through Android's navigation-bar overlays.
func (a *ADB) SetNavigation(ctx context.Context, mode string) error {
	pkg := map[string]string{"gestures": "com.android.internal.systemui.navbar.gestural", "buttons": "com.android.internal.systemui.navbar.threebutton"}[mode]
	if pkg == "" {
		return adapters.Errf(adapters.CodeInvalid, "navigation", "unknown navigation mode")
	}
	_, err := a.run(ctx, "shell", "cmd", "overlay", "enable-exclusive", "--category", pkg)
	return err
}

// SetCutout turns on the display-cutout emulation for a kind, or turns every one off for "none".
func (a *ADB) SetCutout(ctx context.Context, kind string) error {
	if kind == "none" {
		for _, name := range allCutoutOverlays {
			// An overlay that is absent or already off is not an error.
			_, _ = a.run(ctx, "shell", "cmd", "overlay", "disable", "com.android.internal.display.cutout.emulation."+name)
		}
		return nil
	}
	pkg := cutoutOverlays[kind]
	if pkg == "" {
		return adapters.Errf(adapters.CodeInvalid, "cutout", "unknown cutout kind")
	}
	_, err := a.run(ctx, "shell", "cmd", "overlay", "enable-exclusive", "--category", pkg)
	return err
}

// SetRotation locks the screen in portrait or landscape (turns auto-rotate off).
func (a *ADB) SetRotation(ctx context.Context, orientation string) error {
	rot := map[string]string{"portrait": "0", "landscape": "1"}[orientation]
	if rot == "" {
		return adapters.Errf(adapters.CodeInvalid, "rotation", "orientation must be portrait or landscape")
	}
	if _, err := a.run(ctx, "shell", "settings", "put", "system", "accelerometer_rotation", "0"); err != nil {
		return err
	}
	if _, err := a.run(ctx, "shell", "settings", "put", "system", "user_rotation", rot); err != nil {
		return err
	}
	// Launchers ask for portrait, which wins over the user rotation unless the display is fixed to it
	// (checked on an Android 15 emulator: without this a landscape lock stays at ROTATION_0).
	fixed := map[string]string{"portrait": "default", "landscape": "enabled"}[orientation]
	_, err := a.run(ctx, "shell", "cmd", "window", "fixed-to-user-rotation", fixed)
	return err
}

// SetAirplane turns airplane mode on or off (the generic way to take a device offline).
func (a *ADB) SetAirplane(ctx context.Context, on bool) error {
	mode := "disable"
	if on {
		mode = "enable"
	}
	_, err := a.run(ctx, "shell", "cmd", "connectivity", "airplane-mode", mode)
	return err
}

// SetBattery overrides the battery level and charging state the device reports, or hands it back (Reset).
func (a *ADB) SetBattery(ctx context.Context, b adapters.BatteryCondition) error {
	if b.Reset {
		_, err := a.run(ctx, "shell", "dumpsys", "battery", "reset")
		return err
	}
	if b.Level < 0 || b.Level > 100 {
		return adapters.Errf(adapters.CodeInvalid, "battery", "level must be 0..100")
	}
	ac, status := "0", "3" // BatteryManager.BATTERY_STATUS_DISCHARGING
	if b.Charging {
		ac, status = "1", "2" // BATTERY_STATUS_CHARGING
	}
	for _, kv := range [][2]string{{"level", strconv.Itoa(b.Level)}, {"ac", ac}, {"usb", "0"}, {"status", status}} {
		if _, err := a.run(ctx, "shell", "dumpsys", "battery", "set", kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// Emulator console network settings by network profile: speed, then delay (Android Emulator only).
var emuNetwork = map[string][2]string{
	"full": {"full", "none"},
	"lte":  {"lte", "none"},
	"3g":   {"umts", "umts"},
	"edge": {"edge", "edge"},
}

// EmuNetwork shapes the emulator's network to a profile ("offline" is airplane mode, see SetAirplane).
func (a *ADB) EmuNetwork(ctx context.Context, profile string) error {
	v, ok := emuNetwork[profile]
	if !ok {
		return adapters.Errf(adapters.CodeInvalid, "network", "unknown network profile")
	}
	if _, err := a.run(ctx, "emu", "network", "speed", v[0]); err != nil {
		return err
	}
	_, err := a.run(ctx, "emu", "network", "delay", v[1])
	return err
}

// EmuGeoFix sends a GPS fix to the emulator (the console takes longitude first).
func (a *ADB) EmuGeoFix(ctx context.Context, l adapters.Location) error {
	if l.Lat < -90 || l.Lat > 90 || l.Lon < -180 || l.Lon > 180 {
		return adapters.Errf(adapters.CodeInvalid, "location", "out of range")
	}
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }
	_, err := a.run(ctx, "emu", "geo", "fix", f(l.Lon), f(l.Lat))
	return err
}

// ApplyConditions sets each condition in c. Network shaping and GPS fixes go through the emulator console,
// so only an emulator (emulator true) can take them; elsewhere network accepts only "full" and "offline".
func (a *ADB) ApplyConditions(ctx context.Context, c adapters.Conditions, emulator bool) error {
	if errs := c.Validate(); len(errs) > 0 {
		return adapters.Errf(adapters.CodeInvalid, "conditions", "%s", strings.Join(errs, "; "))
	}
	if c.Network != "" {
		if err := a.SetAirplane(ctx, c.Network == "offline"); err != nil {
			return err
		}
		switch {
		case c.Network == "offline":
		case emulator:
			if err := a.EmuNetwork(ctx, c.Network); err != nil {
				return err
			}
		case c.Network != "full":
			return adapters.Unsupported("adb", "conditions", "network shaping needs the Android Emulator")
		}
	}
	if c.Battery != nil {
		if err := a.SetBattery(ctx, *c.Battery); err != nil {
			return err
		}
	}
	if c.Location != nil {
		if !emulator {
			return adapters.Unsupported("adb", "conditions", "setting the location needs the Android Emulator")
		}
		if err := a.EmuGeoFix(ctx, *c.Location); err != nil {
			return err
		}
	}
	if c.Orientation != "" {
		return a.SetRotation(ctx, c.Orientation)
	}
	return nil
}

// ResetConditions undoes conditions a previous run may have left: airplane mode and the battery override
// survive a restart (network shaping does not on an emulator, which restarts at full speed).
func (a *ADB) ResetConditions(ctx context.Context) error {
	if err := a.SetAirplane(ctx, false); err != nil {
		return err
	}
	return a.SetBattery(ctx, adapters.BatteryCondition{Reset: true})
}
