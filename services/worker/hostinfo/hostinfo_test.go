package hostinfo

import "testing"

// Every supported host must report real memory, or a real engine gets no schedulable capacity.
func TestMeasureReportsMemory(t *testing.T) {
	r := Measure(t.TempDir(), 20)
	if r.MemTotalMB <= 0 || r.SchedulableMemMB != r.MemTotalMB*80/100 || r.CPUCount <= 0 {
		t.Fatalf("resources: %+v", r)
	}
}
