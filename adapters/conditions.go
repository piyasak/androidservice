package adapters

import (
	"context"
	"fmt"
	"math"
	"slices"
)

// Runtime conditions a running device can be put in for testing: network quality, battery, location and
// screen rotation. They change what the device experiences, never what it is (no identity is involved).
const (
	CondNetwork     = "network"
	CondBattery     = "battery"
	CondLocation    = "location"
	CondOrientation = "orientation"
)

// NetworkProfiles are the network qualities a device can be given. "full" is the engine's normal network.
var NetworkProfiles = []string{"full", "lte", "3g", "edge", "offline"}

// Conditions is a change to a running device's conditions. Fields left empty are not changed.
type Conditions struct {
	Network     string            `json:"network,omitempty"`
	Battery     *BatteryCondition `json:"battery,omitempty"`
	Location    *Location         `json:"location,omitempty"`
	Orientation string            `json:"orientation,omitempty"`
}

// BatteryCondition overrides the reported battery. Reset hands the battery back to the device.
type BatteryCondition struct {
	Level    int  `json:"level"`
	Charging bool `json:"charging"`
	Reset    bool `json:"reset,omitempty"`
}

// Location is a GPS fix in decimal degrees.
type Location struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Conditioner is implemented by adapters that can change a running device's conditions.
type Conditioner interface {
	SetConditions(ctx context.Context, id string, c Conditions) error
}

// Dimensions lists the conditions this change sets, in a fixed order.
func (c Conditions) Dimensions() []string {
	var out []string
	if c.Network != "" {
		out = append(out, CondNetwork)
	}
	if c.Battery != nil {
		out = append(out, CondBattery)
	}
	if c.Location != nil {
		out = append(out, CondLocation)
	}
	if c.Orientation != "" {
		out = append(out, CondOrientation)
	}
	return out
}

// Validate returns every problem with the change; an empty change is a problem too.
func (c Conditions) Validate() []string {
	var errs []string
	if len(c.Dimensions()) == 0 {
		errs = append(errs, "no condition given")
	}
	if c.Network != "" && !slices.Contains(NetworkProfiles, c.Network) {
		errs = append(errs, fmt.Sprintf("network must be one of %v", NetworkProfiles))
	}
	if b := c.Battery; b != nil && !b.Reset && (b.Level < 0 || b.Level > 100) {
		errs = append(errs, "battery level must be 0..100")
	}
	if l := c.Location; l != nil {
		if math.IsNaN(l.Lat) || l.Lat < -90 || l.Lat > 90 || math.IsNaN(l.Lon) || l.Lon < -180 || l.Lon > 180 {
			errs = append(errs, "location must be lat -90..90, lon -180..180")
		}
	}
	if c.Orientation != "" && !slices.Contains(Orientations, c.Orientation) {
		errs = append(errs, fmt.Sprintf("orientation must be one of %v", Orientations))
	}
	return errs
}

// Unsupported lists the conditions in this change an engine cannot set.
func (c Conditions) Unsupported(caps Capabilities) []string {
	var out []string
	for _, d := range c.Dimensions() {
		if !slices.Contains(caps.Conditions, d) {
			out = append(out, d)
		}
	}
	return out
}

// Merge applies a change on top of the conditions already set. A battery reset removes the override.
func (c Conditions) Merge(change Conditions) Conditions {
	out := c
	if change.Network != "" {
		out.Network = change.Network
	}
	if b := change.Battery; b != nil {
		if b.Reset {
			out.Battery = nil
		} else {
			v := *b
			out.Battery = &v
		}
	}
	if change.Location != nil {
		v := *change.Location
		out.Location = &v
	}
	if change.Orientation != "" {
		out.Orientation = change.Orientation
	}
	return out
}
