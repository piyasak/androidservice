// Package cuttlefish probes for Cuttlefish (crosvm/KVM) prerequisites. Lifecycle management is not
// implemented in this release; all operations return explicit unsupported errors.
package cuttlefish

import (
	"context"
	"os"
	"runtime"

	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/adapters/execx"
)

// Options configure the adapter.
type Options struct {
	HomeDir string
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
		o.Runner = execx.NewRunner([]string{"launch_cvd", "stop_cvd", "adb"}, nil)
	}
	if o.DevRoot == "" {
		o.DevRoot = "/dev"
	}
	return &Adapter{ProbeOnly: adapters.ProbeOnly{Name: adapters.EngineCuttlefish, Reason: "cuttlefish lifecycle is not implemented in this release (probe only)"}, o: o}
}

// Probe reports prerequisites; Supported stays false until lifecycle support ships.
func (a *Adapter) Probe(ctx context.Context) adapters.Capabilities {
	var reasons []string
	if runtime.GOOS != "linux" {
		reasons = append(reasons, "cuttlefish requires Linux")
	}
	if _, err := os.Stat(a.o.DevRoot + "/kvm"); err != nil {
		reasons = append(reasons, "/dev/kvm not present (hardware virtualization unavailable or not exposed; administrator action)")
	}
	for _, b := range []string{"launch_cvd", "stop_cvd", "adb"} {
		if !a.o.Runner.Has(b) {
			reasons = append(reasons, b+" not found in PATH (install cuttlefish host packages)")
		}
	}
	reasons = append(reasons, a.Reason)
	return adapters.Capabilities{Engine: adapters.EngineCuttlefish, Supported: false, Reasons: reasons}
}

var _ adapters.Runtime = (*Adapter)(nil)
