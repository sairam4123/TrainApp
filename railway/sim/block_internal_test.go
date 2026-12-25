package sim

import (
	"log/slog"
	"slices"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/units"
	"trainapp/worlds"
)

// blockCheck fails if two trains are ever in one block through a halt, or a
// train waits for its next section inside one. It notes who was at NMN.
type blockCheck struct {
	t      *testing.T
	s      *Sim
	waited bool // some train waited for a block
	atNMN  map[string]bool
}

func (c *blockCheck) Logged(slog.Level, string, []slog.Attr) {}

func (c *blockCheck) AfterEvent(des.Event[ops.RailwayEvent]) {
	in := map[*infra.Block]ids.TrainID{}
	for _, trk := range c.s.world.TrackGraph.ListTracks() {
		b := c.s.world.BlockOf(trk)
		res, _ := c.s.ilk.TrackHolder(trk)
		if b == nil || res.IsZero() {
			continue
		}
		if other, ok := in[b]; ok && other != res {
			c.t.Fatalf("[%.3f] %s and %s are both in block %s", c.s.CurTime(), other, res, b.Name)
		}
		in[b] = res
	}
	for _, req := range c.s.dispatcher.requests {
		if c.s.dispatcher.withinBlock(req) {
			c.t.Fatalf("[%.3f] %s waits inside its block: %v", c.s.CurTime(), req.Train.Number, req.LastErr)
		}
		for _, trk := range c.s.dispatcher.waits.BlockedOn(req.Train.ID()) {
			track, _ := c.s.world.TrackGraph.GetTrack(trk)
			c.waited = c.waited || c.s.world.BlockOf(track) != nil
		}
	}
	for _, tr := range c.s.trains {
		if trk := tr.CurrentTrack(); trk != nil {
			if stn, ok := c.s.world.StationOfPlatform(trk); ok && stn.Code == "NMN" && c.s.trainCtrllers[tr.ID()].phase == phaseDwelling {
				c.atNMN[tr.Number] = true
			}
		}
	}
}

// blockSim is a run of the trains on the single line, watched by a blockCheck.
func blockSim(t *testing.T, precedence, avoid bool, trains ...*ops.Train) (*Sim, *blockCheck) {
	t.Helper()
	cfg, err := LoadPriorityConfig("../../profiles/ir.json")
	if err != nil {
		t.Fatal(err)
	}
	if !precedence {
		cfg.Precedence = nil
	}
	s := &Sim{OutputDir: t.TempDir(), Priorities: cfg, NoDeadlockAvoidance: !avoid}
	s.SetWorld(worlds.BuildTpjKkdiSingleLineWorld())
	for _, tr := range trains {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	c := &blockCheck{t: t, s: s, atNMN: map[string]bool{}}
	s.Observer = c
	return s, c
}

// blockTrain runs the whole line, east from TPJ or west from KKDI, calling at
// both ends and at the stations given, and running through the others.
func blockTrain(number string, entry float64, east bool, calls ...string) *ops.Train {
	stns := []string{"TPJ", "KRMG", "KRUR", "VEL", "PDKT", "NMN", "TYM", "CTND", "KTYR", "KKDI"}
	if !east {
		slices.Reverse(stns)
	}
	tr := &ops.Train{Name: number, Number: number, Class: "Mail/Express", MaxSpeed: units.KMPH(110)}
	for i, code := range stns {
		var sp *ops.SchedulePoint
		if i == 0 || i == len(stns)-1 || slices.Contains(calls, code) {
			sp = ops.NewStopPoint(ids.StnCode(code), 3, "1")
		} else {
			sp = ops.NewPassPoint(ids.StnCode(code), -1, "")
		}
		if i == 0 {
			sp.SetEntryTime(entry)
		}
		tr.AddSchedule(sp)
	}
	return tr
}

func TestFollowersTakeTheBlockInTurn(t *testing.T) {
	for _, precedence := range []bool{true, false} {
		s, c := blockSim(t, precedence, true,
			blockTrain("E1", 1, true, "PDKT", "NMN"),
			blockTrain("E2", 5, true, "PDKT", "NMN"),
			blockTrain("W1", 1, false, "KTYR", "NMN"))
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		for _, st := range s.Status() {
			if st.Phase != phaseExited.String() {
				t.Errorf("precedence %v: %s ended %s", precedence, st.Train, st.Phase)
			}
		}
		if !c.waited {
			t.Errorf("precedence %v: no train waited for a block", precedence)
		}
		if len(c.atNMN) != 3 {
			t.Errorf("precedence %v: called at NMN: %v, want all three", precedence, c.atNMN)
		}
	}
}

// Without deadlock avoidance the interlocking alone keeps opposing trains out
// of a block; the run itself may deadlock.
func TestABlockNeedsNoDeadlockAvoidance(t *testing.T) {
	s, _ := blockSim(t, false, false,
		blockTrain("E1", 1, true, "PDKT", "NMN"),
		blockTrain("E2", 5, true, "PDKT", "NMN"),
		blockTrain("W1", 1, false, "NMN", "PDKT"),
		blockTrain("W2", 5, false, "NMN", "PDKT"))
	_ = s.Run() // blockCheck fails the test if two trains meet in a block
}

// A pass runs through the halt at speed, with no stop at a signal there.
func TestAPassRunsThroughAHalt(t *testing.T) {
	s, c := blockSim(t, true, true, blockTrain("E1", 1, true, "PDKT"))
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if c.atNMN["E1"] {
		t.Error("the pass stood at NMN")
	}
	sched := s.trains[0].Schedule()
	i := slices.IndexFunc(sched, func(sp *ops.SchedulePoint) bool { return sp.StnCode == "NMN" })
	if sp := sched[i]; !sp.Departed() || sp.ActDeptTime != sp.ActArrTime {
		t.Errorf("at NMN %v to %v, want run through", sp.ActArrTime, sp.ActDeptTime)
	}
}

// An operator cannot hold a train at a halt inside its block.
func TestAManualHoldAtAHaltIsRefused(t *testing.T) {
	s, _ := blockSim(t, true, true,
		blockTrain("E1", 1, true, "PDKT", "NMN"),
		blockTrain("E2", 5, true, "PDKT", "NMN"))
	if err := s.Override(Override{Action: OverrideHold, Train: "E1", For: "E2", Station: "NMN"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	res := s.OverrideResults()
	if len(res) != 1 || res[0].Outcome != OutcomeRefused {
		t.Errorf("results %+v, want the hold refused", res)
	}
}
