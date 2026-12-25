package sim

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
)

// saveRequest is a state to be saved (SaveStateAt).
type saveRequest struct {
	at   float64
	done func(*State, error)
}

// SaveStateAt has the run save its state at the first settled moment from at
// on, in sim minutes, and carry on: done is called with it once, during Run.
// It gets an error if the run ended first. Call it before Run.
//
// The sim moves in chains of events a des.MinDeltaTime apart (a route
// granted, authorised, departed on, entered). Halfway through one, a pending
// event carries a route or an authority nothing else holds yet. The run is
// settled when no chain is in progress. State.T is the moment itself.
func (s *Sim) SaveStateAt(at float64, done func(*State, error)) {
	s.saves = append(s.saves, saveRequest{at, done})
	slices.SortStableFunc(s.saves, func(a, b saveRequest) int { return cmp.Compare(a.at, b.at) })
}

// saveDue saves the states due before the next event, if the run is settled:
// those asked for at or before its time, when every event before then has
// been handled.
func (s *Sim) saveDue() {
	if len(s.saves) == 0 {
		return
	}
	next, ok := s.des.Peek()
	if !ok || s.saves[0].at > next || !s.settled() {
		return
	}
	for len(s.saves) > 0 && s.saves[0].at <= next {
		r := s.saves[0]
		s.saves = s.saves[1:]
		r.done(s.capture(max(r.at, s.CurTime())))
	}
}

// saveMissed answers the states still to be saved when the run ended.
func (s *Sim) saveMissed() {
	for _, r := range s.saves {
		r.done(nil, fmt.Errorf("no state saved at %.2f: the run ended at %.2f", r.at, s.CurTime()))
	}
	s.saves = nil
}

// settledEvents are the events that may be pending in a settled run: what
// they carry is their own train, or a value.
var settledEvents = map[ops.RailwayEvent]bool{
	ops.WorldEntered:       true,
	ops.TrackTravelEnd:     true,
	ops.TrackExited:        true,
	ops.TrackApproach:      true,
	ops.TrainDwellEnd:      true,
	ops.PriorityChanged:    true,
	ops.PrecedenceReview:   true,
	ops.PrecedenceOverride: true,
}

func (s *Sim) settled() bool {
	return !slices.ContainsFunc(s.des.Pending(), func(ev des.Event[ops.RailwayEvent]) bool { return !settledEvents[ev.Type] })
}

// capture is the state of the settled run at time t, no earlier than its
// last event and no later than its next.
func (s *Sim) capture(t float64) (*State, error) {
	if s.err != nil {
		return nil, s.err
	}
	st := &State{Version: StateVersion, T: t, Events: []StateEvent{}, Switches: map[string]string{}}
	var err error
	if st.WorldHash, err = s.world.Hash(); err != nil {
		return nil, err
	}
	if s.scheduleErr != nil {
		return nil, s.scheduleErr
	}
	st.ScheduleHash = s.scheduleHash
	if st.SettingsHash, err = s.settingsHash(); err != nil {
		return nil, err
	}

	entering := map[string]bool{} // trains whose WORLD_ENTER is still to come
	step := map[string][]des.EventID{}
	for _, ev := range s.des.Pending() {
		e := StateEvent{T: ev.Time, Created: ev.CreatedAt, Type: string(ev.Type), Train: ev.TrainID}
		switch data := ev.Data.(type) {
		case *infra.TrackSegment:
			e.Track = data.Id.String()
		case priorityChange:
			e.Priority = &data.to
		case string:
			e.Decision = data
		case *told:
			i := slices.Index(s.prec.told, data)
			if i < 0 {
				return nil, errors.New("an override to come was never given")
			}
			e.Override = &i
		}
		st.Events = append(st.Events, e)
		switch ev.Type {
		case ops.WorldEntered:
			entering[ev.TrainID] = true
		case ops.TrackExited, ops.TrackTravelEnd, ops.TrackApproach:
			step[ev.TrainID] = append(step[ev.TrainID], ev.ID())
		}
	}
	for _, sb := range s.world.ListSwitchBlocks() {
		if active, _ := s.ilk.SwitchState(sb); active != nil {
			st.Switches[sb.Id] = active.Track.Id.String()
		}
	}

	for _, t := range s.trains {
		tc := s.trainCtrllers[t.ID()]
		// restoring finds a train's step events by their type, so there must
		// be no others of those pending
		var own []des.EventID
		for _, id := range append(slices.Clone(tc.exits), tc.travelEnd, tc.approach) {
			if id != 0 {
				own = append(own, id)
			}
		}
		if !sameSet(own, step[t.Number]) {
			return nil, fmt.Errorf("train %s: its pending events are not those of the track it is on", t.Number)
		}
		out, err := tc.capture()
		if err != nil {
			return nil, fmt.Errorf("train %s: %w", t.Number, err)
		}
		if !entering[t.Number] && (tc.phase != phaseOutside || s.dispatcher.requests[t.ID()] != nil) {
			entry := t.Schedule()[0].ArrTime
			out.Entry = &entry
		}
		st.Trains = append(st.Trains, out)
	}

	index := map[*Decision]int{}
	if p := s.prec; p != nil {
		for i, d := range p.all {
			index[d] = i
		}
		if st.Precedence, err = p.capture(index); err != nil {
			return nil, err
		}
	}
	st.Dispatcher, err = s.dispatcher.capture(index)
	return st, err
}

func sameSet(a, b []des.EventID) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func (tc *TrainController) capture() (StateTrain, error) {
	t := tc.train
	out := StateTrain{Number: t.Number, Phase: tc.phase.String(), Stop: t.StopIndex()}
	if tc.reprioritized {
		p := t.Priority
		out.Priority = &p
	}
	out.Points = capturePoints(t)
	out.WokenBy = tc.sim.dispatcher.wokenBy[t.ID()].Number
	if tc.phase == phaseOutside || tc.phase == phaseExited {
		return out, nil
	}

	out.LengthM, out.Accel, out.Brake = float64(t.Length), float64(t.Accel), float64(t.Brake)
	out.Facing = t.FacingToward.Id.String()
	out.OdometerM = t.Odometer()
	out.Since, out.EdgeExit, out.ArrivedAt, out.DwellEnd = tc.since, tc.edgeExit, tc.arrivedAt, tc.dwellEnd
	out.Asked, out.Passing, out.Turned = tc.asked, tc.passing, tc.turned

	// each route once, however many things refer to it
	var routes []*interlocking.Route
	ref := func(r *interlocking.Route) int {
		i := slices.Index(routes, r)
		if i < 0 {
			i = len(routes)
			routes = append(routes, r)
		}
		return i
	}
	opt := func(r *interlocking.Route) *int {
		if r == nil {
			return nil
		}
		i := ref(r)
		return &i
	}
	for _, b := range t.Body() {
		out.Body = append(out.Body, StateBody{StateStep: stateStep(b.Step), Route: ref(b.Route), StartM: b.Start})
	}
	out.Route = opt(t.Route())
	if ma := t.Authority(); ma != nil {
		if ma.Route() != t.Route() {
			return out, errors.New("its authority is not over the route it is on")
		}
		limit := ma.Limit()
		out.Limit = &limit
	}
	if tc.next != nil {
		out.Next = &StateAuthority{Route: ref(tc.next.Route()), Limit: tc.next.Limit()}
	}
	out.Granted = opt(tc.sim.dispatcher.frontier[t.ID()])
	// the route it turned onto matters only while something else refers to it
	if tc.turnedOn != nil && slices.Contains(routes, tc.turnedOn) {
		out.TurnedOn = opt(tc.turnedOn)
	}
	held := map[string]bool{}
	for _, r := range routes {
		if r.Train() != t.ID() {
			return out, fmt.Errorf("it refers to a route of %s", r.Train())
		}
		sr := StateRoute{From: r.Path().InitPoint.Id.String(), Entered: r.Entered(), Left: r.Left(), End: r.End()}
		for i := range r.Len() {
			sr.Tracks = append(sr.Tracks, r.Step(i).Edge.Track.Id.String())
			if i >= r.Left() && i < r.End() {
				held[sr.Tracks[i]] = true
			}
		}
		out.Routes = append(out.Routes, sr)
	}
	// the interlocking is restored from the routes, so they must account
	// for all the train holds
	for _, trk := range tc.sim.ilk.Holdings(t.ID()) {
		if !held[trk.Id.String()] {
			return out, fmt.Errorf("it holds %s by none of its routes", trk)
		}
		delete(held, trk.Id.String())
	}
	if len(held) > 0 {
		return out, fmt.Errorf("its routes hold tracks the interlocking does not have for it: %v", slices.Sorted(maps.Keys(held)))
	}

	// a train that stands keeps the curve it came in by, which the look-ahead
	// still reads between its setting off and its next curve; one just
	// formed from a rake has none
	if len(tc.planned.Steps) > 0 {
		c := &StateCurve{FromM: float64(tc.planned.From), Speed: float64(tc.planned.Speed), Head: tc.wayHead, Anchor: tc.anchor,
			Entered: tc.entered, AtEnd: tc.atEnd, Partway: tc.partway}
		for _, b := range tc.planned.Behind {
			c.Behind = append(c.Behind, stateStep(b))
		}
		for _, st := range tc.planned.Steps {
			c.Steps = append(c.Steps, stateStep(st))
		}
		out.Curve = c
	}
	return out, nil
}

func stateStep(st infra.Step) StateStep {
	return StateStep{Track: st.Edge.Track.Id.String(), From: st.From.Id.String()}
}

func capturePoints(t *ops.Train) []StatePoint {
	var out []StatePoint
	for k, sp := range t.Schedule() {
		p := StatePoint{K: k, Stn: sp.StnCode.String(), Pf: sp.ActPfNo, WaitedFor: sp.WaitedFor.Number, ReadyAt: sp.ReadyAt()}
		if sp.Arrived() {
			arr := sp.ActArrTime
			p.Arr = &arr
			p.Extra = float64(sp.ExtraStand())
		}
		if sp.Departed() {
			dep := sp.ActDeptTime
			p.Dep = &dep
		}
		for _, ss := range sp.SignalStops {
			p.Signals = append(p.Signals, StateSignal{ss.Track, ss.From, ss.To, ss.WaitedFor.Number})
		}
		for _, v := range sp.Via {
			p.Via = append(p.Via, StateVia{v.Track, v.In, v.Out})
		}
		if p.Arr != nil || p.Dep != nil || p.Pf != "" || p.ReadyAt != 0 || len(p.Signals) > 0 || len(p.Via) > 0 {
			out = append(out, p)
		}
	}
	return out
}

func (disp *Dispatcher) capture(index map[*Decision]int) (StateDispatcher, error) {
	out := StateDispatcher{ByMoves: disp.byMoves}
	for _, id := range disp.waits.InLine() {
		req := disp.requests[id]
		if req == nil {
			return out, fmt.Errorf("%s is in the queue with no request", id)
		}
		r := StateRequest{Train: id.Number, Station: req.Station.Code.String(), Pf: req.PrefPfNo, Entry: req.Entry, Since: req.Since}
		if req.From != nil {
			r.At = req.From.At.Id.String()
			if req.From.Via != nil {
				r.Via = req.From.Via.Track.Id.String()
			}
		}
		for _, trk := range disp.waits.BlockedOn(id) {
			r.Tracks = append(r.Tracks, trk.String())
		}
		r.Reason = StateReason{Text: req.LastErr.Error(), Unsafe: errors.Is(req.LastErr, ErrUnsafe)}
		var c *interlocking.ConflictError
		if errors.As(req.LastErr, &c) {
			r.Reason.Conflict = &StateConflict{Track: c.Edge.Track.Id.String(), HeldBy: c.HeldBy.Number, Reason: c.Reason}
			if c.Switch != nil {
				r.Reason.Conflict.Switch = c.Switch.Id
			}
		}
		var h *HeldError
		if errors.As(req.LastErr, &h) {
			for _, d := range h.Decisions {
				i, ok := index[d]
				if !ok {
					return out, fmt.Errorf("%s waits for a hold that is not a decision: %s", id, d.ID)
				}
				r.Reason.Held = append(r.Reason.Held, i)
			}
		}
		out.Requests = append(out.Requests, r)
	}
	out.Reviewing = numbers(disp.reviewing)
	return out, nil
}

// numbers are the trains set in m, sorted.
func numbers(m map[ids.TrainID]bool) []string {
	var out []string
	for id, on := range m {
		if on {
			out = append(out, id.Number)
		}
	}
	slices.Sort(out)
	return out
}

// namesIn are the names set in m, sorted.
func namesIn(m map[string]bool) []string {
	var out []string
	for name, on := range m {
		if on {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (p *precedence) capture(index map[*Decision]int) (*StatePrecedence, error) {
	out := &StatePrecedence{
		Skipped: maps.Clone(p.skipped), Expired: namesIn(p.expired), Vetoed: namesIn(p.vetoed), Disabled: numbers(p.disabled),
		HeldSince: map[string]float64{}, Manual: map[string][]StateManualHold{},
	}
	for _, x := range p.told {
		out.Overrides = append(out.Overrides, StateOverride{x.o, x.applied, x.outcome, x.detail, x.at})
	}
	latest := map[string]*Decision{}
	for _, d := range p.all {
		out.Decisions = append(out.Decisions, stateDecision(d))
		latest[d.ID] = d
	}
	// restoring takes the latest decision of each id as the current one
	if !maps.Equal(latest, p.current) {
		return nil, errors.New("precedence: a current decision is not the latest of its id")
	}
	refs := func(m map[ids.TrainID][]*Decision) (map[string][]int, error) {
		out := map[string][]int{}
		for id, ds := range m {
			for _, d := range ds {
				i, ok := index[d]
				if !ok {
					return nil, fmt.Errorf("precedence: %s is active but was never made", d.ID)
				}
				out[id.Number] = append(out[id.Number], i)
			}
		}
		return out, nil
	}
	var err1, err2 error
	out.Holds, err1 = refs(p.holds)
	out.Defers, err2 = refs(p.defers)
	for id, t := range p.heldSince {
		out.HeldSince[id.Number] = t
	}
	for id, ms := range p.manual {
		for _, m := range ms {
			out.Manual[id.Number] = append(out.Manual[id.Number], StateManualHold{For: m.forTrain.Number, Stn: m.stn.String(), Arrived: m.arrived})
		}
	}
	for k, pf := range p.pinned {
		out.Pinned = append(out.Pinned, StatePin{Train: k.train.Number, Stn: k.stn.String(), Pf: pf})
	}
	slices.SortFunc(out.Pinned, func(a, b StatePin) int { return cmp.Or(cmp.Compare(a.Train, b.Train), cmp.Compare(a.Stn, b.Stn)) })
	return out, errors.Join(err1, err2)
}

func stateDecision(d *Decision) StateDecision {
	out := StateDecision{
		ID: d.ID, Action: d.Action, Kind: string(d.Kind), Train: d.Train.Number, For: d.For.Number, At: d.At,
		PfFrom: d.PfFrom, PfTo: d.PfTo, To: d.To, Status: d.Status, Source: d.Source, Rule: d.Rule, Reason: d.Reason,
		Gain: d.Gain, Wait: d.Wait, Since: d.Since, Until: d.Until, Ended: d.Ended,
		Trail: d.Trail, TrailTo: d.TrailTo, GainHere: d.GainHere, WaitHere: d.WaitHere,
		Milestone: d.milestone, ReviewAt: d.reviewAt, ExpiryAt: d.expiryAt, ToStop: d.toStop,
	}
	if !d.release.IsZero() {
		out.Release = d.release.String()
	}
	for _, id := range d.wake {
		out.Wake = append(out.Wake, id.String())
	}
	return out
}
