package sim_test

import (
	"fmt"
	"testing"
	"trainapp/railway/ids"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
)

// rakeRun runs, on the junction world, A from EJN to MID, whose rake forms
// B there, back to EJN, with a crossing train C from WJN to NJN by way of MID
// in between. A enters at aEntry; B is due away from MID at bDep. It checks
// the trains' bodies after every event and returns A, B and the events.
func rakeRun(t *testing.T, precedence bool, aEntry, bDep, turnaround float64) (*ops.Train, *ops.Train, events) {
	t.Helper()
	cfg, err := sim.LoadPriorityConfig("../../profiles/ir.json")
	if err != nil {
		t.Fatal(err)
	}
	if !precedence {
		cfg.Precedence = nil
	}
	stock := &ops.Stock{TurnaroundMin: &turnaround}
	a := &ops.Train{Name: "In", Number: "A1", Class: "Passenger", MaxSpeed: units.KMPH(100), Stock: stock, Forms: "B1"}
	a.AddSchedule(ops.NewStopPoint("EJN", 3, "1").SetEntryTime(aEntry))
	a.AddSchedule(ops.NewStopPoint("MID", 2, ""))
	b := &ops.Train{Name: "Out", Number: "B1", Class: "Passenger", MaxSpeed: units.KMPH(100), Stock: stock}
	b.AddSchedule(ops.NewArrDepPoint("MID", bDep-5, bDep, ""))
	b.AddSchedule(ops.NewStopPoint("EJN", 3, "1"))
	c := &ops.Train{Name: "Cross", Number: "C1", Class: "Mail/Express", MaxSpeed: units.KMPH(110)}
	c.AddSchedule(ops.NewStopPoint("WJN", 3, "1").SetEntryTime(aEntry + 2))
	c.AddSchedule(ops.NewPassPoint("MID", -1, ""))
	c.AddSchedule(ops.NewStopPoint("NJN", 3, "1"))
	trains := []*ops.Train{a, b, c}
	if err := ops.CheckLinks(trains); err != nil {
		t.Fatal(err)
	}

	s := &sim.Sim{OutputDir: t.TempDir(), Priorities: cfg}
	s.SetWorld(worlds.BuildJunctionWorld(2))
	for _, tr := range trains {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	log := &events{}
	s.Observer = sim.Observers{newBodyCheck(t, s, trains), log}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	assertAllExitedAndClean(t, s)
	if got := s.FormedFrom(b); got != "A1" {
		t.Errorf("B1 formed from %q, want A1", got)
	}
	return a, b, *log
}

// A's rake stays on its platform at MID and leaves as B, back the way it
// came: B never enters from the edge of the world, stands until its own
// departure, and takes A's platform.
func TestRakeFormsTrain(t *testing.T) {
	for _, prec := range []bool{false, true} {
		t.Run(fmt.Sprintf("precedence %v", prec), func(t *testing.T) {
			a, b, log := rakeRun(t, prec, 1, 40, 10)
			last, first := a.Schedule()[1], b.Schedule()[0]
			if !last.Arrived() || !b.Schedule()[1].Arrived() {
				t.Fatal("the rake did not run both trains to their ends")
			}
			if first.ActPfNo != last.ActPfNo {
				t.Errorf("B1 left MID from platform %s, A1 arrived on %s", first.ActPfNo, last.ActPfNo)
			}
			if first.ActDeptTime < 40-1e-9 {
				t.Errorf("B1 left MID at %.2f, before its time 40", first.ActDeptTime)
			}
			if n := log.count(ops.TrainForms); n != 1 {
				t.Errorf("%d TRAIN_FORMS events, want 1", n)
			}
			for _, ev := range log {
				if ev.Type == ops.WorldEntered && ev.TrainID == "B1" {
					t.Error("B1 entered the world from its edge")
				}
			}
		})
	}
}

// A late A makes B late: B leaves no sooner than A's arrival plus B's
// turnaround.
func TestLateRakeMakesTrainLate(t *testing.T) {
	a, b, _ := rakeRun(t, true, 30, 40, 15)
	arr := a.Schedule()[1].ActArrTime
	dep := b.Schedule()[0].ActDeptTime
	if dep < arr+15-1e-9 {
		t.Errorf("B1 left at %.2f, A1 arrived at %.2f: want a 15 min turnaround", dep, arr)
	}
	if dep <= 40 {
		t.Errorf("B1 left on time at %.2f despite its rake arriving at %.2f", dep, arr)
	}
}

func TestCheckLinks(t *testing.T) {
	mk := func(number, forms string, stns ...string) *ops.Train {
		tr := &ops.Train{Number: number, MaxSpeed: units.KMPH(100), Forms: forms}
		for i, stn := range stns {
			sp := ops.NewStopPoint(ids.StnCode(stn), 2, "")
			if i == 0 {
				sp.SetEntryTime(1)
			}
			tr.AddSchedule(sp)
		}
		return tr
	}
	for _, c := range []struct {
		name   string
		trains []*ops.Train
		ok     bool
	}{
		{"fine", []*ops.Train{mk("A", "B", "X", "Y"), mk("B", "", "Y", "X")}, true},
		{"unknown", []*ops.Train{mk("A", "Z", "X", "Y")}, false},
		{"elsewhere", []*ops.Train{mk("A", "B", "X", "Y"), mk("B", "", "X", "Y")}, false},
		{"twice", []*ops.Train{mk("A", "C", "X", "Y"), mk("B", "C", "X", "Y"), mk("C", "", "Y", "X")}, false},
		{"circle", []*ops.Train{mk("A", "B", "X", "Y"), mk("B", "A", "Y", "X")}, false},
	} {
		if err := ops.CheckLinks(c.trains); (err == nil) != c.ok {
			t.Errorf("%s: CheckLinks = %v", c.name, err)
		}
	}
}

// With one platform at each terminus, a train for EJN must not be let onto
// the single line while the rake standing there is still to leave as
// another train: the deadlock check sees A's stops run on into B's.
func TestRakeAtFullTerminusNeverDeadlocks(t *testing.T) {
	for _, prec := range []bool{false, true} {
		for _, gap := range []float64{0, 3, 8, 15} {
			t.Run(fmt.Sprintf("precedence %v gap %v", prec, gap), func(t *testing.T) {
				cfg, err := sim.LoadPriorityConfig("../../profiles/ir.json")
				if err != nil {
					t.Fatal(err)
				}
				if !prec {
					cfg.Precedence = nil
				}
				a := &ops.Train{Number: "A2", Class: "Passenger", MaxSpeed: units.KMPH(100), Forms: "B2"}
				a.AddSchedule(ops.NewStopPoint("WJN", 2, "").SetEntryTime(1))
				a.AddSchedule(ops.NewPassPoint("MID", -1, ""))
				a.AddSchedule(ops.NewStopPoint("EJN", 2, ""))
				b := &ops.Train{Number: "B2", Class: "Passenger", MaxSpeed: units.KMPH(100)}
				b.AddSchedule(ops.NewArrDepPoint("EJN", 25, 30, ""))
				b.AddSchedule(ops.NewStopPoint("MID", 2, ""))
				b.AddSchedule(ops.NewStopPoint("WJN", 2, ""))
				d := &ops.Train{Number: "D2", Class: "Mail/Express", MaxSpeed: units.KMPH(110)}
				d.AddSchedule(ops.NewStopPoint("WJN", 2, "").SetEntryTime(10 + gap))
				d.AddSchedule(ops.NewStopPoint("MID", 2, ""))
				d.AddSchedule(ops.NewStopPoint("EJN", 2, ""))
				trains := []*ops.Train{a, b, d}
				s := &sim.Sim{OutputDir: t.TempDir(), Priorities: cfg}
				s.SetWorld(worlds.BuildJunctionWorld(1))
				for _, tr := range trains {
					if err := s.AddTrain(tr); err != nil {
						t.Fatal(err)
					}
				}
				s.Observer = newBodyCheck(t, s, trains)
				if err := s.Init(); err != nil {
					t.Fatal(err)
				}
				if err := s.Run(); err != nil {
					t.Fatal(err)
				}
				assertAllExitedAndClean(t, s)
			})
		}
	}
}
