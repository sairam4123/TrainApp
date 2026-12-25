package ops

import (
	"errors"
	"fmt"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/units"
)

type Train struct {
	Name   string
	Number string

	curSchedulePoint int
	schedule         []*SchedulePoint

	FacingToward *infra.TrackPoint
	MaxSpeed     units.MetersPerMin

	// Class is the train's service class. The sim only uses it to look up a
	// base priority in its priority config.
	Class string
	// Priority is the base priority; trains with higher numbers are served
	// first. Set from Class when the sim's config knows it.
	Priority int

	// Stock is the train's own makeup, overriding its class's (see
	// RollingStock.ConsistOf); nil if it has none.
	Stock *Stock
	// Length, Accel and Brake are worked out from the class's stock and
	// Stock when the sim starts. 0 means no length, and instant acceleration
	// or braking.
	Length units.Meters
	Accel  units.MetersPerMin2
	Brake  units.MetersPerMin2

	// Forms is the number of the train this one's rake forms at the end of
	// its run, "" for none: it stays on its last platform, changes ends, and
	// leaves as that train (see CheckLinks). The sim links the two when it
	// runs both.
	Forms string

	// EntrySpeed is how fast the train comes into the world, if slower than
	// line speed (its schedule's entry_kmph); 0 for line speed. See
	// EntersAt.
	EntrySpeed units.MetersPerMin
	// slowEntry is a slow_entry disruption's speed, 0 for none (see
	// Disruption).
	slowEntry units.MetersPerMin
	// lateEntry is set once a late_entry disruption has moved the first
	// point's ArrTime, and plannedEntry is what it was
	lateEntry    bool
	plannedEntry float64

	route *interlocking.Route // route the front of the train is on
	ma    *MovementAuthority  // authority on route

	body []BodyStep // the steps it occupies, oldest first (see Body)
	odo  float64    // m its front has run since it entered the world
}

func (t *Train) ID() ids.TrainID {
	return ids.TrainID{Number: t.Number}
}

func (t *Train) GetFullName() string {
	return t.Number + " - " + t.Name
}

func (t *Train) AddSchedule(sp *SchedulePoint) {
	t.schedule = append(t.schedule, sp)
}

// Validate checks the train can be simulated.
func (t *Train) Validate() error {
	var errs []error
	if t.Number == "" {
		errs = append(errs, errors.New("train has no number"))
	}
	if !(t.MaxSpeed > 0) {
		errs = append(errs, fmt.Errorf("train %s: max speed must be positive", t.Number))
	}
	if len(t.schedule) == 0 {
		errs = append(errs, fmt.Errorf("train %s: empty schedule", t.Number))
	} else if t.schedule[0].ArrTime < 0 {
		errs = append(errs, fmt.Errorf("train %s: first schedule point has no entry time, use SetEntryTime", t.Number))
	}
	if t.Forms != "" && t.Forms == t.Number {
		errs = append(errs, fmt.Errorf("train %s: forms itself", t.Number))
	}
	for k, sp := range t.schedule {
		switch {
		case !sp.Reverse:
		case sp.IsPass():
			errs = append(errs, fmt.Errorf("train %s: %s: a pass cannot reverse", t.Number, sp.StnCode))
		case k == 0 || k == len(t.schedule)-1:
			errs = append(errs, fmt.Errorf("train %s: %s: the first and last points cannot reverse", t.Number, sp.StnCode))
		}
	}
	return errors.Join(errs...)
}

func (t *Train) Schedule() []*SchedulePoint {
	return t.schedule
}

// Clone is a fresh copy of the train as planned, ready to run in another
// sim: the same schedule and any disruptions on it, with nothing run yet.
func (t *Train) Clone() *Train {
	c := &Train{Name: t.Name, Number: t.Number, MaxSpeed: t.MaxSpeed, Class: t.Class, Priority: t.Priority,
		Stock: t.Stock, Length: t.Length, Accel: t.Accel, Brake: t.Brake, EntrySpeed: t.EntrySpeed, slowEntry: t.slowEntry,
		lateEntry: t.lateEntry, plannedEntry: t.plannedEntry, Forms: t.Forms}
	for _, sp := range t.schedule {
		cp := *sp
		cp.ActArrTime, cp.ActDeptTime, cp.ActPfNo = -1, -1, ""
		cp.SignalStops, cp.Via, cp.WaitedFor = nil, nil, ids.TrainID{}
		c.schedule = append(c.schedule, &cp)
	}
	return c
}

// EntersAt is how fast the train comes into the world: the lowest of its top
// speed, its EntrySpeed and a slow_entry disruption's, those that are set.
// Its run-time curve then holds it to its first track's limit, and to what it
// can stop from by the end of its first platform.
func (t *Train) EntersAt() units.MetersPerMin {
	v := t.MaxSpeed
	for _, lower := range []units.MetersPerMin{t.EntrySpeed, t.slowEntry} {
		if lower > 0 {
			v = min(v, lower)
		}
	}
	return v
}

// StopIndex is the index of the schedule point the train is at or heading to.
func (t *Train) StopIndex() int {
	return t.curSchedulePoint
}

// CurrentStop is the schedule point the train is at or heading to.
func (t *Train) CurrentStop() (*SchedulePoint, bool) {
	if t.curSchedulePoint < 0 || t.curSchedulePoint >= len(t.schedule) {
		return nil, false
	}
	return t.schedule[t.curSchedulePoint], true
}

// NextStop is the schedule point after the current one.
func (t *Train) NextStop() (*SchedulePoint, bool) {
	i := t.curSchedulePoint + 1
	if i < 0 || i >= len(t.schedule) {
		return nil, false
	}
	return t.schedule[i], true
}

// Delay is how late the train is running at now, negative when early. It is
// the lateness at the last timetabled time the train has met, raised to how
// far it is past the next one if that is already overdue, so a train kept
// waiting gets later as it waits. Untimed arrivals and departures are skipped.
func (t *Train) Delay(now float64) units.Minutes {
	late := 0.0
	for _, sp := range t.schedule {
		for _, ev := range [...][2]float64{{sp.ArrTime, sp.ActArrTime}, {sp.DeptTime, sp.ActDeptTime}} {
			planned, actual := ev[0], ev[1]
			switch {
			case actual >= 0:
				if planned >= 0 {
					late = actual - planned
				}
			case planned >= 0:
				// the next timetabled time not met yet
				if now > planned {
					late = max(late, now-planned)
				}
				return units.Min(late)
			}
		}
	}
	return units.Min(late)
}

// AdvanceStop makes the next schedule point the current one.
func (t *Train) AdvanceStop() {
	t.curSchedulePoint++
}

// Route is the route the front of the train is on, nil before it enters the
// world.
func (t *Train) Route() *interlocking.Route {
	return t.route
}

// Authority is the movement authority the train is running under, if any.
func (t *Train) Authority() *MovementAuthority {
	return t.ma
}

// Authorize hands the train a new movement authority; its route becomes the
// train's route.
func (t *Train) Authorize(ma *MovementAuthority) error {
	if ma.Train() != t.ID() {
		return fmt.Errorf("authority for %s given to %s", ma.Train(), t.Number)
	}
	t.ma = ma
	t.route = ma.Route()
	return nil
}

// Resume puts the train back where it was partway through a run, for
// starting from a saved state: heading to or at schedule point stop, on route
// under authority ma (either may be nil), occupying body with its front at
// odo on its odometer.
func (t *Train) Resume(stop int, route *interlocking.Route, ma *MovementAuthority, body []BodyStep, odo float64) {
	t.curSchedulePoint = stop
	t.route, t.ma = route, ma
	t.body, t.odo = body, odo
}

// ClearMovement drops the train's route and authority, e.g. when it leaves the
// world.
func (t *Train) ClearMovement() {
	t.route = nil
	t.ma = nil
	t.clearBody()
}

// CurrentTrack is the track the front of the train is on, nil if none.
func (t *Train) CurrentTrack() *infra.TrackSegment {
	if e := t.CurrentEdge(); e != nil {
		return e.Track
	}
	return nil
}

// CurrentEdge is the edge the front of the train is on, nil if none. That is
// the head of its route, or, once it has reversed and set off on a route it
// has not entered yet, the head of its body.
func (t *Train) CurrentEdge() *infra.GraphEdge {
	step, ok := t.HeadStep()
	if !ok {
		return nil
	}
	return step.Edge
}

// HeadStep is the step the front of the train is on, run the way it is
// running: the head of its route, or, while its route is not entered yet
// (once it has reversed, see Turn), the head of its body.
func (t *Train) HeadStep() (infra.Step, bool) {
	if t.route == nil {
		return infra.Step{}, false
	}
	if step, ok := t.route.Head(); ok {
		return step, true
	}
	if len(t.body) == 0 {
		return infra.Step{}, false
	}
	return t.body[len(t.body)-1].Step, true
}

func (t *Train) String() string {
	if t == nil {
		return "<nil>"
	}
	return t.GetFullName()
}
