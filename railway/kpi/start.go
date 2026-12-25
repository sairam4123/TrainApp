package kpi

import (
	"slices"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
)

// A run started from a saved state (sim.Sim.Start) is measured from then
// on. What each train had lost by then, its delay at the start, is taken off
// its delay, and only the minutes after the start of its waits, holds, stands
// and running count. The delay at the start is worked out from the state
// alone, so two runs from the same state start level and can be compared.

// runStart is where a run started from a state began; nil for a whole run.
type runStart struct {
	at     float64
	trains map[string]*trainStart
}

// trainStart is where one train was at the start of the run.
type trainStart struct {
	at      float64
	left    bool // it had left the world
	arrived int  // how many of its points it had arrived at
	// k is the point it stood at or, not standing, was on its way to (the
	// first, if it had still to enter), over the way's track number via
	k        int
	standing bool
	via      int
	// free is when it would have been where it was running free, and delay
	// how far behind that it was; 0 without a free run
	free, delay float64
	// late is how late it was against the timetable
	late float64
	// arrivedAt is when it reached the end of the platform it stood at, -1
	// if it was still running along it
	arrivedAt float64
	// lateEntry is what was still to come of a disruption's late entry
	lateEntry float64
}

func newRunStart(s *sim.Sim, opts Options) *runStart {
	if s.Start == nil {
		return nil
	}
	saved := map[string]*sim.StateTrain{}
	for i := range s.Start.Trains {
		saved[s.Start.Trains[i].Number] = &s.Start.Trains[i]
	}
	late := map[string]float64{}
	for _, d := range opts.Disruptions {
		if d.Kind == ops.DisruptLateEntry {
			late[d.Train] += d.Min
		}
	}
	rs := &runStart{at: s.Start.T, trains: map[string]*trainStart{}}
	for _, st := range s.Status() {
		n := st.Train.Number
		if saved[n] == nil {
			continue
		}
		var free *FreeRun
		if fr, ok := opts.Free[n]; ok && len(fr.Calls) >= len(st.Train.Schedule()) {
			free = &fr
		}
		rs.trains[n] = newTrainStart(st.Train, saved[n], free, rs.at, late[n])
	}
	return rs
}

// train is where the train was at the start, nil for a whole run.
func (rs *runStart) train(number string) *trainStart {
	if rs == nil {
		return nil
	}
	return rs.trains[number]
}

// newTrainStart works out where the train was from its state st. free is its
// free run, which may be nil, and late the minutes its entry was held up.
func newTrainStart(t *ops.Train, st *sim.StateTrain, free *FreeRun, at, late float64) *trainStart {
	sched := t.Schedule()
	ts := &trainStart{at: at, arrivedAt: -1}
	departed, vias := 0, map[int]int{}
	for _, p := range st.Points {
		if p.Arr != nil {
			ts.arrived = max(ts.arrived, p.K+1)
		}
		if p.Dep != nil {
			departed = max(departed, p.K+1)
		}
		vias[p.K] = len(p.Via)
	}
	if st.Phase == "exited" || departed >= len(sched) {
		ts.left, ts.k = true, len(sched)
		return ts
	}
	planned := sched[0].ArrTime - late
	if ts.arrived == 0 {
		// still to enter
		ts.lateEntry = overlap(planned, sched[0].ArrTime, at, sched[0].ArrTime)
		if isTimed(t) {
			ts.late = max(at-planned, 0)
		}
		if free != nil {
			ts.free = min(at, free.Calls[0].ArrMin)
			ts.delay = at - ts.free
		}
		return ts
	}

	if isTimed(t) {
		// at the last point the timetable gives a time for, or by how long
		// the next is overdue
		for k := range ts.arrived {
			due := sched[k].ArrTime
			if k == 0 {
				due = planned
			}
			if due >= 0 {
				ts.late = max(sched[k].ActArrTime-due, 0)
			}
		}
		for _, sp := range sched[ts.arrived:] {
			if sp.ArrTime >= 0 {
				ts.late = max(ts.late, at-sp.ArrTime)
				break
			}
		}
	}

	if departed < ts.arrived {
		ts.k, ts.standing = ts.arrived-1, true
		if st.Phase != "running" {
			ts.arrivedAt = st.ArrivedAt
			if st.EdgeExit > 0 && st.EdgeExit <= at {
				ts.arrivedAt = st.EdgeExit // it arrives an event step after its front stops
			}
		}
		if free != nil {
			fc := free.Calls[ts.k]
			ts.free = fc.ArrMin + min(at-sched[ts.k].ActArrTime, fc.DepMin-fc.ArrMin)
			ts.delay = at - ts.free
		}
		return ts
	}

	ts.k = departed
	ts.via = max(vias[ts.k]-1, 0)
	if free == nil {
		return ts
	}
	// a train running along a track has lost nothing there until it has been
	// on it for longer than running free: its state does not say how it will
	// go on. One stopped at a signal has run all of it.
	gone := func(alone float64) float64 {
		if st.Phase != "running" {
			return alone
		}
		return min(at-st.Since, alone)
	}
	left, arrive := free.Calls[ts.k-1].DepMin, free.Calls[ts.k].ArrMin
	front, via := free.Calls[ts.k].Front, sched[ts.k].Via
	shared := sharedWay(sched[ts.k], free.Calls[ts.k])
	freeIn := func(i int) float64 {
		switch {
		case i == 0:
			return left
		case i < len(front):
			return front[i].InMin
		}
		return arrive
	}
	if on, ok := free.on(headTrack(st), left, arrive); ok {
		ts.free = on.enter + gone(on.travelEnd-on.enter)
	} else if ts.via < shared {
		ts.free = freeIn(ts.via) + gone(freeIn(ts.via+1)-freeIn(ts.via))
	} else {
		// it went another way than running free: likewise, over the whole
		// of the way from where they part
		since := sched[ts.k-1].ActDeptTime
		if shared > 0 && shared < len(via) {
			since = via[shared].In
		}
		ts.free = freeIn(shared) + min(at-since, arrive-freeIn(shared))
	}
	ts.delay = at - ts.free
	return ts
}

// headTrack is the track the saved train's front was on, by id.
func headTrack(st *sim.StateTrain) string {
	if len(st.Body) == 0 {
		return ""
	}
	return st.Body[len(st.Body)-1].Track
}

// on is the free-running train's time on a track it ran along between from
// and to, if it did.
func (f *FreeRun) on(track string, from, to float64) (occupation, bool) {
	for _, o := range f.occs {
		if o.track.Id.String() == track && o.travelEnd >= 0 && o.enter >= from-1e-6 && o.travelEnd <= to+1e-6 {
			return o, true
		}
	}
	return occupation{}, false
}

// sharedWay is how many tracks of the way to a point the train ran over as
// it does running free, before the ways part.
func sharedWay(sp *ops.SchedulePoint, free FreeCall) int {
	n := 0
	for n < len(sp.Via) && n < len(free.Front) && sp.Via[n].Track == free.Front[n].Track {
		n++
	}
	return n
}

// firstArrival is when the train's front reached the end of its entry
// platform: as c saw it, or as the state has it. -1 if never.
func (ts *trainStart) firstArrival(t *ops.Train, c *Collector) float64 {
	if ts == nil || ts.arrived == 0 || ts.k == 0 && ts.arrivedAt < 0 {
		return c.arrivedAt(t.Number)
	}
	return ts.arrivedAt // -1 once it had left the platform
}

// waitsFrom are the minutes of the waits after the start.
func (ts *trainStart) waitsFrom(ws []Wait, points []int) ([]Wait, []int) {
	if ts == nil {
		return ws, points
	}
	var out []Wait
	var ks []int
	for i, w := range ws {
		end := w.FromMin + w.Min
		if w.FromMin = max(w.FromMin, ts.at); end-w.FromMin < minWait {
			continue
		}
		w.Min = end - w.FromMin
		out, ks = append(out, w), append(ks, points[i])
	}
	return out, ks
}

// piecesFrom are the minutes of the pieces after the start.
func (ts *trainStart) piecesFrom(ps []piece) []piece {
	if ts == nil {
		return ps
	}
	var out []piece
	for _, p := range ps {
		end := p.FromMin + p.Min
		if p.FromMin = max(p.FromMin, ts.at); end > p.FromMin {
			p.Min = end - p.FromMin
			out = append(out, p)
		}
	}
	return out
}

// primary is the disruptions' minutes on the train still to come at the
// start. ps are its pieces after it.
func (ts *trainStart) primary(t *ops.Train, ds []ops.Disruption, ps []piece) float64 {
	total := ts.lateEntry
	for _, d := range ds {
		if d.Train != t.Number || d.Kind != ops.DisruptStand {
			continue
		}
		k := slices.IndexFunc(t.Schedule(), func(sp *ops.SchedulePoint) bool { return sp.StnCode == d.Stn })
		if k >= ts.arrived {
			total += d.Min
		}
	}
	if ts.standing {
		for _, p := range ps {
			if p.k == ts.k && p.Cause == CauseDisruption {
				total += p.Min
			}
		}
	}
	return total
}

// occsFrom cuts occupations to what is after at, leaving out those over by
// then.
func occsFrom(occs []occupation, end, at float64) []occupation {
	var out []occupation
	for _, o := range occs {
		if _, _, leave := o.span(end); leave <= at {
			continue
		}
		o.reserved, o.enter = max(o.reserved, at), max(o.enter, at)
		if o.travelEnd >= 0 {
			o.travelEnd = max(o.travelEnd, at)
		}
		out = append(out, o)
	}
	return out
}
