package kpi

import (
	"cmp"
	"encoding/json"
	"math"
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

// startCase is a run to save partway and restart.
type startCase struct {
	world  func() *infra.World
	trains func() []*ops.Train
	prio   *sim.PriorityConfig
	ds     []ops.Disruption
}

func startTrain(number string, prio int, kmph, entry float64, stock *ops.Stock, stops ...string) *ops.Train {
	t := &ops.Train{Name: "T" + number, Number: number, MaxSpeed: units.KMPH(kmph), Priority: prio, Stock: stock}
	for i, s := range stops {
		code, pf, _ := strings.Cut(s, ":")
		sp := ops.NewStopPoint(ids.StnCode(code), 2, strings.TrimRight(pf, "!^"))
		if strings.HasSuffix(pf, "!") {
			sp = ops.NewPassPoint(ids.StnCode(code), -1, strings.TrimSuffix(pf, "!"))
		}
		sp.Reverse = strings.HasSuffix(pf, "^")
		if i == 0 {
			sp.SetEntryTime(entry)
		}
		t.AddSchedule(sp)
	}
	return t
}

func startSingleLine() *infra.World {
	return worlds.BuildSingleLineWorld(worlds.SingleLineOptions{TerminusPlatforms: 2, LoopPlatforms: 2, BlocksPerLine: 2})
}

func startStock() *ops.Stock {
	return &ops.Stock{LengthM: ptr(400), AccelMS2: ptr(0.3), BrakeMS2: ptr(0.4)}
}

// run runs the case from start, or whole, saving a state at each of saves.
func (sc startCase) run(t *testing.T, start *sim.State, saves []float64) (*sim.Sim, *Collector, *Report, []*sim.State) {
	t.Helper()
	trains := sc.trains()
	var plan []*ops.Train
	for _, tr := range trains {
		plan = append(plan, tr.Clone())
	}
	if err := ops.ApplyDisruptions(trains, sc.ds); err != nil {
		t.Fatal(err)
	}
	s := &sim.Sim{OutputDir: t.TempDir(), Priorities: sc.prio, Start: start}
	s.SetWorld(sc.world())
	for _, tr := range trains {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	var states []*sim.State
	for _, at := range saves {
		s.SaveStateAt(at, func(st *sim.State, err error) {
			if err == nil {
				states = append(states, st)
			}
		})
	}
	c := Watch(s)
	s.Observer = c
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	free, err := FreeRunning(sc.world(), sc.prio, plan)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.UIC406 = &UIC406{PeakMin: 60, MaxSetupMin: 2, LineType: "mixed", Limits: map[string]Limits{"mixed": {PeakPct: 75, DailyPct: 60}, "node": {PeakPct: 80, DailyPct: 70}},
		Efficiency: map[string]float64{"mixed": 0.7}}
	return s, c, Compute(s, c, Options{Config: cfg, Free: free, Disruptions: sc.ds}), states
}

func every(step, until float64) []float64 {
	var out []float64
	for at := 0.0; at < until; at += step {
		out = append(out, at)
	}
	return out
}

func startCases() map[string]startCase {
	line := func(stock *ops.Stock) func() []*ops.Train {
		return func() []*ops.Train {
			trains := []*ops.Train{
				startTrain("P", 20, 60, 1, stock, "WST:1", "LPA:1", "HLT:1!", "EST:1"),
				startTrain("X", 50, 100, 12, stock, "WST:2", "LPA:1!", "HLT:1!", "EST:2"),
				startTrain("Y", 50, 100, 30, stock, "EST:1", "HLT:1!", "LPA:2!", "WST:2"),
				startTrain("Z", 30, 80, 31, stock, "EST:1", "HLT:1!", "LPA:2", "WST:1"),
			}
			for i, due := range []float64{40, 30, 45, 60} {
				trains[i].Schedule()[len(trains[i].Schedule())-1].ArrTime = due
			}
			trains[3].Schedule()[2].ArrTime = 50
			return trains
		}
	}
	prec := &sim.PriorityConfig{Precedence: &sim.PrecedenceConfig{
		HorizonMin: 40, HeadwayMin: 1, MaxHoldMin: 30, MainLineMaxStayMin: 5, MinPriorityGap: 10, MinSavingMin: 1,
	}}
	ds := []ops.Disruption{{Train: "P", Kind: ops.DisruptStand, Stn: "LPA", Min: 9}, {Train: "Z", Kind: ops.DisruptLateEntry, Min: 12}, {Train: "X", Kind: ops.DisruptSlowEntry, Kmph: 30}}
	junction := func() []*ops.Train {
		rake := startStock()
		a := startTrain("A", 20, 100, 1, rake, "EJN:1", "MID:^", "NJN:")
		a.Forms = "B"
		b := startTrain("B", 20, 100, 40, rake, "NJN:", "MID:!", "WJN:")
		return []*ops.Train{a, b, startTrain("C", 50, 100, 8, startStock(), "WJN:", "MID:", "EJN:"), startTrain("D", 40, 90, 10, startStock(), "EJN:", "MID:!", "WJN:")}
	}
	return map[string]startCase{
		"line":                      {startSingleLine, line(nil), nil, nil},
		"line, precedence":          {startSingleLine, line(startStock()), prec, nil},
		"line, disrupted":           {startSingleLine, line(startStock()), prec, ds},
		"junction, rakes, reversal": {func() *infra.World { return worlds.BuildJunctionWorld(2) }, junction, nil, nil},
	}
}

// Only a disruption's minutes still to come at the start are the run's.
func TestDisruptionsStillToCome(t *testing.T) {
	sc := startCases()["line, disrupted"]
	s, _, full, states := sc.run(t, nil, every(1.7, 120))
	stood := s.Status()[0].Train.Schedule()[1] // P at LPA: 2 min dwell, then 9
	if full.PerTrain[0].PrimaryMin != 9 || full.PerTrain[3].PrimaryMin != 12 {
		t.Fatalf("primary %v and %v", full.PerTrain[0].PrimaryMin, full.PerTrain[3].PrimaryMin)
	}
	partly := 0
	for _, st := range states {
		_, _, r, _ := sc.run(t, st, nil)
		stand := min(max(stood.ActArrTime+11-st.T, 0), 9)
		late := min(max(31+12-st.T, 0), 12)
		for i, want := range map[int]float64{0: stand, 3: late} {
			if got := r.PerTrain[i].PrimaryMin; math.Abs(got-want) > 0.005 {
				t.Errorf("t=%v: %s has %v min to come, want %v", st.T, r.PerTrain[i].Train, got, want)
			}
			if want > 0 && want < 9 {
				partly++
			}
		}
	}
	if partly < 4 {
		t.Errorf("%d starts within a disruption", partly)
	}
}

func close6(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// A restarted run's figures are the whole run's from the start on.
func TestMeasuredFromTheStart(t *testing.T) {
	for name, sc := range startCases() {
		t.Run(name, func(t *testing.T) {
			_, whole, full, states := sc.run(t, nil, every(1.7, 120))
			if len(states) < 20 {
				t.Fatalf("%d states", len(states))
			}
			behind := false
			for _, st := range states {
				s, c, r, _ := sc.run(t, st, nil)
				if r.StartMin == nil || *r.StartMin != st.T || r.Utilization.FromMin != st.T {
					t.Fatalf("t=%v: report starts at %v", st.T, r.StartMin)
				}
				sameOccupations(t, st.T, occsFrom(whole.occs, s.CurTime(), st.T), c.occs)
				if r.Trains+r.FinishedBefore != full.Trains || r.Finished != r.Trains {
					t.Errorf("t=%v: %d of %d trains finished, %d before", st.T, r.Finished, r.Trains, r.FinishedBefore)
				}
				for i, tk := range r.PerTrain {
					was := full.PerTrain[i]
					if tk.LeftBefore {
						if tk.DelayMin != nil || tk.LateMin != nil || len(tk.Losses) > 0 || tk.WaitMin != 0 || tk.PrimaryMin != 0 || was.ExitMin > st.T {
							t.Errorf("t=%v: %s left at %v, and is counted: %+v", st.T, tk.Train, was.ExitMin, tk)
						}
						continue
					}
					if !close6(*tk.StartDelayMin+*tk.DelayMin, *was.DelayMin) {
						t.Errorf("t=%v: %s had %v and gained %v, of %v", st.T, tk.Train, *tk.StartDelayMin, *tk.DelayMin, *was.DelayMin)
					}
					if tk.LateMin != nil && !close6(*tk.StartLateMin+*tk.LateMin, *was.LateMin) {
						t.Errorf("t=%v: %s was late by %v then %v, of %v", st.T, tk.Train, *tk.StartLateMin, *tk.LateMin, *was.LateMin)
					}
					behind = behind || *tk.StartDelayMin > 0.1
					sum := 0.0
					for _, l := range tk.Losses {
						sum += l.Min
						if l.FromMin < st.T-1e-9 {
							t.Errorf("t=%v: %s loses from %v: %+v", st.T, tk.Train, l.FromMin, l)
						}
					}
					if !close6(sum, *tk.DelayMin) {
						t.Errorf("t=%v: %s's losses sum to %v, delay %v: %+v", st.T, tk.Train, sum, *tk.DelayMin, tk.Losses)
					}
					// what it lost wholly after the start is as it was, but
					// for the sim's event steps
					var a, b []Loss
					for _, l := range was.Losses {
						if l.FromMin > st.T && math.Abs(l.Min) > 0.005 {
							a = append(a, l)
						}
					}
					for _, l := range tk.Losses {
						if l.FromMin > st.T && math.Abs(l.Min) > 0.005 {
							b = append(b, l)
						}
					}
					if !slices.EqualFunc(a, b, func(x, y Loss) bool {
						d := x.Min - y.Min
						x.Min = y.Min
						return x == y && math.Abs(d) < 0.005
					}) && !waysPart(s, tk.Train) {
						t.Errorf("t=%v: %s's losses after it\n%+v\nwant\n%+v", st.T, tk.Train, b, a)
					}
					ws := 0.0
					for _, w := range was.Waits {
						if m := w.FromMin + w.Min - max(w.FromMin, st.T); m >= minWait {
							ws += m
						}
					}
					if !close6(ws, tk.WaitMin) {
						t.Errorf("t=%v: %s waits %v after it, want %v", st.T, tk.Train, tk.WaitMin, ws)
					}
				}
				for _, tu := range r.Utilization.Tracks {
					sum := 0.0
					for _, sh := range tu.Split {
						sum += sh.Min
						if sh.Min < -1e-6 {
							t.Errorf("t=%v: %s split %+v", st.T, tu.Track, tu.Split)
						}
					}
					if !close6(sum, tu.OccupiedMin) || tu.Occupancy > 1+1e-9 {
						t.Errorf("t=%v: %s split sums to %v, occupied %v (%v): %+v", st.T, tu.Track, sum, tu.OccupiedMin, tu.Occupancy, tu.Split)
					}
				}
				for _, g := range r.Utilization.Capacity {
					if g.Run.PeakPct > 100+1e-6 || g.Headway != nil && !close6(g.Headway.HeadwayMin, headwayOf(full, g.Name, g.Headway.HeadwayMin)) {
						t.Errorf("t=%v: capacity of %s: %+v", st.T, g.Name, g)
					}
				}
			}
			if !behind {
				t.Error("no train was behind at any start")
			}

			// from before the first train, only the start is new
			_, _, r, _ := sc.run(t, states[0], nil)
			r.StartMin = nil
			for i := range r.PerTrain {
				r.PerTrain[i].StartDelayMin, r.PerTrain[i].StartLateMin = nil, nil
			}
			strip := func(r *Report) string {
				c := *r
				c.Utilization = Utilization{Capacity: r.Utilization.Capacity, Bands: r.Utilization.Bands}
				b, err := json.MarshalIndent(c, "", " ")
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if a, b := strip(full), strip(r); a != b {
				x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
				for i := range min(len(x), len(y)) {
					if x[i] != y[i] {
						t.Fatalf("started at %v, the report differs at line %d:\n%s\nwant\n%s", states[0].T, i, strings.Join(y[max(i-8, 0):i+1], "\n"), x[i])
					}
				}
				t.Fatal("the reports differ in length")
			}
		})
	}
}

// waysPart is whether the train ran another way than running free somewhere:
// its losses there are shared out by its time on each track, so they shift
// with the start.
func waysPart(s *sim.Sim, number string) bool {
	for _, st := range s.Status() {
		if st.Train.Number == number {
			for _, sp := range st.Train.Schedule() {
				if sp.ActPfNo != sp.SpPfNo {
					return true
				}
			}
		}
	}
	return false
}

func headwayOf(r *Report, group string, or float64) float64 {
	for _, g := range r.Utilization.Capacity {
		if g.Name == group && g.Headway != nil {
			return g.Headway.HeadwayMin
		}
	}
	return or
}

func sameOccupations(t *testing.T, at float64, want, got []occupation) {
	t.Helper()
	order := func(occs []occupation) []occupation {
		return slices.SortedFunc(slices.Values(occs), func(a, b occupation) int {
			return cmp.Or(cmp.Compare(a.train, b.train), cmp.Compare(a.leave, b.leave), cmp.Compare(a.enter, b.enter), cmp.Compare(a.track.String(), b.track.String()))
		})
	}
	want, got = order(want), order(got)
	if !slices.EqualFunc(want, got, func(a, b occupation) bool {
		return a.train == b.train && a.track.Id == b.track.Id && close6(a.reserved, b.reserved) && close6(a.enter, b.enter) &&
			close6(a.travelEnd, b.travelEnd) && close6(a.leave, b.leave)
	}) {
		t.Errorf("t=%v: occupations\n%s\nwant\n%s", at, occsText(got), occsText(want))
	}
}

func occsText(occs []occupation) string {
	var b strings.Builder
	for _, o := range occs {
		b.WriteString(strings.Join([]string{o.train, o.track.String(), num(o.reserved), num(o.enter), num(o.travelEnd), num(o.leave)}, " ") + "\n")
	}
	return b.String()
}

func num(v float64) string { b, _ := json.Marshal(v); return string(b) }

// A train with the line to itself is on time whenever its run is started.
func TestLoneTrainIsNeverBehindAtTheStart(t *testing.T) {
	for name, stock := range map[string]*ops.Stock{"steady": nil, "braking": startStock()} {
		t.Run(name, func(t *testing.T) {
			sc := startCase{world: startSingleLine, trains: func() []*ops.Train {
				return []*ops.Train{startTrain("P", 20, 60, 1, stock, "WST:1", "LPA:1", "HLT:1!", "EST:1")}
			}}
			_, _, _, states := sc.run(t, nil, every(0.9, 100))
			for _, st := range states {
				_, _, r, _ := sc.run(t, st, nil)
				if tk := r.PerTrain[0]; !tk.LeftBefore && (!close6(*tk.StartDelayMin, 0) || !close6(*tk.DelayMin, 0) || len(tk.Losses) > 0) {
					t.Errorf("t=%v: behind by %v, delay %v, losses %+v", st.T, *tk.StartDelayMin, *tk.DelayMin, tk.Losses)
				}
				for _, tu := range r.Utilization.Tracks {
					for _, sh := range tu.Split {
						if sh.Cause != CauseFree && sh.Cause != CauseDwell && math.Abs(sh.Min) > 1e-6 {
							t.Errorf("t=%v: %s lost %+v", st.T, tu.Track, sh)
						}
					}
				}
				for _, bd := range r.BlockDelays {
					if math.Abs(bd.GainedMin) > 1e-6 {
						t.Errorf("t=%v: block delay %+v", st.T, bd)
					}
				}
			}
		})
	}
}
