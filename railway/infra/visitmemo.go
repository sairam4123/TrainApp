package infra

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

// DefaultVisitMemoCap is how many answers a VisitMemo keeps when its Cap is
// 0. sl-12 asks about 97,000 different questions in a run.
const DefaultVisitMemoCap = 1 << 17

// VisitMemo remembers VisitEnds answers for a caller that asks the same
// questions again and again, as the safety check does. With what is blocked
// given as a set, an answer depends only on the layout, the starts, the stops
// and that set, so an answer kept is the answer. The layout must not change
// while the memo is used. It keeps at most Cap answers and forgets them all
// when full, which changes only how fast it answers. It is not safe for
// concurrent use.
type VisitMemo struct {
	Cap int
	// Check, for tests, works out again every answer the memo already has
	// and panics if the two differ.
	Check bool

	Hits, Misses int

	answers map[string]visitAnswer
	key     []byte
}

type visitAnswer struct {
	ends []Position
	err  error
}

// VisitEnds is World.VisitEnds with blocked given as a set of edges: a step is
// blocked if its edge is in the set. The answer may be shared with earlier
// and later callers, so it must not be changed.
func (m *VisitMemo) VisitEnds(w *World, starts []Position, stops []Visit, blocked EdgeSet) ([]Position, error) {
	k := m.key[:0]
	for _, s := range starts {
		k = s.AppendKey(k)
	}
	k = append(k, '|')
	for _, v := range stops {
		k = appendString(k, string(v.Stn))
		var flags byte
		if v.Call {
			flags |= 1
		}
		if v.Reverse {
			flags |= 2
		}
		k = append(k, flags)
		if v.Reverse {
			k = binary.LittleEndian.AppendUint64(k, math.Float64bits(float64(v.Length)))
		}
	}
	k = append(k, '|')
	k = blocked.AppendKey(k)
	m.key = k

	if a, ok := m.answers[string(k)]; ok {
		m.Hits++
		if m.Check {
			ends, err := visitEndsIn(w, starts, stops, blocked)
			if !slices.Equal(ends, a.ends) || fmt.Sprint(err) != fmt.Sprint(a.err) {
				panic(fmt.Sprintf("infra: VisitMemo kept %v (%v), VisitEnds gives %v (%v)", a.ends, a.err, ends, err))
			}
		}
		return a.ends, a.err
	}
	m.Misses++
	ends, err := visitEndsIn(w, starts, stops, blocked)
	if m.answers == nil || len(m.answers) >= m.limit() {
		m.answers = make(map[string]visitAnswer)
	}
	m.answers[string(k)] = visitAnswer{ends, err}
	return ends, err
}

func (m *VisitMemo) limit() int {
	if m.Cap > 0 {
		return m.Cap
	}
	return DefaultVisitMemoCap
}

func visitEndsIn(w *World, starts []Position, stops []Visit, blocked EdgeSet) ([]Position, error) {
	return w.VisitEnds(starts, stops, func(s Step) bool { return blocked.Has(s.Edge) })
}
