package sim

import (
	"slices"
	"testing"
	"trainapp/railway/ops"
	"trainapp/units"
	"trainapp/worlds"
)

// A pass or a halt has no passengers to walk across, so prefer_same_platform
// leaves its order of CGL's tracks alone. A call's it changes.
func TestSamePlatformIsOnlyForCalls(t *testing.T) {
	order := func(prefer bool, cgl *ops.SchedulePoint) []string {
		cfg := &PriorityConfig{Precedence: &PrecedenceConfig{HorizonMin: 60, HeadwayMin: 1, MaxHoldMin: 30, MainLineMaxStayMin: 5, PreferSamePlatform: prefer}}
		s := &Sim{OutputDir: t.TempDir(), Priorities: cfg}
		s.SetWorld(worlds.BuildMsVmDoubleLineWorld())
		tr := &ops.Train{Name: "U", Number: "U", MaxSpeed: units.KMPH(110), Priority: 50}
		tr.AddSchedule(ops.NewStopPoint("KGZ", 2, "1").SetEntryTime(1))
		tr.AddSchedule(cgl)
		tr.AddSchedule(ops.NewStopPoint("SKL", 2, "1"))
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		stn, _ := s.world.GetStation("CGL")
		v, ok := s.prec.project(tr).visitAt(stn)
		if !ok || v.from == nil {
			t.Fatal("U is not projected to reach CGL")
		}
		var out []string
		for _, c := range s.prec.rankCandidates(tr, 1, stn, s.prec.candidates(tr, *v.from, stn), 12) {
			out = append(out, c.pf.PfNo)
		}
		return out
	}
	for _, c := range []struct {
		name    string
		sp      func() *ops.SchedulePoint
		changes bool
	}{
		{"a pass", func() *ops.SchedulePoint { return ops.NewPassPoint("CGL", -1, "4") }, false},
		{"a halt", func() *ops.SchedulePoint { return ops.NewArrDepPoint("CGL", 20, 32, "4").AsHalt() }, false},
		{"a call", func() *ops.SchedulePoint { return ops.NewStopPoint("CGL", 12, "4") }, true},
	} {
		off, on := order(false, c.sp()), order(true, c.sp())
		if len(off) < 3 {
			t.Fatalf("%s: only tracks %v to choose from", c.name, off)
		}
		if slices.Equal(off, on) == c.changes {
			t.Errorf("%s: order %v without the setting, %v with it; want a change: %v", c.name, off, on, c.changes)
		}
	}
}
