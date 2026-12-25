package infra

import (
	"slices"
	"trainapp/railway/ids"
)

// Block is an absolute block that runs through one or more halts: a halt
// (Station.Halt) is not a block station, so the single line on both sides of
// it, up to the next station that is not a halt, and its own platform are one
// block. A train that holds any track of a block holds all of it (see
// interlocking). Single line between two stations with no halt between them
// has no Block: its tracks are reserved one by one, as are a one-way line's.
type Block struct {
	Name   string // its first and last tracks
	Tracks []*TrackSegment
	edges  EdgeSet
}

// Has reports whether the track is in the block.
func (b *Block) Has(track *TrackSegment) bool { return slices.Contains(b.Tracks, track) }

// BlockOf is the absolute block through a halt that the track is in, nil if
// it is in none. Requires Finalize.
func (w *World) BlockOf(track *TrackSegment) *Block { return w.blockOf[track.Id] }

// WidenToBlocks adds to the set the rest of every block it has a track of.
func (w *World) WidenToBlocks(s EdgeSet) {
	for _, b := range w.blocks {
		if s.Intersects(b.edges) {
			s.Or(b.edges)
		}
	}
}

// buildBlocks works out the blocks through the halts.
func (w *World) buildBlocks() {
	w.blocks, w.blockOf = nil, map[ids.TrackID]*Block{}
	for _, stn := range w.ListStations() {
		if !stn.Halt {
			continue
		}
		for _, pf := range stn.Platforms() {
			if w.blockOf[pf.Id] != nil {
				continue // in the block of a halt before it
			}
			start := w.TrackGraph.Edges[pf.Id]
			if !w.inHaltBlock(start) {
				continue
			}
			edges := append(w.lineFrom(start, start.From), start)
			slices.Reverse(edges[:len(edges)-1])
			edges = append(edges, w.lineFrom(start, start.To)...)
			b := &Block{edges: w.TrackGraph.NewEdgeSet()}
			for _, e := range edges {
				if b.edges.Has(e) {
					continue
				}
				b.edges.Add(e)
				b.Tracks = append(b.Tracks, e.Track)
				w.blockOf[e.Track.Id] = b
			}
			b.Name = b.Tracks[0].String() + ".." + b.Tracks[len(b.Tracks)-1].String()
			w.blocks = append(w.blocks, b)
		}
	}
}

// lineFrom lists the edges of plain line on from e past its end pt, nearest
// first, as far as the block goes.
func (w *World) lineFrom(e *GraphEdge, pt *TrackPoint) []*GraphEdge {
	var out []*GraphEdge
	for first := e; ; {
		adj := w.TrackGraph.adjacency[pt.Id]
		if len(adj) != 2 {
			return out
		}
		next := adj[0]
		if next == e {
			next = adj[1]
		}
		if next == first || !w.inHaltBlock(next) {
			return out
		}
		out = append(out, next)
		e, pt = next, next.Other(pt)
	}
}

// inHaltBlock reports whether the edge can be in a block through a halt:
// plain track run both ways, not at a station that is not a halt.
func (w *World) inHaltBlock(e *GraphEdge) bool {
	if len(w.switchesOnTrack[e.Track.Id]) > 0 || e.Track.Direction == Up || e.Track.Direction == Down {
		return false
	}
	for _, stn := range w.stations {
		if !stn.Halt && stn.InArea(e.Track.Id) {
			return false
		}
	}
	return true
}
