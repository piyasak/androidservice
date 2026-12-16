package adapters_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/avd"
	"github.com/piyasak/androidservice/adapters/mock"
	"github.com/piyasak/androidservice/adapters/redroid"
)

// Every preset must fit the fixed limits of each engine that runs real or simulated Android. The vCPU limit
// depends on the host and is checked at placement, so it is left out here.
func TestPresetsFitEngines(t *testing.T) {
	ctx := context.Background()
	caps := []adapters.Capabilities{
		avd.New(avd.Options{DataDir: t.TempDir(), SDKRoot: t.TempDir()}).Probe(ctx),
		redroid.New(redroid.Options{DataDir: t.TempDir()}).Probe(ctx),
		mock.New(mock.Options{}).Probe(ctx),
	}
	seen := map[string]bool{}
	for _, p := range adapters.HardwarePresets {
		if seen[p.ID] {
			t.Fatalf("duplicate preset id %s", p.ID)
		}
		seen[p.ID] = true
		if p.FormFactor != "phone" && p.FormFactor != "tablet" {
			t.Errorf("%s: form factor %q", p.ID, p.FormFactor)
		}
		if got, ok := adapters.PresetByID(p.ID); !ok || !reflect.DeepEqual(got, p) {
			t.Errorf("PresetByID(%s) = %+v, %v", p.ID, got, ok)
		}
		for _, c := range caps {
			c.Supported, c.ABIs, c.MaxCPU, c.AndroidVers = true, []string{"arm64-v8a"}, 0, nil
			s := adapters.Spec{CPUCores: p.CPUCores, RAMMB: p.RAMMB, DiskGB: p.DiskGB, Width: p.Width, Height: p.Height, DPI: p.DPI, ABI: "arm64-v8a"}
			if errs := s.Validate(c); len(errs) > 0 {
				t.Errorf("%s does not fit %s: %v", p.ID, c.Engine, errs)
			}
			if len(c.Honors) == 0 {
				t.Errorf("%s reports no honored hardware dimensions", c.Engine)
			}
		}
	}
	if _, ok := adapters.PresetByID("nope"); ok {
		t.Fatal("unknown preset found")
	}
}

func TestPresetPeripheralsValid(t *testing.T) {
	for _, p := range adapters.HardwarePresets {
		if errs := p.Peripherals.Validate(); len(errs) > 0 {
			t.Errorf("%s: %v", p.ID, errs)
		}
	}
}

func TestPeripheralsValidateRejectsUnknownValues(t *testing.T) {
	bad := adapters.Peripherals{CameraBack: "webcam0", CameraFront: "none", Sensors: []string{"gyroscope", "gyroscope", "x;reboot"},
		Orientation: "upside", Navigation: "gestures", Cutout: "none", RefreshHz: 144}
	errs := bad.Validate()
	if len(errs) != 5 {
		t.Fatalf("want 5 problems (camera, orientation, refresh, duplicate and unknown sensor), got %v", errs)
	}
	mid, _ := adapters.PresetByID("phone-mid")
	tab, _ := adapters.PresetByID("tablet-10")
	if d := mid.Peripherals.Differences(tab.Peripherals); !reflect.DeepEqual(d, []string{"sensors", "gps", "orientation", "cutout", "refresh"}) {
		t.Fatalf("differences: %v", d)
	}
}
