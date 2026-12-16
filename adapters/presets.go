package adapters

// Hardware dimensions an engine can apply to a device. Capabilities.Honors lists those an engine enforces, so
// a client can tell which parts of a profile a device will really get.
const (
	HWCPU     = "cpu"     // number of virtual CPUs
	HWRAM     = "ram"     // memory limit
	HWDisk    = "disk"    // data partition size
	HWDisplay = "display" // width, height and density
)

// HardwarePreset is a typical class of Android device, described by its physical characteristics only. Presets
// are named by class, never by a manufacturer or model, and carry no identity (model, serial, IMEI, build
// fingerprint): DroidFleet devices make tests realistic, they do not pose as a particular phone.
type HardwarePreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	FormFactor  string `json:"form_factor"` // phone | tablet
	CPUCores    int    `json:"cpu_cores"`
	RAMMB       int    `json:"ram_mb"`
	DiskGB      int    `json:"disk_gb"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	DPI         int    `json:"dpi"`
	// Peripherals typical of the class.
	Peripherals Peripherals `json:"peripherals"`
}

// HardwarePresets are the built-in classes. Screen sizes and densities are common values for each class;
// vCPU counts are what the device gets from the host, kept low enough to run several devices at once. Every
// preset fits within the limits of the avd, redroid and mock engines (see TestPresetsFitEngines).
var HardwarePresets = []HardwarePreset{
	{ID: "phone-entry", Name: "Phone — entry level", FormFactor: "phone",
		Description: "Budget phone: 720×1600 screen (about 6.5\"), 2 GB RAM. Finds slow screens and memory pressure.",
		CPUCores:    2, RAMMB: 2048, DiskGB: 8, Width: 720, Height: 1600, DPI: 280,
		Peripherals: phone([]string{"accelerometer", "proximity", "light"}, "notch", 60)},
	{ID: "phone-mid", Name: "Phone — mid range", FormFactor: "phone",
		Description: "The most common shape: 1080×2400 screen (about 6.4\"), 4 GB RAM.",
		CPUCores:    4, RAMMB: 4096, DiskGB: 16, Width: 1080, Height: 2400, DPI: 420,
		Peripherals: phone([]string{"accelerometer", "gyroscope", "proximity", "magnetometer", "light"}, "punch_hole", 90)},
	{ID: "phone-flagship", Name: "Phone — flagship", FormFactor: "phone",
		Description: "High-end phone: 1440×3120 screen (about 6.7\"), 8 GB RAM. Checks layouts at high density.",
		CPUCores:    6, RAMMB: 8192, DiskGB: 16, Width: 1440, Height: 3120, DPI: 560,
		Peripherals: phone([]string{"accelerometer", "gyroscope", "proximity", "magnetometer", "light", "pressure"}, "punch_hole", 120)},
	{ID: "tablet-10", Name: "Tablet — 10 inch", FormFactor: "tablet",
		Description: "10\" tablet: 1200×1920 screen, 4 GB RAM. Checks large-screen layouts.",
		CPUCores:    4, RAMMB: 4096, DiskGB: 16, Width: 1200, Height: 1920, DPI: 240,
		// Many tablets are Wi-Fi only (no GPS) and have no proximity sensor; they are mostly used sideways.
		Peripherals: Peripherals{CameraBack: "emulated", CameraFront: "emulated", Sensors: []string{"accelerometer", "gyroscope", "magnetometer", "light"},
			Battery: true, Audio: true, Orientation: "landscape", Navigation: "gestures", Cutout: "none", RefreshHz: 60}},
}

// phone is the usual phone hardware: both cameras, GPS, battery, audio, gesture navigation, portrait.
func phone(sensors []string, cutout string, hz int) Peripherals {
	return Peripherals{CameraBack: "emulated", CameraFront: "emulated", Sensors: sensors, GPS: true, Battery: true, Audio: true,
		Orientation: "portrait", Navigation: "gestures", Cutout: cutout, RefreshHz: hz}
}

// PresetByID returns the built-in preset with that id.
func PresetByID(id string) (HardwarePreset, bool) {
	for _, p := range HardwarePresets {
		if p.ID == id {
			return p, true
		}
	}
	return HardwarePreset{}, false
}
