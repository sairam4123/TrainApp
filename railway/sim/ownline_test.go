package sim_test

import (
	"slices"
	"strings"
	"testing"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
)

// Between Tambaram and Chengalpattu the MS - VM line has a third line,
// signalled both ways, beside the Down and Up ones.

// thirdLineLegs is the stretches between stations the train ran on the third
// line, in order.
func thirdLineLegs(log *eventLog, train string) []string {
	var out []string
	for _, e := range log.find("TRACK_ENTER", map[string]string{"train": train}) {
		if leg, _, ok := strings.Cut(e.attrs["track"], "L3"); ok && !slices.Contains(out, leg) {
			out = append(out, leg)
		}
	}
	return out
}

func downStops(vdr stop) []stop {
	return []stop{{"TBM", "7", 2, false}, vdr, {"GI", "", 0, true}, {"SKL", "", 0, true}, {"CGL", "6", 2, false}}
}

func upStops() []stop {
	return []stop{{"CGL", "4", 2, false}, {"SKL", "", 0, true}, {"GI", "", 0, true}, {"VDR", "", 0, true}, {"TBM", "5", 2, false}}
}

func TestATrainKeepsToItsOwnLine(t *testing.T) {
	for name, cfg := range map[string]*sim.PriorityConfig{"precedence": precedenceConfig(), "no precedence": nil} {
		t.Run(name, func(t *testing.T) {
			_, log := runWith(t, worlds.BuildMsVmDoubleLineWorld(), cfg, nil,
				testTrain("D", 50, 110, 1, downStops(stop{"VDR", "", 0, true})...),
				testTrain("U", 50, 110, 1, upStops()...))
			for _, tr := range []string{"D", "U"} {
				if len(log.find("TRACK_ENTER", map[string]string{"train": tr})) == 0 {
					t.Fatalf("%s never ran", tr)
				}
				if legs := thirdLineLegs(log, tr); len(legs) > 0 {
					t.Errorf("%s ran on the third line over %v, with its own line free", tr, legs)
				}
			}
		})
	}
}

// A stands on the Down main at VDR, which has no loop, for half an hour: B,
// behind it, gets by on the third line.
func TestTheBothWaysLineIsRelief(t *testing.T) {
	_, log := runWith(t, worlds.BuildMsVmDoubleLineWorld(), precedenceConfig(), nil,
		testTrain("A", 50, 110, 1, downStops(stop{"VDR", "3", 30, false})...),
		testTrain("B", 50, 110, 10, downStops(stop{"VDR", "", 0, true})...))
	if legs := thirdLineLegs(log, "A"); len(legs) > 0 {
		t.Errorf("A ran on the third line over %v, with its own line free", legs)
	}
	if legs := thirdLineLegs(log, "B"); len(legs) == 0 {
		t.Error("B did not use the third line to get by A")
	}
}

// Keeping to its own line changes something only where a train has both kinds
// of line to choose from. The all-single and all-double worlds have one kind.
func TestOnlyMsVmHasBothKindsOfLine(t *testing.T) {
	for name, c := range map[string]struct {
		world *infra.World
		want  bool
	}{
		"tpjkkdi":    {worlds.BuildTpjKkdiWorld(), false},
		"tpjkkdi-sl": {worlds.BuildTpjKkdiSingleLineWorld(), false},
		"tpjkkdi-dl": {worlds.BuildTpjKkdiDoubleLineWorld(), false},
		"junction":   {worlds.BuildJunctionWorld(2), false},
		"single":     {singleLine(), false},
		"msvm-dl":    {worlds.BuildMsVmDoubleLineWorld(), true},
	} {
		kinds := map[bool]string{}
		for _, trk := range c.world.TrackGraph.ListTracks() {
			inStation := slices.ContainsFunc(c.world.ListStations(), func(stn *infra.Station) bool { return stn.InArea(trk.Id) })
			if !inStation && len(c.world.SignalsOn(trk)) > 0 {
				kinds[c.world.SignalledBothWays(trk)] = trk.String()
			}
		}
		if got := len(kinds) == 2; got != c.want {
			t.Errorf("%s: both kinds of line %v, want %v (both ways or not: %v)", name, got, c.want, kinds)
		}
	}
}

// Tambaram's PF4 leads only onto the third line: a Down train that starts
// there with no platform booked takes a track that leads onto the Down line.
func TestATrainStartsWhereItCanTakeItsOwnLine(t *testing.T) {
	stops := downStops(stop{"VDR", "", 0, true})
	stops[0].pf = ""
	_, log := runWith(t, worlds.BuildMsVmDoubleLineWorld(), precedenceConfig(), nil, testTrain("D", 50, 110, 1, stops...))
	if legs := thirdLineLegs(log, "D"); len(legs) > 0 {
		t.Errorf("D ran on the third line over %v, with its own line free", legs)
	}
}

// Nothing is in X's way, so it runs through every station on the Down main,
// past the platform, and not through the loop with no platform beside it.
func TestAPassingTrainKeepsOffTheLoops(t *testing.T) {
	stops := []stop{{"CGL", "6", 2, false}}
	for _, code := range []ids.StnCode{"KGZ", "MMK", "MLMR", "OLA", "TMV", "MTL", "PEI", "VVN", "MYP"} {
		stops = append(stops, stop{code, "", 0, true})
	}
	stops = append(stops, stop{"VM", "5", 2, false})
	world := worlds.BuildMsVmDoubleLineWorld()
	cfg := precedenceConfig()
	for _, maxStay := range []float64{0, 20} {
		cfg.Precedence.ThroughTrackMaxStayMin = units.Minutes(maxStay)
		_, log := runWith(t, world, cfg, nil, testTrain("X", 50, 110, 1, stops...))
		for code, no := range map[ids.StnCode]string{"KGZ": "2", "MMK": "2", "MLMR": "3", "OLA": "1", "TMV": "1", "MTL": "1", "PEI": "2", "VVN": "1", "MYP": "3"} {
			stn, _ := world.GetStation(code)
			want := stn.FindStnPlatform(no).String()
			if got := log.find("TRAIN_ARRIVE", map[string]string{"train": "X", "track": want}); len(got) == 0 {
				t.Errorf("through_track_max_stay_min %v: X did not run through %s on the Down main, %s", maxStay, code, want)
			}
		}
	}
}
