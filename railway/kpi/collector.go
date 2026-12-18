package kpi

import (
	"log/slog"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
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
}

func NewCollector() *Collector {
	return &Collector{open: map[occKey]int{}, last: map[string]int{}, reserved: map[occKey]float64{}}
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
