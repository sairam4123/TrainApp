package interlocking_test

import (
	"errors"
	"testing"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/worlds"
)

// A train that holds any track of the block through a halt keeps every other
// train out of all of it, whichever way they run, until it has left the last.
func TestABlockIsHeldWhole(t *testing.T) {
	w := worlds.BuildTpjKkdiSingleLineWorld()
	ilk, err := interlocking.New(w)
	if err != nil {
		t.Fatal(err)
	}
	nmn, _ := w.GetStation("NMN")
	b := w.BlockOf(nmn.FindStnPlatform("1"))
	if b == nil || len(b.Tracks) != 3 {
		t.Fatalf("block through NMN %+v, want its platform and the line either side", b)
	}
	// one-track routes over the block, eastward from the PDKT end or westward
	over := func(trk *infra.TrackSegment, east bool) *infra.Path {
		e, _ := w.TrackGraph.Edge(trk)
		from := e.From
		if !east {
			from = e.To
		}
		return &infra.Path{InitPoint: from, Edges: []*infra.GraphEdge{e}}
	}
	refused := func(when string) {
		t.Helper()
		for _, trk := range b.Tracks {
			for _, east := range []bool{true, false} {
				_, err := ilk.Reserve(over(trk, east), trainB)
				var c *interlocking.ConflictError
				if !errors.As(err, &c) || c.HeldBy != trainA {
					t.Fatalf("%s: B on %s: %v, want a conflict with A", when, trk, err)
				}
				if len(c.Blockers()) != len(b.Tracks) {
					t.Errorf("%s: B waits on %v, want every track of the block", when, c.Blockers())
				}
			}
		}
	}
	var last *interlocking.Route
	for i, trk := range b.Tracks {
		r, err := ilk.Reserve(over(trk, true), trainA)
		if err != nil {
			t.Fatalf("A cannot go on over its own block: %v", err)
		}
		if _, err := ilk.Enter(r); err != nil {
			t.Fatal(err)
		}
		if last != nil {
			if _, err := ilk.Leave(last); err != nil {
				t.Fatal(err)
			}
		}
		last = r
		refused(b.Tracks[i].String())
	}
	if _, err := ilk.Leave(last); err != nil {
		t.Fatal(err)
	}
	if _, err := ilk.Reserve(over(b.Tracks[0], true), trainB); err != nil {
		t.Errorf("the block is clear, but B is refused: %v", err)
	}
}
