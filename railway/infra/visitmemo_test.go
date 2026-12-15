package infra_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"trainapp/railway/infra"
	"trainapp/worlds"
)

// TestVisitMemoAnswersAsVisitEnds asks the memo each question twice, with a
// cap small enough to empty it on the way, and checks it answers what
// VisitEnds answers: from each platform end of tpjkkdi-sl, to each station
// with and without a call, with random tracks blocked.
func TestVisitMemoAnswersAsVisitEnds(t *testing.T) {
	w := worlds.BuildTpjKkdiSingleLineWorld()
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	g := w.TrackGraph
	rng := rand.New(rand.NewPCG(3, 4))
	var all []*infra.GraphEdge
	for _, e := range g.Edges {
		all = append(all, e)
	}
	slices.SortFunc(all, func(a, b *infra.GraphEdge) int { return a.Track.Id.Compare(b.Track.Id) })

	type query struct {
		starts  []infra.Position
		stops   []infra.Visit
		blocked infra.EdgeSet
	}
	var qs []query
	stations := w.ListStations()
	for _, from := range stations {
		for _, pf := range from.Platforms() {
			e, _ := g.Edge(pf.Track)
			for _, end := range []*infra.TrackPoint{e.From, e.To} {
				for _, to := range stations {
					if to == from {
						continue
					}
					blocked := g.NewEdgeSet()
					for _, b := range all {
						if b != e && rng.IntN(20) == 0 {
							blocked.Add(b)
						}
					}
					for _, call := range []bool{true, false} {
						qs = append(qs, query{[]infra.Position{{At: end, Via: e}}, []infra.Visit{{Stn: to.Code, Call: call}}, blocked})
					}
				}
			}
		}
	}

	m := &infra.VisitMemo{Cap: len(qs) / 3}
	for _, q := range qs {
		for pass := range 2 { // the second time from what the memo kept
			got, gotErr := m.VisitEnds(w, q.starts, q.stops, q.blocked)
			want, wantErr := w.VisitEnds(q.starts, q.stops, func(s infra.Step) bool { return q.blocked.Has(s.Edge) })
			if !slices.Equal(got, want) || (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("pass %d, %v to %v: memo %v (%v), VisitEnds %v (%v)", pass, q.starts, q.stops, got, gotErr, want, wantErr)
			}
		}
	}
	if m.Hits != len(qs) || m.Misses != len(qs) {
		t.Fatalf("%d questions asked twice: %d answered from the memo, %d worked out; want each once", len(qs), m.Hits, m.Misses)
	}
}
