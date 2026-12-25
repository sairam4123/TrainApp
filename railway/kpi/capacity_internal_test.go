package kpi

import (
	"math"
	"slices"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/kpi/report"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestCompressOneBlockSumsTheBlockingTimes(t *testing.T) {
	got := compress([]staircase{
		{{"b", 0, 4}},
		{{"b", 30, 35}},
		{{"b", 100, 103}},
	})
	if !approx(got, 12) {
		t.Errorf("compressed %g, want 4+5+3 = 12", got)
	}
}

func TestCompressFollowingTrainIsStaircaseLimited(t *testing.T) {
	// two blocks, each train 3 min on each, the second block blocked from
	// 2 min in: a follower can start 3 min after the leader, not 5 after
	leader := staircase{{"b1", 0, 3}, {"b2", 2, 5}}
	follower := staircase{{"b1", 60, 63}, {"b2", 62, 65}}
	if got := compress([]staircase{leader, follower}); !approx(got, 8) {
		t.Errorf("compressed %g, want 3 + 5 = 8", got)
	}
}

func TestCompressOpposingTrainsOnOneBlock(t *testing.T) {
	up := staircase{{"blk", 10, 22}}
	down := staircase{{"blk", 40, 49}}
	if got := compress([]staircase{down, up}); !approx(got, 21) {
		t.Errorf("compressed %g, want 12+9 = 21", got)
	}
}

func TestCompressParallelPlatformsDoNotConstrain(t *testing.T) {
	a := staircase{{"pf1", 0, 10}}
	b := staircase{{"pf2", 3, 18}}
	if got := compress([]staircase{a, b}); !approx(got, 15) {
		t.Errorf("compressed %g, want the longer, 15", got)
	}
}

func TestCompressThirdTrainCrossesBothThroats(t *testing.T) {
	// A and B stand on parallel platforms, each over its own throat; C
	// runs through both throats, so it follows both
	a := staircase{{"thA", 0, 2}, {"pf1", 1, 10}}
	b := staircase{{"thB", 5, 7}, {"pf2", 6, 12}}
	c := staircase{{"thA", 50, 51}, {"thB", 50, 51}, {"x", 51, 53}}
	got := compress([]staircase{a, b, c})
	// A at 0 (ends 10), B at 0 (ends 7), C after thA (2) and thB (2): 2..5
	if !approx(got, 10) {
		t.Errorf("compressed %g, want 10", got)
	}
	c2 := staircase{{"pf1", 50, 51}, {"thB", 50, 52}}
	if got := compress([]staircase{a, b, c2}); !approx(got, 12) {
		t.Errorf("compressed %g, want 10 + 2 = 12 (after A on pf1)", got)
	}
}

func TestWindowEdgeCutsTheBlockingTime(t *testing.T) {
	stairs := []staircase{{{"b", 50, 70}}, {{"b", 90, 95}}}
	if got := consumption(stairs, 60, 100); !approx(got, (10+5)/40.0) {
		t.Errorf("consumption %g, want 15/40", got)
	}
}

func TestEmptyWindow(t *testing.T) {
	stairs := []staircase{{{"b", 0, 10}}}
	if got := consumption(stairs, 20, 80); got != 0 {
		t.Errorf("consumption %g, want 0", got)
	}
	if got := consumption(nil, 0, 120); got != 0 {
		t.Errorf("no trains: %g, want 0", got)
	}
	if from, share := peak(nil, 120); from != 0 || share != 0 {
		t.Errorf("no trains: peak %g from %g, want 0", share, from)
	}
}

func TestPeakFindsTheBurst(t *testing.T) {
	var stairs []staircase
	// one train every three hours, and a burst of eight at 08:00
	for h := 0.0; h < 24; h += 3 {
		stairs = append(stairs, staircase{{"b", h * 60, h*60 + 5}})
	}
	for i := 0.0; i < 8; i++ {
		stairs = append(stairs, staircase{{"b", 480 + 10*i, 480 + 10*i + 8}})
	}
	from, share := peak(stairs, 120)
	if from != 480 {
		t.Errorf("peak from %g, want 480", from)
	}
	// within 08:00-10:00: the burst's eight, 8 min each, and the 09:00
	if want := (8*8 + 5) / 120.0; !approx(share, want) {
		t.Errorf("peak %g, want %g", share, want)
	}
	day0, day1 := daily(stairs)
	if day0 != 0 || day1 != 1440 {
		t.Errorf("daily window %g-%g, want 0-1440", day0, day1)
	}
}

func TestDailyWindowGrowsPastADay(t *testing.T) {
	stairs := []staircase{{{"b", 300, 310}}, {{"b", 1800, 1830}}}
	from, to := daily(stairs)
	if from != 300 || to != 1830 {
		t.Errorf("daily window %g-%g, want 300-1830", from, to)
	}
}

func TestCollectorRecordsTheReservationLead(t *testing.T) {
	world := worlds.BuildTpjKkdiWorld()
	s := &sim.Sim{OutputDir: t.TempDir()}
	s.SetWorld(world)
	tr := &ops.Train{Name: "TA", Number: "A", MaxSpeed: units.KMPH(110)}
	for i, stn := range []ids.StnCode{"TPJ", "PDKT", "KKDI"} {
		sp := ops.NewStopPoint(stn, 2, "1")
		if i == 0 {
			sp.SetEntryTime(1)
		}
		tr.AddSchedule(sp)
	}
	if err := s.AddTrain(tr); err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	c := NewCollector()
	s.Observer = c
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	lead := 0.0
	for _, o := range c.occs {
		if o.reserved > o.enter+1e-9 {
			t.Errorf("%s reserved at %g, after it was entered at %g", o.track, o.reserved, o.enter)
		}
		lead = max(lead, o.enter-o.reserved)
	}
	// the block out of TPJ is reserved on departure, before the front runs
	// the throat to it
	if lead < 0.1 {
		t.Errorf("longest reservation lead %g min, want the block reserved ahead of the train", lead)
	}
	// capped as planned, no blocking time starts before the front enters
	for _, bts := range blockingOf(s.World(), c.occs, s.CurTime(), 0).by {
		for _, bt := range bts {
			for _, o := range c.occs {
				if o.track.String() == bt.track && bt.from < o.enter-1e-9 {
					t.Errorf("%s blocked from %g, before entry at %g with no setup allowed", bt.track, bt.from, o.enter)
				}
			}
		}
	}
	if len(c.reserved) != 0 {
		t.Errorf("%d reservations left open after the run", len(c.reserved))
	}
}

func TestCollectorReservationNeverEnteredAddsNothing(t *testing.T) {
	world := worlds.BuildTpjKkdiWorld()
	ilk, err := interlocking.New(world)
	if err != nil {
		t.Fatal(err)
	}
	// any two tracks in a row
	var path *infra.Path
	for _, e := range world.TrackGraph.Edges {
		for _, next := range world.TrackGraph.EdgesAt(e.To) {
			if next.From == e.To && next != e {
				if p := (&infra.Path{InitPoint: e.From, Edges: []*infra.GraphEdge{e, next}}); world.IsLegalPath(p) {
					path = p
				}
			}
		}
		if path != nil {
			break
		}
	}
	if path == nil {
		t.Fatal("no two tracks in a row")
	}
	route, err := ilk.Reserve(path, ids.TrainID{Number: "A"})
	if err != nil {
		t.Fatal(err)
	}
	c := NewCollector()
	c.AfterEvent(des.Event[ops.RailwayEvent]{Time: 5, Type: ops.RouteGranted, Data: route, TrainID: "A"})
	if len(c.reserved) != 2 {
		t.Fatalf("%d tracks reserved, want 2", len(c.reserved))
	}
	for _, e := range path.Edges {
		c.AfterEvent(des.Event[ops.RailwayEvent]{Time: 9, Type: ops.TrackReleased, Data: e.Track, TrainID: "A"})
	}
	if len(c.occs) != 0 || len(c.reserved) != 0 {
		t.Errorf("%d occupations, %d reservations after release, want none", len(c.occs), len(c.reserved))
	}
	if got := blockingOf(world, c.occs, 10, -1); len(got.trains) != 0 {
		t.Errorf("blocking times %+v, want none", got.by)
	}
}

func TestJunctionSwitchesAreTheirOwnNode(t *testing.T) {
	w := worlds.BuildJunctionWorld(2)
	jn := junctions(w, places(w))
	if len(jn) != 2 {
		t.Fatalf("%d junction tracks %v, want jctSw's 2", len(jn), jn)
	}
	for id, code := range jn {
		if code != "JCT" {
			t.Errorf("%s in junction %q, want JCT", id, code)
		}
	}
	// station switches stay in their stations
	for _, stn := range w.ListStations() {
		for id := range jn {
			if stn.InArea(id) {
				t.Errorf("%s is in %s's area, yet counted a junction", id, stn.Code)
			}
		}
	}
}

func TestCompressKeepsEachTracksOrder(t *testing.T) {
	// A stands on pf1 an hour and leaves over the throat; B came in over
	// the throat meanwhile, to pf2. Taking A whole first would push B
	// behind A's exit; the throat's real order puts B first
	a := staircase{{"th", 0, 1}, {"pf1", 0, 60}, {"th", 59, 60}}
	b := staircase{{"th", 10, 12}, {"pf2", 11, 20}}
	if got := compress([]staircase{a, b}); !approx(got, 60) {
		t.Errorf("compressed %g, want A's 60 with B tucked in", got)
	}
	if got := compressInOrder([]staircase{a, b}); !(got > 60) {
		t.Errorf("in order %g: the test no longer shows the order problem", got)
	}
}

func TestCompressedRunFitsItsWindow(t *testing.T) {
	// trains as they ran never share a track at once: compressed, they
	// take no longer than they did
	var stairs []staircase
	tracks := []string{"thW", "pf1", "pf2", "pf3", "thE"}
	free := map[string]float64{}
	seed := uint64(7)
	rnd := func(n int) float64 {
		seed = seed*6364136223846793005 + 1442695040888963407
		return float64((seed >> 33) % uint64(n))
	}
	end := 0.0
	for i := range 40 {
		at := float64(i) * 3
		var st staircase
		path := []string{"thW", tracks[1+int(rnd(3))], "thE"}
		for _, tr := range path {
			from := max(at, free[tr])
			to := from + 1 + rnd(40)
			st = append(st, blockTime{tr, from, to})
			free[tr] = to
			at = to - 1
			end = max(end, to)
		}
		stairs = append(stairs, st)
	}
	if got := compress(stairs); got > end+1e-9 {
		t.Errorf("compressed %g, longer than the %g they took", got, end)
	}
	for from := 0.0; from < end; from += 17 {
		if c := consumption(stairs, from, from+120); c > 1+1e-9 {
			t.Errorf("window from %g: %.0f%%, over 100%% as run", from, 100*c)
		}
	}
}

func TestCompressFallsBackWhereOrdersConflict(t *testing.T) {
	// planned solo runs overlapping both ways: x orders A first, y B first
	a := staircase{{"x", 0, 10}, {"y", 5, 15}}
	b := staircase{{"x", 2, 12}, {"y", 3, 13}}
	got := compress([]staircase{a, b})
	if want := compressInOrder([]staircase{a, b}); !approx(got, want) {
		t.Errorf("compressed %g, want the in-order %g", got, want)
	}
}

func TestMaxFromTheConsumption(t *testing.T) {
	// 6 trains at 50% of a day: 12 fit, 9 at a 75% limit; the peak's 3
	// trains at 60% of 120 min: 3×60/120/0.6 = 2.5 an hour
	c := report.Consumption{Trains: 6, DailyPct: 50, WindowMin: 1440, PeakTrains: 3, PeakPct: 60}
	m := maxOf(c, 120, &report.Limits{PeakPct: 80, DailyPct: 75})
	if m == nil || !approx(m.PerDay, 12) || !approx(m.UsablePerDay, 9) || !approx(m.PerHour, 2.5) || !approx(m.UsablePerHour, 2) {
		t.Errorf("max %+v, want 12/day (9 usable), 2.5/h (2 usable)", m)
	}
	// a longer daily window is scaled back to a day
	c.WindowMin = 2880
	if m := maxOf(c, 120, nil); !approx(m.PerDay, 6) || m.UsablePerDay != 0 {
		t.Errorf("over two days %+v, want 6/day, none usable without limits", m)
	}
	if m := maxOf(report.Consumption{WindowMin: 1440}, 120, nil); m != nil {
		t.Errorf("no trains: %+v, want none", m)
	}
}

func TestPeakTrainsAreThoseInThePeakWindow(t *testing.T) {
	stairs := []staircase{{{"b", 0, 10}}, {{"b", 20, 30}}, {{"b", 300, 310}}}
	c := measure(stairs, [2]float64{0, 1440}, 120)
	if c.Trains != 3 || c.PeakTrains != 2 {
		t.Errorf("trains %d, in the peak %d; want 3 and 2", c.Trains, c.PeakTrains)
	}
}

func TestHeadwayOfOneBlockIsItsBlockingTime(t *testing.T) {
	h := slowest([]string{"A"}, map[string]staircase{"A": {{"b", 10, 22}}}, map[string]bool{"b": true}, 0.7)
	if h == nil || !approx(h.HeadwayMin, 12) || !approx(h.PerDay, 120) || !approx(h.UsablePerDay, 84) || !approx(h.PerHour, 5) {
		t.Errorf("headway %+v, want 12 min, 120/day (84 usable), 5/h", h)
	}
}

func TestHeadwayOverTwoBlocksIsStaircaseLimited(t *testing.T) {
	// 3 min on each block, the second blocked from 2 min in: 5 min in
	// all, a follower 3 min behind
	st := staircase{{"b1", 0, 3}, {"b2", 2, 5}}
	if got := headway(st); !approx(got, 3) {
		t.Errorf("headway %g, want 3, below the 5 min blocking time", got)
	}
}

func TestSlowestTrainSetsTheHeadway(t *testing.T) {
	blocks := map[string]bool{"b1": true, "b2": true}
	by := map[string]staircase{
		"fast": {{"b1", 0, 3}, {"b2", 2, 5}},
		"slow": {{"b1", 60, 68}, {"b2", 66, 74}},
		// stands long on one block only: it doesn't run over the section
		"short": {{"b1", 100, 140}},
	}
	h := slowest([]string{"fast", "slow", "short"}, by, blocks, 0.7)
	if h == nil || h.Train != "slow" || !approx(h.HeadwayMin, 8) {
		t.Errorf("headway %+v, want slow's 8 min", h)
	}
	if h := slowest(nil, nil, blocks, 0.7); h != nil {
		t.Errorf("no trains: %+v, want none", h)
	}
}

func TestLineCapacityIsTheLowestSection(t *testing.T) {
	m := func(day float64) *report.MaxCapacity {
		return &report.MaxCapacity{PerDay: 2 * day, UsablePerDay: day}
	}
	groups := []report.GroupCapacity{
		{Name: "A–B", Kind: report.GroupSection, Run: report.Consumption{Max: m(100)}, Plan: &report.Consumption{Max: m(50)},
			Headway: &report.Headway{MaxCapacity: *m(40)}},
		{Name: "B–C", Kind: report.GroupSection, Run: report.Consumption{Max: m(80)}, Plan: &report.Consumption{Max: m(90)},
			Headway: &report.Headway{MaxCapacity: *m(30)}},
		{Name: "B", Kind: report.GroupStation, Run: report.Consumption{Max: m(10)}},
	}
	lc := lineCapacity(groups)
	switch {
	case lc == nil:
		t.Fatal("no line capacity")
	case lc.Run.Section != "B–C" || lc.Run.UsablePerDay != 80:
		t.Errorf("run %+v, want B–C's 80 (stations aside)", lc.Run)
	case lc.Plan.Section != "A–B" || lc.Plan.UsablePerDay != 50:
		t.Errorf("plan %+v, want A–B's 50", lc.Plan)
	case lc.Headway.Section != "B–C" || lc.Headway.UsablePerDay != 30:
		t.Errorf("headway %+v, want B–C's 30", lc.Headway)
	}
	if lc := lineCapacity(groups[2:]); lc != nil {
		t.Errorf("no sections: %+v, want none", lc)
	}
}

func TestCrossingSectionsMergeAtBlockPoints(t *testing.T) {
	// A–B–C–D, B a block point: A–C holds A–B, B and B–C
	names := sectionNames{lines: map[[2]string]int{}, rank: map[string]int{"A": 0, "B": 1, "C": 2, "D": 3}}
	m := crossingSections([]string{"A–B", "B–C", "C–D"}, map[string]bool{"B": true}, names)
	for _, k := range []string{"A–B", "B", "B–C"} {
		if g := m[k]; g.name != "A–C" || !slices.Equal(g.via, []string{"B"}) {
			t.Errorf("%s in %+v, want A–C via B", k, g)
		}
	}
	if _, ok := m["C–D"]; ok {
		t.Errorf("C–D merged: %+v", m["C–D"])
	}
	// two block points in a row
	m = crossingSections([]string{"A–B", "B–C", "C–D"}, map[string]bool{"B": true, "C": true}, names)
	if g := m["C"]; g.name != "A–D" || !slices.Equal(g.via, []string{"B", "C"}) {
		t.Errorf("C in %+v, want A–D via B, C", g)
	}
	// double line sections keep their names
	m = crossingSections([]string{"A→B", "B→C"}, map[string]bool{"B": true}, names)
	if len(m) != 0 {
		t.Errorf("double line merged: %+v", m)
	}
}

func TestOpposingTrainsTakeTheWholeCrossingSection(t *testing.T) {
	// A–C via B: blocks ab and bc, B's one platform track pf
	up := staircase{{"ab", 0, 5}, {"pf", 4, 7}, {"bc", 6, 11}}
	down := staircase{{"bc", 100, 105}, {"pf", 104, 107}, {"ab", 106, 111}}
	if got := compress([]staircase{up, down}); !approx(got, 22) {
		t.Errorf("opposing compressed %g, want 11 + 11 = 22", got)
	}
	// following trains are staircase-limited at B
	follow := staircase{{"ab", 100, 105}, {"pf", 104, 107}, {"bc", 106, 111}}
	if got := compress([]staircase{up, follow}); !approx(got, 16) {
		t.Errorf("following compressed %g, want 5 behind, 16", got)
	}
}

func TestBlockPointsOfTheSingleLine(t *testing.T) {
	w := worlds.BuildTpjKkdiSingleLineWorld()
	var order []StationUse
	for _, stn := range w.ListStations() {
		order = append(order, StationUse{Stn: stn.Code.String()})
	}
	got := blockPoints(w, newSectionNames(w, order))
	if len(got) != 2 || !got["NMN"] || !got["KTYR"] {
		t.Errorf("block points %v, want NMN and KTYR", got)
	}
	dl := worlds.BuildTpjKkdiDoubleLineWorld()
	order = order[:0]
	for _, stn := range dl.ListStations() {
		order = append(order, StationUse{Stn: stn.Code.String()})
	}
	if got := blockPoints(dl, newSectionNames(dl, order)); len(got) != 0 {
		t.Errorf("double line block points %v, want none", got)
	}
}
