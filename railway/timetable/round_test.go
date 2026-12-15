package timetable_test

import (
	"os"
	"strings"
	"testing"
	"trainapp/railway/timetable"
)

func TestRound(t *testing.T) {
	raw := timetable.Timetable{Trains: []timetable.Train{{
		Number: "1",
		Points: []timetable.Point{
			{Stn: "A", Kind: timetable.KindStop, Arr: 10.25, Dep: 21.2, MinDwell: 10},
			{Stn: "B", Kind: timetable.KindPass, Arr: 30.1, Dep: 30.103},
			{Stn: "C", Kind: timetable.KindHalt, Arr: 40.002, Dep: 43.7},
			{Stn: "D", Kind: timetable.KindStop, Arr: 50.0000000001, Dep: 50.6, MinDwell: 2},
			{Stn: "E", Kind: timetable.KindStop, Arr: -1, Dep: -1, MinDwell: 2},
		},
	}}}
	cases := []struct {
		name     string
		cfg      timetable.Config
		arr, dep []float64
	}{
		{"whole minutes", timetable.Config{RoundingMin: 1}, []float64{10.25, 31, 41, 51, -1}, []float64{22, 31, 44, 53, -1}},
		{"half minutes", timetable.Config{RoundingMin: 0.5}, []float64{10.25, 30.5, 40.5, 50.5, -1}, []float64{21.5, 30.5, 44, 52.5, -1}},
		// running times 8.9, 9.899, 6.3 grow by 10%
		{"recovery", timetable.Config{RoundingMin: 1, RecoveryPct: 10}, []float64{10.25, 32, 43, 51, -1}, []float64{22, 32, 44, 53, -1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := timetable.Round(raw, c.cfg)
			if got.RoundingMin != c.cfg.RoundingMin {
				t.Errorf("RoundingMin = %v", got.RoundingMin)
			}
			for i, p := range got.Trains[0].Points {
				if p.Arr != c.arr[i] || p.Dep != c.dep[i] {
					t.Errorf("%s: arr %v dep %v, want %v %v", p.Stn, p.Arr, p.Dep, c.arr[i], c.dep[i])
				}
				r := raw.Trains[0].Points[i]
				if p.Reached() && (p.Arr < r.Arr || p.Dep < r.Dep) {
					t.Errorf("%s moved earlier: %v-%v from %v-%v", p.Stn, p.Arr, p.Dep, r.Arr, r.Dep)
				}
				if p.Reached() && p.Kind == timetable.KindStop && p.Dep-p.Arr < p.MinDwell {
					t.Errorf("%s: dwell %v under %v", p.Stn, p.Dep-p.Arr, p.MinDwell)
				}
			}
			if raw.Trains[0].Points[1].Arr != 30.1 {
				t.Error("Round changed its input")
			}
		})
	}
}

func TestLoadConfig(t *testing.T) {
	cfg, err := timetable.LoadConfig(nil)
	if err != nil || cfg != timetable.DefaultConfig() {
		t.Errorf("no section: %+v, %v", cfg, err)
	}
	cfg, err = timetable.LoadConfig([]byte(`{"rounding_min": 0.5}`))
	if err != nil || cfg.RoundingMin != 0.5 || cfg.HaltMin != timetable.DefaultConfig().HaltMin {
		t.Errorf("partial section: %+v, %v", cfg, err)
	}
	for _, bad := range []string{`{"rounding_min": 0}`, `{"halt_min": -1}`, `{"nope": 1}`, `{"check_precedence": "maybe"}`} {
		if _, err := timetable.LoadConfig([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// lineWaitTimetable has a train stop at A, pass B and stop at C, held on the
// line on track "bc" on the way to C for 3 minutes. The way to C is "b1",
// "bc", then "c1" into C.
func lineWaitTimetable(cKind string) timetable.Timetable {
	return timetable.Timetable{Trains: []timetable.Train{{
		Number: "1",
		Points: []timetable.Point{
			{Stn: "A", Kind: timetable.KindStop, Pf: "1", Arr: 0, Dep: 10, MinDwell: 2},
			{Stn: "B", Kind: timetable.KindPass, Pf: "1", Arr: 20, Dep: 20, Via: via("ab", 10, 20)},
			{Stn: "C", Kind: cKind, Pf: "1", Arr: 32, Dep: 32,
				Via:       []timetable.Via{{Track: "b1", In: 20, Out: 21}, {Track: "bc", In: 20.5, Out: 31}, {Track: "c1", In: 30, Out: 32}},
				LineWaits: []timetable.LineWait{{Track: "bc", Name: "slBc0", For: "2", Since: 25, Until: 29, Min: 3}}},
			{Stn: "D", Kind: timetable.KindStop, Pf: "1", Arr: 40, Dep: 45, MinDwell: 5, Via: via("cd", 32, 40)},
		},
	}}}
}

func TestRoundMovesALineWaitBack(t *testing.T) {
	cfg := timetable.Config{RoundingMin: 1}
	raw := lineWaitTimetable(timetable.KindStop)
	raw.Trains[0].Points[2].Dep = 34
	raw.Trains[0].Points[2].MinDwell = 2
	ps := timetable.Round(raw, cfg).Trains[0].Points
	a, b, c := ps[0], ps[1], ps[2]
	if a.Dep != 13 || b.Arr != 23 || c.Arr != 32 {
		t.Errorf("dep A %v, pass B %v, arr C %v; want 13, 23, 32", a.Dep, b.Arr, c.Arr)
	}
	if c.Run != 9 || a.Dwell != 13 {
		t.Errorf("run to C %v, dwell at A %v; want 9 (12 less the wait), 13", c.Run, a.Dwell)
	}
	if v := b.Via[0]; v.In != 13 || v.Out != 23 {
		t.Errorf("way to B %+v, want moved on by 3", v)
	}
	want := []timetable.Via{{Track: "b1", In: 23, Out: 24}, {Track: "bc", In: 23.5, Out: 31}, {Track: "c1", In: 30, Out: 32}}
	for n, v := range c.Via {
		if v.Track != want[n].Track || v.In != want[n].In || v.Out != want[n].Out {
			t.Errorf("way to C %d: %+v, want %+v", n, v, want[n])
		}
	}
	if len(c.LineWaits) != 0 || len(a.WaitsAhead) != 1 || a.WaitsAhead[0].To != "C" || a.WaitsAhead[0].Min != 3 {
		t.Errorf("C waits %+v, A waits ahead %+v; want the wait moved to A, to C", c.LineWaits, a.WaitsAhead)
	}
	if raw.Trains[0].Points[0].Dep != 10 || len(raw.Trains[0].Points[2].LineWaits) != 1 || raw.Trains[0].Points[1].Via[0].In != 10 {
		t.Error("Round changed its input")
	}

}

func TestRoundKeepsAPassWithALineWait(t *testing.T) {
	cfg := timetable.Config{RoundingMin: 1}
	ps := timetable.Round(lineWaitTimetable(timetable.KindPass), cfg).Trains[0].Points
	for n, kind := range []string{timetable.KindStop, timetable.KindPass, timetable.KindPass, timetable.KindStop} {
		if ps[n].Kind != kind || ps[n].Halt != nil {
			t.Errorf("%s is a %s (halt %+v), want a %s", ps[n].Stn, ps[n].Kind, ps[n].Halt, kind)
		}
	}
	if ps[0].Dep != 13 || ps[2].Arr != 32 || ps[3].Arr != 40 {
		t.Errorf("dep A %v, pass C %v, arr D %v; want 13, 32, 40", ps[0].Dep, ps[2].Arr, ps[3].Arr)
	}
}

func TestATimetableWithoutLineWaitsRoundsAsBefore(t *testing.T) {
	// a timetable saved before line waits, as TestRoundKeepsMeetings has it
	old := `{"rounding_min": 0, "trains": [
	  {"number": "H", "name": "", "max_speed_kmph": 0, "points": [
	    {"stn": "X", "kind": "stop", "pf": "1", "arr": 0, "dep": 10.05, "dwell": 10.05, "min_dwell": 10},
	    {"stn": "Y", "kind": "pass", "pf": "2", "arr": 20.1, "dep": 20.1, "dwell": 0, "via": [{"track": "xy", "in": 10.1, "out": 20}]},
	    {"stn": "Z", "kind": "stop", "pf": "1", "arr": 30.2, "dep": 32, "dwell": 1.8, "min_dwell": 1, "via": [{"track": "yz", "in": 20.1, "out": 30.1}]}]},
	  {"number": "L", "name": "", "max_speed_kmph": 0, "points": [
	    {"stn": "Z", "kind": "stop", "pf": "2", "arr": 0, "dep": 5, "dwell": 5, "min_dwell": 5},
	    {"stn": "Y", "kind": "halt", "pf": "1", "arr": 15, "dep": 20.3, "dwell": 5.3, "halt": {"reason": "cross", "for": "H", "min": 5}, "via": [{"track": "yz", "in": 5.1, "out": 14.9}]},
	    {"stn": "X", "kind": "stop", "pf": "2", "arr": 30.4, "dep": 31, "dwell": 0.6, "min_dwell": 0.5, "via": [{"track": "xy", "in": 20.4, "out": 30.3}]}]}]}`
	path := t.TempDir() + "/old.json"
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	tt, err := timetable.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := timetable.Config{RoundingMin: 1}
	got, want := timetable.Round(tt, cfg), timetable.Round(meetingTimetable(), cfg)
	for i := range want.Trains {
		for k, p := range want.Trains[i].Points {
			g := got.Trains[i].Points[k]
			if g.Arr != p.Arr || g.Dep != p.Dep || g.Kind != p.Kind || len(g.WaitsAhead) != 0 {
				t.Errorf("%s %s: %v-%v %s, want %v-%v %s", want.Trains[i].Number, p.Stn, g.Arr, g.Dep, g.Kind, p.Arr, p.Dep, p.Kind)
			}
		}
	}
	var sb strings.Builder
	if err := timetable.WriteJSON(&sb, got); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb.String(), "line_wa") || strings.Contains(sb.String(), "waits_ahead") {
		t.Error("a timetable without line waits writes them")
	}
}
