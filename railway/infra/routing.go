package infra

import (
	"cmp"
	"fmt"
	"slices"
	"trainapp/railway/ids"
	"trainapp/units"
)

// RunsCorrectWay reports whether running the step obeys the signals on its
// track: unsignalled track can be run either way, signalled track only in a
// direction one of its signals faces.
func (w *World) RunsCorrectWay(step Step) bool {
	sigs := w.signalsOnTrack[step.Edge.Track.Id]
	return len(sigs) == 0 || slices.ContainsFunc(sigs, func(s *Signal) bool { return s.FacesMovement(step.From, step.To) })
}

// FollowsSignals reports whether every step of the path runs the correct way.
// Paths that fail this are wrong-direction running.
func (w *World) FollowsSignals(path *Path) bool {
	steps, err := path.Steps()
	if err != nil {
		return false
	}
	for _, step := range steps {
		if !w.RunsCorrectWay(step) {
			return false
		}
	}
	return true
}

// EndsAtSignal reports whether a train running the step meets a signal at its
// end: a real signal facing the movement, or the invisible signal that stands
// at each end of every platform. Movement authority never runs past one
// without being extended.
func (w *World) EndsAtSignal(step Step) bool {
	if w.IsStationPlatform(step.Edge.Track) {
		return true
	}
	return slices.ContainsFunc(w.signalsOnTrack[step.Edge.Track.Id], func(s *Signal) bool { return s.FacesMovement(step.From, step.To) })
}

// SectionEnd returns the index just past the signal section that starts at
// steps[from]: the section runs up to and including the first step that ends
// at a signal, or to the end of the steps if none does.
func (w *World) SectionEnd(steps []Step, from int) int {
	for i := from; i < len(steps); i++ {
		if w.EndsAtSignal(steps[i]) {
			return i + 1
		}
	}
	return len(steps)
}

// IsLegalPath checks that the path is continuous and never makes a transition
// the layout forbids.
func (w *World) IsLegalPath(path *Path) bool {
	steps, err := path.Steps()
	if err != nil || len(steps) == 0 {
		return false
	}
	for i := 1; i < len(steps); i++ {
		if !w.TrackGraph.TransitionAllowed(steps[i].From, steps[i-1].Edge, steps[i].Edge) {
			return false
		}
	}
	return true
}

// SignalledBothWays reports whether the track has signals for running either
// way. Unsignalled track does not count.
func (w *World) SignalledBothWays(track *TrackSegment) bool {
	e, ok := w.TrackGraph.Edges[track.Id]
	if !ok {
		return false
	}
	sigs := w.signalsOnTrack[track.Id]
	return slices.ContainsFunc(sigs, func(s *Signal) bool { return s.FacesMovement(e.From, e.To) }) &&
		slices.ContainsFunc(sigs, func(s *Signal) bool { return s.FacesMovement(e.To, e.From) })
}

// usesBothWaysLine reports whether the path runs over a line between stations
// that is signalled both ways.
func (w *World) usesBothWaysLine(path *Path) bool {
	steps, err := path.Steps()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(steps, func(st Step) bool {
		if !w.SignalledBothWays(st.Edge.Track) {
			return false
		}
		for _, stn := range w.stations {
			if stn.InArea(st.Edge.Track.Id) {
				return false
			}
		}
		return true
	})
}

// RankedPath is a candidate path with the facts used to rank it.
type RankedPath struct {
	Path           *Path
	FollowsSignals bool
	// BothWays: it runs over a line signalled both ways. Where there is also
	// a line signalled for the train's own direction only, that is its own
	// line, and the both-ways one is relief for when its own is refused.
	BothWays bool
}

// RankedPaths returns the candidate paths from `from` to `to`, signal-correct
// paths first, then those that keep off lines signalled both ways, then
// shortest first. Ordering is deterministic. via is the edge
// the train is standing on (nil if it is entering the world); paths never
// reverse onto it. Requires Finalize.
//
// The answer is worked out once and kept with the world, so the slice and its
// paths are shared: callers must not change them.
func (w *World) RankedPaths(from *TrackPoint, via *GraphEdge, to *TrackSegment) ([]RankedPath, error) {
	if from == nil || to == nil || !w.TrackGraph.cacheBuilt {
		return w.rankPaths(from, via, to) // reports the error
	}
	k := rankedKey{from: from.Id, to: to.Id}
	if via != nil {
		k.via = via.Track.Id
	}
	if r, ok := w.lookupRanked(k); ok {
		return r, nil
	}
	r, err := w.rankPaths(from, via, to)
	if err != nil {
		return nil, err
	}
	return w.storeRanked(k, r), nil
}

func (w *World) rankPaths(from *TrackPoint, via *GraphEdge, to *TrackSegment) ([]RankedPath, error) {
	paths, err := w.TrackGraph.GenerateCandidatePathsVia(via, from, to)
	if err != nil {
		return nil, err
	}

	type keyed struct {
		RankedPath
		length float64
	}
	ks := make([]keyed, len(paths))
	for i, p := range paths {
		ks[i] = keyed{RankedPath{p, w.FollowsSignals(p), w.usesBothWaysLine(p)}, float64(p.Length())}
	}
	slices.SortStableFunc(ks, func(a, b keyed) int {
		if a.FollowsSignals != b.FollowsSignals {
			if a.FollowsSignals {
				return -1
			}
			return 1
		}
		if a.BothWays != b.BothWays {
			if b.BothWays {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.length, b.length)
	})

	ranked := make([]RankedPath, len(ks))
	for i, k := range ks {
		ranked[i] = k.RankedPath
	}
	return ranked, nil
}

// Visit is a stop on a train's way: its station, and whether the train calls
// there with passengers. A call is made at a platform, never on a through
// track (one with no platform); a train running through or standing without
// calling may use any of the station's tracks. A train that reverses there
// leaves by the end of the track it came in at (see Position.Reversed), and
// must stand wholly on the track to: it is no shorter than Length.
type Visit struct {
	Stn     ids.StnCode
	Call    bool
	Reverse bool
	Length  units.Meters // the train's, for a reversing visit
}

// CanVisit reports whether a train standing at pos can call at each station
// in stops, in order, without using any step for which blocked returns true
// (nil blocks nothing). Calling at a station means running onto one of its
// platform tracks, one with a platform if the visit is a call. For each leg
// the train must run the correct way if the station can be reached the
// correct way at all, matching how the dispatcher routes; otherwise
// wrong-direction running is allowed. Requires Finalize.
func (w *World) CanVisit(pos Position, stops []Visit, blocked func(Step) bool) (bool, error) {
	ends, err := w.VisitEnds([]Position{pos}, stops, blocked)
	return len(ends) > 0, err
}

// VisitEnds is CanVisit for a train that may stand at any of starts. It
// returns the positions the train can end at, on a platform track of the last
// stop (facing back the way it came, if it reverses there): none if it cannot
// call at every stop, the starts themselves if stops is empty. Requires
// Finalize.
func (w *World) VisitEnds(starts []Position, stops []Visit, blocked func(Step) bool) ([]Position, error) {
	cur := starts
	for _, v := range stops {
		if len(cur) == 0 {
			return nil, nil
		}
		stn, ok := w.stations[v.Stn]
		if !ok {
			return nil, fmt.Errorf("unknown station %s", v.Stn)
		}
		at := map[ids.TrackID]bool{}
		for _, pf := range stn.Platforms() {
			if (!v.Call || !pf.IsThrough()) && (!v.Reverse || pf.Track.Length >= v.Length) {
				at[pf.Track.Id] = true
			}
		}
		atStation := func(s Step) bool { return at[s.Edge.Track.Id] }

		correctOnly := func(s Step) bool { return w.RunsCorrectWay(s) }
		rightWay, err := w.reachesRightWay(cur, v, atStation, correctOnly)
		if err != nil {
			return nil, err
		}
		policy := correctOnly
		if !rightWay {
			policy = nil // no correct way exists; wrong-direction running is the only option
		}
		allow := func(s Step) bool {
			if policy != nil && !policy(s) {
				return false
			}
			return blocked == nil || !blocked(s)
		}
		next, err := w.TrackGraph.Reach(cur, atStation, allow)
		if err != nil {
			return nil, err
		}
		if v.Reverse {
			for i, p := range next {
				next[i] = p.Reversed()
			}
		}
		cur = next
	}
	return cur, nil
}

// reachesRightWay reports whether a train standing at any of starts can get to
// the visit's station running the way the signals face, ignoring other
// trains. That depends on the layout alone, so the answer for each start is
// kept with the world; the station is reachable from the starts if it is from
// any one of them.
func (w *World) reachesRightWay(starts []Position, v Visit, atStation, correctOnly func(Step) bool) (bool, error) {
	for _, s := range starts {
		k := rightWayKey{start: s.key(), stn: v.Stn, call: v.Call}
		ok, known := w.lookupRightWay(k)
		if !known {
			ends, err := w.TrackGraph.Reach([]Position{s}, atStation, correctOnly)
			if err != nil {
				return false, err
			}
			ok = len(ends) > 0
			w.storeRightWay(k, ok)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}
