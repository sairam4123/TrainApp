package vizproto

import "testing"

// A recording that starts partway: A stands at the second station, B is past
// it, C has finished, and D is still to come.
func TestCallsFromPartway(t *testing.T) {
	at := func(t float64, m Message) Message { m.Head().T = t; return m }
	sched := []SchedulePoint{{Stn: "P"}, {Stn: "Q"}, {Stn: "R"}}
	w := &World{
		Tracks:   []Track{{ID: "p", Name: "pPf"}, {ID: "q", Name: "qPf"}, {ID: "r", Name: "rPf"}, {ID: "l", Name: "line"}},
		Stations: []Station{{Code: "P", Platforms: []Platform{{No: "1", Track: "p"}}}, {Code: "Q", Platforms: []Platform{{No: "2", Track: "q"}}}, {Code: "R", Platforms: []Platform{{No: "3", Track: "r"}}}},
		Trains:   []Train{{Number: "A", Schedule: sched}, {Number: "B", Schedule: sched}, {Number: "C", Schedule: sched}, {Number: "D", Schedule: sched}},
	}
	arrive := func(train, track string) Message {
		return &EventMsg{Event: "TRAIN_ARRIVE", Train: train, Fields: []Field{{"track", track}}}
	}
	msgs := []Message{
		at(50, &TrainMsg{Train: "A", Phase: "dwelling", Track: "q"}),
		at(50, &TrainMsg{Train: "B", Phase: "running", Track: "l"}),
		at(50, &TrainMsg{Train: "C", Phase: "exited"}),
		at(50, &TrainMsg{Train: "D", Phase: "outside"}),
		at(55, &EventMsg{Event: "TRAIN_DEPART", Train: "A"}),
		at(60, arrive("B", "rPf")),
		at(70, arrive("D", "pPf")),
	}
	for train, want := range map[string][]Call{
		"A": {{-1, -1, "", true}, {-1, 55, "2", false}, {-1, -1, "", false}},
		"B": {{-1, -1, "", true}, {-1, -1, "", true}, {60, -1, "3", false}},
		"C": {{-1, -1, "", true}, {-1, -1, "", true}, {-1, -1, "", true}},
		"D": {{70, -1, "1", false}, {-1, -1, "", false}, {-1, -1, "", false}},
	} {
		got := Calls(w, msgs, train)
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s, point %d: %+v, want %+v", train, i, got[i], want[i])
			}
		}
	}
}
