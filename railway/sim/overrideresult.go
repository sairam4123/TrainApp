package sim

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
)

// What became of each override.
//
// The log says an override was applied, which is only that the sim took note
// of it: a hold may then be ruled out, or a train be given another platform
// than the one pinned. Precedence notes here what came of each, where it
// makes the decision the override is about. It only watches: nothing here
// changes what the sim does or logs.

// OverrideOutcome is what became of an override.
type OverrideOutcome string

const (
	OutcomeTook    OverrideOutcome = "took_effect"
	OutcomeRefused OverrideOutcome = "refused"       // the operating rules ruled it out
	OutcomeTooLate OverrideOutcome = "too_late"      // the train already had its route, or had gone
	OutcomeNever   OverrideOutcome = "never_came_up" // the train was never in that situation
)

// OverrideResult is what became of an override by the end of the run.
type OverrideResult struct {
	Override Override
	Outcome  OverrideOutcome
	Detail   string  // e.g. "12605 kept on pf 1 at PDKT"
	At       float64 // when that was settled; 0 if it never came up
}

// told is an override the sim was given, and what has become of it so far.
type told struct {
	o       Override
	applied bool
	outcome OverrideOutcome // "" until something has
	detail  string
	at      float64
	saved   bool // it came from the state the run started from
	matched bool // ... and has been given again since (ApplyOverrides)
}

// OverrideResults says what became of every override the run was given, in
// the order given, those before the state it started from included. Call it
// after Run.
func (s *Sim) OverrideResults() []OverrideResult {
	if s.prec == nil {
		return nil
	}
	var out []OverrideResult
	for _, x := range s.prec.told {
		r := OverrideResult{Override: x.o, Outcome: x.outcome, Detail: x.detail, At: x.at}
		if r.Outcome == "" {
			r.Outcome = OutcomeNever
			r.Detail = describeOverride(x.o)
			if !x.applied {
				r.Detail += ": the run ended before its time"
			}
		}
		out = append(out, r)
	}
	return out
}

// describeOverride is what the override asks for, in words.
func describeOverride(o Override) string {
	switch o.Action {
	case OverrideRelease:
		train, forTrain, at, _ := parseDecisionID(o.Decision)
		if strings.HasPrefix(o.Decision, "defer:") {
			return fmt.Sprintf("hold of %s for %s at %s, not further on", train, forTrain, at)
		}
		return fmt.Sprintf("release of %s, held for %s at %s", train, forTrain, at)
	case OverrideHold:
		return fmt.Sprintf("hold of %s for %s at %s", o.Train, o.For, o.Station)
	case OverridePlatform:
		return fmt.Sprintf("pf %s for %s at %s", o.Pf, o.Train, o.Station)
	}
	return fmt.Sprintf("precedence off for %s", o.Train)
}

// parseDecisionID takes apart a hold's or a deferral's id (holdID, deferID).
func parseDecisionID(id string) (train, forTrain ids.TrainID, at string, ok bool) {
	_, rest, _ := strings.Cut(id, ":")
	a, rest, ok1 := strings.Cut(rest, ">")
	b, at, ok2 := strings.Cut(rest, "@")
	return ids.TrainID{Number: a}, ids.TrainID{Number: b}, at, ok1 && ok2
}

// settle notes what became of an override. Once it has taken effect, or come
// too late, that stands; a refusal gives way to whatever comes after it, as
// the sim asks again each time the train is looked at.
func (p *precedence) settle(x *told, outcome OverrideOutcome, detail string) {
	if x.outcome == OutcomeTook || x.outcome == OutcomeTooLate {
		return
	}
	x.outcome, x.detail, x.at = outcome, detail, p.sim.CurTime()
}

// refuse settles an override as ruled out for the reason.
func (p *precedence) refuse(x *told, reason string) {
	p.settle(x, OutcomeRefused, describeOverride(x.o)+": "+reason)
}

// open lists the applied overrides of an action that match and have not taken
// effect or come too late.
func (p *precedence) open(action OverrideAction, match func(Override) bool) []*told {
	var out []*told
	for _, x := range p.told {
		if x.applied && x.o.Action == action && x.outcome != OutcomeTook && x.outcome != OutcomeTooLate && match(x.o) {
			out = append(out, x)
		}
	}
	return out
}

func (p *precedence) openRelease(id string) []*told {
	return p.open(OverrideRelease, func(o Override) bool { return o.Decision == id })
}

func (p *precedence) openHolds(train ids.TrainID, at string) []*told {
	return p.open(OverrideHold, func(o Override) bool { return o.Train == train.Number && o.Station == at })
}

func (p *precedence) openHold(train, forTrain ids.TrainID, at string) []*told {
	return slices.DeleteFunc(p.openHolds(train, at), func(x *told) bool { return x.o.For != forTrain.Number })
}

// noteApplied notes what applying the override did at once: it ended a hold,
// or the train had already gone. ended is the hold or deferral a release
// ended, nil for none.
func (p *precedence) noteApplied(x *told, ended *Decision) {
	s := p.sim
	o := x.o
	switch o.Action {
	case OverrideRelease:
		train, _, at, _ := parseDecisionID(o.Decision)
		switch {
		case ended != nil && ended.Action == ActionHold:
			detail := fmt.Sprintf("%s let go at %s", train, at)
			if held := p.holds[train]; len(held) > 0 {
				detail += ", still held for " + joinFor(held)
			}
			p.settle(x, OutcomeTook, detail)
		case p.leaving(train, at):
			p.settle(x, OutcomeTooLate, fmt.Sprintf("%s: %s had its route already", describeOverride(o), train))
		}
	case OverrideHold:
		train, h := ids.TrainID{Number: o.Train}, ids.TrainID{Number: o.For}
		htc := s.trainCtrllers[h]
		k := stopAt(htc.train, o.Station)
		switch {
		case p.leaving(train, o.Station):
			p.settle(x, OutcomeTooLate, fmt.Sprintf("%s: %s had its route already", describeOverride(o), train))
		case htc.phase == phaseExited || htc.train.Schedule()[k].Departed():
			p.settle(x, OutcomeTooLate, fmt.Sprintf("%s: %s had left %s", describeOverride(o), h, o.Station))
		case o.Until == HoldUntilArrived && htc.train.Schedule()[k].Arrived():
			p.settle(x, OutcomeTooLate, fmt.Sprintf("%s: %s was at %s already", describeOverride(o), h, o.Station))
		}
	case OverridePlatform:
		tc := s.trainCtrllers[ids.TrainID{Number: o.Train}]
		for _, y := range p.open(OverridePlatform, func(b Override) bool { return b.Train == o.Train && b.Station == o.Station }) {
			if y != x {
				p.refuse(y, "a later override asked for pf "+o.Pf)
			}
		}
		if k := stopAt(tc.train, o.Station); k >= 0 {
			if _, next := s.dispatcher.standing(tc.train); tc.phase == phaseExited || next > k {
				p.settle(x, OutcomeTooLate, fmt.Sprintf("%s: %s had its route already", describeOverride(o), o.Train))
			}
		}
	case OverrideDisable:
		if tc := s.trainCtrllers[ids.TrainID{Number: o.Train}]; tc.phase == phaseExited {
			p.settle(x, OutcomeTooLate, fmt.Sprintf("%s: it had finished", describeOverride(o)))
		} else {
			p.settle(x, OutcomeTook, fmt.Sprintf("%s no longer held or moved", o.Train))
		}
	}
}

func joinFor(ds []*Decision) string {
	names := make([]string, len(ds))
	for i, d := range ds {
		names[i] = d.For.Number
	}
	return strings.Join(names, ", ")
}

// stopAt is the schedule index of the train's next stop at the station, its
// last there if it has left it, or -1 if it has none.
func stopAt(t *ops.Train, code string) int {
	last := -1
	for k, sp := range t.Schedule() {
		if sp.StnCode.String() == code {
			if last = k; !sp.Departed() {
				return k
			}
		}
	}
	return last
}

// leaving reports whether the train has left the station, or has its route
// out of it.
func (p *precedence) leaving(id ids.TrainID, code string) bool {
	s := p.sim
	tc := s.trainCtrllers[id]
	if tc == nil {
		return false
	}
	k := stopAt(tc.train, code)
	switch {
	case k < 0:
		return false
	case tc.phase == phaseExited || tc.train.Schedule()[k].Departed():
		return true
	}
	r := s.dispatcher.frontier[id]
	if r == nil {
		return false
	}
	if _, next := s.dispatcher.standing(tc.train); next <= k {
		return false // still to be routed in
	} else if next > k+1 {
		return true
	}
	stn, ok := s.world.GetStation(ids.StnCode(code))
	return ok && platformOf(stn, r.Step(r.End()-1).Edge.Track) == nil
}

// noteVetoed notes that a release kept the hold c from being placed, if it
// would have been.
func (p *precedence) noteVetoed(t *ops.Train, id string, c conflict, at string, held []*Decision) {
	open := p.openRelease(id)
	if len(open) == 0 {
		return
	}
	if !c.manual {
		limit := p.cfg.maxHold()
		if c.reception {
			limit = p.cfg.maxReceptionHold()
		}
		if p.expired[id] || p.heldFor(t.ID())+float64(c.Wait) > limit {
			return
		}
		if !c.reception && !c.chosen {
			if ok, _ := p.rule.Hold(c.Conflict); !ok {
				return
			}
		}
	}
	if p.ruledOut(t, c, held) != "" {
		return
	}
	p.noteLetGo(id)
}

// noteLetGo notes that the release of hold id kept it from being placed.
func (p *precedence) noteLetGo(id string) {
	train, forTrain, at, _ := parseDecisionID(id)
	for _, x := range p.openRelease(id) {
		p.settle(x, OutcomeTook, fmt.Sprintf("%s not held for %s at %s", train, forTrain, at))
	}
}

const thenHeld = ", then held for "

// noteHeld adds a new hold to the releases that let the train go where it
// stands: the operator let it go, and it is held for another all the same.
func (p *precedence) noteHeld(d *Decision) {
	for _, x := range p.told {
		if x.o.Action != OverrideRelease || x.outcome != OutcomeTook || !strings.HasPrefix(x.o.Decision, "hold:") {
			continue
		}
		if train, forTrain, at, _ := parseDecisionID(x.o.Decision); train == d.Train && at == d.At && forTrain != d.For {
			if !strings.Contains(x.detail, thenHeld) {
				x.detail += thenHeld + d.For.Number
			} else {
				x.detail += ", " + d.For.Number
			}
		}
	}
}

// noteKept notes, for a train whose deferral an operator ruled out, whether
// it is held where it stands instead. ch is where it is best held.
func (p *precedence) noteKept(t *ops.Train, at string, ch *trailChoice, held []*Decision) {
	for _, x := range p.open(OverrideRelease, func(o Override) bool { return strings.HasPrefix(o.Decision, "defer:") }) {
		train, forTrain, place, _ := parseDecisionID(x.o.Decision)
		if train != t.ID() || place != at {
			continue
		}
		if slices.ContainsFunc(held, func(d *Decision) bool { return d.For == forTrain }) {
			p.settle(x, OutcomeTook, fmt.Sprintf("%s held for %s at %s", train, forTrain, at))
		} else if ch != nil && ch.trails[forTrain] != nil {
			reason := p.skipped[holdID(train, forTrain, at)]
			if reason == "" {
				reason = "the hold rule would not hold it there"
			}
			p.refuse(x, reason)
		}
	}
}

// notePlatform notes that the train was given pf at its stop k, for the
// platform an operator pinned there.
func (p *precedence) notePlatform(req *RouteRequest, k int, pf *infra.Platform) {
	t, stn := req.Train, req.Station.Code.String()
	pin := p.pinned[pinKey{t.ID(), req.Station.Code}] // the latest
	for _, x := range p.open(OverridePlatform, func(o Override) bool { return o.Train == t.Number && o.Station == stn && o.Pf == pin }) {
		if pf.PfNo != x.o.Pf {
			p.refuse(x, p.pinRefused(req, k, x.o.Pf)+"; it got pf "+pf.PfNo)
			continue
		}
		verb := "put"
		if pf.PfNo == t.Schedule()[k].SpPfNo {
			verb = "kept"
		}
		p.settle(x, OutcomeTook, fmt.Sprintf("%s %s on pf %s at %s", t.Number, verb, pf.PfNo, stn))
	}
}

// pinRefused says why the train was not given the platform pinned for it.
func (p *precedence) pinRefused(req *RouteRequest, k int, pfNo string) string {
	s := p.sim
	var pf *infra.Platform
	for _, x := range req.Station.Platforms() {
		if x.PfNo == pfNo {
			pf = x
		}
	}
	if pf == nil {
		return "there is no such platform"
	}
	id := req.Train.ID()
	if !callable(req.Train.Schedule()[k], pf) {
		return "no platform there to call at"
	}
	if p.disabled[id] {
		return "precedence is off for it"
	}
	err := s.dispatcher.refused[pf]
	if errors.Is(err, ErrUnsafe) {
		return "it could deadlock"
	}
	if !s.ManualPrecedence {
		pl := p.plan(req.Station)
		if a := pl.assign[id]; a != nil {
			if b, ok := p.bookingAgainst(id, pl, a, pf); ok {
				return "booked for " + b.train.Number
			}
		}
	}
	res, occ := s.ilk.TrackHolder(pf.Track)
	for _, h := range []ids.TrainID{occ, res} {
		if !h.IsZero() && h != id {
			return "taken by " + h.Number
		}
	}
	var c *interlocking.ConflictError
	if errors.As(err, &c) {
		return "the way there is held by " + c.HeldBy.Number
	}
	return "it cannot be reached"
}
