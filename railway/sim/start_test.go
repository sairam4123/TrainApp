package sim_test

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
	tm "trainapp/worlds/templates"
)

// startRun runs trains over world, some of which start at in-between
// stations, checking their bodies after every event, and that all finish.
func startRun(t *testing.T, world *infra.World, cfg *sim.PriorityConfig, trains ...*ops.Train) events {
	t.Helper()
	s := &sim.Sim{OutputDir: t.TempDir(), Priorities: cfg}
	s.SetWorld(world)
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
	return *log
}

func bothWays(t *testing.T, f func(t *testing.T, cfg *sim.PriorityConfig)) {
	for _, prec := range []bool{false, true} {
		t.Run(fmt.Sprintf("precedence %v", prec), func(t *testing.T) {
			cfg := precedenceConfig()
			if !prec {
				cfg = nil
			}
			f(t, cfg)
		})
	}
}

// initErr is why the sim refuses the trains before the run.
func initErr(t *testing.T, world *infra.World, trains ...*ops.Train) error {
	t.Helper()
	s := &sim.Sim{OutputDir: t.TempDir()}
	s.SetWorld(world)
	for _, tr := range trains {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	return s.Init()
}

// entered is the tracks the train's front entered, in order.
func entered(log events, train string) []*ops.Train {
	var out []*ops.Train
	for _, ev := range log {
		if ev.Type == ops.TrackEntered && ev.TrainID == train {
			out = append(out, ev.Data.(*ops.Train))
		}
	}
	return out
}

func startsAt(log events, train string) (des.Event[ops.RailwayEvent], bool) {
	i := slices.IndexFunc(log, func(ev des.Event[ops.RailwayEvent]) bool { return ev.Type == ops.TrainStarted && ev.TrainID == train })
	if i < 0 {
		return des.Event[ops.RailwayEvent]{}, false
	}
	return log[i], true
}

// Trains start at LPA on the same platform, one each way.
func TestStartEachWayFromOnePlatform(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		trains := braking([]*ops.Train{
			testTrain("E", 20, 60, 5, stop{"LPA", "1", 3, false}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
			testTrain("W", 20, 60, 40, stop{"LPA", "1", 3, false}, stop{"WST", "1", 2, false}),
		})
		log := startRun(t, singleLine(), cfg, trains...)
		for _, tr := range trains {
			first := tr.Schedule()[0]
			if first.ActPfNo != "1" {
				t.Errorf("%s started on platform %q, want 1", tr.Number, first.ActPfNo)
			}
			if first.ActArrTime < first.ArrTime || first.ActArrTime > first.ArrTime+0.01 {
				t.Errorf("%s started at %v, want %v", tr.Number, first.ActArrTime, first.ArrTime)
			}
			if stood := first.ActDeptTime - first.ActArrTime; stood < 3 {
				t.Errorf("%s stood %v min, want its 3 min dwell", tr.Number, stood)
			}
			if _, ok := startsAt(log, tr.Number); !ok {
				t.Errorf("%s has no TRAIN_START", tr.Number)
			}
			// it is never seen running along the platform it starts on
			if n := len(entered(log, tr.Number)); n != len(slices.Collect(viaTracks(tr)))+len(tr.Schedule())-1 {
				t.Errorf("%s entered %d tracks", tr.Number, n)
			}
		}
	})
}

func viaTracks(tr *ops.Train) func(func(string) bool) {
	return func(yield func(string) bool) {
		for _, sp := range tr.Schedule() {
			for _, v := range sp.Via {
				if !yield(v.Track) {
					return
				}
			}
		}
	}
}

// A start on a platform another train stands on takes the other platform;
// with only one there, it waits outside until that is free.
func TestStartWaitsForAPlatform(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		first := testTrain("A", 20, 60, 1, stop{"HLT", "1", 10, false}, stop{"EST", "1", 2, false})
		second := testTrain("B", 20, 60, 3, stop{"HLT", "1", 2, false}, stop{"EST", "2", 2, false})
		startRun(t, singleLine(), cfg, first, second)
		if got, free := second.Schedule()[0].ActArrTime, first.Schedule()[0].ActDeptTime; got < free {
			t.Errorf("B started at %v on HLT's one platform, which A left at %v", got, free)
		}

		a := testTrain("A", 20, 60, 1, stop{"LPA", "1", 20, false}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false})
		b := testTrain("B", 20, 60, 3, stop{"LPA", "1", 2, false}, stop{"HLT", "1", 0, true}, stop{"EST", "2", 2, false})
		startRun(t, singleLine(), cfg, a, b)
		if pf, on, at := b.Schedule()[0].ActPfNo, a.Schedule()[0].ActPfNo, b.Schedule()[0].ActArrTime; pf == on || at > 3.01 {
			t.Errorf("B started on platform %s at %v, want the one A is not on (A is on %s) at 3", pf, at, on)
		}
	})
}

// Trains run through the platform a train starts on, before and after it.
func TestStartAmongThroughTrains(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		trains := braking([]*ops.Train{
			testTrain("X", 50, 100, 1, stop{"WST", "1", 1, false}, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
			testTrain("S", 20, 60, 25, stop{"LPA", "1", 3, false}, stop{"HLT", "1", 2, false}, stop{"EST", "1", 2, false}),
			testTrain("Y", 50, 100, 45, stop{"WST", "1", 1, false}, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "2", 2, false}),
		})
		startRun(t, singleLine(), cfg, trains...)
	})
}

// LPA has two platforms. With W on its way there over the single line, two
// trains starting there to go against it would leave W nowhere to stand and
// none could move, so one of them waits until W is in.
func TestStartThatWouldDeadlockWaits(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		trains := []*ops.Train{
			testTrain("W", 50, 60, 1, stop{"EST", "2", 1, false}, stop{"HLT", "1", 0, true}, stop{"LPA", "2", 2, false}, stop{"WST", "2", 2, false}),
			testTrain("S1", 20, 60, 15, stop{"LPA", "1", 1, false}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
			testTrain("S2", 20, 60, 15, stop{"LPA", "2", 1, false}, stop{"HLT", "1", 0, true}, stop{"EST", "2", 2, false}),
		}
		startRun(t, singleLine(), cfg, trains...)
		in := arrivalAt(trains[0], "LPA")
		first, last := trains[1].Schedule()[0].ActArrTime, trains[2].Schedule()[0].ActArrTime
		if first, last = min(first, last), max(first, last); last < in {
			t.Errorf("S1 and S2 started at %v and %v: want one of them only once W is in at %v", first, last, in)
		}
	})
}

// On the double line a train starts facing the way it is to go, on a track
// it can leave with the signals, and in each direction.
func TestStartOnDoubleLine(t *testing.T) {
	cfg, err := sim.LoadPriorityConfig("../../profiles/ir.json")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(number string, stns ...ids.StnCode) *ops.Train {
		tr := &ops.Train{Name: number, Number: number, Class: "Passenger", MaxSpeed: units.KMPH(100)}
		for i, c := range stns {
			sp := ops.NewPassPoint(c, -1, "")
			if i == 0 || i == len(stns)-1 {
				sp = ops.NewStopPoint(c, 3, "")
			}
			if i == 0 {
				sp.SetEntryTime(5)
			}
			tr.AddSchedule(sp)
		}
		return tr
	}
	world := worlds.BuildTpjKkdiDoubleLineWorld()
	east := mk("E", "PDKT", "NMN", "TYM", "CTND", "KTYR", "KKDI")
	west := mk("W", "PDKT", "VEL", "KRUR", "KRMG", "TPJ")
	log := startRun(t, world, cfg, east, west)
	for _, tr := range []*ops.Train{east, west} {
		if at := tr.Schedule()[0].ActArrTime; at > 5.01 {
			t.Errorf("%s started at %v, want 5", tr.Number, at)
		}
		if _, ok := startsAt(log, tr.Number); !ok {
			t.Errorf("%s has no TRAIN_START", tr.Number)
		}
		for name := range viaTracks(tr) {
			for _, trk := range world.TrackGraph.ListTracks() {
				if trk.Id.String() != name {
					continue
				}
				e, _ := world.TrackGraph.Edge(trk)
				st := infra.Step{Edge: e, From: e.From, To: e.To}
				if tr == west {
					st.From, st.To = st.To, st.From
				}
				if !world.RunsCorrectWay(st) {
					t.Errorf("%s ran over %s against its signals", tr.Number, name)
				}
			}
		}
	}
}

// A start inside an absolute block (PDKT to TYM, through the halt NMN)
// holds it, so a train coming into it waits.
func TestStartInsideAbsoluteBlock(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		world := worlds.BuildTpjKkdiSingleLineWorld()
		s := testTrain("S", 20, 60, 5, stop{"NMN", "", 20, false}, stop{"TYM", "", 0, true}, stop{"CTND", "", 0, true}, stop{"KTYR", "", 0, true}, stop{"KKDI", "", 2, false})
		w := testTrain("W", 20, 100, 6, stop{"PDKT", "", 1, false}, stop{"NMN", "", 0, true}, stop{"TYM", "", 0, true}, stop{"CTND", "", 0, true}, stop{"KTYR", "", 0, true}, stop{"KKDI", "", 2, false})
		startRun(t, world, cfg, s, w)
		if got, free := w.Schedule()[0].ActDeptTime, s.Schedule()[1].ActArrTime; got < free-5 {
			t.Errorf("W left PDKT at %v, with S in the block until about %v", got, free)
		}
	})
}

func emptyWorld(track units.Meters) *infra.World {
	w := &infra.World{}
	w.Init(infra.WorldData{DefaultSwMaxSpeed: units.KMPH(30), DefaultPfMaxSpeed: units.KMPH(50), DefaultSwLength: units.M(100),
		DefaultPfLength: track, DefaultRouteSpeed: units.KMPH(100)})
	return w
}

// shortWorld is a line WST - MID - EST whose platform tracks are track long,
// and MID's platforms of the given lengths.
func shortWorld(t *testing.T, track units.Meters, lengths ...units.Meters) *infra.World {
	t.Helper()
	w := emptyWorld(track)
	var mids []tm.Track
	for i, l := range lengths {
		mids = append(mids, tm.Track{PfNo: fmt.Sprint(i + 1), Length: l, Straight: i == 0})
	}
	station := func(code ids.StnCode, edge string, tracks ...tm.Track) (*infra.TrackPoint, *infra.TrackPoint) {
		a, b, err := tm.Station(w, code, string(code), edge, 0, tracks...)
		if err != nil {
			t.Fatal(err)
		}
		return a, b
	}
	term := []tm.Track{{PfNo: "1", Length: 600, Straight: true}, {PfNo: "2", Length: 600}}
	_, we := station("WST", "W", term...)
	mw, me := station("MID", "", mids...)
	ew, _ := station("EST", "E", term...)
	tm.SingleLine(w, "slA", we, mw, units.KM(5), 2)
	tm.SingleLine(w, "slB", me, ew, units.KM(5), 2)
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	return w
}

// A train is not started at a platform shorter than it while a longer one is
// there, even a busy one; with none long enough it overhangs, holding what
// its tail stands on until it has left.
func TestStartLongerThanThePlatform(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		a := testTrain("A", 20, 60, 1, stop{"MID", "2", 10, false}, stop{"EST", "1", 2, false})
		b := testTrain("B", 20, 60, 3, stop{"MID", "1", 2, false}, stop{"EST", "2", 2, false})
		startRun(t, shortWorld(t, 800, 300, 600), cfg, braking([]*ops.Train{a, b})...)
		if sp := b.Schedule()[0]; sp.ActPfNo != "2" || sp.ActArrTime < a.Schedule()[0].ActDeptTime {
			t.Errorf("B, 400 m long, started on platform %s at %v; want 2, the long one, once A left it at %v", sp.ActPfNo, sp.ActArrTime, a.Schedule()[0].ActDeptTime)
		}

		c := testTrain("C", 20, 60, 1, stop{"MID", "1", 5, false}, stop{"EST", "1", 2, false})
		d := testTrain("D", 20, 60, 1, stop{"WST", "1", 1, false}, stop{"MID", "2", 2, false}, stop{"EST", "2", 2, false})
		var most int
		world := shortWorld(t, 300, 300, 300)
		s := &sim.Sim{OutputDir: t.TempDir(), Priorities: cfg}
		s.SetWorld(world)
		trains := braking([]*ops.Train{c, d})
		for _, tr := range trains {
			if err := s.AddTrain(tr); err != nil {
				t.Fatal(err)
			}
		}
		s.Observer = sim.Observers{newBodyCheck(t, s, trains), after(func(ev des.Event[ops.RailwayEvent]) {
			if ev.Type != ops.TrainStarted {
				return
			}
			most = len(c.Body())
			if head, _ := c.Head(); head.Step.Edge.Track != c.CurrentTrack() || head.Offset != head.Step.Edge.Track.Length {
				t.Errorf("C's front is at %v of %s, want the end of its platform", head.Offset, head.Step.Edge.Track)
			}
			if _, ok := c.Rear(); !ok {
				t.Error("C's rear is outside the world")
			}
		})}
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		assertAllExitedAndClean(t, s)
		if most < 2 {
			t.Errorf("C, 400 m long on 300 m of platform, stood on %d track(s)", most)
		}
	})
}

type after func(des.Event[ops.RailwayEvent])

func (after) Logged(slog.Level, string, []slog.Attr)      {}
func (f after) AfterEvent(ev des.Event[ops.RailwayEvent]) { f(ev) }

// What cannot start is refused before the run, saying which train and where.
func TestStartRefused(t *testing.T) {
	pass := testTrain("P", 20, 60, 1, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false})
	if err := initErr(t, singleLine(), pass); err == nil || !strings.Contains(err.Error(), "train P") || !strings.Contains(err.Error(), "LPA") {
		t.Errorf("a pass at LPA to start with: %v", err)
	}
	// from EJN's leg it can only go on west, and NJN is back east
	stuck := testTrain("Q", 20, 60, 1, stop{"MID", "1", 2, false}, stop{"EJN", "1", 2, false}, stop{"NJN", "1", 2, false})
	if err := initErr(t, junction(), stuck); err == nil || !strings.Contains(err.Error(), "train Q") {
		t.Errorf("no way to make its stops: %v", err)
	}
}

// A state saved before a start, during its first dwell or after carries on
// as the run it was saved from.
func TestRestartAroundAStart(t *testing.T) {
	for name, world := range map[string]func() *infra.World{
		"fits":      singleLine,
		"overhangs": func() *infra.World { return shortWorld(t, 300, 300, 300) },
	} {
		t.Run(name, func(t *testing.T) {
			for _, cfg := range []func() *sim.PriorityConfig{nil, precedenceConfig} {
				states := stateRun{world: world, cfg: cfg, trains: func() []*ops.Train {
					if name == "fits" {
						return braking([]*ops.Train{
							testTrain("S", 20, 60, 6, stop{"LPA", "1", 5, false}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
							testTrain("X", 50, 100, 1, stop{"WST", "1", 1, false}, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "2", 2, false}),
							testTrain("L", 20, 60, 7, stop{"HLT", "1", 2, false}, stop{"LPA", "2", 2, false}, stop{"WST", "2", 2, false}),
						})
					}
					return braking([]*ops.Train{
						testTrain("S", 20, 60, 4, stop{"MID", "1", 5, false}, stop{"EST", "1", 2, false}),
						testTrain("X", 50, 100, 1, stop{"WST", "1", 1, false}, stop{"MID", "2", 0, true}, stop{"EST", "2", 2, false}),
					})
				}}.check(t, 0.7)
				assertSeen(t, states, map[string]func(sim.StateTrain) bool{
					"S still outside": func(st sim.StateTrain) bool { return st.Number == "S" && st.Phase == "outside" },
					"S standing":      func(st sim.StateTrain) bool { return st.Number == "S" && st.Phase == "dwelling" && st.Stop == 0 },
				})
			}
		})
	}
}

// branchWorld is WST - CGL - EST with a branch from AJJ, one track with no
// platform at the world's edge, joining the line west of CGL.
func branchWorld(t *testing.T) *infra.World {
	t.Helper()
	w := emptyWorld(800)
	station := func(code ids.StnCode, edge string, tracks ...tm.Track) (*infra.TrackPoint, *infra.TrackPoint) {
		a, b, err := tm.Station(w, code, string(code), edge, 0, tracks...)
		if err != nil {
			t.Fatal(err)
		}
		return a, b
	}
	two := []tm.Track{{PfNo: "1", Length: 600, Straight: true}, {PfNo: "2", Length: 600}}
	_, we := station("WST", "W", two...)
	_, ae := station("AJJ", "W", tm.Track{PfNo: "T", Straight: true})
	cw, ce := station("CGL", "", two...)
	ew, _ := station("EST", "E", two...)
	toe := w.NewTrackPoint(ids.PointID{StnCode: "JCT", Type: "Tp"})
	main := w.NewTrackPoint(ids.PointID{StnCode: "JCT", Type: "Ma"})
	branch := w.NewTrackPoint(ids.PointID{StnCode: "JCT", Type: "Br"})
	infra.NewSwitch(w, "jctSw", toe, main, branch, infra.SwitchLayout{Legs: infra.West, Lanes: 3})
	tm.SingleLine(w, "slA", we, main, units.KM(5), 2)
	tm.SingleLine(w, "slJ", ae, branch, units.KM(1), 1)
	tm.SingleLine(w, "slC", toe, cw, units.KM(1), 1)
	tm.SingleLine(w, "slB", ce, ew, units.KM(8), 2)
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	return w
}

// A train comes in from a branch the world leaves out, over a small station
// at its edge. With the yard ahead full it waits on the branch, and then runs in.
func TestEntryPointAtInBetweenStation(t *testing.T) {
	bothWays(t, func(t *testing.T, cfg *sim.PriorityConfig) {
		b := testTrain("B", 20, 60, 6, stop{"AJJ", "", 0, true}, stop{"CGL", "", 2, false}, stop{"EST", "1", 2, false})
		one := testTrain("A1", 20, 60, 1, stop{"CGL", "1", 20, false}, stop{"EST", "1", 2, false})
		two := testTrain("A2", 20, 60, 1, stop{"CGL", "2", 25, false}, stop{"EST", "2", 2, false})
		log := startRun(t, branchWorld(t), cfg, braking([]*ops.Train{b, one, two})...)
		if _, ok := startsAt(log, "B"); ok {
			t.Error("B started standing, not from the world's edge")
		}
		if in := b.Schedule()[0].ActArrTime; in > 6.01 {
			t.Errorf("B came in at %v, want 6", in)
		}
		if got, free := b.Schedule()[1].ActArrTime, one.Schedule()[0].ActDeptTime; got < free {
			t.Errorf("B arrived at CGL at %v, with no platform free until %v", got, free)
		}
	})
}
