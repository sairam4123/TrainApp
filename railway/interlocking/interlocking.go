// Package interlocking owns the runtime safety state of the railway: which
// train has reserved or occupied each track, and how each switch block is set
// and locked. Callers never touch that state directly; they reserve a Route and
// then Enter and Leave its edges as the train moves.
//
// Trains are identified by ids.TrainID, so this package does not depend on how
// trains or schedules are modelled.
package interlocking

import (
	"errors"
	"fmt"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
)

var ErrIllegalPath = errors.New("path is broken or makes a forbidden transition")

// ConflictError reports a resource held by another route that stopped a
// reservation.
type ConflictError struct {
	Edge   *infra.GraphEdge
	Train  ids.TrainID        // the train that asked
	HeldBy ids.TrainID        // the train holding the resource
	Switch *infra.SwitchBlock // the locked switch, if that was the conflict; nil if it was the track
	Block  *infra.Block       // the absolute block the track is in, if the conflict was the track; nil if none
	Reason string
}

// Blockers returns the tracks whose release could clear the conflict: the
// track itself, or for a locked switch every track the switch manages (it is
// unlocked when its holder leaves whichever of them it is using), or for a
// track in an absolute block every track of the block (it is free when its
// holder leaves the last of them).
func (e *ConflictError) Blockers() []*infra.TrackSegment {
	if e.Block != nil {
		return e.Block.Tracks
	}
	if e.Switch == nil {
		return []*infra.TrackSegment{e.Edge.Track}
	}
	edges := e.Switch.ListManagedEdges()
	tracks := make([]*infra.TrackSegment, len(edges))
	for i, edge := range edges {
		tracks[i] = edge.Track
	}
	return tracks
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%s cannot use %s: %s by %s", e.Train, e.Edge.Track, e.Reason, e.HeldBy)
}

// StateError reports an operation that does not match the state of a track,
// which means the caller's bookkeeping is wrong.
type StateError struct {
	Edge       *infra.GraphEdge
	Train      ids.TrainID
	Op         string
	ReservedBy ids.TrainID
	OccupiedBy ids.TrainID
}

func (e *StateError) Error() string {
	return fmt.Sprintf("%s cannot %s %s (reserved by %q, occupied by %q)", e.Train, e.Op, e.Edge.Track, e.ReservedBy, e.OccupiedBy)
}

type Interlocking struct {
	world *infra.World

	tracks   *trackClaims
	switches *switchControl
}

// New creates an interlocking for a finalized world with everything free.
func New(world *infra.World) (*Interlocking, error) {
	if !world.IsFinalized() {
		return nil, errors.New("interlocking: world is not finalized, call World.Finalize first")
	}
	return &Interlocking{
		world:    world,
		tracks:   newTrackClaims(world),
		switches: newSwitchControl(world),
	}, nil
}

// Reserve reserves every track on the path and sets and locks every switch on
// it, for the train. It is all or nothing: on failure nothing this call
// claimed is kept, and nothing the train already held is touched. A
// *ConflictError names the first resource in the way.
func (ilk *Interlocking) Reserve(path *infra.Path, train ids.TrainID) (*Route, error) {
	if train.IsZero() {
		return nil, errors.New("interlocking: empty train id")
	}
	if !ilk.world.IsLegalPath(path) {
		return nil, ErrIllegalPath
	}
	steps, _ := path.Steps()

	reserved := 0
	switched := 0
	undo := func() {
		for _, s := range steps[:switched] {
			ilk.switches.release(s.Edge, train)
		}
		for _, s := range steps[:reserved] {
			ilk.tracks.release(s.Edge, train)
		}
	}

	for _, s := range steps {
		if err := ilk.claimTrack(s.Edge, train); err != nil {
			undo()
			return nil, err
		}
		reserved++
		if err := ilk.switches.claim(s.Edge, train); err != nil {
			undo()
			return nil, err
		}
		switched++
	}

	return &Route{train: train, path: path, steps: steps, end: len(steps)}, nil
}

// claimTrack reserves the track for the train, unless another train holds it
// or any other track of the absolute block it is in.
func (ilk *Interlocking) claimTrack(edge *infra.GraphEdge, train ids.TrainID) error {
	b := ilk.world.BlockOf(edge.Track)
	if b != nil {
		if h := ilk.HeldBy(edge.Track); !h.IsZero() && h != train {
			return &ConflictError{Edge: edge, Train: train, HeldBy: h, Block: b, Reason: "block held"}
		}
	}
	return ilk.tracks.reserve(edge, train)
}

// HeldBy is the train that holds the track, zero for none: the one that has
// reserved or occupied it, or any other track of the absolute block it is in.
func (ilk *Interlocking) HeldBy(track *infra.TrackSegment) ids.TrainID {
	if r, _ := ilk.tracks.holder(track); !r.IsZero() {
		return r
	}
	if b := ilk.world.BlockOf(track); b != nil {
		for _, t := range b.Tracks {
			if r, _ := ilk.tracks.holder(t); !r.IsZero() {
				return r
			}
		}
	}
	return ids.TrainID{}
}

// ReserveFirst tries the paths in order and reserves the first that succeeds.
// If none can be reserved it returns the error from the first path, which is
// usually the most useful one to wait on.
func (ilk *Interlocking) ReserveFirst(paths []*infra.Path, train ids.TrainID) (*Route, error) {
	if len(paths) == 0 {
		return nil, errors.New("interlocking: no candidate paths")
	}
	var firstErr error
	for _, p := range paths {
		route, err := ilk.Reserve(p, train)
		if err == nil {
			return route, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

// Enter moves the front of the train onto the next edge of the route and
// returns it.
func (ilk *Interlocking) Enter(route *Route) (infra.Step, error) {
	if route.entered >= route.end {
		return infra.Step{}, fmt.Errorf("interlocking: %s has no reserved edge left to enter", route.train)
	}
	step := route.steps[route.entered]
	if err := ilk.tracks.occupy(step.Edge, route.train); err != nil {
		return infra.Step{}, err
	}
	route.entered++
	return step, nil
}

// Leave moves the rear of the train off the oldest edge it occupies on the
// route, freeing the track and unlocking its switches, and returns it.
func (ilk *Interlocking) Leave(route *Route) (infra.Step, error) {
	if route.left >= route.entered {
		return infra.Step{}, fmt.Errorf("interlocking: %s occupies no edge of the route", route.train)
	}
	step := route.steps[route.left]
	if err := ilk.tracks.vacate(step.Edge, route.train); err != nil {
		return infra.Step{}, err
	}
	ilk.switches.release(step.Edge, route.train)
	route.left++
	return step, nil
}

// Turn hands the one track a train occupies on route to a new route that
// runs it the other way, for a train that changes ends where it stands. The
// route must hold nothing ahead and its train must occupy only its last edge;
// it is then done. The track stays occupied, and any switch on it stays
// locked, until the new route's train Leaves it. That train is to: the same
// train, or the one its rake forms (handed the track and switches).
func (ilk *Interlocking) Turn(route *Route, to ids.TrainID) (*Route, error) {
	if route.entered == 0 || route.end != route.entered || route.left != route.entered-1 {
		return nil, fmt.Errorf("interlocking: %s can only turn standing on the last edge of its route, holding nothing ahead", route.train)
	}
	if to.IsZero() {
		return nil, errors.New("interlocking: empty train id")
	}
	s := route.steps[route.entered-1]
	if to != route.train {
		if err := ilk.tracks.handOver(s.Edge, route.train, to); err != nil {
			return nil, err
		}
		ilk.switches.handOver(s.Edge, route.train, to)
	}
	back := infra.Step{Edge: s.Edge, From: s.To, To: s.From}
	route.left = route.entered
	return &Route{
		train:   to,
		path:    &infra.Path{InitPoint: back.From, Edges: []*infra.GraphEdge{s.Edge}},
		steps:   []infra.Step{back},
		entered: 1,
		end:     1,
	}, nil
}

// Restore gives a train back a route it had partly run, as Entered, Left and
// End had it: the tracks it is on are occupied, those ahead of it reserved,
// and their switches set and locked. What it has left or given up is not
// claimed. It is for starting from a saved state, not for a train that wants
// a route (Reserve). On an error the interlocking is left partly restored.
func (ilk *Interlocking) Restore(path *infra.Path, train ids.TrainID, left, entered, end int) (*Route, error) {
	if train.IsZero() {
		return nil, errors.New("interlocking: empty train id")
	}
	steps, err := path.Steps()
	if err != nil {
		return nil, fmt.Errorf("interlocking: route of %s: %w", train, err)
	}
	if left < 0 || left > entered || entered > end || end > len(steps) {
		return nil, fmt.Errorf("interlocking: route of %s: left %d, entered %d and end %d do not fit its %d edges", train, left, entered, end, len(steps))
	}
	for i := left; i < end; i++ {
		edge := steps[i].Edge
		if err := ilk.claimTrack(edge, train); err != nil {
			return nil, err
		}
		if err := ilk.switches.claim(edge, train); err != nil {
			return nil, err
		}
		if i < entered {
			if err := ilk.tracks.occupy(edge, train); err != nil {
				return nil, err
			}
		}
	}
	return &Route{train: train, path: path, steps: steps, left: left, entered: entered, end: end}, nil
}

// SetSwitch sets a switch block nobody has locked to one of its tracks. It
// too is for starting from a saved state: a run sets switches by reserving
// routes over them.
func (ilk *Interlocking) SetSwitch(sb *infra.SwitchBlock, edge *infra.GraphEdge) error {
	if !sb.Manages(edge) {
		return fmt.Errorf("interlocking: switch %s has no track %s", sb.Id, edge.Track)
	}
	st := ilk.switches.state(sb)
	if !st.lockedBy.IsZero() {
		return fmt.Errorf("interlocking: switch %s is locked by %s", sb.Id, st.lockedBy)
	}
	st.active = edge
	return nil
}

// Release gives up the part of the route the train has not entered yet. Edges
// the train occupies stay occupied until it Leaves them. It returns the
// tracks freed.
func (ilk *Interlocking) Release(route *Route) []*infra.TrackSegment {
	freed := make([]*infra.TrackSegment, 0, route.end-route.entered)
	for i := route.entered; i < route.end; i++ {
		step := route.steps[i]
		ilk.switches.release(step.Edge, route.train)
		if err := ilk.tracks.release(step.Edge, route.train); err == nil {
			freed = append(freed, step.Edge.Track)
		}
	}
	route.end = route.entered
	return freed
}

// TrackHolder reports which train has reserved and which has occupied the
// track (zero for none).
func (ilk *Interlocking) TrackHolder(track *infra.TrackSegment) (reservedBy, occupiedBy ids.TrainID) {
	return ilk.tracks.holder(track)
}

// Holdings returns the tracks the train has reserved or occupied, sorted.
func (ilk *Interlocking) Holdings(train ids.TrainID) []*infra.TrackSegment {
	return ilk.tracks.holdings(train)
}

func (ilk *Interlocking) IsTrackFree(track *infra.TrackSegment) bool {
	r, o := ilk.tracks.holder(track)
	return r.IsZero() && o.IsZero()
}

// SwitchState reports the edge a switch block is set for and the train that
// has it locked (zero for none).
func (ilk *Interlocking) SwitchState(sb *infra.SwitchBlock) (active *infra.GraphEdge, lockedBy ids.TrainID) {
	st := ilk.switches.state(sb)
	return st.active, st.lockedBy
}
