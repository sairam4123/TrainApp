package sim

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
)

// Remembering safety checks.
//
// A check is a function of what it is given: where each participant stands,
// its stops left, its length and the tracks it holds, the holds in place and
// the switches participants have locked. The world, precedence on or off and
// the search budget do not change during a run. A train refused as unsafe is
// often tried again with all of that unchanged: with precedence on a train
// is judged where its granted route ends, so a release behind it changes
// nothing the check sees. So the dispatcher keeps each check's answer by
// what it was given, and answers a repeat from that.
//
// Within a check, the questions put to VisitEnds repeat even more, from one
// order of moves to another and from one check to the next, so those
// answers are kept too (Dispatcher.visits).

// checkMemoCap is how many check answers the dispatcher keeps; it forgets
// them all when full. sl-12 asks about 300 different checks in a run.
const checkMemoCap = 10000

// switchLock is a switch block locked by a participant, as the check sees it.
type switchLock struct {
	owner   int           // the participant that locked it
	id      string        // the switch block's
	managed infra.EdgeSet // the tracks it manages
	barred  infra.EdgeSet // those but the one it is set for
}

// switchLocks lists the switch blocks participants have locked, by id.
func (disp *Dispatcher) switchLocks(parts []participant, index map[ids.TrainID]int) []switchLock {
	g := disp.world.TrackGraph
	var out []switchLock
	for _, sb := range disp.world.ListSwitchBlocks() {
		active, lockedBy := disp.ilk.SwitchState(sb)
		if lockedBy.IsZero() {
			continue
		}
		j, ok := index[lockedBy]
		if !ok {
			continue
		}
		l := switchLock{owner: j, id: sb.Id, managed: g.NewEdgeSet(), barred: g.NewEdgeSet()}
		for _, e := range sb.ListManagedEdges() {
			l.managed.Add(e)
			if e != active {
				l.barred.Add(e)
			}
		}
		out = append(out, l)
	}
	return out
}

// checkAnswer is what a check found: whether it is safe, and which
// participants could be shown to finish.
type checkAnswer struct {
	ok       bool
	finished []bool
}

// checkMemo runs the check, or answers it from an earlier check given the
// same. The finished flags may be shared: they must not be changed.
func (disp *Dispatcher) checkMemo(ck *safetyCheck, holds []holdConstraint) (bool, []bool) {
	disp.checkKey = appendCheckKey(disp.checkKey[:0], ck, holds)
	a, known := disp.checks[string(disp.checkKey)]
	if known && !disp.checkMemoCheck {
		disp.checkHits++
		return a.ok, a.finished
	}
	root := ck.start()
	ok := ck.solve(root)
	if known {
		disp.checkHits++
		if ok != a.ok || !slices.Equal(root.finished, a.finished) {
			panic(fmt.Sprintf("sim: a remembered safety check said %v %v, the check says %v %v", a.ok, a.finished, ok, root.finished))
		}
		return ok, root.finished
	}
	if disp.checks == nil || len(disp.checks) >= checkMemoCap {
		disp.checks = make(map[string]checkAnswer)
	}
	disp.checks[string(disp.checkKey)] = checkAnswer{ok, root.finished}
	return ok, root.finished
}

// appendCheckKey appends to b everything the check reads, so that two checks
// append the same bytes only when they must give the same answer.
func appendCheckKey(b []byte, ck *safetyCheck, holds []holdConstraint) []byte {
	str := func(b []byte, s string) []byte {
		b = binary.AppendUvarint(b, uint64(len(s)))
		return append(b, s...)
	}
	b = binary.AppendUvarint(b, uint64(len(ck.parts)))
	for _, p := range ck.parts {
		b = str(b, p.train.ID().Number)
		b = binary.LittleEndian.AppendUint64(b, math.Float64bits(float64(p.train.Length)))
		b = binary.AppendUvarint(b, uint64(p.next))
		b = binary.AppendUvarint(b, uint64(len(p.pos)))
		for _, pos := range p.pos {
			b = pos.AppendKey(b)
		}
		b = binary.AppendUvarint(b, uint64(len(p.remaining)))
		for _, v := range p.remaining {
			b = str(b, string(v.Stn))
			if v.Call {
				b = append(b, 1)
			} else {
				b = append(b, 0)
			}
		}
		b = p.holds.AppendKey(b)
	}
	b = binary.AppendUvarint(b, uint64(len(holds)))
	for _, h := range holds {
		b = str(b, h.held.Number)
		b = str(b, h.forTrain.Number)
		b = binary.AppendVarint(b, int64(h.milestone))
	}
	b = binary.AppendUvarint(b, uint64(len(ck.locks)))
	for _, l := range ck.locks {
		b = str(b, l.id)
		b = binary.AppendUvarint(b, uint64(l.owner))
		b = l.barred.AppendKey(b)
	}
	return b
}
