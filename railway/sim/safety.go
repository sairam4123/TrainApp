package sim

import (
	"fmt"
	"slices"
	"strings"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
)

// Deadlock avoidance.
//
// Before a route is granted the dispatcher checks that the railway would still
// be in a safe state: one where the trains in the world can be ordered so that
// each, in turn, can call at all its remaining stops using only track that is
// free or held by trains earlier in the order (which will have moved on by
// then). This is the banker's algorithm with routes as the resources. If no
// such order exists the grant could close a cycle of trains each waiting for
// track another holds, so it is refused and the request waits.
//
// It covers, without special cases: entering trains filling a terminus that
// arriving trains need, a train waiting at a home signal on the only way out
// of a full station, and opposing trains meeting on a single line.
//
// Precedence holds (precedence.go) are part of the order: a train held for
// another can only come after it, once the other has reached its milestone,
// the first station past the held train. A train with a milestone can make
// that much progress on its own: it moves to the milestone, giving up the
// track it holds now and standing on whichever platform track it could reach
// there. A train that is the beneficiary of a hold counts even before it has
// entered the world.
//
// With precedence on, the check also reasons the way the milestone step does,
// so that a move judged safe while a hold was in place does not look unsafe
// once the hold ends:
//   - every train is judged where it will stand once its granted route is
//     run, holding only the track it ends on: routes always run to the end,
//     and each track (with its switches) is released as the train leaves it;
//   - when no train can finish, one train may move on a single stop, after
//     which the check looks again.
// Both are still sound: an order found is made of moves the trains can
// really make. With precedence off the check is the plain one it always was,
// except in a run restarted from a state (Sim.Start) that was reached with
// this one: the plain check can find that state unsafe, and would then refuse
// every train (Dispatcher.byMoves).

// participant is a train as the safety check sees it.
type participant struct {
	train     *ops.Train
	pos       []infra.Position // where it may stand once its granted route is run
	remaining []infra.Visit    // stops still to call at from pos
	next      int              // schedule index of remaining[0]
	holds     infra.EdgeSet    // the tracks it holds
}

// stopAfter returns the index of the first stop the train still has to call
// at once it has run route: the stop it is heading to, or the one after if the
// route ends on one of its platforms. headingTo is the index of that stop.
func (disp *Dispatcher) stopAfter(train *ops.Train, headingTo int, route *interlocking.Route) int {
	sched := train.Schedule()
	k := headingTo
	if route != nil && route.End() > 0 && k < len(sched) {
		last := route.Step(route.End() - 1).Edge.Track
		if stn, ok := disp.world.GetStation(sched[k].StnCode); ok && stn.IsPlatform(last.Id) {
			k++
		}
	}
	return min(k, len(sched))
}

// headingTo is the index of the stop the train is at or will run to next.
func headingTo(tc *TrainController) int {
	k := tc.train.StopIndex()
	if tc.phase == phaseReady || tc.passing {
		// dwell is over, or it runs through a pass: any route it is
		// granted leads to the next stop
		k++
	}
	return k
}

func routeEnd(route *interlocking.Route) infra.Position {
	last := route.Step(route.End() - 1)
	return infra.Position{At: last.To, Via: last.Edge}
}

// standing returns where the train stands for planning, once its granted
// route is run, and the index of the first stop it still has to call at. A
// train not in the world yet stands at the boundary of its first station.
func (disp *Dispatcher) standing(t *ops.Train) ([]infra.Position, int) {
	return disp.standingWith(t, disp.frontier[t.ID()])
}

func (disp *Dispatcher) standingWith(t *ops.Train, r *interlocking.Route) ([]infra.Position, int) {
	tc := disp.sim.trainCtrllers[t.ID()]
	sched := t.Schedule()
	switch {
	case tc.phase == phaseExited:
		return nil, len(sched)
	case r != nil:
		k := headingTo(tc)
		next := disp.stopAfter(t, k, r)
		pos := routeEnd(r)
		if next > k && sched[k].Turns() && r != tc.turnedOn {
			// it will reverse on the platform the route ends on, or its
			// rake turn round there
			pos = pos.Reversed()
		}
		return []infra.Position{pos}, next
	case t.FacingToward != nil:
		return []infra.Position{{At: t.FacingToward, Via: t.CurrentEdge()}}, disp.stopAfter(t, headingTo(tc), nil)
	}
	if disp.sim.formedFrom(t) != nil {
		return nil, 0 // still to be formed: the train it is formed from stands for it
	}
	var out []infra.Position
	if stn, ok := disp.world.GetStation(sched[0].StnCode); ok {
		for _, pf := range stn.Platforms() {
			if b := disp.world.TrackGraph.FindWorldBoundaryPoint(pf.Track); b != nil {
				out = append(out, infra.Position{At: b})
			}
		}
	}
	return out, 0
}

// participants lists the trains in the world as they would be if route were
// granted to requester, in the order trains were added, plus the trains holds
// wait for that have not entered yet. requester may be nil.
func (disp *Dispatcher) participants(requester *TrainController, route *interlocking.Route, holds []holdConstraint) []participant {
	g := disp.world.TrackGraph
	needed := map[ids.TrainID]bool{}
	for _, h := range holds {
		needed[h.forTrain] = true
	}
	var out []participant
	for _, t := range disp.sim.trains {
		tc := disp.sim.trainCtrllers[t.ID()]
		r := disp.frontier[t.ID()]
		if tc == requester {
			r = route
		}
		// a train granted its entry route counts even before it has moved
		inWorld := tc.phase != phaseExited && (tc.phase != phaseOutside || r != nil)
		if !inWorld && tc != requester && !(needed[t.ID()] && tc.phase == phaseOutside) {
			continue
		}
		p := participant{train: t, holds: g.NewEdgeSet()}
		p.pos, p.next = disp.standingWith(t, r)
		if len(p.pos) == 0 {
			continue // not placed yet and nothing granted: holds nothing, needs nothing yet
		}
		hold := func(trk *infra.TrackSegment) {
			if e, ok := g.Edge(trk); ok {
				p.holds.Add(e)
			}
		}
		if disp.byMoves {
			for _, pos := range p.pos {
				if pos.Via != nil {
					p.holds.Add(pos.Via)
				}
			}
			for _, trk := range disp.footprint(t, r) {
				hold(trk)
			}
		} else {
			for _, trk := range disp.ilk.Holdings(t.ID()) {
				hold(trk)
			}
		}
		disp.world.WidenToBlocks(p.holds)
		for _, sp := range t.Schedule()[p.next:] {
			p.remaining = append(p.remaining, visitOf(t, sp))
		}
		// its rake runs on as the train it forms
		p.remaining = append(p.remaining, disp.sim.rakeVisits(t)...)
		out = append(out, p)
	}
	return out
}

// safe reports whether the state is safe if route is granted to requester,
// with the given holds in place. requester and route may be nil to check the
// holds alone. When it is not safe, it returns the tracks held by the trains
// that could not be shown to finish: the state can only improve when one of
// them is released.
func (disp *Dispatcher) safe(requester *TrainController, route *interlocking.Route, holds []holdConstraint) (bool, []*infra.TrackSegment) {
	if disp.sim.NoDeadlockAvoidance {
		return true, nil
	}
	parts := disp.participants(requester, route, holds)
	index := map[ids.TrainID]int{}
	for i, p := range parts {
		index[p.train.ID()] = i
	}

	// mile[i] is how many of i's remaining stops it must call at to be past
	// the trains held for it (0: none held for it, or it must finish);
	// after[i] are the trains i is held for.
	mile := make([]int, len(parts))
	mustFinish := make([]bool, len(parts))
	after := make([][]int, len(parts))
	for _, h := range holds {
		i, okHeld := index[h.held]
		j, okFor := index[h.forTrain]
		if !okHeld || !okFor {
			continue // the held train holds nothing, or the other has left
		}
		if h.milestone < 0 {
			mustFinish[j] = true
		} else if n := h.milestone - parts[j].next + 1; n > 0 {
			mile[j] = max(mile[j], n)
		} else {
			continue // already past
		}
		after[i] = append(after[i], j)
	}
	for j := range parts {
		if mustFinish[j] || mile[j] >= len(parts[j].remaining) {
			mile[j] = 0
		}
	}

	ck := &safetyCheck{disp: disp, parts: parts, after: after, mile: mile, budget: searchBudget,
		locks: disp.switchLocks(parts, index), scratch: disp.world.TrackGraph.NewEdgeSet()}
	ok, finished := disp.checkMemo(ck, holds)
	if ok {
		return true, nil
	}
	var blockers []*infra.TrackSegment
	for i, p := range parts {
		if finished[i] || (requester != nil && p.train.ID() == requester.train.ID()) {
			continue
		}
		blockers = append(blockers, disp.ilk.Holdings(p.train.ID())...)
	}
	return false, blockers
}

// searchBudget caps how many states the check looks at when it has to try
// moving trains on a stop at a time. Running out counts as unsafe.
const searchBudget = 4096

// safetyCheck searches for an order in which every participant can finish.
type safetyCheck struct {
	disp   *Dispatcher
	parts  []participant
	after  [][]int // trains each is held for
	mile   []int   // stops each must move on by to be past those held for it
	budget int
	locks  []switchLock // the switches participants have locked
	// scratch holds the tracks blocked to one train in one state, worked
	// out afresh for each question (see blockedSet)
	scratch infra.EdgeSet

	// for the search of moves (see solve): the most moves still allowed
	// from each state already looked at, and whether the current round
	// stopped anywhere for lack of moves
	seen map[string]int
	cut  bool
}

// checkState is where the participants stand at one point of the search.
type checkState struct {
	pos       [][]infra.Position
	remaining [][]infra.Visit
	holds     []infra.EdgeSet
	finished  []bool
	advanced  []int // stops each has moved on by
}

func (ck *safetyCheck) start() *checkState {
	n := len(ck.parts)
	st := &checkState{pos: make([][]infra.Position, n), remaining: make([][]infra.Visit, n), holds: make([]infra.EdgeSet, n), finished: make([]bool, n), advanced: make([]int, n)}
	for i, p := range ck.parts {
		st.pos[i], st.remaining[i], st.holds[i] = p.pos, p.remaining, p.holds
	}
	return st
}

func (st *checkState) clone() *checkState {
	c := &checkState{
		pos: slices.Clone(st.pos), remaining: slices.Clone(st.remaining), holds: slices.Clone(st.holds),
		finished: slices.Clone(st.finished), advanced: slices.Clone(st.advanced),
	}
	return c
}

// past reports whether train j no longer holds anyone up.
func (ck *safetyCheck) past(st *checkState, j int) bool {
	return st.finished[j] || (ck.mile[j] > 0 && st.advanced[j] >= ck.mile[j])
}

// held reports whether train i still waits for a train it is held for.
func (ck *safetyCheck) held(st *checkState, i int) bool {
	return slices.ContainsFunc(ck.after[i], func(j int) bool { return !ck.past(st, j) })
}

// blockedSet is the set of tracks train i cannot run onto: those another
// unfinished train holds, and those a switch locked by one is set against.
// Judged where it ends up, a train with precedence on keeps only the locks on
// the track it stands on. The set is ck.scratch, so it holds only until the
// next call.
func (ck *safetyCheck) blockedSet(st *checkState, i int) infra.EdgeSet {
	b := ck.scratch
	b.Clear()
	for j := range ck.parts {
		if j != i && !st.finished[j] {
			b.Or(st.holds[j])
		}
	}
	for _, l := range ck.locks {
		if l.owner == i || st.finished[l.owner] {
			continue
		}
		if ck.disp.byMoves && !st.holds[l.owner].Intersects(l.managed) {
			continue
		}
		b.Or(l.barred)
	}
	return b
}

// moveTo has train i move on by n stops to end: it stands there, holding
// holds, and gives up what it held before.
func (st *checkState) moveTo(i, n int, end infra.Position, holds infra.EdgeSet) {
	st.pos[i] = []infra.Position{end}
	st.remaining[i] = st.remaining[i][n:]
	st.holds[i] = holds
	st.advanced[i] += n
}

// standingHolds is what train t holds standing at end once the check has
// moved it there: the track it ends on and, if it is longer than that track,
// every track its tail could be on behind it. The check does not know which
// way it came in, so it takes them all, which is only ever more cautious. A
// track in an absolute block brings the whole block with it.
func (ck *safetyCheck) standingHolds(t *ops.Train, end infra.Position) infra.EdgeSet {
	g := ck.disp.world.TrackGraph
	holds := g.NewEdgeSet()
	holds.Add(end.Via)
	if need := float64(t.Length - end.Via.Track.Length); need > 0 {
		behind(g, end.Via.Other(end.At), end.Via, need, holds)
	}
	ck.disp.world.WidenToBlocks(holds)
	return holds
}

// behind adds every track a train's tail could be on, need metres back from
// point from, where it ran onto via.
func behind(g *infra.TrackGraph, from *infra.TrackPoint, via *infra.GraphEdge, need float64, holds infra.EdgeSet) {
	for _, e := range g.EdgesAt(from) {
		if e == via || !g.TransitionAllowed(from, e, via) || holds.Has(e) {
			continue
		}
		holds.Add(e)
		if rest := need - float64(e.Track.Length); rest > 0 {
			behind(g, e.Other(from), e, rest, holds)
		}
	}
}

// footprint is what train t stands on once it has run route r to its end,
// besides the track it ends on: the tracks under its last Length metres. The
// way there is the steps its tail is on now, then the rest of its current
// route, then r. With no route to run, it is what the train occupies now. A
// train with no length has none.
func (disp *Dispatcher) footprint(t *ops.Train, r *interlocking.Route) []*infra.TrackSegment {
	if t.Length <= 0 {
		return nil
	}
	if r == nil || r.End() == 0 {
		var out []*infra.TrackSegment
		for _, b := range t.Body() {
			out = append(out, b.Step.Edge.Track)
		}
		return out
	}
	var way []infra.Step
	for _, b := range t.Body() {
		if b.Route != r {
			way = append(way, b.Step)
		}
	}
	if cur := t.Route(); cur != nil && cur != r {
		for i := cur.Entered(); i < cur.End(); i++ {
			way = append(way, cur.Step(i))
		}
	}
	for i := range r.End() {
		way = append(way, r.Step(i))
	}
	// the rear exactly on a boundary still holds the step behind it, as the
	// controller does (freeCleared)
	var out []*infra.TrackSegment
	covered := 0.0
	for i := len(way) - 1; i >= 0 && covered <= float64(t.Length); i-- {
		out = append(out, way[i].Edge.Track)
		covered += float64(way[i].Edge.Track.Length)
	}
	return out
}

// solve finishes every train it can, which only ever frees track. If some
// are left and precedence is on, it looks for moves that free the way: one
// train moved on a stop (or to its milestone), to each platform track it
// could reach, then the trains finished again, and so on. It tries every
// single move before any pair of moves, every pair before any three, and so
// on, and never looks at a state twice in a round, so the shortest way out is
// found first and the budget is not spent reaching one state in different
// orders.
func (ck *safetyCheck) solve(st *checkState) bool {
	ck.finishAll(st)
	if !slices.Contains(st.finished, false) {
		return true
	}
	if !ck.disp.byMoves {
		return false
	}
	for depth := 1; ck.budget > 0; depth++ {
		ck.seen, ck.cut = map[string]int{}, false
		if ck.search(st, depth) {
			return true
		}
		if !ck.cut {
			return false // every way of moving trains on was tried
		}
	}
	return false
}

// finishAll marks finished every train that can call at all its remaining
// stops, over and over, as each one finished frees its track for the rest.
func (ck *safetyCheck) finishAll(st *checkState) {
	disp := ck.disp
	for progress := true; progress; {
		progress = false
		for i := range ck.parts {
			if st.finished[i] || ck.held(st, i) {
				continue
			}
			if len(st.remaining[i]) > 0 {
				ends, err := disp.visits.VisitEnds(disp.world, st.pos[i], st.remaining[i], ck.blockedSet(st, i))
				if err != nil || len(ends) == 0 {
					continue
				}
			}
			st.finished[i] = true
			progress = true
		}
	}
}

// search tries every way of moving trains on, at most depth moves, after
// which every train must be able to finish.
func (ck *safetyCheck) search(st *checkState, depth int) bool {
	if depth == 0 {
		ck.cut = true
		return false
	}
	key := st.key()
	if d, ok := ck.seen[key]; ok && d >= depth {
		return false
	}
	ck.seen[key] = depth
	disp := ck.disp
	for i := range ck.parts {
		if st.finished[i] || len(st.remaining[i]) == 0 || ck.held(st, i) {
			continue
		}
		n := 1
		if ck.mile[i] > st.advanced[i] {
			n = ck.mile[i] - st.advanced[i] // trains held for it wait for all of it
		} else if len(st.remaining[i]) < 2 {
			continue // one stop left: moving on is finishing
		}
		ends, err := disp.visits.VisitEnds(disp.world, st.pos[i], st.remaining[i][:n], ck.blockedSet(st, i))
		if err != nil {
			continue
		}
		for _, end := range ends {
			if ck.budget <= 0 {
				return false
			}
			ck.budget--
			next := st.clone()
			next.moveTo(i, n, end, ck.standingHolds(ck.parts[i].train, end))
			ck.finishAll(next)
			if !slices.Contains(next.finished, false) || ck.search(next, depth-1) {
				return true
			}
		}
	}
	return false
}

// key identifies where the trains stand, so the search can tell a state it
// has reached before by another order of moves.
func (st *checkState) key() string {
	var b strings.Builder
	for i := range st.pos {
		if st.finished[i] {
			b.WriteString("F;")
			continue
		}
		fmt.Fprintf(&b, "%d", st.advanced[i])
		for _, p := range st.pos[i] {
			b.WriteString(" " + p.At.Id.String())
			if p.Via != nil {
				b.WriteString("<" + p.Via.Track.Id.String())
			}
		}
		b.WriteString(";")
	}
	return b.String()
}
