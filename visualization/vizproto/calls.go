package vizproto

import "fmt"

// Call is when a train reached and left a point of its schedule, and on
// which platform; -1 and "" until it has.
type Call struct {
	Arr, Dep float64
	Pf       string
	// Before is whether the train had left the point before the recording
	// starts, which then does not say when: a run started from a state.
	Before bool
}

// Place is a platform of a station.
type Place struct{ Stn, Pf string }

// Places are the platforms the station tracks are at, by the tracks' ids and
// by their names.
func (w *World) Places() map[string]Place {
	name := map[string]string{}
	for _, t := range w.Tracks {
		name[t.ID] = t.Name
	}
	out := map[string]Place{}
	for _, stn := range w.Stations {
		for _, pf := range stn.Platforms {
			out[pf.Track] = Place{stn.Code, pf.No}
			out[name[pf.Track]] = Place{stn.Code, pf.No}
		}
	}
	return out
}

// Train is the train as the recording describes it, nil if it does not.
func (w *World) Train(number string) *Train {
	for i := range w.Trains {
		if w.Trains[i].Number == number {
			return &w.Trains[i]
		}
	}
	return nil
}

// Calls is how far the train got through its schedule by the last of msgs,
// one entry per schedule point: each point is a TRAIN_ARRIVE, with the
// TRAIN_DEPART (or, at the last, the SCHEDULE_END) after it when it left, or
// a TRAIN_PASS where it ran through, arriving and leaving at once. The
// recording may start partway.
func Calls(w *World, msgs []Message, train string) []Call {
	t := w.Train(train)
	if t == nil {
		return nil
	}
	places := w.Places()
	out := make([]Call, len(t.Schedule))
	for i := range out {
		out[i] = Call{Arr: -1, Dep: -1}
	}
	k, seen := -1, false
	// at moves on to the next point at the station, or if it is not one,
	// just the next
	at := func(stn string) *Call {
		next := k + 1
		for i := next; i < len(out); i++ {
			if t.Schedule[i].Stn == stn {
				next = i
				break
			}
		}
		for i := k + 1; i < next && i < len(out); i++ {
			out[i].Before = true
		}
		if k = next; k >= len(out) {
			return nil
		}
		return &out[k]
	}
	for _, m := range msgs {
		switch m := m.(type) {
		case *TrainMsg:
			if m.Train == train && !seen {
				seen = true
				if m.Phase == "exited" { // it had finished when the recording started
					for i := range out {
						out[i].Before = true
					}
					return out
				}
				if p, ok := places[m.Track]; ok && m.Phase != "running" {
					// it stood there when the recording started
					if c := at(p.Stn); c != nil {
						c.Pf = p.Pf
					}
				}
			}
		case *EventMsg:
			if m.Train != train {
				continue
			}
			field := func(key string) string {
				for _, f := range m.Fields {
					if f.Key == key {
						return fmt.Sprint(f.Value)
					}
				}
				return ""
			}
			switch m.Event {
			case "TRAIN_ARRIVE":
				p := places[field("track")]
				if c := at(p.Stn); c != nil {
					c.Arr, c.Pf = m.T, p.Pf
				}
			case "TRAIN_PASS":
				if c := at(field("station")); c != nil {
					c.Arr, c.Dep, c.Pf = m.T, m.T, field("pf")
				}
			case "TRAIN_DEPART", "SCHEDULE_END":
				if k >= 0 && k < len(out) && out[k].Dep < 0 {
					out[k].Dep = m.T
				}
			}
		}
	}
	return out
}
