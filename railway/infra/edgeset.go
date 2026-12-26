package infra

import (
	"encoding/binary"
	"math/bits"
)

// EdgeSet is a set of a track graph's edges, one bit for each by its number
// (see state). A graph has one edge for each track, so it is also a set of
// tracks. Requires the cache: the numbers are given by BuildCacheMap.
type EdgeSet []uint64

// NewEdgeSet returns an empty set sized for the graph.
func (graph *TrackGraph) NewEdgeSet() EdgeSet {
	return make(EdgeSet, (len(graph.byIdx)+63)/64)
}

// EdgesIn lists the edges in the set, by number.
func (graph *TrackGraph) EdgesIn(s EdgeSet) []*GraphEdge {
	var out []*GraphEdge
	for i, e := range graph.byIdx {
		if s[i/64]&(1<<(i%64)) != 0 {
			out = append(out, e)
		}
	}
	return out
}

// Has reports whether e is in the set.
func (s EdgeSet) Has(e *GraphEdge) bool { return s[e.idx/64]&(1<<(e.idx%64)) != 0 }

// Add puts e in the set.
func (s EdgeSet) Add(e *GraphEdge) { s[e.idx/64] |= 1 << (e.idx % 64) }

// Or adds every edge in o to the set.
func (s EdgeSet) Or(o EdgeSet) {
	for i := range s {
		s[i] |= o[i]
	}
}

// Intersects reports whether the sets have an edge in common.
func (s EdgeSet) Intersects(o EdgeSet) bool {
	for i := range s {
		if s[i]&o[i] != 0 {
			return true
		}
	}
	return false
}

// Clear empties the set.
func (s EdgeSet) Clear() { clear(s) }

// Len is how many edges are in the set.
func (s EdgeSet) Len() int {
	n := 0
	for _, w := range s {
		n += bits.OnesCount64(w)
	}
	return n
}

// AppendKey appends the set to b, for use in a map key.
func (s EdgeSet) AppendKey(b []byte) []byte {
	for _, w := range s {
		b = binary.LittleEndian.AppendUint64(b, w)
	}
	return b
}

// AppendKey appends the position to b, for use in a map key: two positions
// append the same bytes exactly when they are the same position.
func (p Position) AppendKey(b []byte) []byte {
	if p.Via != nil {
		b = append(b, 'e')
		return binary.AppendUvarint(b, uint64(state(p.At, p.Via)))
	}
	if p.Onto != nil {
		b = append(b, 'o')
		return binary.AppendUvarint(b, uint64(state(p.At, p.Onto)))
	}
	b = append(b, 'p')
	for _, f := range []string{string(p.At.Id.StnCode), p.At.Id.Type, p.At.Id.Seq, p.At.Id.Other} {
		b = appendString(b, f)
	}
	return b
}

// appendString appends s with its length first, so that no two lists of
// strings append the same bytes.
func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}
