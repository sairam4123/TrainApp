package timetable

import (
	"fmt"
	"os"
	"slices"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
)

// Line waits. Precedence may hold a train at a signal on the line, short of a
// station where the timetable has no stop. The run counts the wait in the
// running time to the next point, but a run of the timetable has nothing to
// hold the train there again: it runs free, gets there early and takes a
// platform or track another train is timed to use. So FromRun records each
// such wait on the point it was on the way to, and Round moves it back to
// the train's last stop or halt, which it leaves that much later: the
// running time is only running, and the train waits at a platform rather than
// on the line.

// LineWait is a precedence hold on the line on the way to a point, and the
// running time it cost.
type LineWait struct {
	Track string  `json:"track"`          // where it was held, by id as in Via
	Name  string  `json:"name,omitempty"` // its display name, if it has one
	For   string  `json:"for,omitempty"`  // the train it was held for
	Since float64 `json:"since"`          // the hold, from the run's decisions
	Until float64 `json:"until"`
	Min   float64 `json:"min"` // running time lost
	// To is, once Round has moved the wait back to a stop or halt
	// (Point.WaitsAhead), the station it was on the way to.
	To string `json:"to,omitempty"`
}

// lineWaits records the run's precedence holds on the line on the trains of
// tt, which FromRun has just built from the run. What each cost is the
// train's arrival at the point less its arrival there run alone, from the
// same departure from its last stop or halt: the hold span is not it, as much
// of a hold is spent braking and creeping. Only trains with a hold are run
// alone. A train it cannot run alone keeps no line waits, and a warning.
func lineWaits(s *sim.Sim, tt *Timetable) {
	w := s.World()
	byName := map[string]string{} // a hold names the track it is on as the track prints
	for _, trk := range w.TrackGraph.ListTracks() {
		byName[trk.String()] = trk.Id.String()
	}
	type leg struct{ i, k int }
	waits := map[leg][]LineWait{}
	var legs []leg
	for _, d := range s.Decisions() {
		if d.Action != sim.ActionHold || d.At == "" {
			continue
		}
		if _, ok := w.GetStation(ids.StnCode(d.At)); ok {
			continue // held at a station: a stop or halt, timed as it is
		}
		i := slices.IndexFunc(tt.Trains, func(t Train) bool { return t.Number == d.Train.Number })
		if i < 0 {
			continue
		}
		track, name := d.At, ""
		if id, ok := byName[d.At]; ok && id != d.At {
			track, name = id, d.At
		}
		k := legOf(tt.Trains[i].Points, track, d.Since)
		if k < 0 {
			continue
		}
		until := d.Until
		if d.Ended >= d.Since && d.Ended > 0 {
			until = d.Ended
		}
		lw := LineWait{Track: track, Name: name, For: d.For.Number, Since: d.Since, Until: until}
		key := leg{i, k}
		if _, ok := waits[key]; !ok {
			legs = append(legs, key)
		}
		// the same hold made again, or renewed, is one wait
		n := slices.IndexFunc(waits[key], func(o LineWait) bool { return o.Track == lw.Track && o.For == lw.For })
		if n < 0 {
			waits[key] = append(waits[key], lw)
			continue
		}
		o := &waits[key][n]
		o.Since, o.Until = min(o.Since, lw.Since), max(o.Until, lw.Until)
	}
	if len(legs) == 0 {
		return
	}
	alone := map[int][]*ops.SchedulePoint{} // train -> its schedule, run alone
	for _, l := range legs {
		if _, ok := alone[l.i]; ok {
			continue
		}
		sched, err := runAlone(w, s.Priorities, tt.Trains[l.i])
		if err != nil {
			t := &tt.Trains[l.i]
			t.Warnings = append(t.Warnings, fmt.Sprintf("line waits not moved: %v", err))
		}
		alone[l.i] = sched
	}
	for _, l := range legs {
		sched := alone[l.i]
		p := &tt.Trains[l.i].Points[l.k]
		if l.k >= len(sched) || !sched[l.k].Arrived() {
			continue
		}
		lost := p.Arr - sched[l.k].ActArrTime
		if lost <= haltNoiseMin {
			continue
		}
		ws := waits[l]
		// several holds on one leg share what it lost, by how long each was
		span := 0.0
		for _, lw := range ws {
			span += max(lw.Until-lw.Since, 0)
		}
		for n := range ws {
			if span > 0 {
				ws[n].Min = lost * max(ws[n].Until-ws[n].Since, 0) / span
			} else {
				ws[n].Min = lost / float64(len(ws))
			}
		}
		p.LineWaits = ws
	}
}

// legOf is the point of the train whose way there (Via) has the track, and
// which it was on the way to at time at; -1 if none.
func legOf(points []Point, track string, at float64) int {
	found := -1
	for k := 1; k < len(points); k++ {
		if !slices.ContainsFunc(points[k].Via, func(v Via) bool { return v.Track == track }) {
			continue
		}
		if points[k-1].Dep >= 0 && at >= points[k-1].Dep-1e-9 && (!points[k].Reached() || at <= points[k].Arr+1e-9) {
			return k
		}
		if found < 0 {
			found = k
		}
	}
	return found
}

// runAlone runs the train's raw timetable alone over the world, timed as in
// the run and kept to its platforms, as a check run would, and returns its
// schedule as run: a point it never got to is not Arrived. Timed, it leaves
// each stop or halt when it did in the run, so what it gains on a leg is what
// the leg lost to other trains.
func runAlone(w *infra.World, prio *sim.PriorityConfig, tr Train) ([]*ops.SchedulePoint, error) {
	dir, err := os.MkdirTemp("", "trainapp-linewait-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	s, err := NewCheckSim(w, prio, Timetable{Trains: []Train{tr}}, CheckPlan, dir)
	if err != nil {
		return nil, err
	}
	if err := s.Run(); err != nil {
		return nil, fmt.Errorf("train %s alone: %w", tr.Number, err)
	}
	st := s.Status()
	if len(st) == 0 {
		return nil, fmt.Errorf("train %s has no times", tr.Number)
	}
	return st[0].Train.Schedule(), nil
}

// moveLineWaits moves each line wait in tt back to the train's last stop or
// halt before it (or its first point): that departure, and the passes and the
// way between, move on by what the wait cost, and the arrival it was on the
// way to stays, so the running time there is only running. The wait is
// recorded on the stop or halt as a wait ahead. A pass stays a pass.
func moveLineWaits(tt *Timetable) {
	for i := range tt.Trains {
		ps := tt.Trains[i].Points
		moved := false
		for k := 1; k < len(ps); k++ {
			if len(ps[k].LineWaits) == 0 || !ps[k].Reached() {
				continue
			}
			s := k - 1
			for s > 0 && ps[s].Kind == KindPass {
				s--
			}
			if ps[s].Kind == KindPass || ps[s].Dep < 0 {
				continue // an entry at a pass, which is kept as it is
			}
			total := 0.0
			for _, lw := range ps[k].LineWaits {
				total += lw.Min
			}
			ps[s].Dep += total
			for q := s + 1; q < k; q++ {
				ps[q].Arr += total
				ps[q].Dep += total
				ps[q].Via = shiftVia(ps[q].Via, total, total)
			}
			ps[k].Via = moveVia(ps[k].Via, ps[k].LineWaits)
			for _, lw := range ps[k].LineWaits {
				lw.To = ps[k].Stn
				ps[s].WaitsAhead = append(slices.Clip(ps[s].WaitsAhead), lw)
			}
			ps[k].LineWaits = nil
			moved = true
		}
		if moved {
			tt.Trains[i].fill()
		}
	}
}

// moveVia is the way to a point moved on for its line waits: each track before a held one moves on by its wait, and the held one's
// entry does but not when it was left.
func moveVia(vs []Via, waits []LineWait) []Via {
	vs = slices.Clone(vs)
	held := make([]int, len(waits))
	for n, lw := range waits {
		held[n] = slices.IndexFunc(vs, func(v Via) bool { return v.Track == lw.Track })
		if held[n] < 0 {
			held[n] = len(vs) - 1
		}
	}
	for j := range vs {
		in, out := 0.0, 0.0
		for n, lw := range waits {
			if j <= held[n] {
				in += lw.Min
			}
			if j < held[n] {
				out += lw.Min
			}
		}
		vs[j].In += in
		if vs[j].Out >= 0 {
			vs[j].Out += out
		}
	}
	return vs
}

// shiftVia is the way moved on: entries by in, exits by out.
func shiftVia(vs []Via, in, out float64) []Via {
	vs = slices.Clone(vs)
	for n := range vs {
		vs[n].In += in
		if vs[n].Out >= 0 {
			vs[n].Out += out
		}
	}
	return vs
}
