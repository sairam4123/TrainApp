package kpi

import (
	"log/slog"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
)

// Collector watches a run for when each track was reserved for each train,
// when the train's front entered it and reached its far end, and when the
// track was released: the track occupations utilization and capacity are
// worked out from. It is a sim.Observer; attach it before Run.
//
// The times are those of the ROUTE_GRANTED, TRACK_ENTER, travel end and
// TRACK_RELEASED events. A track is released once the train's rear has
// cleared it.
type Collector struct {
	occs     []occupation
	open     map[occKey]int     // occupations not left yet, as indexes into occs
	last     map[string]int     // each train's latest occupation
	reserved map[occKey]float64 // tracks reserved and not entered yet: when
	from     *sim.State         // what the run it watches started from, if a state
	// past are the tracks its trains had run over by then, in order: for
	// the line's order only, so it is the same as the whole run's
	past []occupation
}

type occKey struct {
	train string
	track ids.TrackID
}

// occupation is one train on one track: reserved for it from reserved,
// running from enter to travelEnd, standing from then until leave.
// travelEnd and leave are -1 until known; reserved is enter if the track
// was not reserved before the train entered it.
type occupation struct {
	train                             string
	track                             *infra.TrackSegment
	reserved, enter, travelEnd, leave float64
	// before is how long the train had been on the track before enter, for
	// one it was on when the run was started from a state
	before float64
}

func NewCollector() *Collector {
	return &Collector{open: map[occKey]int{}, last: map[string]int{}, reserved: map[occKey]float64{}}
}

// Watch is a collector for the run s, already initialised. If s starts from a
// state, the tracks its trains hold then are occupied, or reserved, from then
// on: Compute needs a collector made here for such a run.
func Watch(s *sim.Sim) *Collector {
	c := NewCollector()
	c.from = s.Start
	if s.Start == nil {
		return c
	}
	at := s.CurTime()
	tracks := map[string]*infra.TrackSegment{}
	for _, trk := range s.World().TrackGraph.ListTracks() {
		tracks[trk.Id.String()] = trk
	}
	since := map[string]float64{} // when each train's front entered its track
	for _, st := range s.Start.Trains {
		since[st.Number] = st.Since
		if st.Since == 0 {
			since[st.Number] = st.ArrivedAt // formed there
		}
	}
	for _, st := range s.Status() {
		t := st.Train
		c.addPast(s.World(), t, tracks)
		for i, b := range t.Body() {
			trk := b.Step.Edge.Track
			k := occKey{t.Number, trk.Id}
			if _, on := c.open[k]; on {
				continue
			}
			o := occupation{train: t.Number, track: trk, reserved: at, enter: at, travelEnd: at, leave: -1, before: at - enteredAt(s.World(), t, trk, at)}
			if i == len(t.Body())-1 {
				o.before = at - since[t.Number]
				c.last[t.Number] = len(c.occs)
				if st.Phase == "running" && st.EdgeExit > at {
					o.travelEnd = -1
				}
			}
			c.open[k] = len(c.occs)
			c.occs = append(c.occs, o)
		}
	}
	number := map[string]bool{}
	for _, st := range s.Status() {
		number[st.Train.Number] = true
	}
	for _, trk := range s.World().TrackGraph.ListTracks() {
		reserved, _ := s.Interlocking().TrackHolder(trk)
		k := occKey{reserved.Number, trk.Id}
		if _, on := c.open[k]; !on && number[reserved.Number] {
			c.reserved[k] = at
		}
	}
	return c
}

// addPast lists the tracks the train has run over so far.
func (c *Collector) addPast(w *infra.World, t *ops.Train, tracks map[string]*infra.TrackSegment) {
	add := func(trk *infra.TrackSegment) {
		if trk != nil {
			c.past = append(c.past, occupation{train: t.Number, track: trk})
		}
	}
	for _, sp := range t.Schedule() {
		for _, v := range sp.Via {
			add(tracks[v.Track])
		}
		if stn, ok := w.GetStation(sp.StnCode); ok && sp.Arrived() && sp.ActPfNo != "" {
			add(stn.FindStnPlatform(sp.ActPfNo))
		}
	}
}

// enteredAt is when the train entered a track its rear is still on, by what
// its points recorded: of a platform, when it arrived there. now if they do
// not say.
func enteredAt(w *infra.World, t *ops.Train, trk *infra.TrackSegment, now float64) float64 {
	sched := t.Schedule()
	for k := len(sched) - 1; k >= 0; k-- {
		sp := sched[k]
		if stn, ok := w.GetStation(sp.StnCode); ok && sp.Arrived() && stn.FindStnPlatform(sp.ActPfNo) == trk {
			return sp.ActArrTime
		}
		for i := len(sp.Via) - 1; i >= 0; i-- {
			if v := sp.Via[i]; v.Track == trk.Id.String() {
				return v.In
			}
		}
	}
	return now
}

func (c *Collector) Logged(slog.Level, string, []slog.Attr) {}

func (c *Collector) AfterEvent(ev des.Event[ops.RailwayEvent]) {
	switch ev.Type {
	case ops.RouteGranted:
		r, ok := ev.Data.(*interlocking.Route)
		if !ok {
			return
		}
		for i := range r.End() {
			k := occKey{ev.TrainID, r.Step(i).Edge.Track.Id}
			if _, on := c.open[k]; on {
				continue // the track it stands on
			}
			if _, ok := c.reserved[k]; !ok {
				c.reserved[k] = ev.Time
			}
		}
	case ops.TrackEntered:
		t, ok := ev.Data.(*ops.Train)
		if !ok {
			return
		}
		trk := t.CurrentTrack()
		if trk == nil {
			return
		}
		k := occKey{t.Number, trk.Id}
		if _, ok := c.open[k]; ok {
			return
		}
		reserved, ok := c.reserved[k]
		if !ok {
			reserved = ev.Time
		}
		delete(c.reserved, k)
		c.open[k] = len(c.occs)
		c.last[t.Number] = len(c.occs)
		c.occs = append(c.occs, occupation{train: t.Number, track: trk, reserved: reserved, enter: ev.Time, travelEnd: -1, leave: -1})
	case ops.TrackTravelEnd:
		if i, ok := c.last[ev.TrainID]; ok && c.occs[i].travelEnd < 0 && c.occs[i].leave < 0 {
			c.occs[i].travelEnd = ev.Time
		}
	case ops.TrainForms:
		// its rake forms another train where it stands: its occupations end
		for k, i := range c.open {
			if k.train == ev.TrainID {
				c.occs[i].leave = ev.Time
				delete(c.open, k)
			}
		}
		for k := range c.reserved {
			if k.train == ev.TrainID {
				delete(c.reserved, k)
			}
		}
	case ops.TrainFormed:
		// formed standing on the track
		t, ok := ev.Data.(*ops.Train)
		if !ok || t.CurrentTrack() == nil {
			return
		}
		trk := t.CurrentTrack()
		c.open[occKey{t.Number, trk.Id}] = len(c.occs)
		c.last[t.Number] = len(c.occs)
		c.occs = append(c.occs, occupation{train: t.Number, track: trk, reserved: ev.Time, enter: ev.Time, travelEnd: ev.Time, leave: -1})
	case ops.TrainStarted:
		// it starts standing on every track of its body at once
		t, ok := ev.Data.(*ops.Train)
		if !ok {
			return
		}
		for _, b := range t.Body() {
			trk := b.Step.Edge.Track
			k := occKey{t.Number, trk.Id}
			reserved, ok := c.reserved[k]
			if !ok {
				reserved = ev.Time
			}
			delete(c.reserved, k)
			c.open[k] = len(c.occs)
			c.last[t.Number] = len(c.occs)
			c.occs = append(c.occs, occupation{train: t.Number, track: trk, reserved: reserved, enter: ev.Time, travelEnd: ev.Time, leave: -1})
		}
	case ops.TrackReleased:
		trk, ok := ev.Data.(*infra.TrackSegment)
		if !ok {
			return
		}
		// a track only reserved, never entered, is released too: no occupation
		k := occKey{ev.TrainID, trk.Id}
		delete(c.reserved, k)
		if i, ok := c.open[k]; ok {
			c.occs[i].leave = ev.Time
			delete(c.open, k)
		}
	}
}

// arrivedAt is when the train's front first reached the far end of a track:
// at its entry platform, when its first dwell began. -1 if never.
func (c *Collector) arrivedAt(train string) float64 {
	for _, o := range c.occs {
		if o.train == train {
			return o.travelEnd
		}
	}
	return -1
}

// span is when the train's front ran and stood on o, with the open ends
// closed at end.
func (o occupation) span(end float64) (enter, travelEnd, leave float64) {
	leave = o.leave
	if leave < 0 {
		leave = end
	}
	travelEnd = o.travelEnd
	if travelEnd < 0 || travelEnd > leave {
		travelEnd = leave
	}
	return o.enter, travelEnd, leave
}
