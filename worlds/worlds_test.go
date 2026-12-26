package worlds

import (
	"slices"
	"testing"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
)

func TestWorldsBuild(t *testing.T) {
	for name, build := range map[string]func() any{
		"TpjKkdi":           func() any { return BuildTpjKkdiWorld() },
		"TpjKkdiSingleLine": func() any { return BuildTpjKkdiSingleLineWorld() },
		"TpjKkdiDoubleLine": func() any { return BuildTpjKkdiDoubleLineWorld() },
		"MsVmDoubleLine":    func() any { return BuildMsVmDoubleLineWorld() },
		"Test":              func() any { return BuildTestWorld() },
		"SingleLine": func() any {
			return BuildSingleLineWorld(SingleLineOptions{TerminusPlatforms: 3, LoopPlatforms: 2, BlocksPerLine: 3})
		},
		"Junction": func() any { return BuildJunctionWorld(2) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("build panicked: %v", r)
				}
			}()
			build()
		})
	}
}

func TestTpjKkdiSingleLineTracks(t *testing.T) {
	w := BuildTpjKkdiSingleLineWorld()
	want := map[ids.StnCode]map[string]infra.TrackClass{
		"TPJ":  {"1": infra.Loop, "9": infra.Through, "5": infra.Main, "8": infra.Loop},
		"KRMG": {"1": infra.Loop, "3": infra.Through, "2": infra.Loop},
		"KRUR": {"1": infra.Loop, "3": infra.Through, "2": infra.Loop},
		"VEL":  {"1": infra.Loop, "3": infra.Through, "2": infra.Loop},
		"PDKT": {"1": infra.Main, "2": infra.Loop, "3": infra.Loop},
		"NMN":  {"1": infra.Main},
		"TYM":  {"1": infra.Loop, "3": infra.Through, "2": infra.Loop},
		"CTND": {"1": infra.Loop, "2": infra.Main, "3": infra.Loop},
		"KTYR": {"1": infra.Main},
		"KKDI": {"1": infra.Loop, "6": infra.Through, "3": infra.Main, "5": infra.Loop},
	}
	if n := len(w.ListStations()); n != len(want) {
		t.Errorf("%d stations, want %d", n, len(want))
	}
	for code, pfs := range want {
		stn, ok := w.GetStation(code)
		if !ok {
			t.Errorf("no station %s", code)
			continue
		}
		for no, class := range pfs {
			trk := stn.FindStnPlatform(no)
			if trk == nil {
				t.Errorf("%s has no platform %s", code, no)
				continue
			}
			if got := stn.TrackClass(trk.Id); got != class {
				t.Errorf("%s pf%s is %s, want %s", code, no, got, class)
			}
		}
	}
	for _, code := range []ids.StnCode{"TPJ", "KKDI"} {
		if stn, _ := w.GetStation(code); stn.RunsThrough() {
			t.Errorf("%s is the world's edge, but can be run through", code)
		}
	}
}

func TestTpjKkdiDoubleLineTracks(t *testing.T) {
	w := BuildTpjKkdiDoubleLineWorld()
	crossing := map[string]infra.TrackClass{"1": infra.Loop, "3": infra.Through, "4": infra.Through, "2": infra.Loop}
	want := map[ids.StnCode]map[string]infra.TrackClass{
		"TPJ":  {"1": infra.Loop, "9": infra.Through, "4": infra.Main, "5": infra.Main, "8": infra.Loop},
		"KRMG": {"1": infra.Main, "3": infra.Through, "2": infra.Loop},
		"KRUR": crossing,
		"VEL":  crossing,
		"PDKT": {"1": infra.Main, "2": infra.Main, "3": infra.Loop},
		"NMN":  {"1": infra.Main, "2": infra.Main},
		"TYM":  crossing,
		"CTND": {"1": infra.Main, "2": infra.Main, "3": infra.Loop},
		"KTYR": {"1": infra.Main, "2": infra.Main},
		"KKDI": {"1": infra.Loop, "6": infra.Through, "2": infra.Main, "3": infra.Main, "5": infra.Loop},
	}
	if n := len(w.ListStations()); n != len(want) {
		t.Errorf("%d stations, want %d", n, len(want))
	}
	for code, pfs := range want {
		stn, ok := w.GetStation(code)
		if !ok {
			t.Errorf("no station %s", code)
			continue
		}
		for no, class := range pfs {
			trk := stn.FindStnPlatform(no)
			if trk == nil {
				t.Errorf("%s has no platform %s", code, no)
				continue
			}
			if got := stn.TrackClass(trk.Id); got != class {
				t.Errorf("%s pf%s is %s, want %s", code, no, got, class)
			}
		}
	}
	for _, code := range []ids.StnCode{"TPJ", "KKDI"} {
		if stn, _ := w.GetStation(code); stn.RunsThrough() {
			t.Errorf("%s is the world's edge, but can be run through", code)
		}
	}
}

// A train runs from the station before onto a platform of the next on its
// own line, the way the signals let it; it reaches the other line's tracks
// only over a crossover (TPJ, KRMG, PDKT, CTND, KKDI).
func TestTpjKkdiDoubleLineRoutes(t *testing.T) {
	w := BuildTpjKkdiDoubleLineWorld()
	runs := runsIn(t, w)
	for _, c := range []struct {
		from, fromNo string
		east         bool
		to, no       string
		want         bool
	}{
		// the east line, TPJ to KKDI
		{"TPJ", "8", true, "KRMG", "1", true}, // over TPJ's scissors
		{"KRMG", "1", true, "KRUR", "1", true},
		{"KRMG", "1", true, "KRUR", "3", true},
		{"KRMG", "1", true, "KRUR", "2", false}, // no crossover at KRUR
		{"KRUR", "1", true, "VEL", "4", false},
		{"VEL", "3", true, "PDKT", "3", true}, // over PDKT's scissors
		{"PDKT", "1", true, "NMN", "1", true},
		{"PDKT", "1", true, "NMN", "2", false},
		{"TYM", "1", true, "CTND", "1", true},
		{"KTYR", "1", true, "KKDI", "5", true}, // over KKDI's scissors
		// the west line, KKDI to TPJ
		{"KKDI", "1", false, "KTYR", "2", true},
		{"KTYR", "2", false, "CTND", "2", true},
		{"KTYR", "2", false, "CTND", "1", true},
		{"CTND", "3", false, "TYM", "2", true},
		{"CTND", "3", false, "TYM", "1", false},
		{"KRUR", "2", false, "KRMG", "2", true},
		{"KRUR", "2", false, "KRMG", "1", true},
		{"KRMG", "3", false, "TPJ", "1", true},
		// neither line runs the wrong way
		{"KRMG", "2", true, "KRUR", "2", false},
		{"KRUR", "1", false, "KRMG", "1", false},
	} {
		if got := runs(ids.StnCode(c.from), c.fromNo, c.east, ids.StnCode(c.to), c.no); got != c.want {
			way := "west"
			if c.east {
				way = "east"
			}
			t.Errorf("%s pf%s running %s to %s pf%s: %v, want %v", c.from, c.fromNo, way, c.to, c.no, got, c.want)
		}
	}
}

// runsIn returns whether a train leaving platform fromNo of from (its east
// end going east, its west end going west) can run onto platform no of to
// the way the signals let it.
func runsIn(t *testing.T, w *infra.World) func(from ids.StnCode, fromNo string, east bool, to ids.StnCode, no string) bool {
	return func(from ids.StnCode, fromNo string, east bool, to ids.StnCode, no string) bool {
		end := "S"
		if east {
			end = "E"
		}
		id := ids.PointID{StnCode: from, Type: "Pf", Seq: fromNo, Other: end}
		var start *infra.TrackPoint
		for _, e := range w.TrackGraph.Edges {
			if e.From.Id == id {
				start = e.From
			} else if e.To.Id == id {
				start = e.To
			}
		}
		if start == nil {
			t.Fatalf("no point %s", id)
		}
		stn, ok := w.GetStation(to)
		if !ok {
			t.Fatalf("no station %s", to)
		}
		trk := stn.FindStnPlatform(no)
		if trk == nil {
			t.Fatalf("%s has no platform %s", to, no)
		}
		paths, err := w.TrackGraph.GenerateCandidatePaths(start, trk)
		if err != nil {
			return false
		}
		for _, p := range paths {
			if w.IsLegalPath(p) && w.FollowsSignals(p) {
				return true
			}
		}
		return false
	}
}

func TestMsVmTracks(t *testing.T) {
	w := BuildMsVmDoubleLineWorld()
	const m, l, th = infra.Main, infra.Loop, infra.Through
	pair := map[string]infra.TrackClass{"4": m, "3": m}
	want := map[ids.StnCode]map[string]infra.TrackClass{
		"MS":  {"1": l, "2": l, "3": l, "4": m, "5": m, "6": l, "7": l, "8": l, "9": l},
		"MBM": pair, "GDY": pair, "STM": pair, "TLM": pair,
		"TBM":  {"10": l, "9": l, "8": l, "7": m, "2": th, "6": l, "5": m, "1": th, "4": m},
		"VDR":  {"3": m, "2": m, "1": m},
		"GI":   {"1": m, "2": th, "3": m, "4": m},
		"SKL":  {"4": th, "2": m, "1": m, "3": m},
		"CGL":  {"7": l, "6": m, "5": l, "4": m, "3": m, "2": m, "1": l},
		"KGZ":  {"3": th, "2": m, "1": m, "4": th},
		"MMK":  {"3": l, "2": m, "1": m, "4": th},
		"MLMR": {"4": l, "3": m, "2": l, "1": m},
		"OLA":  {"3": th, "1": m, "4": th, "2": m, "5": th},
		"TMV":  {"3": th, "1": m, "2": m},
		"MTL":  {"3": th, "1": m, "2": m, "4": th},
		"PEI":  {"3": th, "2": m, "1": m, "4": th},
		"VVN":  {"3": th, "1": m, "2": m, "4": th},
		"MYP":  {"4": th, "3": m, "5": th, "2": m, "6": th},
		"VM":   {"7": l, "6": l, "5": m, "4": m, "3": l, "2": l, "1": l},
		"AJJ":  {"1": th},
	}
	if n := len(w.ListStations()); n != len(want) {
		t.Errorf("%d stations, want %d", n, len(want))
	}
	for code, pfs := range want {
		stn, ok := w.GetStation(code)
		if !ok {
			t.Errorf("no station %s", code)
			continue
		}
		if n := len(stn.Platforms()); n != len(pfs) {
			t.Errorf("%s has %d tracks, want %d", code, n, len(pfs))
		}
		for no, class := range pfs {
			trk := stn.FindStnPlatform(no)
			if trk == nil {
				t.Errorf("%s has no platform %s", code, no)
			} else if got := stn.TrackClass(trk.Id); got != class {
				t.Errorf("%s pf%s is %s, want %s", code, no, got, class)
			}
		}
		edge := code == "MS" || code == "VM" || code == "AJJ"
		if stn.RunsThrough() == edge {
			t.Errorf("%s: runs through %v, want %v", code, stn.RunsThrough(), !edge)
		}
	}
}

// Trains keep left on the two lines, run either way on the third, and change
// lines only where docs/trainapp/ms_vm/plan.md, 2.1, has a crossover.
func TestMsVmRoutes(t *testing.T) {
	runs := runsIn(t, BuildMsVmDoubleLineWorld())
	for _, c := range []struct {
		from, fromNo string
		east         bool
		to, no       string
		want         bool
	}{
		// Down, MS to VM
		{"MS", "9", true, "MBM", "4", true},
		{"MS", "1", true, "MBM", "3", false},
		{"TLM", "4", true, "TBM", "10", true},
		{"TLM", "4", true, "TBM", "4", true},
		{"TBM", "7", true, "VDR", "3", true},
		{"VDR", "3", true, "GI", "1", true},
		{"VDR", "3", true, "GI", "2", true},
		{"VDR", "3", true, "GI", "3", false}, // no Down - Up crossover at GI
		{"SKL", "2", true, "CGL", "4", true},
		{"SKL", "2", true, "CGL", "3", false}, // it meets the crossovers beyond the Up line first
		{"CGL", "7", true, "KGZ", "2", true},
		{"CGL", "1", true, "KGZ", "3", true},
		{"MLMR", "2", true, "OLA", "4", true},
		{"MLMR", "3", true, "OLA", "2", false},
		{"OLA", "1", true, "TMV", "2", false},
		{"MYP", "3", true, "VM", "1", true},
		// Up, VM to MS
		{"VM", "7", false, "MYP", "2", true},
		{"VM", "7", false, "MYP", "3", false},
		{"MTL", "2", false, "TMV", "2", true},
		{"MTL", "2", false, "TMV", "1", false}, // no crossover at TMV
		{"KGZ", "1", false, "CGL", "7", true},
		{"CGL", "5", false, "SKL", "1", true},
		{"TBM", "9", false, "TLM", "3", true},
		{"MBM", "3", false, "MS", "1", true},
		// PF9 and PF10 at TBM reach the Up line too, over the crossovers
		{"VDR", "2", false, "TBM", "9", true},
		{"VDR", "2", false, "TBM", "10", true},
		{"TBM", "10", false, "TLM", "3", true},
		{"TBM", "1", false, "TLM", "3", true},
		{"TBM", "2", true, "VDR", "3", true},
		// the third line, both ways
		{"TBM", "4", true, "VDR", "1", true},
		{"TBM", "7", true, "VDR", "1", true},
		{"VDR", "1", true, "GI", "4", true},
		{"SKL", "3", true, "CGL", "3", true},
		{"CGL", "3", false, "SKL", "3", true},
		{"CGL", "4", false, "SKL", "3", true},
		{"VDR", "1", false, "TBM", "5", true},
		// Up - third at GI and SKL, not at VDR
		{"SKL", "1", false, "GI", "4", true},
		{"SKL", "3", false, "GI", "3", true},
		{"GI", "3", false, "VDR", "1", true},
		{"VDR", "2", false, "TBM", "4", true},
		{"VDR", "1", true, "GI", "3", true},
		{"VDR", "1", true, "GI", "1", false}, // a Down train on the third line stays on it to CGL
		// the Arakkonam line, onto any of CGL's tracks and on to VM
		{"AJJ", "1", true, "CGL", "2", true},
		{"AJJ", "1", true, "CGL", "7", true},
		{"CGL", "2", true, "KGZ", "2", true},
		// neither line runs the wrong way
		{"MBM", "4", false, "MS", "4", false},
		{"MBM", "3", true, "GDY", "3", false},
		{"KGZ", "2", false, "CGL", "6", false},
		{"KGZ", "1", true, "MMK", "1", false},
	} {
		if got := runs(ids.StnCode(c.from), c.fromNo, c.east, ids.StnCode(c.to), c.no); got != c.want {
			way := "west"
			if c.east {
				way = "east"
			}
			t.Errorf("%s pf%s running %s to %s pf%s: %v, want %v", c.from, c.fromNo, way, c.to, c.no, got, c.want)
		}
	}
}

// At TBM PF4 to PF6 and T1 hang off the Up line, and T2 and PF7 to PF10 off
// the Down: a train keeps to its own line's without a crossover.
func TestTambaramTracks(t *testing.T) {
	w := BuildMsVmDoubleLineWorld()
	tbm, _ := w.GetStation("TBM")
	tlm, _ := w.GetStation("TLM")
	for _, c := range []struct {
		tlmPf string
		own   []string
	}{
		{"4", []string{"2", "7", "8", "9", "10"}}, // Down
		{"3", []string{"1", "4", "5", "6"}},       // Up
	} {
		// from TLM's track of that line, running to TBM
		edge, _ := w.TrackGraph.Edge(tlm.FindStnPlatform(c.tlmPf))
		for _, pf := range tbm.Platforms() {
			ranked, err := w.RankedPaths(edge.To, edge, pf.Track)
			if err != nil || len(ranked) == 0 {
				t.Errorf("no way from TLM pf%s to TBM pf%s: %v", c.tlmPf, pf.PfNo, err)
				continue
			}
			steps, err := ranked[0].Path.Steps()
			if err != nil {
				t.Fatal(err)
			}
			// past the crossover's line-side end the way changes lanes only
			// if it takes the diagonal
			crosses := slices.ContainsFunc(steps, func(st infra.Step) bool {
				return st.From.Id.StnCode == "TBM" && st.From.Id.Type == "XoW" && st.Edge.Lanes != 0
			})
			if own := slices.Contains(c.own, pf.PfNo); crosses == own {
				t.Errorf("TLM pf%s to TBM pf%s: over a crossover %v, want %v", c.tlmPf, pf.PfNo, crosses, !own)
			}
		}
	}
}
