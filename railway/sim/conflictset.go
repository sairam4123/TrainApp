package sim

import (
	"slices"
	"trainapp/railway/infra"
)

// Which tracks conflict depends only on the layout, so it is worked out once
// for each track and kept as a set. The predictions ask, again and again,
// whether a train can reach its stops with every track that conflicts with
// one platform track blocked; with the blocked tracks as a fixed set, those
// answers are kept too (canReach).

// tracksConflict reports whether two trains cannot use the tracks at once:
// the same track, or two tracks of one switch block.
func (p *precedence) tracksConflict(a, b *infra.TrackSegment) bool {
	if a == b {
		return true
	}
	if e := p.edgeOf(a); e != nil {
		return p.conflictSet(b).Has(e)
	}
	// not in the track graph (never so in a built world): by its blocks
	w := p.sim.world
	return slices.ContainsFunc(w.SwitchBlocksOn(a), func(sb *infra.SwitchBlock) bool {
		return slices.Contains(w.SwitchBlocksOn(b), sb)
	})
}

// conflictSet is the tracks that conflict with trk: trk and every track of a
// switch block it is in. The set is kept and shared: it must not be changed.
func (p *precedence) conflictSet(trk *infra.TrackSegment) infra.EdgeSet {
	if c, ok := p.conflicts[trk]; ok {
		return c
	}
	g := p.sim.world.TrackGraph
	c := g.NewEdgeSet()
	if e := p.edgeOf(trk); e != nil {
		c.Add(e)
	}
	for _, sb := range p.sim.world.SwitchBlocksOn(trk) {
		for _, e := range sb.ListManagedEdges() {
			c.Add(e)
		}
	}
	p.conflicts[trk] = c
	return c
}

// edgeOf is the track graph's edge for trk, or nil.
func (p *precedence) edgeOf(trk *infra.TrackSegment) *infra.GraphEdge {
	if e, ok := p.edges[trk]; ok {
		return e
	}
	e, _ := p.sim.world.TrackGraph.Edge(trk)
	p.edges[trk] = e
	return e
}
