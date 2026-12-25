package sim

import (
	"log/slog"
	"slices"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
)

// conflictBefore is how tracksConflict decided before the conflicting tracks
// were kept as sets: the same track, or a switch block the two share.
func conflictBefore(w *infra.World, a, b *infra.TrackSegment) bool {
	if a == b {
		return true
	}
	return slices.ContainsFunc(w.SwitchBlocksOn(a), func(sb *infra.SwitchBlock) bool {
		return slices.Contains(w.SwitchBlocksOn(b), sb)
	})
}

func TestTracksConflictMatchesSharedBlocks(t *testing.T) {
	s := newSl6(t, true)
	w := s.world
	tracks := w.TrackGraph.ListTracks()
	pairs, conflicting := 0, 0
	for _, a := range tracks {
		for _, b := range tracks {
			got, want := s.prec.tracksConflict(a, b), conflictBefore(w, a, b)
			if got != want {
				t.Fatalf("%s and %s: tracksConflict says %v, shared blocks say %v", a, b, got, want)
			}
			pairs++
			if got {
				conflicting++
			}
		}
	}
	if conflicting <= len(tracks) {
		t.Fatalf("only %d of %d pairs conflict: no two tracks share a switch block?", conflicting, pairs)
	}
	t.Logf("%d pairs, %d conflict", pairs, conflicting)
}

// blockedByBefore is how blockedBy decided before it gave a set: by asking,
// for each step, about the train's tracks and the switches on the step's.
func blockedByBefore(s *Sim, id ids.TrainID, st infra.Step) bool {
	for _, trk := range s.ilk.Holdings(id) {
		if b := s.world.BlockOf(trk); trk.Id == st.Edge.Track.Id || (b != nil && b.Has(st.Edge.Track)) {
			return true
		}
	}
	for _, sb := range s.world.SwitchBlocksOn(st.Edge.Track) {
		if active, by := s.ilk.SwitchState(sb); by == id && active != st.Edge {
			return true
		}
	}
	return false
}

// blockedByCheck compares, after every event, each train's blockedBy set
// with blockedByBefore, on every edge.
type blockedByCheck struct {
	t                *testing.T
	s                *Sim
	compared, barred int
}

func (c *blockedByCheck) Logged(slog.Level, string, []slog.Attr) {}

func (c *blockedByCheck) AfterEvent(des.Event[ops.RailwayEvent]) {
	g := c.s.world.TrackGraph
	edges := g.EdgesIn(allEdges(g))
	for _, tr := range c.s.trains {
		set := c.s.prec.blockedBy(tr.ID())
		for _, e := range edges {
			step := infra.Step{Edge: e, From: e.From, To: e.To}
			if got, want := set.Has(e), blockedByBefore(c.s, tr.ID(), step); got != want {
				c.t.Fatalf("[%.3f] %s on %s: blockedBy says %v, asking each step says %v", c.s.CurTime(), tr.Number, e.Track, got, want)
			}
			c.compared++
			if set.Has(e) {
				c.barred++
			}
		}
	}
}

func TestBlockedByMatchesAskingEachStep(t *testing.T) {
	s := newSl6(t, true)
	c := &blockedByCheck{t: t, s: s}
	s.Observer = c
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if c.barred == 0 {
		t.Fatalf("%d compared, none barred", c.compared)
	}
	t.Logf("%d compared, %d barred", c.compared, c.barred)
}
