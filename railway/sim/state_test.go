package sim_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
)

// stateRun is a run to save and restart: what makes it afresh each time.
type stateRun struct {
	world  func() *infra.World
	trains func() []*ops.Train
	cfg    func() *sim.PriorityConfig // nil for none
	// setup is done once Init has run, in the original only
	setup func(t *testing.T, s *sim.Sim)
}

func (r stateRun) sim(t *testing.T, start *sim.State) *sim.Sim {
	t.Helper()
	s := &sim.Sim{OutputDir: t.TempDir(), Start: start}
	if r.cfg != nil {
		s.Priorities = r.cfg()
	}
	s.SetWorld(r.world())
	for _, tr := range r.trains() {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

// saved is a state, through JSON and back as a file has it, and how much of
// the original's log had been written when it was saved.
type saved struct {
	st     *sim.State
	logged int
	runs   map[string]running
}

// running is what a viewer is told of where a running train is.
type running struct {
	edgeExit float64
	keys     []sim.Key
	pos      ops.Pointer
}

func runningNow(s *sim.Sim) map[string]running {
	out := map[string]running{}
	for _, st := range s.Status() {
		head, _ := st.Train.Head()
		out[st.Train.Number] = running{st.EdgeExit, st.Keys, ops.Pointer{Offset: head.Offset}}
	}
	return out
}

// saves runs the original, saving every step minutes, and returns the
// states, its log and its trains.
func (r stateRun) saves(t *testing.T, step float64) ([]saved, string, *sim.Sim) {
	t.Helper()
	s := r.sim(t, nil)
	if r.setup != nil {
		r.setup(t, s)
	}
	var out []saved
	ended := false
	for at := 0.0; at < 400; at += step {
		s.SaveStateAt(at, func(st *sim.State, err error) {
			if err != nil {
				if !strings.Contains(err.Error(), "the run ended") {
					t.Fatalf("saving at %.2f: %v", at, err)
				}
				ended = true
				return
			}
			if st.T < at {
				t.Errorf("state for %.3f is of %.3f", at, st.T)
			}
			b, err := json.Marshal(st)
			if err != nil {
				t.Fatal(err)
			}
			back := &sim.State{}
			if err := json.Unmarshal(b, back); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(s.LogPath())
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, saved{back, int(info.Size()), runningNow(s)})
		})
	}
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if !ended {
		t.Fatal("the run outlasted the saves")
	}
	return out, readLog(t, s), s
}

func readLog(t *testing.T, s *sim.Sim) string {
	t.Helper()
	b, err := os.ReadFile(s.LogPath())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// check restarts the run from every state saved, and fails unless each
// restarted run logs the rest of the original, line for line, and leaves its
// trains and decisions as the original did. It returns the states.
func (r stateRun) check(t *testing.T, step float64) []*sim.State {
	t.Helper()
	states, log, orig := r.saves(t, step)
	var out []*sim.State
	for _, sv := range states {
		out = append(out, sv.st)
		s := r.sim(t, sv.st)
		if n := s.StartNotes(); len(n) > 0 {
			t.Errorf("t=%.3f: notes %v on a restart that changes nothing", sv.st.T, n)
		}
		if got := runningNow(s); !reflect.DeepEqual(got, sv.runs) {
			t.Fatalf("t=%.3f: trains restored as %+v, were %+v", sv.st.T, got, sv.runs)
		}
		if err := s.Run(); err != nil {
			t.Fatalf("t=%.3f: %v", sv.st.T, err)
		}
		if want, got := log[sv.logged:], readLog(t, s); got != want {
			t.Fatalf("restarted at t=%.3f, the log differs:\n%s", sv.st.T, firstDifference(want, got))
		}
		a, b := orig.Status(), s.Status()
		for i := range a {
			if !reflect.DeepEqual(a[i].Train.Schedule(), b[i].Train.Schedule()) {
				t.Fatalf("t=%.3f: %s recorded another run", sv.st.T, a[i].Train)
			}
		}
		if !reflect.DeepEqual(orig.Decisions(), s.Decisions()) {
			t.Fatalf("t=%.3f: other decisions", sv.st.T)
		}
		if orig.CurTime() != s.CurTime() {
			t.Fatalf("t=%.3f: ended at %v, not %v", sv.st.T, s.CurTime(), orig.CurTime())
		}
	}
	return out
}

func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(w), len(g)) {
		a, b := "<end>", "<end>"
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d\nwant %s\ngot  %s", i+1, a, b)
		}
	}
	return "none"
}

// anyTrain reports whether some train in some state is as f says.
func anyTrain(states []*sim.State, f func(sim.StateTrain) bool) bool {
	return slices.ContainsFunc(states, func(st *sim.State) bool { return slices.ContainsFunc(st.Trains, f) })
}

func assertSeen(t *testing.T, states []*sim.State, cases map[string]func(sim.StateTrain) bool) {
	t.Helper()
	for what, f := range cases {
		if !anyTrain(states, f) {
			t.Errorf("no state was saved with a train %s", what)
		}
	}
}

func inPhase(phase string) func(sim.StateTrain) bool {
	return func(st sim.StateTrain) bool { return st.Phase == phase }
}

// lineTraffic is trains both ways over the small single line, some behind
// slower ones, so they meet, follow and wait at signals.
func lineTraffic() []*ops.Train {
	var out []*ops.Train
	for i := range 3 {
		at := float64(i * 12)
		out = append(out,
			testTrain(fmt.Sprintf("P%d", i), 20, 60, 1+at, stop{"WST", "1", 2, false}, stop{"LPA", "1", 2, false}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
			testTrain(fmt.Sprintf("X%d", i), 50, 100, 5+at, stop{"WST", "2", 2, false}, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "2", 2, false}),
			testTrain(fmt.Sprintf("W%d", i), 30, 80, 3+at, stop{"EST", "1", 2, false}, stop{"HLT", "1", 0, true}, stop{"LPA", "2", 2, false}, stop{"WST", "1", 2, false}))
	}
	return out
}

// braking gives trains a length and finite acceleration and braking.
func braking(trains []*ops.Train) []*ops.Train {
	length, accel, brake := 400.0, 0.3, 0.4
	for _, tr := range trains {
		tr.Stock = &ops.Stock{LengthM: &length, AccelMS2: &accel, BrakeMS2: &brake}
	}
	return trains
}

func irProfile(t *testing.T, precedence bool) func() *sim.PriorityConfig {
	return func() *sim.PriorityConfig {
		cfg, err := sim.LoadPriorityConfig("../../profiles/ir.json")
		if err != nil {
			t.Fatal(err)
		}
		if !precedence {
			cfg.Precedence = nil
		}
		return cfg
	}
}

func TestRestartWithoutPrecedence(t *testing.T) {
	t.Parallel()
	t.Run("no length", func(t *testing.T) {
		t.Parallel()
		states := stateRun{world: singleLine, trains: lineTraffic}.check(t, 0.7)
		assertSeen(t, states, map[string]func(sim.StateTrain) bool{
			"outside": inPhase("outside"), "running": inPhase("running"), "held at a signal": inPhase("held"),
			"dwelling": inPhase("dwelling"), "waiting to leave": inPhase("ready"), "gone": inPhase("exited"),
		})
	})
	t.Run("length", func(t *testing.T) {
		t.Parallel()
		states := stateRun{world: singleLine, trains: func() []*ops.Train { return braking(lineTraffic()) }}.check(t, 0.7)
		assertSeen(t, states, map[string]func(sim.StateTrain) bool{
			"over two tracks":              func(st sim.StateTrain) bool { return len(st.Body) > 1 },
			"on two routes":                func(st sim.StateTrain) bool { return len(st.Body) > 1 && st.Body[0].Route != st.Body[1].Route },
			"with a section granted ahead": func(st sim.StateTrain) bool { return st.Next != nil },
			"that has asked and waits":     func(st sim.StateTrain) bool { return st.Phase == "running" && st.Asked && st.Next == nil },
		})
	})
}

// X asks for the section past LPA, a pass, while P still runs there, and is
// granted it before it has to stop: that P let it through is noted only once
// it runs through.
func TestRestartLetThroughAPass(t *testing.T) {
	t.Parallel()
	states := stateRun{world: singleLine, trains: func() []*ops.Train {
		return braking([]*ops.Train{
			testTrain("P", 20, 60, 1, stop{"WST", "1", 0, false}, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
			testTrain("X", 50, 100, 10.5, stop{"WST", "2", 0, false}, stop{"LPA", "1", 0, true}, stop{"HLT", "1", 0, true}, stop{"EST", "2", 2, false}),
		})
	}, cfg: func() *sim.PriorityConfig {
		lead := units.Min(2)
		return &sim.PriorityConfig{ApproachLeadMin: &lead}
	}}.check(t, 0.2)
	assertSeen(t, states, map[string]func(sim.StateTrain) bool{
		"let through a pass by another": func(st sim.StateTrain) bool { return st.Passing && st.Next != nil && st.WokenBy != "" },
	})
}

func reversingTrains() []*ops.Train {
	least := 12.0
	r := &ops.Train{Name: "Turn", Number: "R1", Class: "Passenger", MaxSpeed: units.KMPH(100), Stock: &ops.Stock{ReversalMin: &least}}
	r.AddSchedule(ops.NewStopPoint("EJN", 3, "1").SetEntryTime(1))
	mid := ops.NewStopPoint("MID", 2, "1")
	mid.Reverse = true
	r.AddSchedule(mid)
	r.AddSchedule(ops.NewStopPoint("NJN", 3, "1"))
	return []*ops.Train{r}
}

// A train that stops instantly has no keys to draw it by but while it runs
// the rest of the track it reversed on.
func TestRestartReversedWithoutDynamics(t *testing.T) {
	t.Parallel()
	length := 300.0
	stateRun{world: junction, trains: func() []*ops.Train {
		trains := reversingTrains()
		trains[0].Class, trains[0].Stock = "", &ops.Stock{LengthM: &length}
		return trains
	}}.check(t, 0.1)
}

// junctionTraffic is reversing trains among others over the junction, which
// each must be judged able to finish before the rest may move.
func junctionTraffic() []*ops.Train {
	routes := [][]ids.StnCode{
		{"EJN", turn("MID"), "NJN"}, {"NJN", turn("MID"), "EJN"}, {"WJN", "MID", "EJN"},
		{"EJN", "MID", "WJN"}, {"WJN", turn("MID"), "WJN"}, {"NJN", "MID", "WJN"},
	}
	var out []*ops.Train
	for i := range 12 {
		tr := &ops.Train{Name: "Junction", Number: fmt.Sprintf("J%02d", i), MaxSpeed: units.KMPH(100), Priority: []int{20, 50, 40}[i%3]}
		for k, code := range routes[i%len(routes)] {
			name, reverses := strings.CutSuffix(string(code), turnMark)
			sp := ops.NewStopPoint(ids.StnCode(name), 6, "1")
			sp.Reverse = reverses
			if k == 0 {
				sp.SetEntryTime(float64(1 + 5*i))
			}
			tr.AddSchedule(sp)
		}
		out = append(out, tr)
	}
	return out
}

func TestRestartAmongReversals(t *testing.T) {
	t.Parallel()
	for name, cfg := range map[string]func() *sim.PriorityConfig{"off": nil, "on": precedenceConfig} {
		t.Run("precedence "+name, func(t *testing.T) {
			t.Parallel()
			states := stateRun{world: junction, trains: junctionTraffic, cfg: cfg}.check(t, 1.3)
			assertSeen(t, states, map[string]func(sim.StateTrain) bool{
				"that has reversed and stands": func(st sim.StateTrain) bool { return st.TurnedOn != nil },
			})
		})
	}
}

func rakeTrains() []*ops.Train {
	turnaround := 10.0
	stock := &ops.Stock{TurnaroundMin: &turnaround}
	a := &ops.Train{Name: "In", Number: "A1", Class: "Passenger", MaxSpeed: units.KMPH(100), Stock: stock, Forms: "B1"}
	a.AddSchedule(ops.NewStopPoint("EJN", 3, "1").SetEntryTime(1))
	a.AddSchedule(ops.NewStopPoint("MID", 2, ""))
	b := &ops.Train{Name: "Out", Number: "B1", Class: "Passenger", MaxSpeed: units.KMPH(100), Stock: stock}
	b.AddSchedule(ops.NewArrDepPoint("MID", 35, 40, ""))
	b.AddSchedule(ops.NewStopPoint("EJN", 3, "1"))
	c := &ops.Train{Name: "Cross", Number: "C1", Class: "Mail/Express", MaxSpeed: units.KMPH(110)}
	c.AddSchedule(ops.NewStopPoint("WJN", 3, "1").SetEntryTime(3))
	c.AddSchedule(ops.NewPassPoint("MID", -1, ""))
	c.AddSchedule(ops.NewStopPoint("NJN", 3, "1"))
	return []*ops.Train{a, b, c}
}

func junction() *infra.World { return worlds.BuildJunctionWorld(2) }

func TestRestartReversed(t *testing.T) {
	t.Parallel()
	for _, prec := range []bool{false, true} {
		t.Run(fmt.Sprintf("precedence %v", prec), func(t *testing.T) {
			t.Parallel()
			states := stateRun{world: junction, trains: reversingTrains, cfg: irProfile(t, prec)}.check(t, 0.3)
			assertSeen(t, states, map[string]func(sim.StateTrain) bool{
				"that has reversed and stands":                 func(st sim.StateTrain) bool { return st.Turned },
				"running the rest of the track it reversed on": func(st sim.StateTrain) bool { return st.Curve != nil && st.Curve.Partway },
			})
		})
	}
}

func TestRestartRakeLink(t *testing.T) {
	t.Parallel()
	for _, prec := range []bool{false, true} {
		t.Run(fmt.Sprintf("precedence %v", prec), func(t *testing.T) {
			t.Parallel()
			states := stateRun{world: junction, trains: rakeTrains, cfg: irProfile(t, prec)}.check(t, 0.5)
			assertSeen(t, states, map[string]func(sim.StateTrain) bool{
				"still to be formed":     func(st sim.StateTrain) bool { return st.Number == "B1" && st.Phase == "outside" },
				"formed, standing ready": func(st sim.StateTrain) bool { return st.Number == "B1" && st.Phase == "dwelling" },
			})
		})
	}
}

func inPrecedence(states []*sim.State, f func(p *sim.StatePrecedence) bool) bool {
	return slices.ContainsFunc(states, func(st *sim.State) bool { return st.Precedence != nil && f(st.Precedence) })
}

func withStatus(status string) func(p *sim.StatePrecedence) bool {
	return func(p *sim.StatePrecedence) bool {
		return slices.ContainsFunc(p.Decisions, func(d sim.StateDecision) bool { return d.Action == sim.ActionHold && d.Status == status })
	}
}

func TestRestartWithPrecedence(t *testing.T) {
	t.Parallel()
	t.Run("holds", func(t *testing.T) {
		t.Parallel()
		states := stateRun{world: singleLine, trains: lineTraffic, cfg: precedenceConfig}.check(t, 0.7)
		if !inPrecedence(states, withStatus(sim.StatusActive)) || !inPrecedence(states, withStatus(sim.StatusReleased)) {
			t.Error("no state was saved during a hold, or none after one")
		}
	})
	t.Run("timed out", func(t *testing.T) {
		t.Parallel()
		// P is held at WST for the express X, which then stands there
		// itself, unforeseen: the hold ends at its limit
		const limit = 25
		run := stateRun{world: singleLine, cfg: func() *sim.PriorityConfig {
			cfg := precedenceConfig()
			cfg.Precedence.MaxHoldMin = limit
			return cfg
		}, trains: func() []*ops.Train {
			trains := append(overtakeTrains(), testTrain("Y", 60, 100, 13,
				stop{"EST", "2", 2, false}, stop{"HLT", "1", 0, true}, stop{"LPA", "2", 2, false}, stop{"WST", "2", 2, false}))
			trains[1].Schedule()[0].SetEntryTime(14)
			if err := ops.ApplyDisruptions(trains, []ops.Disruption{{Train: "X", Kind: ops.DisruptStand, Stn: "WST", Min: 40}}); err != nil {
				t.Fatal(err)
			}
			return trains
		}}
		states := run.check(t, 0.7)
		if !inPrecedence(states, func(p *sim.StatePrecedence) bool {
			return slices.ContainsFunc(p.Decisions, func(d sim.StateDecision) bool {
				return d.Action == sim.ActionHold && d.Status != sim.StatusActive && d.Ended-d.Since >= limit && slices.Contains(p.Expired, d.ID)
			})
		}) {
			t.Error("no state was saved after a hold had timed out")
		}
	})
	t.Run("lengths, IR profile", func(t *testing.T) {
		t.Parallel()
		stateRun{world: singleLine, trains: func() []*ops.Train { return braking(lineTraffic()) }, cfg: irProfile(t, true)}.check(t, 0.7)
	})
	t.Run("in a block through a halt", func(t *testing.T) {
		t.Parallel()
		w := worlds.BuildTpjKkdiSingleLineWorld()
		nmn, _ := w.GetStation("NMN")
		block := w.BlockOf(nmn.FindStnPlatform("1"))
		trains := func() []*ops.Train {
			trains, err := ops.LoadTrains("../../scenarios/schedules/sl-6.json")
			if err != nil {
				t.Fatal(err)
			}
			return trains
		}
		states := stateRun{world: worlds.BuildTpjKkdiSingleLineWorld, trains: trains, cfg: irProfile(t, true)}.check(t, 6)
		if !anyTrain(states, func(st sim.StateTrain) bool {
			return slices.ContainsFunc(block.Tracks, func(trk *infra.TrackSegment) bool { return strings.Contains(fmt.Sprintf("%+v", st), trk.Id.String()) })
		}) {
			t.Error("no state was saved with a train in the block")
		}
	})
	t.Run("trailing", func(t *testing.T) {
		t.Parallel()
		states := stateRun{world: worlds.BuildTpjKkdiDoubleLineWorld, trains: func() []*ops.Train { return dlPair(t) },
			cfg: func() *sim.PriorityConfig { return irConfig(t, 180) }}.check(t, 11)
		if !inPrecedence(states, func(p *sim.StatePrecedence) bool { return len(p.Decisions) > 0 }) {
			t.Error("no state was saved with a decision")
		}
	})
}

// Overrides come back from the state, those applied and those to come, and
// so does a base priority changed during the run.
func TestRestartWithOverrides(t *testing.T) {
	t.Parallel()
	at := func(m float64) *float64 { return &m }
	run := stateRun{world: singleLine, trains: lineTraffic, cfg: precedenceConfig, setup: func(t *testing.T, s *sim.Sim) {
		err := s.ApplyOverrides([]sim.Override{
			{Action: sim.OverridePlatform, Train: "P1", Station: "LPA", Pf: "2"},
			{Action: sim.OverrideRelease, Decision: "hold:W2>X2@EST"},
			{T: at(10), Action: sim.OverrideHold, Train: "P1", For: "W1", Station: "LPA", Until: sim.HoldUntilArrived},
			{T: at(20), Action: sim.OverrideDisable, Train: "P2"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetPriorityAt(15, ids.TrainID{Number: "W1"}, 60); err != nil {
			t.Fatal(err)
		}
	}}
	states := run.check(t, 0.7)
	for what, f := range map[string]func(*sim.State) bool{
		"an override to come": func(st *sim.State) bool {
			return slices.ContainsFunc(st.Events, func(e sim.StateEvent) bool { return e.Override != nil })
		},
		"a veto, a pin, a manual hold and a train disabled": func(st *sim.State) bool {
			p := st.Precedence
			return len(p.Vetoed) > 0 && len(p.Pinned) > 0 && len(p.Manual) > 0 && len(p.Disabled) > 0
		},
		"a priority to change": func(st *sim.State) bool {
			return slices.ContainsFunc(st.Events, func(e sim.StateEvent) bool { return e.Priority != nil })
		},
		"a priority changed": func(st *sim.State) bool {
			return slices.ContainsFunc(st.Trains, func(tr sim.StateTrain) bool { return tr.Priority != nil })
		},
	} {
		if !slices.ContainsFunc(states, f) {
			t.Errorf("no state was saved with %s", what)
		}
	}
}

// stateAt is the run's state at time at.
func (r stateRun) stateAt(t *testing.T, at float64) *sim.State {
	t.Helper()
	s := r.sim(t, nil)
	var out *sim.State
	s.SaveStateAt(at, func(st *sim.State, err error) {
		if err != nil {
			t.Fatal(err)
		}
		out = st
	})
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	return out
}

// tryStart is Init's error for the run started from st.
func (r stateRun) tryStart(t *testing.T, st *sim.State) error {
	t.Helper()
	s := &sim.Sim{OutputDir: t.TempDir(), Start: st}
	if r.cfg != nil {
		s.Priorities = r.cfg()
	}
	s.SetWorld(r.world())
	for _, tr := range r.trains() {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	return s.Init()
}

func TestRestartRefused(t *testing.T) {
	t.Parallel()
	run := stateRun{world: singleLine, trains: overtakeTrains, cfg: precedenceConfig}
	st := run.stateAt(t, 20)

	world := run
	world.world = func() *infra.World {
		return worlds.BuildSingleLineWorld(worlds.SingleLineOptions{TerminusPlatforms: 2, LoopPlatforms: 2, BlocksPerLine: 3})
	}
	if err := world.tryStart(t, st); !errors.Is(err, sim.ErrStateWorld) {
		t.Errorf("another world: %v", err)
	}
	schedule := run
	schedule.trains = func() []*ops.Train {
		trains := overtakeTrains()
		trains[0].Schedule()[1].DwellTime = 3
		return trains
	}
	if err := schedule.tryStart(t, st); !errors.Is(err, sim.ErrStateSchedule) {
		t.Errorf("another schedule: %v", err)
	}
	old := *st
	old.Version++
	if err := run.tryStart(t, &old); !errors.Is(err, sim.ErrStateVersion) {
		t.Errorf("another version: %v", err)
	}
	if err := run.tryStart(t, st); err != nil {
		t.Errorf("the same run: %v", err)
	}
}

// A state restarts under another rule, or with precedence off, with a note
// that the run will differ, and every train still finishes.
func TestRestartUnderAnotherRule(t *testing.T) {
	t.Parallel()
	run := stateRun{world: singleLine, trains: lineTraffic, cfg: precedenceConfig}
	states, _, _ := run.saves(t, 2.1)
	held := 0
	for name, cfg := range map[string]func() *sim.PriorityConfig{
		"off": func() *sim.PriorityConfig { return &sim.PriorityConfig{} },
		"weighted": func() *sim.PriorityConfig {
			c := precedenceConfig()
			c.Precedence.Rule = "weighted"
			return c
		},
	} {
		changed := run
		changed.cfg = cfg
		for _, sv := range states {
			if len(sv.st.Precedence.Holds) > 0 {
				held++
			}
			s := changed.sim(t, sv.st)
			if len(s.StartNotes()) == 0 {
				t.Errorf("%s from t=%.2f: no note that the rules have changed", name, sv.st.T)
			}
			if err := s.Run(); err != nil {
				t.Fatalf("%s from t=%.2f: %v", name, sv.st.T, err)
			}
			assertAllExitedAndClean(t, s)
		}
	}
	if held == 0 {
		t.Error("no state had a train held")
	}
	// and the other way: saved with precedence off, restarted with it on
	off := run
	off.cfg = nil
	for _, sv := range func() []saved { s, _, _ := off.saves(t, 4.3); return s }() {
		s := run.sim(t, sv.st)
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		assertAllExitedAndClean(t, s)
	}
}

// Disruptions may change on a restart. Those of what has already happened do
// nothing; a train still to enter follows the new ones.
func TestRestartWithOtherDisruptions(t *testing.T) {
	t.Parallel()
	run := stateRun{world: singleLine, trains: overtakeTrains}
	st := run.stateAt(t, 8) // P has entered and left WST, X enters at 12
	changed := run
	changed.trains = func() []*ops.Train {
		trains := overtakeTrains()
		if err := ops.ApplyDisruptions(trains, []ops.Disruption{
			{Train: "P", Kind: ops.DisruptLateEntry, Min: 30},
			{Train: "P", Kind: ops.DisruptStand, Stn: "WST", Min: 30},
			{Train: "X", Kind: ops.DisruptLateEntry, Min: 25},
		}); err != nil {
			t.Fatal(err)
		}
		return trains
	}
	plain, late := run.sim(t, st), changed.sim(t, st)
	for _, s := range []*sim.Sim{plain, late} {
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
	}
	p, x := late.Status()[0].Train, late.Status()[1].Train
	if got, want := p.Schedule()[0], plain.Status()[0].Train.Schedule()[0]; got.ArrTime != want.ArrTime || got.ActDeptTime != want.ActDeptTime || got.ExtraStand() != 0 {
		t.Errorf("P's entry changed: due %v, left %v, extra stand %v", got.ArrTime, got.ActDeptTime, got.ExtraStand())
	}
	if got := x.Schedule()[0].ActArrTime; got < 37-0.01 {
		t.Errorf("X entered at %.2f, want 37, 25 min late", got)
	}
}

// Overrides given on a restart are added to the saved run's, one whose time
// has passed at once.
func TestRestartWithNewOverrides(t *testing.T) {
	t.Parallel()
	run := stateRun{world: singleLine, trains: overtakeTrains, cfg: precedenceConfig}
	st := run.stateAt(t, 5)
	log := &eventLog{}
	s := run.sim(t, st)
	s.Observer = log
	early := 2.0
	if err := s.ApplyOverrides([]sim.Override{{T: &early, Action: sim.OverrideDisable, Train: "P"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if len(log.find("PRECEDENCE_OVERRIDE", map[string]string{"train": "P"})) != 1 {
		t.Error("the override was not applied")
	}
	if holds := log.find("PRECEDENCE_HOLD", map[string]string{"train": "P"}); len(holds) > 0 {
		t.Errorf("P was held with precedence off for it: %v", holds)
	}
}

func TestStateFile(t *testing.T) {
	t.Parallel()
	run := stateRun{world: singleLine, trains: overtakeTrains, cfg: precedenceConfig}
	st := run.stateAt(t, 20)
	path := t.TempDir() + "/state.json"
	if err := st.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := sim.LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.tryStart(t, back); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version": 999, "t": "of another shape"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.LoadState(path); !errors.Is(err, sim.ErrStateVersion) {
		t.Errorf("another version: %v", err)
	}
	// a damaged state is refused, not run
	broken := *back
	broken.Trains = slices.Clone(back.Trains)
	for i, tr := range broken.Trains {
		if len(tr.Routes) > 0 {
			routes := slices.Clone(tr.Routes)
			routes[0].Tracks = []string{"nowhere"}
			broken.Trains[i].Routes = routes
		}
	}
	if err := run.tryStart(t, &broken); err == nil {
		t.Error("a state with a track the world does not have was accepted")
	}
}
