package sim

import (
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
)

// Rake links (decision T-b in docs/trainapp/reversals/plan.md).
//
// A train A whose rake forms B (ops.Train.Forms) does not leave the world
// from its last stop. It stands on its platform track, wholly (R-a), for
// its own dwell there; then it changes ends and becomes B: the interlocking
// hands B the track (Interlocking.Turn), B takes the train's place on it,
// facing back the way A came, and A is gone. B never enters from the
// world's edge. It stands on at its first stop until its own departure, and
// no earlier than A's arrival plus B's turnaround time.
//
// Until then B is outside the world, and the deadlock check and the
// look-ahead see the pair as one train: A's stops run on into B's, A
// reversing at the join.

// linkRakes links the trains whose rake forms another the sim runs too,
// where the other starts at the station the first ends at and both stop
// there (ops.CheckLinks). A train that forms one not in this sim, or one it
// cannot, leaves the world as before.
func (s *Sim) linkRakes() {
	s.forms = map[ids.TrainID]*ops.Train{}
	s.formedBy = map[ids.TrainID]*ops.Train{}
	byNumber := map[string]*ops.Train{}
	for _, t := range s.trains {
		byNumber[t.Number] = t
	}
	for _, a := range s.trains {
		sched := a.Schedule()
		b, ok := byNumber[a.Forms]
		linked := ok && a.Forms != "" && b != a && s.formedBy[b.ID()] == nil
		if linked {
			last, first := sched[len(sched)-1], b.Schedule()[0]
			linked = last.StnCode == first.StnCode && !last.IsPass() && !first.IsPass()
		}
		if linked {
			s.forms[a.ID()], s.formedBy[b.ID()] = b, a
		}
	}
	// a ring of links would have no train enter: break it at its first
	for _, t := range s.trains {
		for x := s.formedBy[t.ID()]; x != nil; x = s.formedBy[x.ID()] {
			if x == t {
				delete(s.forms, s.formedBy[t.ID()].ID())
				delete(s.formedBy, t.ID())
				break
			}
		}
	}
	for _, t := range s.trains {
		sched := t.Schedule()
		sched[len(sched)-1].SetTurnsRound(s.forms[t.ID()] != nil)
	}
}

// formedFrom is the train whose rake forms t, nil if none.
func (s *Sim) formedFrom(t *ops.Train) *ops.Train {
	return s.formedBy[t.ID()]
}

// FormedFrom is the number of the train whose rake formed or forms t in this
// run, "" if none.
func (s *Sim) FormedFrom(t *ops.Train) string {
	if a := s.formedBy[t.ID()]; a != nil {
		return a.Number
	}
	return ""
}

// waitingRake is the train t's rake forms, if that train is still to be
// formed: what the deadlock check and the look-ahead run t on into.
func (s *Sim) waitingRake(t *ops.Train) *ops.Train {
	b := s.forms[t.ID()]
	if b == nil || s.trainCtrllers[b.ID()].phase != phaseOutside {
		return nil
	}
	return b
}

// handOver ends train A's run at its last stop by forming B from its rake:
// B takes the track A stands on, the other way round. It reports false,
// having failed the run, if A is not wholly on one track.
func (tc *TrainController) handOver(b *ops.Train) bool {
	a := tc.train
	sim := tc.sim
	if body := a.Body(); len(body) != 1 {
		tc.fail("cannot form %s: the train is on %d tracks, not wholly on its platform track", b.Number, len(body))
		return false
	}
	route, err := sim.ilk.Turn(a.Route(), b.ID())
	if err != nil {
		tc.fail("%v", err)
		return false
	}
	last, _ := a.CurrentStop()
	arrived := last.ActArrTime
	last.RecordDeparture(sim.CurTime())
	tc.cancelStep()
	a.ClearMovement()
	sim.dispatcher.Forget(a.ID())
	tc.phase = phaseExited
	sim.ScheduleEventNext(ops.TrainForms, b, a.ID())
	sim.ScheduleEventNext(ops.WorldExited, a, a.ID())

	bc := sim.trainCtrllers[b.ID()]
	b.FormOn(route)
	bc.form(arrived)
	return true
}

// form starts the train standing at its first stop, just formed from
// another's rake that arrived there at arrived: it stands its dwell, and at
// least until its turnaround is done. It never arrived, so its arrival is
// counted as when it was formed, or its timetabled one if that is later.
func (tc *TrainController) form(arrived float64) {
	t := tc.train
	sim := tc.sim
	now := sim.CurTime()
	stop, _ := t.CurrentStop()
	stop.RecordArrival(max(now, stop.ArrTime))
	stop.SetReadyAt(arrived + float64(sim.turnaround[t.ID()]))
	tc.recordPlatform(stop)
	tc.phase = phaseDwelling
	tc.turned, tc.turnedOn = true, t.Route()
	tc.since = now
	sim.dispatcher.turned(t.ID(), t.Route())
	dwell := stop.ExpDwellTime(now, sim.MinStop()) + stop.ExtraStand()
	tc.arrivedAt = now
	tc.dwellEnd = now + max(float64(dwell), des.MinDeltaTime)
	sim.ScheduleEventNext(ops.TrainFormed, t, t.ID())
	sim.ScheduleEventAfter(dwell, ops.TrainDwellEnd, t, t.ID())
}

// formedProjection starts the look-ahead of a train still to be formed from
// a's rake: on a's last platform track, the other way round, from when a is
// due to leave it: the step, when it takes the track, and its visit there.
// It reports false if a is not projected to get there.
func (p *precedence) formedProjection(b, a *ops.Train, horizon float64) (infra.Step, float64, visit, bool) {
	if p.building[a.ID()] {
		return infra.Step{}, 0, visit{}, false
	}
	var ap *projection
	if horizon > p.cfg.horizon() {
		ap = p.projectLong(a)
	} else {
		ap = p.project(a)
	}
	av, ok := ap.visitOf(len(a.Schedule()) - 1)
	if !ok {
		return infra.Step{}, 0, visit{}, false
	}
	s := p.sim
	sp := b.Schedule()[0]
	st := ap.slots[av.slot].step
	step := infra.Step{Edge: st.Edge, From: st.To, To: st.From}
	enter := av.dep
	dep := max(enter+s.dwellAt(sp, enter), av.arr+float64(s.turnaround[b.ID()]))
	v := visit{stop: 0, stn: av.stn, pf: av.pf, arr: max(enter, sp.ArrTime), dep: dep, committed: true}
	return step, enter, v, true
}

// rakeVisits are the stops t's rake still runs to as the train it forms,
// once t has finished: none if it forms none still to be formed.
func (s *Sim) rakeVisits(t *ops.Train) []infra.Visit {
	b := s.waitingRake(t)
	if b == nil {
		return nil
	}
	var out []infra.Visit
	for _, sp := range b.Schedule()[1:] {
		out = append(out, visitOf(b, sp))
	}
	return out
}
