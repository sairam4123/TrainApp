package sim

import (
	"cmp"
	"slices"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
)

// fit is how well a train fits a platform track for a call at it; lower is
// better. See docs/trainapp/length_dynamics/phase2.md, §4.
type fit int

const (
	// fitsPlatform: for a stop, the platform is long enough; for a pass or a
	// halt (no passengers), the track is.
	fitsPlatform fit = iota
	// fitsTrack: a stop where the track is long enough but the platform is
	// not, so some coaches stand beyond it.
	fitsTrack
	// fitsNeither: the train is longer than the track, so its tail stands on
	// the track behind.
	fitsNeither
)

// passengers reports whether passengers get on or off at sp: a stop, not a
// pass or a halt timed to stand.
func passengers(sp *ops.SchedulePoint) bool {
	return !sp.IsPass() && !sp.IsHalt()
}

// fitOf is how well train t fits platform pf for its call sp. A train with no
// length fits everywhere.
func fitOf(t *ops.Train, sp *ops.SchedulePoint, pf *infra.Platform) fit {
	l := t.Length
	switch {
	case l <= 0:
		return fitsPlatform
	case passengers(sp) && l <= pf.Length:
		return fitsPlatform
	case l <= pf.Track.Length:
		if passengers(sp) {
			return fitsTrack
		}
		return fitsPlatform
	}
	return fitsNeither
}

// callable reports whether pf can take a train's call sp. A call with
// passengers (a stop, not a pass or a halt) is only ever made at a track with
// a platform: a through track has none, so it is for trains that run through
// or stand without calling. A nil sp is unknown, and anything goes.
func callable(sp *ops.SchedulePoint, pf *infra.Platform) bool {
	return sp == nil || !passengers(sp) || !pf.IsThrough()
}

// standable says why a train at its call sp at stn may not stand on pf for
// stay minutes, or "". A through track is for trains running through; with
// through_track_max_stay_min set, one that does not call may also stand
// there that long, e.g. while another gets by on a loop. A main line takes a
// stand up to main_line_max_stay_min, unless nothing runs through the
// station. A loop takes any stand. A nil sp counts as a call.
func (p *precedence) standable(sp *ops.SchedulePoint, stn *infra.Station, pf *infra.Platform, stay float64) string {
	switch stn.TrackClass(pf.Id) {
	case infra.Through:
		if sp == nil || passengers(sp) || !p.cfg.throughRefuge() {
			return "through_track"
		}
		if stay > float64(p.cfg.ThroughTrackMaxStayMin) {
			return "through_track_limit"
		}
	case infra.Main:
		if stn.RunsThrough() && stay > float64(p.cfg.MainLineMaxStayMin) {
			return "main_line_limit"
		}
	}
	return ""
}

// visitOf is train t's schedule point as a stop VisitEnds checks: a call if
// passengers get on or off there, a reversal if it changes ends there.
func visitOf(t *ops.Train, sp *ops.SchedulePoint) infra.Visit {
	v := infra.Visit{Stn: sp.StnCode, Call: passengers(sp), Reverse: sp.Turns()}
	if sp.Turns() {
		v.Length = t.Length
	}
	return v
}

// turnable reports whether train t can make its call sp on pf: one where it
// reverses, or where its rake turns round to form another train, needs the
// whole train on the track (docs/trainapp/reversals, decision R-a). A nil sp
// is unknown, and anything goes.
func turnable(t *ops.Train, sp *ops.SchedulePoint, pf *infra.Platform) bool {
	return sp == nil || !sp.Turns() || t.Length <= pf.Track.Length
}

// byFit orders the platforms best fit first for train t's call sp, keeping
// their order within each fit, and leaves out those it cannot call at
// (callable).
func byFit(t *ops.Train, sp *ops.SchedulePoint, pfs []*infra.Platform) []*infra.Platform {
	pfs = slices.DeleteFunc(slices.Clone(pfs), func(pf *infra.Platform) bool { return !callable(sp, pf) || !turnable(t, sp, pf) })
	if t.Length <= 0 || sp == nil {
		return pfs
	}
	out := slices.Clone(pfs)
	slices.SortStableFunc(out, func(a, b *infra.Platform) int {
		return cmp.Compare(fitOf(t, sp, a), fitOf(t, sp, b))
	})
	return out
}

// stopOf is the schedule point a request is for: the first on entry, else the
// one the train is heading to.
func (disp *Dispatcher) stopOf(req *RouteRequest) *ops.SchedulePoint {
	sched := req.Train.Schedule()
	k := 0
	if !req.Entry {
		k = headingTo(disp.sim.trainCtrllers[req.Train.ID()])
	}
	if k >= len(sched) {
		return nil
	}
	return sched[k]
}
