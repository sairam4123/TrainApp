package sim

import (
	"errors"
	"fmt"
	"math"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/motion"
	"trainapp/railway/ops"
	"trainapp/units"
)

// StartNotes are what whoever restarted the run from a state (Start) should
// know: why it may differ from the run the state came from. Empty if it
// should not.
func (s *Sim) StartNotes() []string { return s.notes }

// checkStart refuses a state of another version, or of another world or
// schedule than the sim's.
func (s *Sim) checkStart() error {
	s.notes = nil
	st := s.Start
	if err := checkVersion(st.Version); err != nil {
		return fmt.Errorf("sim: %w", err)
	}
	world, err := s.world.Hash()
	if err != nil {
		return err
	}
	if world != st.WorldHash {
		return fmt.Errorf("sim: %w", ErrStateWorld)
	}
	if s.scheduleErr != nil {
		return s.scheduleErr
	}
	if s.scheduleHash != st.ScheduleHash {
		return fmt.Errorf("sim: %w", ErrStateSchedule)
	}
	settings, err := s.settingsHash()
	if err != nil {
		return err
	}
	if settings != st.SettingsHash {
		s.notes = append(s.notes, "the profile or the rules have changed since the state was saved: the run will differ from the one it came from")
	}
	return nil
}

// restorer puts a State back into a sim, resolving the ids in it. It keeps
// the first thing it cannot find in err.
type restorer struct {
	s      *Sim
	st     *State
	edges  map[string]*infra.GraphEdge
	points map[string]*infra.TrackPoint
	err    error
}

func (r *restorer) fail(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(format, args...)
	}
}

// restore puts the sim, just made by Init, where the state has it.
func (s *Sim) restore(st *State) error {
	r := &restorer{s: s, st: st, edges: map[string]*infra.GraphEdge{}, points: map[string]*infra.TrackPoint{}}
	for _, trk := range s.world.TrackGraph.ListTracks() {
		e, _ := s.world.TrackGraph.Edge(trk)
		r.edges[trk.Id.String()] = e
		r.points[e.From.Id.String()], r.points[e.To.Id.String()] = e.From, e.To
	}
	for id, trk := range st.Switches {
		sb, ok := s.world.GetSwitchBlock(id)
		e := r.edge(trk)
		if !ok {
			return fmt.Errorf("no switch %q", id)
		}
		if e == nil {
			break
		}
		if err := s.ilk.SetSwitch(sb, e); err != nil {
			return err
		}
	}
	if len(st.Trains) != len(s.trains) {
		return fmt.Errorf("it has %d trains, the run %d", len(st.Trains), len(s.trains))
	}
	for _, t := range st.Trains {
		tc := r.train(t.Number)
		if tc == nil {
			break
		}
		if err := r.restoreTrain(tc, t); err != nil {
			return fmt.Errorf("train %s: %w", t.Number, err)
		}
	}
	if r.err != nil {
		return r.err
	}
	decisions := r.restorePrecedence()
	again := r.restoreRequests(decisions)
	if r.err != nil {
		return r.err
	}
	return r.restoreEvents(again)
}

func (r *restorer) edge(id string) *infra.GraphEdge {
	e, ok := r.edges[id]
	if !ok {
		r.fail("no track %q", id)
	}
	return e
}

func (r *restorer) point(id string) *infra.TrackPoint {
	pt, ok := r.points[id]
	if !ok {
		r.fail("no point %q", id)
	}
	return pt
}

// track is a track's id; zero for none.
func (r *restorer) track(id string) ids.TrackID {
	if id == "" {
		return ids.TrackID{}
	}
	if e := r.edge(id); e != nil {
		return e.Track.Id
	}
	return ids.TrackID{}
}

func (r *restorer) train(number string) *TrainController {
	tc, ok := r.s.trainCtrllers[ids.TrainID{Number: number}]
	if !ok {
		r.fail("no train %q", number)
	}
	return tc
}

func (r *restorer) step(st StateStep) infra.Step {
	e, from := r.edge(st.Track), r.point(st.From)
	if e == nil || from == nil {
		return infra.Step{}
	}
	to := e.Other(from)
	if to == nil {
		r.fail("track %s does not touch %s", st.Track, st.From)
	}
	return infra.Step{Edge: e, From: from, To: to}
}

func (r *restorer) steps(sts []StateStep) []infra.Step {
	out := make([]infra.Step, len(sts))
	for i, st := range sts {
		out[i] = r.step(st)
	}
	return out
}

func phaseOf(name string) (trainPhase, bool) {
	for p := phaseOutside; p <= phaseExited; p++ {
		if p.String() == name {
			return p, true
		}
	}
	return 0, false
}

func (r *restorer) restoreTrain(tc *TrainController, st StateTrain) error {
	t, disp := tc.train, r.s.dispatcher
	phase, ok := phaseOf(st.Phase)
	if !ok {
		return fmt.Errorf("no phase %q", st.Phase)
	}
	tc.phase = phase
	if st.Priority != nil {
		t.Priority, tc.reprioritized = *st.Priority, true
	}
	if st.WokenBy != "" {
		disp.wokenBy[t.ID()] = ids.TrainID{Number: st.WokenBy}
	}
	sched := t.Schedule()
	if st.Entry != nil {
		sched[0].ArrTime = *st.Entry
	}
	for _, p := range st.Points {
		if p.K < 0 || p.K >= len(sched) || sched[p.K].StnCode.String() != p.Stn {
			return fmt.Errorf("its point %d is not %s", p.K, p.Stn)
		}
		restorePoint(sched[p.K], p)
	}
	if phase == phaseOutside || phase == phaseExited {
		t.Resume(st.Stop, nil, nil, nil, 0)
		return nil
	}

	t.Length, t.Accel, t.Brake = units.Meters(st.LengthM), units.MetersPerMin2(st.Accel), units.MetersPerMin2(st.Brake)
	routes := make([]*interlocking.Route, len(st.Routes))
	for i, sr := range st.Routes {
		path := &infra.Path{InitPoint: r.point(sr.From)}
		for _, trk := range sr.Tracks {
			path.Edges = append(path.Edges, r.edge(trk))
		}
		if r.err != nil {
			return r.err
		}
		var err error
		if routes[i], err = r.s.ilk.Restore(path, t.ID(), sr.Left, sr.Entered, sr.End); err != nil {
			return err
		}
	}
	route := func(i *int) *interlocking.Route {
		if i == nil {
			return nil
		}
		if *i < 0 || *i >= len(routes) {
			r.fail("it has no route %d", *i)
			return nil
		}
		return routes[*i]
	}
	cur := route(st.Route)
	var ma *ops.MovementAuthority
	var err1, err2 error
	if st.Limit != nil {
		ma, err1 = ops.RestoreAuthority(cur, *st.Limit)
	}
	if st.Next != nil {
		tc.next, err2 = ops.RestoreAuthority(route(&st.Next.Route), st.Next.Limit)
	}
	var body []ops.BodyStep
	for _, b := range st.Body {
		body = append(body, ops.BodyStep{Step: r.step(b.StateStep), Route: route(&b.Route), Start: b.StartM})
	}
	t.FacingToward = r.point(st.Facing)
	if g := route(st.Granted); g != nil {
		disp.frontier[t.ID()] = g
	}
	tc.turnedOn = route(st.TurnedOn)
	if err := errors.Join(r.err, err1, err2); err != nil {
		return err
	}
	if len(body) == 0 || cur == nil {
		return errors.New("it is in the world but on no track")
	}
	t.Resume(st.Stop, cur, ma, body, st.OdometerM)

	tc.since, tc.edgeExit, tc.arrivedAt, tc.dwellEnd = st.Since, st.EdgeExit, st.ArrivedAt, st.DwellEnd
	tc.asked, tc.passing, tc.turned = st.Asked, st.Passing, st.Turned
	c := st.Curve
	if c == nil {
		if phase == phaseRunning {
			return errors.New("it is running but has no curve")
		}
		return nil
	}
	tc.planned = motion.Way{Behind: r.steps(c.Behind), Steps: r.steps(c.Steps), From: units.Meters(c.FromM), Speed: units.MetersPerMin(c.Speed), Stop: true}
	if r.err != nil {
		return r.err
	}
	if c.Head < 0 || c.Head >= len(c.Steps) {
		return fmt.Errorf("it is on step %d of a curve over %d", c.Head, len(c.Steps))
	}
	tc.way, tc.wayHead, tc.anchor = tc.planned.Steps, c.Head, c.Anchor
	tc.curve = motion.Plan(t, tc.planned)
	tc.entered, tc.atEnd, tc.partway = c.Entered, c.AtEnd, c.Partway
	return nil
}

func restorePoint(sp *ops.SchedulePoint, p StatePoint) {
	if p.Arr != nil {
		sp.ActArrTime = *p.Arr
		// it has arrived: what stand there was is settled
		sp.SetExtraStand(units.Min(p.Extra))
	}
	if p.Dep != nil {
		sp.ActDeptTime = *p.Dep
	}
	sp.ActPfNo, sp.WaitedFor = p.Pf, ids.TrainID{Number: p.WaitedFor}
	sp.SetReadyAt(p.ReadyAt)
	for _, x := range p.Signals {
		sp.SignalStops = append(sp.SignalStops, ops.SignalStop{Track: x.Track, From: x.From, To: x.To, WaitedFor: ids.TrainID{Number: x.WaitedFor}})
	}
	for _, v := range p.Via {
		sp.Via = append(sp.Via, ops.ViaTrack{Track: v.Track, In: v.In, Out: v.Out})
	}
}

// restorePrecedence puts back what precedence had decided and been told, if
// the sim has precedence on, and returns the decisions, in order.
func (r *restorer) restorePrecedence() []*Decision {
	st, p := r.st.Precedence, r.s.prec
	if st == nil {
		return nil
	}
	all := make([]*Decision, len(st.Decisions))
	for i, d := range st.Decisions {
		all[i] = r.decision(d)
	}
	if p == nil {
		return all // off now: only the reasons requests wait refer to them
	}
	for _, x := range st.Overrides {
		p.told = append(p.told, &told{o: x.Override, applied: x.Applied, outcome: x.Outcome, detail: x.Detail, at: x.At, saved: true})
	}
	p.all = all
	for _, d := range all {
		p.current[d.ID] = d
	}
	put := func(m map[ids.TrainID][]*Decision, from map[string][]int) {
		for number, refs := range from {
			for _, i := range refs {
				if i < 0 || i >= len(all) {
					r.fail("precedence: no decision %d", i)
					return
				}
				id := ids.TrainID{Number: number}
				m[id] = append(m[id], all[i])
			}
		}
	}
	put(p.holds, st.Holds)
	put(p.defers, st.Defers)
	for number, t := range st.HeldSince {
		p.heldSince[ids.TrainID{Number: number}] = t
	}
	for id, reason := range st.Skipped {
		p.skipped[id] = reason
	}
	for _, id := range st.Expired {
		p.expired[id] = true
	}
	for _, id := range st.Vetoed {
		p.vetoed[id] = true
	}
	for number, ms := range st.Manual {
		id := ids.TrainID{Number: number}
		for _, m := range ms {
			r.train(m.For) // must be there
			p.manual[id] = append(p.manual[id], manualHold{forTrain: ids.TrainID{Number: m.For}, stn: ids.StnCode(m.Stn), arrived: m.Arrived})
		}
	}
	for _, pin := range st.Pinned {
		p.pinned[pinKey{ids.TrainID{Number: pin.Train}, ids.StnCode(pin.Stn)}] = pin.Pf
	}
	for _, number := range st.Disabled {
		p.disabled[ids.TrainID{Number: number}] = true
	}
	return all
}

func (r *restorer) decision(d StateDecision) *Decision {
	out := &Decision{
		ID: d.ID, Action: d.Action, Kind: ConflictKind(d.Kind), Train: ids.TrainID{Number: d.Train}, For: ids.TrainID{Number: d.For}, At: d.At,
		PfFrom: d.PfFrom, PfTo: d.PfTo, To: d.To, Status: d.Status, Source: d.Source, Rule: d.Rule, Reason: d.Reason,
		Gain: d.Gain, Wait: d.Wait, Since: d.Since, Until: d.Until, Ended: d.Ended,
		Trail: d.Trail, TrailTo: d.TrailTo, GainHere: d.GainHere, WaitHere: d.WaitHere,
		release: r.track(d.Release), milestone: d.Milestone, reviewAt: d.ReviewAt, expiryAt: d.ExpiryAt, toStop: d.ToStop,
	}
	for _, id := range d.Wake {
		out.wake = append(out.wake, r.track(id))
	}
	return out
}

// restoreRequests puts the queue back. With precedence off now but on when
// the state was saved, nothing tells a train held then that it is free to
// go: it returns those trains, and any refused as unsafe, perhaps for a hold,
// to be looked at again.
func (r *restorer) restoreRequests(decisions []*Decision) (again []ids.TrainID) {
	s, disp := r.s, r.s.dispatcher
	off := r.st.Precedence != nil && s.prec == nil
	for _, q := range r.st.Dispatcher.Requests {
		tc := r.train(q.Train)
		stn, ok := s.world.GetStation(ids.StnCode(q.Station))
		if !ok {
			r.fail("no station %q", q.Station)
		}
		if r.err != nil {
			return nil
		}
		req := &RouteRequest{Train: tc.train, Station: stn, PrefPfNo: q.Pf, Entry: q.Entry, Since: q.Since, LastErr: r.reason(q.Train, q.Reason, decisions)}
		if q.At != "" {
			req.From = &infra.Position{At: r.point(q.At)}
			if q.Via != "" {
				req.From.Via = r.edge(q.Via)
			}
		}
		id := tc.train.ID()
		var on []ids.TrackID
		for _, trk := range q.Tracks {
			on = append(on, r.track(trk))
		}
		disp.requests[id] = req
		disp.waits.Wait(id, on...)
		if off && (q.Reason.Unsafe || len(q.Reason.Held) > 0) {
			again = append(again, id)
			disp.reviewing[id] = true
		}
	}
	if !off {
		for _, number := range r.st.Dispatcher.Reviewing {
			disp.reviewing[ids.TrainID{Number: number}] = true
		}
	}
	return again
}

// reason is the error a request waits for, as it was: the same text, and the
// same kind of error behind it.
func (r *restorer) reason(train string, st StateReason, decisions []*Decision) error {
	var err error
	switch {
	case len(st.Held) > 0:
		h := &HeldError{}
		for _, i := range st.Held {
			if i < 0 || i >= len(decisions) {
				r.fail("%s waits for decision %d, which there is not", train, i)
				return nil
			}
			h.Decisions = append(h.Decisions, decisions[i])
		}
		return h // its text follows the decisions
	case st.Conflict != nil:
		c := &interlocking.ConflictError{Edge: r.edge(st.Conflict.Track), Train: ids.TrainID{Number: train}, HeldBy: ids.TrainID{Number: st.Conflict.HeldBy}, Reason: st.Conflict.Reason}
		if st.Conflict.Switch != "" {
			c.Switch, _ = r.s.world.GetSwitchBlock(st.Conflict.Switch)
		}
		if r.err != nil {
			return nil
		}
		err = c
	case st.Unsafe:
		err = ErrUnsafe
	}
	if err != nil && err.Error() == st.Text {
		return err
	}
	return &savedError{text: st.Text, err: err}
}

// restoreEvents queues the pending events in their saved order and ties each
// train to those of the track it is on. again are trains to be looked at
// again at once.
func (r *restorer) restoreEvents(again []ids.TrainID) error {
	s, t := r.s, r.st.T
	if !(t >= 0) || math.IsInf(t, 0) {
		return fmt.Errorf("its time is %v", t)
	}
	off := r.st.Precedence != nil && s.prec == nil
	var evs []des.Event[ops.RailwayEvent]
	for _, e := range r.st.Events {
		ev := des.Event[ops.RailwayEvent]{Time: e.T, CreatedAt: e.Created, Type: ops.RailwayEvent(e.Type), TrainID: e.Train}
		if !settledEvents[ev.Type] {
			return fmt.Errorf("an event %s cannot be pending", e.Type)
		}
		var tc *TrainController
		if ev.Type != ops.PrecedenceOverride {
			if tc = r.train(e.Train); tc == nil {
				return r.err
			}
		}
		switch ev.Type {
		case ops.PrecedenceOverride:
			if off {
				continue
			}
			if e.Override == nil || *e.Override < 0 || *e.Override >= len(s.prec.told) {
				return errors.New("an override event has no override")
			}
			ev.Data = s.prec.told[*e.Override]
		case ops.PrecedenceReview:
			if off {
				continue
			}
			ev.Data = e.Decision
		case ops.PriorityChanged:
			if e.Priority == nil {
				return errors.New("a priority change has no priority")
			}
			ev.Data = priorityChange{to: *e.Priority}
		case ops.TrackExited:
			edge := r.edge(e.Track)
			if edge == nil {
				return r.err
			}
			ev.Data = edge.Track
		case ops.WorldEntered:
			// still to enter: when, the schedule and its disruptions now say
			ev.Data = tc.train
			if ev.Time = tc.train.Schedule()[0].ArrTime - des.MinDeltaTime; ev.Time < t {
				ev.Time = t + des.MinDeltaTime
			}
		default:
			ev.Data = tc.train
		}
		evs = append(evs, ev)
	}
	for _, id := range again {
		evs = append(evs, des.Event[ops.RailwayEvent]{Time: t + des.MinDeltaTime, CreatedAt: t, Type: ops.PrecedenceReview, Data: "", TrainID: id.Number})
	}
	eventIDs, err := s.des.Restore(t, evs)
	if err != nil {
		return err
	}
	for i, ev := range evs {
		if ev.TrainID == "" {
			continue
		}
		tc := r.train(ev.TrainID)
		switch ev.Type {
		case ops.TrackTravelEnd:
			tc.travelEnd = eventIDs[i]
		case ops.TrackApproach:
			tc.approach = eventIDs[i]
		case ops.TrackExited:
			tc.exits = append(tc.exits, eventIDs[i])
		}
	}
	for _, tc := range s.trainCtrllers {
		if tc.phase == phaseRunning && tc.travelEnd == 0 {
			return fmt.Errorf("train %s is running but not due anywhere", tc.train.Number)
		}
	}
	return nil
}
