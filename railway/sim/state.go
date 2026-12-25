package sim

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"trainapp/units"
)

// States.
//
// A State is a run partway through, as plain data (JSON): everything the sim
// needs to carry on from there, so a run restarted from it (Sim.Start) logs
// what the first one went on to log, line for line. Only the sim writes one
// (Sim.SaveStateAt, capture.go); restore.go reads it back. It goes with the
// world, the trains and the profile of the run it came from, which it does
// not hold: the world and the schedule must be the same, and are checked by
// their hashes.
//
// A place on the line is a track, the end the train came in by, and metres
// along it. Points, tracks and switches are named by their ids, as in a
// world snapshot, and trains by number. Speeds are in metres per minute, the
// sim's own unit, so nothing is lost in converting them.
//
// What is worked out from the rest is not in it: projections, station plans
// and remembered safety checks. The holders of tracks and switches follow
// from the trains' routes.

// StateVersion is the state format Sim writes and reads. Raise it with any
// change that has the sim keep something else from one event to the next: a
// state without it would restart differently.
const StateVersion = 2

// State is a run at time T.
type State struct {
	Version int     `json:"version"`
	T       float64 `json:"t"`
	// WorldHash and ScheduleHash identify what the run was of
	// (infra.World.Hash, ops.ScheduleHash). SettingsHash is of the profile
	// and the modes that decide how it runs; a restart may change those.
	WorldHash    string `json:"world_hash"`
	ScheduleHash string `json:"schedule_hash"`
	SettingsHash string `json:"settings_hash"`

	// Events are the pending events, in the order they are due.
	Events []StateEvent `json:"events"`
	// Switches is the track each switch block is set for.
	Switches   map[string]string `json:"switches"`
	Trains     []StateTrain      `json:"trains"`
	Dispatcher StateDispatcher   `json:"dispatcher"`
	// Precedence is nil if the run had precedence off.
	Precedence *StatePrecedence `json:"precedence,omitempty"`
}

// StateEvent is a pending event. Which of the last four it has goes with its
// type; most have none, being about their own train.
type StateEvent struct {
	T        float64 `json:"t"`
	Created  float64 `json:"created"`
	Type     string  `json:"type"`
	Train    string  `json:"train,omitempty"`
	Track    string  `json:"track,omitempty"`
	Priority *int    `json:"priority,omitempty"`
	Decision string  `json:"decision,omitempty"`
	// Override is an override still to come, by its place in
	// StatePrecedence.Overrides.
	Override *int `json:"override,omitempty"`
}

// StateStep is a track run from its end From.
type StateStep struct {
	Track string `json:"track"`
	From  string `json:"from"`
}

// StateRoute is a route the train holds, or has held and still refers to:
// the tracks it runs over from point From, and how many of them it has
// entered, left and holds.
type StateRoute struct {
	From    string   `json:"from"`
	Tracks  []string `json:"tracks"`
	Entered int      `json:"entered"`
	Left    int      `json:"left"`
	End     int      `json:"end"`
}

// StateAuthority is authority over one of the train's routes, by its place
// in StateTrain.Routes, up to its edge Limit.
type StateAuthority struct {
	Route int `json:"route"`
	Limit int `json:"limit"`
}

// StateBody is a track the train is on: the route it is on it by, and the
// odometer reading at the track's start.
type StateBody struct {
	StateStep
	Route  int     `json:"route"`
	StartM float64 `json:"start_m"`
}

// StateCurve is what a train's speed curve was planned from, and how far the
// train is through it: a standing train's is the one it came in by. Planned
// again, it is the same curve.
type StateCurve struct {
	Behind []StateStep `json:"behind,omitempty"`
	Steps  []StateStep `json:"steps"`
	FromM  float64     `json:"from_m"`
	Speed  float64     `json:"speed_m_per_min"`
	Head   int         `json:"head"`
	Anchor float64     `json:"anchor"`
	// Entered and AtEnd are how far the front is through its step's events
	// (see TrainController).
	Entered bool `json:"entered,omitempty"`
	AtEnd   bool `json:"at_end,omitempty"`
	Partway bool `json:"partway,omitempty"`
}

// StateTrain is a train. One that is not in the world has only its phase,
// its stop and what its points recorded.
type StateTrain struct {
	Number string `json:"number"`
	Phase  string `json:"phase"`
	Stop   int    `json:"stop"`
	// Priority is its base priority, if it was changed during the run.
	Priority *int `json:"priority,omitempty"`
	// Entry is its first point's arrival as the run had it, once the train
	// has entered or asked to: a late entry can no longer change it.
	Entry  *float64     `json:"entry,omitempty"`
	Points []StatePoint `json:"points,omitempty"`

	// a train in the world keeps the makeup it entered with, whatever the
	// profile now says; accelerations are in m/min²
	LengthM float64 `json:"length_m,omitempty"`
	Accel   float64 `json:"accel_m_per_min2,omitempty"`
	Brake   float64 `json:"brake_m_per_min2,omitempty"`

	// Its front is on the last of Body, OdometerM less that track's StartM
	// along it, and heads for point Facing.
	Facing    string       `json:"facing,omitempty"`
	Body      []StateBody  `json:"body,omitempty"`
	OdometerM float64      `json:"odometer_m,omitempty"`
	Routes    []StateRoute `json:"routes,omitempty"`
	// Route is the route its front is on, Granted the latest it was
	// granted and TurnedOn the one it reversed onto, by their place in
	// Routes. Limit is its authority on Route, if it has one; Next is its
	// authority over a section granted ahead.
	Route    *int            `json:"route,omitempty"`
	Limit    *int            `json:"limit,omitempty"`
	Next     *StateAuthority `json:"next,omitempty"`
	Granted  *int            `json:"granted,omitempty"`
	TurnedOn *int            `json:"turned_on,omitempty"`
	Curve    *StateCurve     `json:"curve,omitempty"`

	// the rest of its controller's flags and times
	Since     float64 `json:"since,omitempty"`
	EdgeExit  float64 `json:"edge_exit,omitempty"`
	ArrivedAt float64 `json:"arrived_at,omitempty"`
	DwellEnd  float64 `json:"dwell_end,omitempty"`
	Asked     bool    `json:"asked,omitempty"`
	Passing   bool    `json:"passing,omitempty"`
	Turned    bool    `json:"turned,omitempty"`

	// WokenBy is the train whose leaving a track let its latest route be
	// granted, if it waited for one.
	WokenBy string `json:"woken_by,omitempty"`
}

// StatePoint is what the run recorded at one of a train's schedule points.
type StatePoint struct {
	K         int           `json:"k"`
	Stn       string        `json:"stn"`
	Arr       *float64      `json:"arr,omitempty"`
	Dep       *float64      `json:"dep,omitempty"`
	Pf        string        `json:"pf,omitempty"`
	WaitedFor string        `json:"waited_for,omitempty"`
	ReadyAt   float64       `json:"ready_at,omitempty"`
	Extra     float64       `json:"extra_stand,omitempty"` // a disruption's, once the train has arrived
	Signals   []StateSignal `json:"signal_stops,omitempty"`
	Via       []StateVia    `json:"via,omitempty"`
}

// StateSignal is a stop at a signal; To is -1 while the train stands there.
type StateSignal struct {
	Track     string  `json:"track"`
	From      float64 `json:"from"`
	To        float64 `json:"to"`
	WaitedFor string  `json:"waited_for,omitempty"`
}

// StateVia is a track run over on the way to a point; Out is -1 until
// the rear has left it.
type StateVia struct {
	Track string  `json:"track"`
	In    float64 `json:"in"`
	Out   float64 `json:"out"`
}

// StateDispatcher is the dispatcher's queue.
type StateDispatcher struct {
	// Requests are the queued requests, by place in line.
	Requests []StateRequest `json:"requests,omitempty"`
	// Reviewing are the trains a review is on its way for.
	Reviewing []string `json:"reviewing,omitempty"`
	// ByMoves is whether the safety check that let the trains get here is
	// the one precedence uses (safety.go).
	ByMoves bool `json:"by_moves,omitempty"`
}

// StateRequest is a queued request for a route, and the tracks it waits on.
type StateRequest struct {
	Train   string `json:"train"`
	Station string `json:"station"`
	Pf      string `json:"pf,omitempty"`
	Entry   bool   `json:"entry,omitempty"`
	// At and Via are where the route must start, for a train that asked on
	// approach.
	At     string      `json:"at,omitempty"`
	Via    string      `json:"via,omitempty"`
	Since  float64     `json:"since"`
	Tracks []string    `json:"tracks,omitempty"`
	Reason StateReason `json:"reason"`
}

// StateReason is why a request waits: its text, and what the sim and its
// viewers read from the error behind it.
type StateReason struct {
	Text   string `json:"text"`
	Unsafe bool   `json:"unsafe,omitempty"`
	// Conflict is a track or switch another route holds.
	Conflict *StateConflict `json:"conflict,omitempty"`
	// Held are the precedence holds, by their place in
	// StatePrecedence.Decisions.
	Held []int `json:"held,omitempty"`
}

// StateConflict is an interlocking.ConflictError.
type StateConflict struct {
	Track  string `json:"track"`
	Switch string `json:"switch,omitempty"`
	HeldBy string `json:"held_by"`
	Reason string `json:"reason"`
}

// StatePrecedence is what precedence has decided and been told.
type StatePrecedence struct {
	// Decisions is every decision, in the order made. Holds and Defers are
	// each train's active ones, by their place in it.
	Decisions []StateDecision    `json:"decisions,omitempty"`
	Holds     map[string][]int   `json:"holds,omitempty"`
	Defers    map[string][]int   `json:"defers,omitempty"`
	HeldSince map[string]float64 `json:"held_since,omitempty"`
	// Skipped is why each decision that was ruled out was, as last logged;
	// Expired are the holds not to be placed again.
	Skipped map[string]string `json:"skipped,omitempty"`
	Expired []string          `json:"expired,omitempty"`

	// Overrides is every override given, in order, and what has become of
	// it; the rest is what those applied have changed.
	Overrides []StateOverride `json:"overrides,omitempty"`

	Vetoed   []string                     `json:"vetoed,omitempty"`
	Manual   map[string][]StateManualHold `json:"manual,omitempty"`
	Pinned   []StatePin                   `json:"pinned,omitempty"`
	Disabled []string                     `json:"disabled,omitempty"`
}

// StateOverride is an override the run was given and what became of it.
type StateOverride struct {
	Override Override        `json:"override"`
	Applied  bool            `json:"applied,omitempty"`
	Outcome  OverrideOutcome `json:"outcome,omitempty"`
	Detail   string          `json:"detail,omitempty"`
	At       float64         `json:"at,omitempty"`
}

// StateManualHold is an operator's hold for train For at a station.
type StateManualHold struct {
	For     string `json:"for"`
	Stn     string `json:"stn"`
	Arrived bool   `json:"arrived,omitempty"` // until For has reached it, not left it
}

// StatePin is a platform an operator pinned.
type StatePin struct {
	Train string `json:"train"`
	Stn   string `json:"stn"`
	Pf    string `json:"pf"`
}

// StateDecision is a Decision.
type StateDecision struct {
	ID       string        `json:"id"`
	Action   string        `json:"action"`
	Kind     string        `json:"kind,omitempty"`
	Train    string        `json:"train"`
	For      string        `json:"for,omitempty"`
	At       string        `json:"at"`
	PfFrom   string        `json:"pf_from,omitempty"`
	PfTo     string        `json:"pf_to,omitempty"`
	To       string        `json:"to,omitempty"`
	Status   string        `json:"status"`
	Source   string        `json:"source"`
	Rule     string        `json:"rule,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Gain     units.Minutes `json:"gain,omitempty"`
	Wait     units.Minutes `json:"wait,omitempty"`
	Since    float64       `json:"since"`
	Until    float64       `json:"until,omitempty"`
	Ended    float64       `json:"ended,omitempty"`
	Trail    units.Minutes `json:"trail,omitempty"`
	TrailTo  string        `json:"trail_to,omitempty"`
	GainHere units.Minutes `json:"gain_here,omitempty"`
	WaitHere units.Minutes `json:"wait_here,omitempty"`

	Release   string   `json:"release,omitempty"`
	Wake      []string `json:"wake,omitempty"`
	Milestone int      `json:"milestone"`
	ReviewAt  float64  `json:"review_at,omitempty"`
	ExpiryAt  float64  `json:"expiry_at,omitempty"`
	ToStop    int      `json:"to_stop,omitempty"`
}

// Errors restarting from a state. The error says which file or value it was
// about; these are for errors.Is.
var (
	ErrStateVersion  = errors.New("the state is of another version")
	ErrStateWorld    = errors.New("the world has changed since the state was saved")
	ErrStateSchedule = errors.New("the schedule has changed since the state was saved")
)

// LoadState reads a state file.
func LoadState(path string) (*State, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// the version first: a state of another one may not read at all
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := checkVersion(head.Version); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	st := &State{}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return st, nil
}

func checkVersion(v int) error {
	if v != StateVersion {
		return fmt.Errorf("%w: %d, and this program reads %d; save it again", ErrStateVersion, v, StateVersion)
	}
	return nil
}

// Save writes the state to a file.
func (st *State) Save(path string) error {
	b, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// settingsHash identifies the settings that decide how the sim runs: what it
// reads of the profile, and its modes.
func (s *Sim) settingsHash() (string, error) {
	var cfg PriorityConfig
	if s.Priorities != nil {
		cfg = *s.Priorities
	}
	cfg.Timetable, cfg.KPI = nil, nil // not the sim's
	b, err := json.Marshal(struct {
		Profile          PriorityConfig
		Manual, NoSafety bool
	}{cfg, s.ManualPrecedence, s.NoDeadlockAvoidance})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

// savedError is a request's reason as saved, where the error behind it alone
// would read differently.
type savedError struct {
	text string
	err  error // may be nil
}

func (e *savedError) Error() string { return e.text }
func (e *savedError) Unwrap() error { return e.err }
