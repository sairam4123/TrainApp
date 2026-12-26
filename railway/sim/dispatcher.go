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
)

// Dispatcher decides which route a train should get next and asks the
// interlocking to reserve it. Routes are one signal section long: from where
// the train stands up to the next signal or platform end. Every grant must
// leave the railway in a safe state (see safety.go). A request that cannot be
// met waits on the tracks that stood in its way and is retried only when one
// of them is released, highest train priority first (see priority.go). With
// precedence on, a train may also be held back or given another platform for a
// higher-priority one (see precedence.go).
type Dispatcher struct {
	sim   *Sim
	world *infra.World
	ilk   *interlocking.Interlocking
	prec  *precedence // nil when precedence is off
	// byMoves has the safety check judge trains where they will stand, and
	// move them on a stop at a time (safety.go): with precedence on, and in
	// a run restarted from a state reached that way
	byMoves bool

	requests map[ids.TrainID]*RouteRequest
	waits    des.WaitList[ids.TrackID, ids.TrainID]

	frontier  map[ids.TrainID]*interlocking.Route // latest route granted to each train
	reviewing map[ids.TrainID]bool                // a review event is on its way
	// wokenBy is, for a train whose latest route came after a wait, the
	// train whose leaving a track let it through
	wokenBy map[ids.TrainID]ids.TrainID
	// refused is why the latest request was refused each platform it tried
	refused map[*infra.Platform]error

	// answers the safety check has worked out (see safetymemo.go)
	visits    infra.VisitMemo
	checks    map[string]checkAnswer
	checkKey  []byte
	checkHits int
	// checkMemoCheck, for tests, runs every check it already has an
	// answer for again and panics if the answers differ
	checkMemoCheck bool
}

func newDispatcher(s *Sim) *Dispatcher {
	disp := &Dispatcher{
		sim:       s,
		world:     s.world,
		ilk:       s.ilk,
		prec:      s.prec,
		byMoves:   s.prec != nil || (s.Start != nil && s.Start.Dispatcher.ByMoves),
		requests:  map[ids.TrainID]*RouteRequest{},
		frontier:  map[ids.TrainID]*interlocking.Route{},
		reviewing: map[ids.TrainID]bool{},
		wokenBy:   map[ids.TrainID]ids.TrainID{},
	}
	disp.waits.Rank = disp.rank
	return disp
}

// rank orders the waiting requests: the train's priority, raised by ageing
// for how long its request has waited.
func (disp *Dispatcher) rank(id ids.TrainID) int {
	r := disp.sim.Priority(id)
	if req := disp.requests[id]; req != nil {
		r += disp.sim.ageAdjust(disp.sim.CurTime() - req.Since)
	}
	return r
}

// rankedPaths is World.RankedPaths, none on an error. The world remembers
// them, so they are shared: they must not be changed.
func (disp *Dispatcher) rankedPaths(from *infra.TrackPoint, via *infra.GraphEdge, to *infra.TrackSegment) []infra.RankedPath {
	r, err := disp.world.RankedPaths(from, via, to)
	if err != nil {
		return nil
	}
	return r
}

// RouteRequest is a queued request for a route towards a station.
type RouteRequest struct {
	Train    *ops.Train
	Station  *infra.Station
	PrefPfNo string

	// Entry is true for a train waiting to enter the world, which appears on a
	// platform of its first station rather than running from its current
	// position.
	Entry bool
	// From is where the route must start, for a running train asking on
	// approach: the end of the route it is on. nil for where the train
	// stands.
	From *infra.Position

	Since   float64
	LastErr error
}

var (
	ErrNoEntryPlatform = errors.New("no free platform to enter the world on")
	ErrUnsafe          = errors.New("granting it could deadlock")
)

// RequestEntry finds a route for a train entering the world at a station:
// the train appears on a free platform it can come in on (start.go),
// preferring prefPfNo. On failure the request is queued.
func (disp *Dispatcher) RequestEntry(train *ops.Train, toStn *infra.Station, prefPfNo string) (*interlocking.Route, bool) {
	return disp.request(&RouteRequest{Train: train, Station: toStn, PrefPfNo: prefPfNo, Entry: true})
}

// RequestRoute finds the next signal section from where the train stands
// towards a platform of the station. On failure the request is queued.
func (disp *Dispatcher) RequestRoute(train *ops.Train, toStn *infra.Station, prefPfNo string) (*interlocking.Route, bool) {
	return disp.request(&RouteRequest{Train: train, Station: toStn, PrefPfNo: prefPfNo})
}

// RequestAhead is RequestRoute for a running train asking on approach: the
// section starts at from, the end of the route it is on, not where its front
// is now.
func (disp *Dispatcher) RequestAhead(train *ops.Train, toStn *infra.Station, prefPfNo string, from infra.Position) (*interlocking.Route, bool) {
	return disp.request(&RouteRequest{Train: train, Station: toStn, PrefPfNo: prefPfNo, From: &from})
}

// Authorize grants movement authority over a reserved route, up to its next
// signal.
func (disp *Dispatcher) Authorize(train *ops.Train, route *interlocking.Route) (*ops.MovementAuthority, error) {
	if route.Train() != train.ID() {
		return nil, fmt.Errorf("route belongs to %s, not %s", route.Train(), train.Number)
	}
	return ops.NewMovementAuthority(disp.world, route)
}

// Forget drops everything the dispatcher knows about a train that left.
func (disp *Dispatcher) Forget(train ids.TrainID) {
	delete(disp.requests, train)
	delete(disp.wokenBy, train)
	delete(disp.frontier, train)
	disp.waits.Remove(train)
	if disp.prec != nil {
		if tc, ok := disp.sim.trainCtrllers[train]; ok {
			disp.prec.forget(tc.train)
		}
		disp.prec.invalidate()
	}
}

func (disp *Dispatcher) request(req *RouteRequest) (*interlocking.Route, bool) {
	id := req.Train.ID()
	route, blockers, err := disp.try(req)
	if err == nil {
		disp.served(id, route, ids.TrainID{})
		return route, true
	}
	if existing := disp.requests[id]; existing != nil {
		req.Since = existing.Since
	} else {
		req.Since = disp.sim.CurTime()
	}
	req.LastErr = err
	disp.requests[id] = req
	disp.waits.Wait(id, blockers...)
	disp.sim.logRouteWait(req, blockers)
	return nil, false
}

func (disp *Dispatcher) served(id ids.TrainID, route *interlocking.Route, wokenBy ids.TrainID) {
	delete(disp.requests, id)
	delete(disp.wokenBy, id)
	if wokenBy != id && !wokenBy.IsZero() {
		disp.wokenBy[id] = wokenBy
	}
	disp.waits.Remove(id)
	disp.frontier[id] = route
	if disp.prec != nil {
		disp.prec.invalidate()
	}
}

// turned notes that the train has reversed onto route (TrainController.turn):
// it now stands at that route's end, facing the other way.
func (disp *Dispatcher) turned(id ids.TrainID, route *interlocking.Route) {
	disp.frontier[id] = route
	if disp.prec != nil {
		disp.prec.invalidate()
	}
}

// OnTrackReleased retries the requests waiting on the track, which train by
// released, highest rank first (see rank), then longest-waiting. Each either gets
// its route or waits again on whatever now blocks it.
func (disp *Dispatcher) OnTrackReleased(track *infra.TrackSegment, by ids.TrainID) {
	for _, id := range disp.waits.Wake(track.Id) {
		disp.retry(id, track, by)
	}
}

// WokenBy is the train whose leaving a track let the train's latest route be
// granted, zero if it was granted without waiting for one.
func (disp *Dispatcher) WokenBy(train ids.TrainID) ids.TrainID {
	return disp.wokenBy[train]
}

// Review retries the train's request, if it has one queued: a precedence hold
// on it is due to be looked at again.
func (disp *Dispatcher) Review(train ids.TrainID) {
	delete(disp.reviewing, train)
	if _, ok := disp.requests[train]; ok {
		disp.retry(train, nil, ids.TrainID{})
	}
}

// reviewUnsafe has every request refused as unsafe tried again shortly: a
// precedence hold that may have been why has ended, and no track release
// will tell them.
func (disp *Dispatcher) reviewUnsafe() {
	for _, id := range disp.waits.Waiting() {
		if req := disp.requests[id]; !errors.Is(req.LastErr, ErrUnsafe) {
			continue
		}
		if !disp.reviewing[id] {
			disp.reviewing[id] = true
			disp.sim.ScheduleEventNext(ops.PrecedenceReview, "", id)
		}
	}
}

// retry tries a queued request again. released is the track whose release
// woke it and by the train that released it, nil and zero if none.
func (disp *Dispatcher) retry(id ids.TrainID, released *infra.TrackSegment, by ids.TrainID) {
	req := disp.requests[id]
	route, blockers, err := disp.try(req)
	if err != nil {
		req.LastErr = err
		disp.waits.Wait(id, blockers...)
		return
	}
	disp.served(id, route, by)
	disp.sim.logRouteRetryOK(req, released)
	disp.sim.ScheduleEventNext(ops.RouteGranted, route, id)
}

// Waiting returns the queued requests in the order they would be served:
// highest rank first, then longest-waiting.
func (disp *Dispatcher) Waiting() []*RouteRequest {
	ids := disp.waits.Waiting()
	out := make([]*RouteRequest, len(ids))
	for i, id := range ids {
		out[i] = disp.requests[id]
	}
	return out
}

func (disp *Dispatcher) waitingFor(train ids.TrainID) *RouteRequest {
	return disp.requests[train]
}

// blockerSet collects the tracks a failed request should wait on.
type blockerSet struct {
	seen map[ids.TrackID]struct{}
	ids  []ids.TrackID
}

func (b *blockerSet) add(tracks ...*infra.TrackSegment) {
	if b.seen == nil {
		b.seen = map[ids.TrackID]struct{}{}
	}
	for _, t := range tracks {
		if _, ok := b.seen[t.Id]; !ok {
			b.seen[t.Id] = struct{}{}
			b.ids = append(b.ids, t.Id)
		}
	}
}

// withinBlock reports whether the request is for more of an absolute block
// the train is in: nobody else can be given it, and there is no signal at a
// halt to hold the train at, so it is always granted. What it does to others
// was weighed when the train was let into the block.
func (disp *Dispatcher) withinBlock(req *RouteRequest) bool {
	if req.Entry {
		return false
	}
	at, via := req.Train.FacingToward, req.Train.CurrentEdge()
	if req.From != nil {
		at, via = req.From.At, req.From.Via
	}
	if at == nil || via == nil {
		return false
	}
	b := disp.world.BlockOf(via.Track)
	return b != nil && slices.ContainsFunc(disp.world.TrackGraph.EdgesAt(at), func(e *infra.GraphEdge) bool {
		return e != via && b.Has(e.Track)
	})
}

// attempt reserves the section and keeps it only if the result is safe.
func (disp *Dispatcher) attempt(section *infra.Path, req *RouteRequest, blockers *blockerSet) (*interlocking.Route, error) {
	train := req.Train
	route, err := disp.ilk.Reserve(section, train.ID())
	if err != nil {
		var conflict *interlocking.ConflictError
		if errors.As(err, &conflict) {
			blockers.add(conflict.Blockers()...)
		}
		return nil, err
	}
	if disp.withinBlock(req) {
		return route, nil
	}
	ok, holders := disp.safe(disp.sim.trainCtrllers[train.ID()], route, disp.prec.constraints(ids.TrainID{}))
	if !ok {
		disp.ilk.Release(route) // nothing changed overall, so nobody needs waking
		blockers.add(holders...)
		return nil, ErrUnsafe
	}
	return route, nil
}

func (disp *Dispatcher) try(req *RouteRequest) (*interlocking.Route, []ids.TrackID, error) {
	var blockers blockerSet
	var route *interlocking.Route
	var err error
	var pfs []*infra.Platform
	planned := false
	disp.refused = map[*infra.Platform]error{}
	if disp.prec != nil {
		v := disp.prec.evaluate(req)
		if v.hold {
			return nil, v.waitOn, v.err
		}
		pfs, planned = v.order, len(v.order) > 0
	}
	if pfs == nil {
		pfs = byFit(req.Train, disp.stopOf(req), platformsByPreference(req.Station, req.PrefPfNo))
	}
	if req.Entry {
		route, err = disp.tryEntry(req, pfs, &blockers)
	} else {
		route, err = disp.tryRoute(req, pfs, planned, &blockers)
	}
	if err == nil && disp.prec != nil {
		k := 0
		if !req.Entry {
			k = headingTo(disp.sim.trainCtrllers[req.Train.ID()])
		}
		disp.prec.granted(req, k, route.Step(route.End()-1).Edge.Track)
	}
	return route, blockers.ids, err
}

// platformsByPreference lists the station's platforms, preferred one first.
func platformsByPreference(stn *infra.Station, prefPfNo string) []*infra.Platform {
	pfs := stn.Platforms()
	if i := slices.IndexFunc(pfs, func(p *infra.Platform) bool { return p.PfNo == prefPfNo }); i > 0 {
		pref := pfs[i]
		pfs = append([]*infra.Platform{pref}, slices.Delete(pfs, i, i+1)...)
	}
	return pfs
}

func (disp *Dispatcher) tryEntry(req *RouteRequest, pfs []*infra.Platform, blockers *blockerSet) (*interlocking.Route, error) {
	var firstErr error
	unsafeAt := "" // a later platform refused as unsafe
	for _, pf := range pfs {
		way, ok := disp.sim.entryOn(req.Train, pf)
		if !ok {
			continue
		}
		route, err := disp.attempt(way.path(), req, blockers)
		if err == nil {
			return route, nil
		}
		disp.refused[pf] = err
		if firstErr == nil {
			firstErr = err
		} else if unsafeAt == "" && errors.Is(err, ErrUnsafe) {
			unsafeAt = pf.Track.String()
		}
	}
	if firstErr == nil {
		firstErr = ErrNoEntryPlatform
	}
	return nil, withUnsafe(firstErr, unsafeAt)
}

// withUnsafe adds to a request's first error that a later way, to track at,
// was refused as unsafe, so the reason shows the safe-state check held it
// too. Only first is wrapped: errors.Is(err, ErrUnsafe) is as it was.
func withUnsafe(first error, at string) error {
	if at == "" || errors.Is(first, ErrUnsafe) {
		return first
	}
	return fmt.Errorf("%w; %s: %s", first, at, ErrUnsafe.Error())
}

// tryRoute reserves the first signal section of the best way from the train
// to a platform of the station. Ways to free platforms are tried before ways
// to occupied ones (in the order of pfs within each), then by rank. Where the
// train has a line of its own, every way over it is tried before any over a
// line signalled both ways, so a platform that is only occupied for now does
// not send it there: unless the first of pfs is reached that way, and is where
// the station plan (planned) or the timetable wants it.
// Wrong-direction running is only considered when the station cannot be
// reached the right way at all (e.g. single-line working).
func (disp *Dispatcher) tryRoute(req *RouteRequest, pfs []*infra.Platform, planned bool, blockers *blockerSet) (*interlocking.Route, error) {
	train := req.Train
	from, via := train.FacingToward, train.CurrentEdge()
	if req.From != nil {
		from, via = req.From.At, req.From.Via
	}
	if from == nil {
		return nil, errors.New("train has no position")
	}

	type way struct {
		pf *infra.Platform
		infra.RankedPath
	}
	var free, busy []way
	anyCorrect := false
	reliefFirst := false // the first of pfs is meant, and only reached over a both-ways line
	for i, pf := range pfs {
		ranked := disp.rankedPaths(from, via, pf.Track)
		if i == 0 && len(ranked) > 0 {
			reliefFirst = ranked[0].BothWays && (planned || pf.PfNo == req.PrefPfNo)
		}
		for _, r := range ranked {
			if disp.ilk.IsTrackFree(pf.Track) {
				free = append(free, way{pf, r})
			} else {
				busy = append(busy, way{pf, r})
			}
			anyCorrect = anyCorrect || r.FollowsSignals
		}
	}
	ways := slices.DeleteFunc(append(free, busy...), func(w way) bool { return anyCorrect && !w.FollowsSignals })
	if !reliefFirst {
		slices.SortStableFunc(ways, func(a, b way) int {
			switch {
			case a.BothWays == b.BothWays:
				return 0
			case b.BothWays:
				return -1
			}
			return 1
		})
	}

	tried := map[string]struct{}{}
	var firstErr error
	unsafeAt := "" // a later way, to this platform, refused as unsafe
	for _, w := range ways {
		steps, err := w.Path.Steps()
		if err != nil {
			continue
		}
		section := w.Path.Prefix(disp.world.SectionEnd(steps, 0))
		key := section.String()
		if _, done := tried[key]; done {
			continue
		}
		tried[key] = struct{}{}

		route, err := disp.attempt(section, req, blockers)
		if err == nil {
			return route, nil
		}
		if disp.refused[w.pf] == nil {
			disp.refused[w.pf] = err
		}
		if firstErr == nil {
			firstErr = err
		} else if unsafeAt == "" && errors.Is(err, ErrUnsafe) {
			unsafeAt = w.pf.Track.String()
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("no route to %s", req.Station.Code)
	}
	return nil, withUnsafe(firstErr, unsafeAt)
}
