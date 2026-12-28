package main

import (
	"testing"

	"trainapp/railway/ops"
)

func TestPlannedStand(t *testing.T) {
	for _, tt := range []struct {
		name string
		sp   *ops.SchedulePoint
		want float64
		ok   bool
	}{
		{"timed stop", ops.NewArrDepPoint("TMV", 343, 345, "2"), 2, true},
		{"timed stop, longer minimum dwell", ops.NewArrDepPoint("TMV", 343, 345, "2").WithMinDwell(3), 3, true},
		{"stop with a dwell", ops.NewStopPoint("TMV", 5, "2"), 5, true},
		{"timed stop without an arrival", ops.NewArrDepPoint("TMV", -1, 345, "2"), 0, false},
	} {
		got, ok := plannedStand(tt.sp)
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("%s: plannedStand = %g, %v, want %g, %v", tt.name, got, ok, tt.want, tt.ok)
		}
	}
}
