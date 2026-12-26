package sim

import (
	"errors"
	"fmt"
	"slices"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
	"trainapp/units"
)

// How trains come into the world (docs/trainapp/midline_starts/plan.md).
//
// At a station with a platform track at the world's edge a train runs in from
// the edge, over that track. At any other it starts standing on a platform
// track, facing its next stop: the train is made up there, and nothing says
// how it got there. Either way it first asks for its track (RequestEntry),
// and waits outside, holding nothing, until it is granted it.

// entryWay is one way a train can come into the world: a platform track of
// its first station, and the steps it is granted.
type entryWay struct {
	pf *infra.Platform
	// steps are the platform track's, last, run the way the train leaves. For
	// a train that starts standing and is longer than that track, the
	// tracks its tail stands on come before it.
	steps    []infra.Step
	standing bool // it starts standing there, not running in from the edge
	// line is the running line a standing train leaves over, zero if none
	line ids.TrackID
	// bothWays: line is signalled both ways
	bothWays bool
}

func (w entryWay) platformStep() infra.Step { return w.steps[len(w.steps)-1] }

func (w entryWay) path() *infra.Path {
	p := &infra.Path{InitPoint: w.steps[0].From}
	for _, st := range w.steps {
		p.Edges = append(p.Edges, st.Edge)
	}
	return p
}

// start is where the train is before it comes in this way: about to take the
// first track of it. At the world's edge a point is enough, as there is only
// one way to go. A train that starts standing could otherwise be thought to
// leave its platform backwards, so it is held to the platform track.
func (w entryWay) start() infra.Position {
	if !w.standing {
		return infra.Position{At: w.steps[0].From}
	}
	st := w.platformStep()
	return infra.Position{At: st.From, Onto: st.Edge}
}

// findEntries works out how each train can come into the world, and refuses
// one that cannot. The layout and the schedules do not change during a run,
// so nor does this. Trains formed from another's rake do not come in; an
// unknown station is left for the run to report.
func (s *Sim) findEntries() error {
	s.entries = map[ids.TrainID][]entryWay{}
	var errs []error
	for _, t := range s.trains {
		stn, ok := s.world.GetStation(t.Schedule()[0].StnCode)
		if !ok || s.formedBy[t.ID()] != nil {
			continue
		}
		ways := s.edgeEntries(stn)
		var err error
		if len(ways) == 0 {
			ways, err = s.standingEntries(t, stn)
		} else if sp := t.Schedule()[0]; !slices.ContainsFunc(ways, func(w entryWay) bool { return callable(sp, w.pf) && turnable(t, sp, w.pf) }) {
			err = fmt.Errorf("train %s: cannot enter at %s: it calls there, and no track at the world's edge there can take its call", t.Number, stn.Code)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		s.entries[t.ID()] = ways
	}
	return errors.Join(errs...)
}

// edgeEntries are the station's platform tracks that touch the world's edge.
func (s *Sim) edgeEntries(stn *infra.Station) []entryWay {
	var out []entryWay
	for _, pf := range stn.Platforms() {
		b := s.world.TrackGraph.FindWorldBoundaryPoint(pf.Track)
		if b == nil {
			continue
		}
		edge, _ := s.world.TrackGraph.Edge(pf.Track)
		out = append(out, entryWay{pf: pf, steps: []infra.Step{{Edge: edge, From: b, To: edge.Other(b)}}})
	}
	return out
}

// standingEntries are the platform tracks t can start standing on, each
// facing the way it is to leave: one it can make all its stops from. As
// anywhere, it sets off against the signals only if no platform lets it set
// off with them. A platform the train does not fit is offered only if it fits
// none (fitOf), even while the ones it fits are taken; one whose track is too
// short as well, only if every track is, and there is track behind it for the
// tail.
func (s *Sim) standingEntries(t *ops.Train, stn *infra.Station) ([]entryWay, error) {
	sched := t.Schedule()
	sp := sched[0]
	if sp.IsPass() {
		return nil, fmt.Errorf("train %s: cannot start with a pass at %s, which is not at the world's edge: it starts standing there, so make it a stop", t.Number, stn.Code)
	}
	var rest []infra.Visit
	for _, next := range sched[1:] {
		rest = append(rest, visitOf(t, next))
	}
	if b := s.forms[t.ID()]; b != nil {
		for _, next := range b.Schedule()[1:] {
			rest = append(rest, visitOf(b, next))
		}
	}

	var correct, wrong []entryWay
	for _, pf := range stn.Platforms() {
		if !callable(sp, pf) || !turnable(t, sp, pf) {
			continue
		}
		edge, _ := s.world.TrackGraph.Edge(pf.Track)
		var best *entryWay
		var bestLeg infra.RankedPath
		for _, from := range []*infra.TrackPoint{edge.From, edge.To} {
			st := infra.Step{Edge: edge, From: from, To: edge.Other(from)}
			ends, err := s.world.VisitEnds([]infra.Position{endOf(st)}, rest, nil)
			if err != nil {
				return nil, fmt.Errorf("train %s: %w", t.Number, err)
			}
			if len(ends) == 0 {
				continue
			}
			w := entryWay{pf: pf, steps: []infra.Step{st}, standing: true}
			leg, ok := s.firstLeg(sched, st)
			if ok {
				steps, _ := leg.Path.Steps()
				_, w.line = stationPart(stn, steps)
				w.bothWays = leg.BothWays
			}
			if best == nil || betterLeg(leg, bestLeg) {
				best, bestLeg = &w, leg
			}
		}
		switch {
		case best == nil:
		case bestLeg.FollowsSignals:
			correct = append(correct, *best)
		default:
			wrong = append(wrong, *best)
		}
	}
	ways := correct
	if len(ways) == 0 {
		ways = wrong
	}
	if len(ways) == 0 {
		return nil, fmt.Errorf("train %s: cannot start at %s: from no platform there can it make the rest of its stops", t.Number, stn.Code)
	}

	best := fitsNeither
	for _, w := range ways {
		best = min(best, fitOf(t, sp, w.pf))
	}
	if best < fitsNeither {
		return slices.DeleteFunc(ways, func(w entryWay) bool { return fitOf(t, sp, w.pf) > best }), nil
	}
	var out []entryWay
	for _, w := range ways {
		st := w.platformStep()
		if tail := s.tailBehind(st, float64(t.Length-w.pf.Track.Length)); tail != nil {
			w.steps = append(tail, st)
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("train %s: cannot start at %s: it is %.0f m long, longer than every track it could start on, with no room behind them", t.Number, stn.Code, float64(t.Length))
	}
	return out, nil
}

// firstLeg is the best way from the end of st to the second point of sched.
// It reports false if there is no second point.
func (s *Sim) firstLeg(sched []*ops.SchedulePoint, st infra.Step) (infra.RankedPath, bool) {
	var best infra.RankedPath
	if len(sched) < 2 {
		return infra.RankedPath{FollowsSignals: true}, false
	}
	next, ok := s.world.GetStation(sched[1].StnCode)
	if !ok {
		return best, false
	}
	for _, pf := range next.Platforms() {
		ranked, err := s.world.RankedPaths(st.To, st.Edge, pf.Track)
		if err == nil && len(ranked) > 0 && (best.Path == nil || betterLeg(ranked[0], best)) {
			best = ranked[0]
		}
	}
	return best, best.Path != nil
}

// betterLeg reports whether a is a better way than b, as RankedPaths orders
// them: with the signals first, then off lines signalled both ways, then the
// shorter.
func betterLeg(a, b infra.RankedPath) bool {
	if a.FollowsSignals != b.FollowsSignals {
		return a.FollowsSignals
	}
	if a.BothWays != b.BothWays {
		return b.BothWays
	}
	return a.Path != nil && b.Path != nil && a.Path.Length() < b.Path.Length()
}

// tailBehind is the steps a train facing along st stands on behind it, first
// the one under its rear, when over metres of it do not fit on st: the way
// back with the fewest tracks, run with the signals if one is. nil if there
// is none. It never reaches onto another platform track.
func (s *Sim) tailBehind(st infra.Step, over float64) []infra.Step {
	type part struct {
		steps []infra.Step // from st back
		left  float64
	}
	var against []infra.Step
	queue := []part{{steps: []infra.Step{st}, left: over}}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		ahead := p.steps[len(p.steps)-1]
		for _, e := range s.world.TrackGraph.EdgesAt(ahead.From) {
			back := infra.Step{Edge: e, From: e.Other(ahead.From), To: ahead.From}
			if !s.world.TrackGraph.TransitionAllowed(ahead.From, e, ahead.Edge) || s.world.IsStationPlatform(e.Track) ||
				slices.ContainsFunc(p.steps, func(x infra.Step) bool { return x.Edge == e }) {
				continue
			}
			n := part{steps: append(slices.Clone(p.steps), back), left: p.left - float64(e.Track.Length)}
			if n.left > 0 {
				queue = append(queue, n)
				continue
			}
			tail := slices.Clone(n.steps[1:])
			slices.Reverse(tail)
			if !slices.ContainsFunc(tail, func(x infra.Step) bool { return !s.world.RunsCorrectWay(x) }) {
				return tail
			}
			if against == nil {
				against = tail
			}
		}
	}
	return against
}

// entryOn is how the train comes in on platform pf, if it can.
func (s *Sim) entryOn(t *ops.Train, pf *infra.Platform) (entryWay, bool) {
	ways := s.entries[t.ID()]
	i := slices.IndexFunc(ways, func(w entryWay) bool { return w.pf == pf })
	if i < 0 {
		return entryWay{}, false
	}
	return ways[i], true
}

// startsStanding reports whether the train starts standing on a platform.
func (s *Sim) startsStanding(t *ops.Train) bool {
	ways := s.entries[t.ID()]
	return len(ways) > 0 && ways[0].standing
}

// start has the train, granted route as its way into the world, stand there:
// it is on all of it at once, at rest, and begins its dwell at its first
// stop.
func (tc *TrainController) start(route *interlocking.Route) {
	t := tc.train
	sim := tc.sim
	for range route.End() {
		if _, err := sim.ilk.Enter(route); err != nil {
			tc.fail("%v", err)
			return
		}
	}
	t.FormOn(route)
	now := sim.CurTime()
	stop, _ := t.CurrentStop()
	stop.RecordArrival(now)
	dwell := stop.ExpDwellTime(now, sim.MinStop()) + stop.ExtraStand()
	if stn, ok := sim.world.GetStation(stop.StnCode); ok {
		_, extra := sim.overhang(t, stop, platformOf(stn, t.CurrentTrack()))
		dwell += units.Min(extra)
	}
	sim.ScheduleEventNext(ops.TrainStarted, t, t.ID())
	tc.standFor(route, dwell)
}

// standFor begins the dwell of a train that has not run to its stop but was
// put on route there, standing.
func (tc *TrainController) standFor(route *interlocking.Route, dwell units.Minutes) {
	t := tc.train
	sim := tc.sim
	now := sim.CurTime()
	stop, _ := t.CurrentStop()
	tc.recordPlatform(stop)
	tc.phase = phaseDwelling
	tc.turned, tc.turnedOn = true, route
	tc.since, tc.arrivedAt = now, now
	tc.dwellEnd = now + max(float64(dwell), des.MinDeltaTime)
	sim.dispatcher.turned(t.ID(), route)
	sim.ScheduleEventAfter(dwell, ops.TrainDwellEnd, t, t.ID())
}
