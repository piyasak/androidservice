package adapters

import (
	"slices"
	"testing"
)

func TestConditionsValidate(t *testing.T) {
	if errs := (Conditions{}).Validate(); len(errs) != 1 {
		t.Fatalf("empty change: %v", errs)
	}
	bad := Conditions{Network: "5g", Battery: &BatteryCondition{Level: 101}, Location: &Location{Lat: 91}, Orientation: "upside"}
	if errs := bad.Validate(); len(errs) != 4 {
		t.Fatalf("want 4 errors, got %v", errs)
	}
	ok := Conditions{Network: "3g", Battery: &BatteryCondition{Level: 15}, Location: &Location{Lat: 13.75, Lon: 100.5}, Orientation: "landscape"}
	if errs := ok.Validate(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := ok.Dimensions(); !slices.Equal(got, []string{CondNetwork, CondBattery, CondLocation, CondOrientation}) {
		t.Fatal(got)
	}
	if got := ok.Unsupported(Capabilities{Conditions: []string{CondBattery, CondOrientation}}); !slices.Equal(got, []string{CondNetwork, CondLocation}) {
		t.Fatal(got)
	}
	if errs := (Conditions{Battery: &BatteryCondition{Level: -1, Reset: true}}).Validate(); len(errs) != 0 {
		t.Fatal("a reset ignores the level", errs)
	}
}

func TestConditionsMerge(t *testing.T) {
	c := Conditions{}.Merge(Conditions{Network: "edge", Battery: &BatteryCondition{Level: 5}})
	c = c.Merge(Conditions{Location: &Location{Lat: 1, Lon: 2}})
	if c.Network != "edge" || c.Battery == nil || c.Battery.Level != 5 || c.Location == nil {
		t.Fatalf("merge kept earlier conditions: %+v", c)
	}
	c = c.Merge(Conditions{Network: "full", Battery: &BatteryCondition{Reset: true}})
	if c.Network != "full" || c.Battery != nil {
		t.Fatalf("reset: %+v", c)
	}
}
