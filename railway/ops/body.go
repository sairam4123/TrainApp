package ops

import (
	"slices"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/units"
)

// Pointer is a place on the track: a step and how far along it, from the end
// the train entered by.
type Pointer struct {
	Step   infra.Step
	Offset units.Meters
}

// BodyStep is a step the train occupies, with the route it is on and the
// odometer reading where it starts.
type BodyStep struct {
	Step  infra.Step
	Route *interlocking.Route
	Start float64 // m, on the train's odometer
}

// End is the odometer reading at the step's end.
func (b BodyStep) End() float64 {
	return b.Start + float64(b.Step.Edge.Track.Length)
}

// Body is the steps the train occupies, oldest (under its rear) first; the
// last is its head. The train's odometer is how far its front has run since it
// entered the world. Only the sim's controller changes them, as the train
// moves; see docs/trainapp/length_dynamics/phase2.md.
func (t *Train) Body() []BodyStep {
	return t.body
}

// Odometer is how far the front has run since the train entered the world, as
// of the train's last event.
func (t *Train) Odometer() float64 {
	return t.odo
}

// EnterStep puts the front at the start of step, the next on route.
func (t *Train) EnterStep(route *interlocking.Route, step infra.Step) {
	t.body = append(t.body, BodyStep{Step: step, Route: route, Start: t.odo})
}

// MoveFront sets the odometer: the front has run to odo.
func (t *Train) MoveFront(odo float64) {
	t.odo = odo
}

// DropRear removes the oldest step from the body, once the rear has left it.
func (t *Train) DropRear() BodyStep {
	b := t.body[0]
	t.body[0] = BodyStep{}
	t.body = t.body[1:]
	return b
}

// ClearPoint is the odometer reading at which the rear leaves body step b: its
// end plus the train's length.
func (t *Train) ClearPoint(b BodyStep) float64 {
	return b.End() + float64(t.Length)
}

// Head is where the front of the train is, as of its last event. It reports
// false when the train occupies nothing.
func (t *Train) Head() (Pointer, bool) {
	if len(t.body) == 0 {
		return Pointer{}, false
	}
	h := t.body[len(t.body)-1]
	return Pointer{Step: h.Step, Offset: units.Meters(t.odo - h.Start)}, true
}

// Rear is where the back of the train is, Length metres behind its front, as
// of its last event. It reports false when the train occupies nothing, or
// while its rear is still outside the world, entering.
func (t *Train) Rear() (Pointer, bool) {
	if len(t.body) == 0 {
		return Pointer{}, false
	}
	r := t.odo - float64(t.Length)
	if r < t.body[0].Start {
		return Pointer{}, false
	}
	for _, b := range t.body {
		if r <= b.End() {
			return Pointer{Step: b.Step, Offset: units.Meters(r - b.Start)}, true
		}
	}
	return t.Head()
}

// Reverse changes the train's ends where it stands: its rear becomes its
// front, and it faces back the way it came (FacingToward). The body keeps the
// tracks from the rear's on, with their routes, each run the other way and
// newest first now; the odometer reading stays as it is, so ClearPoint still
// works. Route and authority are left for the caller. It reports false,
// changing nothing, if the train occupies nothing or its rear is still
// outside the world.
func (t *Train) Reverse() bool {
	rear, ok := t.Rear()
	if !ok {
		return false
	}
	k := slices.IndexFunc(t.body, func(b BodyStep) bool { return b.Step == rear.Step })
	// the new front is as far along the rear's step, run the other way, as
	// the old rear was short of its end
	start := t.odo - float64(rear.Step.Edge.Track.Length-rear.Offset)
	out := make([]BodyStep, len(t.body)-k)
	for i := k; i < len(t.body); i++ {
		b := t.body[i]
		if i > k {
			start -= float64(b.Step.Edge.Track.Length)
		}
		s := b.Step
		out[len(t.body)-1-i] = BodyStep{Step: infra.Step{Edge: s.Edge, From: s.To, To: s.From}, Route: b.Route, Start: start}
	}
	t.body = out
	t.FacingToward = out[len(out)-1].Step.To
	return true
}

// Turn reverses a train standing wholly on one track (Reverse) and puts it on
// route, which holds that track run the other way (Interlocking.Turn). It has
// no authority until it is next granted one. It reports false, changing
// nothing, if the train is on more than one track or its rear is still
// outside the world.
func (t *Train) Turn(route *interlocking.Route) bool {
	if len(t.body) != 1 || !t.Reverse() {
		return false
	}
	t.body[0].Route = route
	t.route = route
	t.ma = nil
	return true
}

// FormOn puts a train not yet in the world on route, standing on all of it,
// run the way the train is to leave. On one track (its rake was standing
// there, see Interlocking.Turn, or it starts there) its rear is at the
// track's start and its front its length along. On several, for a train
// longer than the last of them, its front is at the last one's end. It has no
// authority until it is first granted one.
func (t *Train) FormOn(route *interlocking.Route) {
	t.body = nil
	end := 0.0
	for i := range route.End() {
		b := BodyStep{Step: route.Step(i), Route: route, Start: end}
		t.body = append(t.body, b)
		end = b.End()
		t.FacingToward = b.Step.To
	}
	t.odo = float64(t.Length)
	if len(t.body) > 1 {
		t.odo = end
	}
	t.route = route
	t.ma = nil
}

// clearBody forgets where the train is, e.g. when it leaves the world.
func (t *Train) clearBody() {
	t.body = nil
	t.odo = 0
}
