// Package avd probes for the Android Emulator (AVD). Native ARM64 AVD on Apple Silicon is the intended
// macOS path. Lifecycle management is not implemented in this release; operations return unsupported.
package avd

import (
	"context"
	"os"
	"runtime"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/execx"
)

// Options configure the adapter.
type Options struct {
	Runner  *execx.Runner
	DevRoot string
}

// Adapter is probe-only.
type Adapter struct {
	adapters.ProbeOnly
	o Options
}

// New creates the adapter.
func New(o Options) *Adapter {
	if o.Runner == nil {
		o.Runner = execx.NewRunner([]string{"emulator", "avdmanager", "adb"}, nil)
	}
	if o.DevRoot == "" {
		o.DevRoot = "/dev"
	}
	return &Adapter{ProbeOnly: adapters.ProbeOnly{Name: adapters.EngineAVD, Reason: "AVD lifecycle is not implemented in this release (probe only)"}, o: o}
}

// Probe reports prerequisites; Supported stays false until lifecycle support ships.
func (a *Adapter) Probe(ctx context.Context) adapters.Capabilities {
	var reasons []string
	switch runtime.GOOS {
	case "darwin":
		if runtime.GOARCH != "arm64" {
			reasons = append(reasons, "only Apple Silicon (arm64) macOS hosts are targeted")
		}
	case "linux":
		if _, err := os.Stat(a.o.DevRoot + "/kvm"); err != nil {
			reasons = append(reasons, "/dev/kvm not present (emulator acceleration unavailable)")
		}
	default:
		reasons = append(reasons, "unsupported host OS "+runtime.GOOS)
	}
	for _, b := range []string{"emulator", "avdmanager", "adb"} {
		if !a.o.Runner.Has(b) {
			reasons = append(reasons, b+" not found in PATH (install Android SDK command-line tools)")
		}
	}
	reasons = append(reasons, a.Reason)
	return adapters.Capabilities{Engine: adapters.EngineAVD, Supported: false, Reasons: reasons}
}

var _ adapters.Runtime = (*Adapter)(nil)
