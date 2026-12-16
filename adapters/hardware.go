package adapters

import (
	"fmt"
	"slices"
)

// More hardware dimensions an engine can apply (see Capabilities.Honors).
const (
	HWCameras     = "cameras"     // front and back camera present or not
	HWSensors     = "sensors"     // which motion and environment sensors exist
	HWGPS         = "gps"         // location hardware
	HWBattery     = "battery"     // battery hardware
	HWAudio       = "audio"       // microphone and speaker
	HWKeyboard    = "keyboard"    // physical keyboard
	HWOrientation = "orientation" // portrait or landscape at boot
	HWNavigation  = "navigation"  // gesture or 3-button system navigation
	HWCutout      = "cutout"      // display cutout (notch, punch hole, corner)
	HWRefresh     = "refresh"     // display refresh rate
)

// Sensors a template can include.
var SensorNames = []string{"accelerometer", "gyroscope", "proximity", "magnetometer", "light", "pressure", "humidity", "temperature"}

// Allowed values of the enumerated peripheral fields.
var (
	CameraModes      = []string{"none", "emulated"}
	Orientations     = []string{"portrait", "landscape"}
	NavigationModes  = []string{"gestures", "buttons"}
	CutoutKinds      = []string{"none", "notch", "punch_hole", "corner"}
	RefreshRatesHz   = []int{60, 90, 120}
	allPeripheralDim = []string{HWCameras, HWSensors, HWGPS, HWBattery, HWAudio, HWKeyboard, HWOrientation, HWNavigation, HWCutout, HWRefresh}
)

// Peripherals is the part of a hardware template beyond CPU, memory, storage and screen size: what the device
// has and how its screen behaves. Like the rest of a template it describes capabilities only, never an
// identity. A nil *Peripherals in a Spec means the engine's own defaults (devices made before templates had
// peripherals).
type Peripherals struct {
	CameraBack  string   `json:"camera_back"`
	CameraFront string   `json:"camera_front"`
	Sensors     []string `json:"sensors"`
	GPS         bool     `json:"gps"`
	Battery     bool     `json:"battery"`
	Audio       bool     `json:"audio"`
	Keyboard    bool     `json:"keyboard"`
	Orientation string   `json:"orientation"`
	Navigation  string   `json:"navigation"`
	Cutout      string   `json:"cutout"`
	RefreshHz   int      `json:"refresh_hz"`
}

// Validate checks every field against its allowed values and returns each problem. Values reach config files
// and adb arguments, so only these enumerated values are ever accepted.
func (p Peripherals) Validate() []string {
	var out []string
	enum := func(field, v string, allowed []string) {
		if !slices.Contains(allowed, v) {
			out = append(out, fmt.Sprintf("%s must be one of %v", field, allowed))
		}
	}
	enum("camera_back", p.CameraBack, CameraModes)
	enum("camera_front", p.CameraFront, CameraModes)
	enum("orientation", p.Orientation, Orientations)
	enum("navigation", p.Navigation, NavigationModes)
	enum("cutout", p.Cutout, CutoutKinds)
	if !slices.Contains(RefreshRatesHz, p.RefreshHz) {
		out = append(out, fmt.Sprintf("refresh_hz must be one of %v", RefreshRatesHz))
	}
	seen := map[string]bool{}
	for _, s := range p.Sensors {
		if !slices.Contains(SensorNames, s) {
			out = append(out, fmt.Sprintf("unknown sensor %q (known: %v)", s, SensorNames))
		} else if seen[s] {
			out = append(out, fmt.Sprintf("sensor %q listed twice", s))
		}
		seen[s] = true
	}
	return out
}

// HasSensor reports whether the sensor is included.
func (p Peripherals) HasSensor(s string) bool { return slices.Contains(p.Sensors, s) }

// Differences names the peripheral dimensions in which two sets differ.
func (p Peripherals) Differences(q Peripherals) []string {
	var out []string
	add := func(dim string, differ bool) {
		if differ && !slices.Contains(out, dim) {
			out = append(out, dim)
		}
	}
	a, b := slices.Clone(p.Sensors), slices.Clone(q.Sensors)
	slices.Sort(a)
	slices.Sort(b)
	add(HWCameras, p.CameraBack != q.CameraBack || p.CameraFront != q.CameraFront)
	add(HWSensors, !slices.Equal(a, b))
	add(HWGPS, p.GPS != q.GPS)
	add(HWBattery, p.Battery != q.Battery)
	add(HWAudio, p.Audio != q.Audio)
	add(HWKeyboard, p.Keyboard != q.Keyboard)
	add(HWOrientation, p.Orientation != q.Orientation)
	add(HWNavigation, p.Navigation != q.Navigation)
	add(HWCutout, p.Cutout != q.Cutout)
	add(HWRefresh, p.RefreshHz != q.RefreshHz)
	return out
}

// PeripheralDimensions lists every peripheral dimension, in display order.
func PeripheralDimensions() []string { return slices.Clone(allPeripheralDim) }

// Unhonored returns the peripheral dimensions an engine does not apply. With the engine's defaults (nil
// peripherals) nothing is requested, so nothing is unhonored.
func (p *Peripherals) Unhonored(c Capabilities) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, d := range allPeripheralDim {
		if !slices.Contains(c.Honors, d) {
			out = append(out, d)
		}
	}
	return out
}
