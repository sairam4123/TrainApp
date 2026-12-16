package sim_test

import (
	"fmt"
	"log/slog"
	"math/rand/v2"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
)

// events records every event the sim runs, with its time and track.
type events []des.Event[ops.RailwayEvent]

func (e *events) Logged(slog.Level, string, []slog.Attr)    {}
func (e *events) AfterEvent(ev des.Event[ops.RailwayEvent]) { *e = append(*e, ev) }

func (e events) count(typ ops.RailwayEvent) int {
	n := 0
	for _, ev := range e {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

// In the junction world the north and east legs both leave JCT eastward, so
// EJN -> NJN reverses at MID. reverseRun runs one such train, long and
// braking on the IR profile, with or without precedence, checking its body
// after every event, and returns the train, the sim and the run's events.
func reverseRun(t *testing.T, precedence bool, reversalMin float64) (*ops.Train, *sim.Sim, events) {
	t.Helper()
	cfg, err := sim.LoadPriorityConfig("../../profiles/ir.json")
	if err != nil {
		t.Fatal(err)
	}
	if !precedence {
		cfg.Precedence = nil
	}
	tr := &ops.Train{Name: "Turn", Number: "R1", Class: "Passenger", MaxSpeed: units.KMPH(100), Stock: &ops.Stock{ReversalMin: &reversalMin}}
	tr.AddSchedule(ops.NewStopPoint("EJN", 3, "1").SetEntryTime(1))
	mid := ops.NewStopPoint("MID", 2, "1")
	mid.Reverse = true
	tr.AddSchedule(mid)
	tr.AddSchedule(ops.NewStopPoint("NJN", 3, "1"))

	s := &sim.Sim{OutputDir: t.TempDir(), Priorities: cfg}
	s.SetWorld(worlds.BuildJunctionWorld(2))
	if err := s.AddTrain(tr); err != nil {
		t.Fatal(err)
	}
	log := &events{}
	s.Observer = sim.Observers{newBodyCheck(t, s, []*ops.Train{tr}), log}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	assertAllExitedAndClean(t, s)
	if last := tr.Schedule()[2]; !last.Arrived() {
		t.Errorf("never reached NJN")
	}
	return tr, s, *log
}

func TestReverseAtJunction(t *testing.T) {
	for _, prec := range []bool{false, true} {
		t.Run(fmt.Sprintf("precedence %v", prec), func(t *testing.T) {
			tr, _, log := reverseRun(t, prec, 12)
			mid := tr.Schedule()[1]
			if !mid.Departed() {
				t.Fatal("never left MID")
			}
			// it stands its reversal time, not the 2 min dwell
			if stood := mid.ActDeptTime - mid.ActArrTime; stood < 12 {
				t.Errorf("stood %.2f min at MID, want at least its reversal_min 12", stood)
			}
			if n := log.count(ops.TrainReversed); n != 1 {
				t.Errorf("%d TRAIN_REVERSE events, want 1", n)
			}
		})
	}
}

// Setting off from where its rear was, a reversed train runs the rest of its
// platform track before its front enters the next: no faster than the
// track's limit allows.
func TestReversedTrainRunsTheRestOfItsTrack(t *testing.T) {
	tr, s, log := reverseRun(t, false, 0)
	mid := tr.Schedule()[1]
	stn, _ := s.World().GetStation("MID")
	var pf *infra.Platform
	for _, p := range stn.Platforms() {
		if p.PfNo == mid.ActPfNo {
			pf = p
		}
	}
	if pf == nil {
		t.Fatalf("no MID platform %q", mid.ActPfNo)
	}
	rest := float64(pf.Track.Length - tr.Length)
	if rest <= 0 {
		t.Fatalf("MID %s is %v m, the train %v m: nothing to run", pf.PfNo, pf.Track.Length, tr.Length)
	}
	least := rest / float64(min(tr.MaxSpeed, pf.Track.MaxSpeed))
	for _, ev := range log {
		if ev.Type == ops.TrackEntered && ev.Time > mid.ActDeptTime {
			if got := ev.Time - mid.ActDeptTime; got < least {
				t.Errorf("front entered the next track %.3f min after leaving MID, want at least %.3f to run the last %.0f m of %s", got, least, rest, pf.Track)
			}
			return
		}
	}
	t.Error("never entered a track after leaving MID")
}

// Reversing traffic mixed with through traffic on the junction world never
// deadlocks, and every train calls at every stop.
func TestRandomReversalsNeverDeadlock(t *testing.T) {
	routes := [][]ids.StnCode{
		{"EJN", turn("MID"), "NJN"}, {"NJN", turn("MID"), "EJN"},
		{"WJN", "MID", "EJN"}, {"EJN", "MID", "WJN"},
		{"WJN", pass("MID"), "NJN"}, {"NJN", "MID", "WJN"},
		{"WJN", turn("MID"), "WJN"},
	}
	for seed := range uint64(8) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 7))
			var js []journey
			for i := range 12 {
				js = append(js, journey{
					number: fmt.Sprintf("R%02d", i),
					entry:  1 + float64(rng.IntN(90)),
					stops:  routes[rng.IntN(len(routes))],
				})
			}
			s := runJourneys(t, worlds.BuildJunctionWorld(2), js)
			for _, st := range s.Status() {
				for _, sp := range st.Train.Schedule() {
					if !sp.Arrived() {
						t.Errorf("%s never got to %s", st.Train.Number, sp.StnCode)
					}
				}
			}
		})
	}
}

func TestReverseValidation(t *testing.T) {
	cases := map[string]func(tr *ops.Train){
		"on a pass": func(tr *ops.Train) {
			sp := ops.NewPassPoint("MID", -1, "1")
			sp.Reverse = true
			tr.AddSchedule(sp)
			tr.AddSchedule(ops.NewStopPoint("NJN", 3, "1"))
		},
		"on the last point": func(tr *ops.Train) {
			sp := ops.NewStopPoint("MID", 3, "1")
			sp.Reverse = true
			tr.AddSchedule(sp)
		},
	}
	for name, build := range cases {
		tr := &ops.Train{Number: "V", MaxSpeed: units.KMPH(100)}
		tr.AddSchedule(ops.NewStopPoint("EJN", 3, "1").SetEntryTime(1))
		build(tr)
		if err := tr.Validate(); err == nil {
			t.Errorf("reverse %s accepted", name)
		}
	}
}
