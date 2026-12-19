package loop

import (
	"testing"
	"time"
)

// Slots are an interval apart in the order asked for, a loop asking after
// the last slot has passed goes at once, and a nil Release lets every loop
// go at once (#1982).
func TestReleaseSpacesSlots(t *testing.T) {
	release := NewRelease(30 * time.Second)
	for _, step := range []struct {
		name   string
		at     int64
		wantAt int64
	}{
		{"the first goes at once", 1_000, 1_000},
		{"the second an interval later", 1_000, 31_000},
		{"the third an interval after that", 2_000, 61_000},
		{"one asking after the last slot goes at once", 100_000, 100_000},
		{"and the next waits for it", 100_500, 130_000},
	} {
		if got := release.Slot(step.at); got != step.wantAt {
			t.Fatalf("%s: Slot(%d) = %d; want %d", step.name, step.at, got, step.wantAt)
		}
	}
	var none *Release
	if got := none.Slot(5_000); got != 5_000 {
		t.Fatalf("a nil Release gave slot %d; want 5000, at once", got)
	}
}
