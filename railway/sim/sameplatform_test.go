package sim_test

import (
	"testing"
	"trainapp/railway/ops"
	"trainapp/worlds"
)

// U is booked on CGL's PF4, a main line, for longer than one may be stood on,
// so it goes to a loop. PF5 is the other side of PF4's platform; PF1 is not,
// but its way in and out conflicts with fewer tracks.
func TestACallMovesAcrossTheSamePlatform(t *testing.T) {
	up := func(cgl stop) []stop {
		return []stop{{"VM", "4", 2, false}, {"MYP", "", 0, true}, {"VVN", "", 0, true}, {"PEI", "", 0, true}, {"MTL", "", 0, true},
			{"TMV", "", 0, true}, {"OLA", "", 0, true}, {"MLMR", "", 0, true}, {"MMK", "", 0, true}, {"KGZ", "", 0, true},
			cgl, {"SKL", "", 0, true}, {"GI", "", 0, true}, {"VDR", "", 0, true}, {"TBM", "5", 2, false}}
	}
	for _, c := range []struct {
		name   string
		prefer bool
		dwell  float64
		taken  bool // another train stands on PF5 throughout
		want   string
	}{
		{"off", false, 12, false, "1"},
		{"on", true, 12, false, "5"},
		{"on, the other side taken", true, 12, true, "1"},
		{"on, a stay the main line takes", true, 2, false, "4"},
	} {
		t.Run(c.name, func(t *testing.T) {
			world := worlds.BuildMsVmDoubleLineWorld()
			cfg := precedenceConfig()
			cfg.Precedence.PreferSamePlatform = c.prefer
			trains := []*ops.Train{testTrain("U", 50, 110, 1, up(stop{"CGL", "4", c.dwell, false})...)}
			if c.taken {
				trains = append(trains, testTrain("S", 50, 110, 1, stop{"CGL", "5", 240, false}, stop{"SKL", "", 0, true}, stop{"GI", "", 0, true}, stop{"VDR", "", 0, true}, stop{"TBM", "5", 2, false}))
			}
			_, log := runWith(t, world, cfg, nil, trains...)
			cgl, _ := world.GetStation("CGL")
			want := cgl.FindStnPlatform(c.want).String()
			if len(log.find("TRAIN_ARRIVE", map[string]string{"train": "U", "track": want})) == 0 {
				t.Errorf("U did not call at PF%s; platform changes: %v", c.want, log.find("PLATFORM_CHANGE", map[string]string{"train": "U"}))
			}
		})
	}
}
