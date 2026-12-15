package infra_test

import (
	"os"
	"slices"
	"sync"
	"testing"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/worlds"
)

// enumerateUnpruned is GenerateCandidatePathsVia as it was before it learned
// to drop partial paths that can never reach the target: every simple path,
// breadth first, at most MaxCandidatePaths. It is the reference the pruned
// search must match.
func enumerateUnpruned(g *infra.TrackGraph, via *infra.GraphEdge, fromTp *infra.TrackPoint, toTrack *infra.TrackSegment) []*infra.Path {
	type partial struct {
		edges  []*infra.GraphEdge
		points []*infra.TrackPoint
	}
	queue := []partial{{points: []*infra.TrackPoint{fromTp}}}
	var all []*infra.Path
	for head := 0; head < len(queue) && len(all) < infra.MaxCandidatePaths; head++ {
		cur := queue[head]
		queue[head] = partial{}
		curPoint := cur.points[len(cur.points)-1]
		lastEdge := via
		if len(cur.edges) > 0 {
			lastEdge = cur.edges[len(cur.edges)-1]
		}
		for _, edge := range g.EdgesAt(curPoint) {
			if lastEdge != nil && !g.TransitionAllowed(curPoint, lastEdge, edge) {
				continue
			}
			next := edge.Other(curPoint)
			if slices.ContainsFunc(cur.points, func(p *infra.TrackPoint) bool { return p.Id == next.Id }) {
				continue
			}
			edges := append(slices.Clip(cur.edges), edge)
			if edge.Track.Id == toTrack.Id {
				all = append(all, &infra.Path{InitPoint: fromTp, Edges: edges})
				continue
			}
			queue = append(queue, partial{edges: edges, points: append(slices.Clip(cur.points), next)})
		}
	}
	return all
}

// starts lists every place a search can start from: each point reached over
// each of its tracks, and each world boundary point with no track behind it.
func starts(w *infra.World) []infra.Position {
	var out []infra.Position
	seen := map[*infra.TrackPoint]bool{}
	for _, trk := range w.TrackGraph.ListTracks() {
		e, _ := w.TrackGraph.Edge(trk)
		for _, pt := range []*infra.TrackPoint{e.From, e.To} {
			out = append(out, infra.Position{At: pt, Via: e})
			if pt.IsSimBoundary && !seen[pt] {
				seen[pt] = true
				out = append(out, infra.Position{At: pt})
			}
		}
	}
	return out
}

func platformTracks(w *infra.World) []*infra.TrackSegment {
	var out []*infra.TrackSegment
	for _, stn := range w.ListStations() {
		for _, pf := range stn.Platforms() {
			out = append(out, pf.Track)
		}
	}
	return out
}

// The pruned search finds the same paths, in the same order, as the full one,
// from everywhere to every platform track, on the small worlds. On the single
// and double TPJ-KKDI lines the full search takes about a minute, so they are
// checked from each platform end to the platforms of one station mid-line,
// PDKT. INFRA_FULL_PATHS=1 checks every platform there (it passed on
// 2026-12-15).
func TestPrunedPathsMatchFullSearch(t *testing.T) {
	small := map[string]*infra.World{
		"test":     worlds.BuildTestWorld(),
		"tpjkkdi":  worlds.BuildTpjKkdiWorld(),
		"junction": worlds.BuildJunctionWorld(2),
		"single": worlds.BuildSingleLineWorld(worlds.SingleLineOptions{
			TerminusPlatforms: 2, LoopPlatforms: 2, BlocksPerLine: 2, ThroughTrack: true,
		}),
	}
	for name, w := range small {
		t.Run(name, func(t *testing.T) {
			for _, s := range starts(w) {
				for _, trk := range platformTracks(w) {
					comparePaths(t, w, s, trk)
				}
			}
		})
	}
	big := map[string]*infra.World{
		"tpjkkdi-sl": worlds.BuildTpjKkdiSingleLineWorld(),
		"tpjkkdi-dl": worlds.BuildTpjKkdiDoubleLineWorld(),
	}
	full := os.Getenv("INFRA_FULL_PATHS") == "1"
	for name, w := range big {
		t.Run(name, func(t *testing.T) {
			targets := platformTracks(w)
			if !full {
				targets = nil
				for _, code := range []ids.StnCode{"PDKT"} {
					stn, ok := w.GetStation(code)
					if !ok {
						t.Fatalf("no station %s", code)
					}
					for _, pf := range stn.Platforms() {
						targets = append(targets, pf.Track)
					}
				}
			}
			for _, a := range w.ListStations() {
				for _, pf := range a.Platforms() {
					e, _ := w.TrackGraph.Edge(pf.Track)
					for _, end := range []*infra.TrackPoint{e.From, e.To} {
						for _, to := range targets {
							comparePaths(t, w, infra.Position{At: end, Via: e}, to)
						}
					}
				}
			}
		})
	}
}

func comparePaths(t *testing.T, w *infra.World, s infra.Position, to *infra.TrackSegment) {
	t.Helper()
	got, err := w.TrackGraph.GenerateCandidatePathsVia(s.Via, s.At, to)
	if err != nil {
		t.Fatal(err)
	}
	want := enumerateUnpruned(w.TrackGraph, s.Via, s.At, to)
	if !slices.EqualFunc(got, want, func(a, b *infra.Path) bool { return pathKey(a) == pathKey(b) }) {
		via := "nothing"
		if s.Via != nil {
			via = s.Via.Track.String()
		}
		t.Errorf("from %s over %s to %s: %d paths, want %d", s.At.Id, via, to, len(got), len(want))
	}
}

// RankedPaths answers from the world's cache the second time, with the same
// paths, and many sims may ask at once.
func TestRankedPathsCachedAndSafeToShare(t *testing.T) {
	w := worlds.BuildTpjKkdiSingleLineWorld()
	start, _ := boundaryOf(t, w, "TPJ", "1")
	to := platform(t, w, "KKDI", "1")
	first, err := w.RankedPaths(start, nil, to)
	if err != nil || len(first) == 0 {
		t.Fatalf("no paths: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for _, stn := range w.ListStations() {
				for _, pf := range stn.Platforms() {
					w.RankedPaths(start, nil, pf.Track)
				}
			}
		})
	}
	wg.Wait()
	again, _ := w.RankedPaths(start, nil, to)
	if &again[0] != &first[0] {
		t.Error("the second answer was searched for again, not taken from the cache")
	}
}

// Changing the world drops what was cached.
func TestRankedPathsCacheDroppedOnChange(t *testing.T) {
	w := worlds.BuildTpjKkdiSingleLineWorld()
	start, _ := boundaryOf(t, w, "TPJ", "1")
	to := platform(t, w, "KKDI", "1")
	first, _ := w.RankedPaths(start, nil, to)
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	again, _ := w.RankedPaths(start, nil, to)
	if &again[0] == &first[0] {
		t.Error("the cache outlived Finalize")
	}
	if !slices.EqualFunc(first, again, func(a, b infra.RankedPath) bool { return pathKey(a.Path) == pathKey(b.Path) }) {
		t.Error("a fresh search found other paths")
	}
}
