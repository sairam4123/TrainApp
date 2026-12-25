package sim

import (
	"log/slog"
	"math/rand/v2"
	"slices"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/worlds"
)

// newSl6 sets up sl-6 on the single line, with precedence on or off.
func newSl6(t *testing.T, precedence bool) *Sim {
	t.Helper()
	return newSl(t, "sl-6", precedence)
}

// newSl is a run of a single-line schedule on the real line.
func newSl(t *testing.T, schedule string, precedence bool) *Sim {
	t.Helper()
	cfg, err := LoadPriorityConfig("../../profiles/ir.json")
	if err != nil {
		t.Fatal(err)
	}
	if !precedence {
		cfg.Precedence = nil
	}
	trains, err := ops.LoadTrains("../../scenarios/schedules/" + schedule + ".json")
	if err != nil {
		t.Fatal(err)
	}
	s := &Sim{OutputDir: t.TempDir(), Priorities: cfg}
	s.SetWorld(worlds.BuildTpjKkdiSingleLineWorld())
	for _, tr := range trains {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

// blockedBefore is how the check decided blocked steps before the tracks
// blocked to a train were worked out as a set: by asking each other
// unfinished train, and each switch on the step's track.
func blockedBefore(ck *safetyCheck, st *checkState, i int, s infra.Step) bool {
	disp := ck.disp
	for j := range ck.parts {
		if j != i && !st.finished[j] && st.holds[j].Has(s.Edge) {
			return true
		}
	}
	for _, sb := range disp.world.SwitchBlocksOn(s.Edge.Track) {
		active, lockedBy := disp.ilk.SwitchState(sb)
		if lockedBy.IsZero() || active == s.Edge {
			continue
		}
		for j, q := range ck.parts {
			if j == i || st.finished[j] || q.train.ID() != lockedBy {
				continue
			}
			if disp.prec != nil && !slices.ContainsFunc(sb.ListManagedEdges(), func(e *infra.GraphEdge) bool { return st.holds[j].Has(e) }) {
				continue
			}
			return true
		}
	}
	return false
}

// blockedCheck compares, after every event, the blocked set of each train
// with blockedBefore, on every edge, with random trains marked finished.
type blockedCheck struct {
	t        *testing.T
	s        *Sim
	rng      *rand.Rand
	compared int
}

func (c *blockedCheck) Logged(slog.Level, string, []slog.Attr) {}

func (c *blockedCheck) AfterEvent(des.Event[ops.RailwayEvent]) {
	disp := c.s.dispatcher
	g := disp.world.TrackGraph
	cons := disp.prec.constraints(ids.TrainID{})
	parts := disp.participants(nil, nil, cons)
	index := map[ids.TrainID]int{}
	for i, p := range parts {
		index[p.train.ID()] = i
	}
	ck := &safetyCheck{disp: disp, parts: parts, locks: disp.switchLocks(parts, index), scratch: g.NewEdgeSet()}
	st := ck.start()
	edges := g.EdgesIn(allEdges(g))
	for round := 0; round < 3; round++ {
		for j := range st.finished {
			st.finished[j] = round > 0 && c.rng.IntN(3) == 0
		}
		for i := range parts {
			set := ck.blockedSet(st, i)
			for _, e := range edges {
				for _, from := range []*infra.TrackPoint{e.From, e.To} {
					step := infra.Step{Edge: e, From: from, To: e.Other(from)}
					if got, want := set.Has(e), blockedBefore(ck, st, i, step); got != want {
						c.t.Fatalf("[%.3f] %s on %s: blocked set says %v, asking each train says %v", c.s.CurTime(), parts[i].train.Number, e.Track, got, want)
					}
					c.compared++
				}
			}
		}
	}
}

func allEdges(g *infra.TrackGraph) infra.EdgeSet {
	s := g.NewEdgeSet()
	for _, e := range g.Edges {
		s.Add(e)
	}
	return s
}

func TestBlockedSetMatchesAskingEachTrain(t *testing.T) {
	for _, prec := range []bool{true, false} {
		s := newSl6(t, prec)
		c := &blockedCheck{t: t, s: s, rng: rand.New(rand.NewPCG(1, 2))}
		s.Observer = c
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		if c.compared == 0 {
			t.Fatalf("precedence %v: nothing compared", prec)
		}
	}
}

// holdsCheck compares, after every event, each participant's edge set with
// the tracks it was judged to hold before: where it stands and its footprint
// with precedence on, what the interlocking gives it without, and the rest of
// any absolute block it has a track of.
type holdsCheck struct {
	t        *testing.T
	s        *Sim
	compared int
}

func (c *holdsCheck) Logged(slog.Level, string, []slog.Attr) {}

func (c *holdsCheck) AfterEvent(des.Event[ops.RailwayEvent]) {
	disp := c.s.dispatcher
	g := disp.world.TrackGraph
	for _, p := range disp.participants(nil, nil, disp.prec.constraints(ids.TrainID{})) {
		want := map[ids.TrackID]bool{}
		if disp.prec != nil {
			for _, pos := range p.pos {
				if pos.Via != nil {
					want[pos.Via.Track.Id] = true
				}
			}
			for _, trk := range disp.footprint(p.train, disp.frontier[p.train.ID()]) {
				want[trk.Id] = true
			}
		} else {
			for _, trk := range disp.ilk.Holdings(p.train.ID()) {
				want[trk.Id] = true
			}
		}
		for _, trk := range g.ListTracks() {
			if b := disp.world.BlockOf(trk); want[trk.Id] && b != nil {
				for _, o := range b.Tracks {
					want[o.Id] = true
				}
			}
		}
		got := map[ids.TrackID]bool{}
		for _, e := range g.EdgesIn(p.holds) {
			got[e.Track.Id] = true
		}
		if len(got) != len(want) {
			c.t.Fatalf("[%.3f] %s holds %d tracks, want %d", c.s.CurTime(), p.train.Number, len(got), len(want))
		}
		for id := range want {
			if !got[id] {
				c.t.Fatalf("[%.3f] %s does not hold %v", c.s.CurTime(), p.train.Number, id)
			}
		}
		c.compared++
	}
}

func TestParticipantHoldsAreTheTracksHeld(t *testing.T) {
	for _, prec := range []bool{true, false} {
		s := newSl6(t, prec)
		c := &holdsCheck{t: t, s: s}
		s.Observer = c
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		if c.compared == 0 {
			t.Fatalf("precedence %v: nothing compared", prec)
		}
	}
}

// TestRememberedAnswersMatch runs sl-12 (sl-6 never repeats a check) with both memos checking every answer
// they already had against working it out again; they panic on a
// difference.
func TestRememberedAnswersMatch(t *testing.T) {
	for _, prec := range []bool{true, false} {
		s := newSl(t, "sl-12", prec)
		disp := s.dispatcher
		disp.checkMemoCheck = true
		disp.visits.Check = true
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		t.Logf("precedence %v: %d checks, %d answered again; VisitEnds %d asked, %d answered again",
			prec, len(disp.checks)+disp.checkHits, disp.checkHits, disp.visits.Hits+disp.visits.Misses, disp.visits.Hits)
		if prec && (disp.checkHits == 0 || disp.visits.Hits == 0) {
			t.Fatal("with precedence on, sl-12 should repeat checks and VisitEnds questions")
		}
	}
}
