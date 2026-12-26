package record_test

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/visualization/record"
	"trainapp/visualization/vizproto"
	"trainapp/worlds"
)

// mainScenario mirrors cmd/trainapp: 6 up and 6 down trains, 20 minutes apart.
func mainScenario(t *testing.T) *sim.Sim {
	t.Helper()
	s := &sim.Sim{OutputDir: t.TempDir()}
	s.SetWorld(worlds.BuildTpjKkdiWorld())
	for i := range 6 {
		for _, dir := range []struct {
			suffix string
			stops  []string
			pf     string
		}{{"U", []string{"TPJ", "PDKT", "KKDI"}, "1"}, {"D", []string{"KKDI", "PDKT", "TPJ"}, "3"}} {
			tr := &ops.Train{Name: "T", Number: fmt.Sprintf("045%d%s", i+1, dir.suffix), MaxSpeed: units.KMPH(110)}
			for j, code := range dir.stops {
				sp := ops.NewStopPoint(ids.StnCode(code), 5, dir.pf)
				if j == 0 {
					sp.SetEntryTime(float64(i*20 + 1))
				}
				tr.AddSchedule(sp)
			}
			if err := s.AddTrain(tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

// checker replays the stream as it is written and compares it with the sim
// after every event.
type checker struct {
	t     *testing.T
	s     *sim.Sim
	rec   *record.Recorder
	buf   *bytes.Buffer
	read  int
	state *vizproto.State
}

func (c *checker) Logged(level slog.Level, event string, attrs []slog.Attr) {
	c.rec.Logged(level, event, attrs)
}

func (c *checker) AfterEvent(ev des.Event[ops.RailwayEvent]) {
	c.rec.AfterEvent(ev)
	c.catchUp()
	c.compare(fmt.Sprintf("after %s %s at %.2f", ev.Type, ev.TrainID, ev.Time))
}

func (c *checker) catchUp() {
	r := vizproto.NewReader(bytes.NewReader(c.buf.Bytes()[c.read:]))
	c.read = c.buf.Len()
	for {
		m, err := r.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			c.t.Fatal(err)
		}
		c.state.Apply(m)
	}
}

func (c *checker) compare(when string) {
	c.t.Helper()
	ilk := c.s.Interlocking()
	for _, trk := range c.s.World().TrackGraph.ListTracks() {
		r, o := ilk.TrackHolder(trk)
		gr, gotO := c.state.TrackHolder(trk.Id.String())
		if gr != r.Number || gotO != o.Number {
			c.t.Fatalf("%s: track %s replays as reserved %q occupied %q, sim has %q %q", when, trk, gr, gotO, r, o)
		}
	}
	for _, sb := range c.s.World().ListSwitchBlocks() {
		active, locked := ilk.SwitchState(sb)
		got := c.state.Switches[sb.Id]
		if got.SetFor != active.Track.Id.String() || got.LockedBy != locked.Number {
			c.t.Fatalf("%s: switch %s replays as %+v, sim has %s locked by %q", when, sb.Id, got, active.Track, locked)
		}
	}
	for _, st := range c.s.Status() {
		if got := c.state.Trains[st.Train.Number]; got.Phase != st.Phase {
			c.t.Fatalf("%s: train %s replays as %s, sim has %s", when, st.Train.Number, got.Phase, st.Phase)
		}
	}
}

func TestReplayMatchesTheSimAfterEveryEvent(t *testing.T) {
	s := mainScenario(t)
	var buf bytes.Buffer
	rec, err := record.New(&buf, s)
	if err != nil {
		t.Fatal(err)
	}
	c := &checker{t: t, s: s, rec: rec, buf: &buf, state: vizproto.NewState()}
	c.catchUp()
	s.Observer = c
	runErr := s.Run()
	if err := rec.Close(runErr); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	c.catchUp()
	c.compare("at the end")

	hello, msgs, err := vizproto.ReadAll(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(hello.World.Trains) != 12 {
		t.Errorf("hello lists %d trains, want 12", len(hello.World.Trains))
	}
	if sched := hello.World.Trains[0].Schedule; len(sched) != 3 || sched[0].Stn != "TPJ" || sched[0].Arr != 1 || sched[1].Kind != "dwell" {
		t.Errorf("first train's schedule in hello: %+v", sched)
	}
	if last := msgs[len(msgs)-1]; last.Head().Type != vizproto.TypeEnd {
		t.Errorf("stream ends with %s, want end", last.Head().Type)
	}
	waits := 0
	for _, m := range msgs {
		if e, ok := m.(*vizproto.EventMsg); ok && e.Event == "ROUTE_WAIT" && e.Train == "0452U" {
			waits++
		}
	}
	if waits == 0 {
		t.Error("no ROUTE_WAIT for 0452U in the stream")
	}
}

func TestRecordingDoesNotChangeTheLog(t *testing.T) {
	logOf := func(s *sim.Sim) string {
		b, err := os.ReadFile(filepath.Join(s.OutputDir, "logs", "logs.log"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	plain := mainScenario(t)
	if err := plain.Run(); err != nil {
		t.Fatal(err)
	}

	recorded := mainScenario(t)
	rec, err := record.New(io.Discard, recorded)
	if err != nil {
		t.Fatal(err)
	}
	recorded.Observer = rec
	if err := recorded.Run(); err != nil {
		t.Fatal(err)
	}
	if logOf(plain) != logOf(recorded) {
		t.Error("the log differs when the run is recorded")
	}
}

// A train that reverses at MID, on the junction world, and whose rake then
// forms another at NJN: the hello says so, the replay keeps up with the sim,
// and a train standing turned round is drawn where its front stands, short
// of the end of its track, until it sets off from there.
func TestReversalsRecorded(t *testing.T) {
	s := &sim.Sim{OutputDir: t.TempDir()}
	s.SetWorld(worlds.BuildJunctionWorld(2))
	stock := &ops.Stock{LengthM: ptr(200.0)}
	a := &ops.Train{Name: "A", Number: "A", MaxSpeed: units.KMPH(100), Stock: stock, Forms: "B"}
	a.AddSchedule(ops.NewStopPoint("EJN", 2, "1").SetEntryTime(1))
	mid := ops.NewStopPoint("MID", 3, "")
	mid.Reverse = true
	a.AddSchedule(mid)
	a.AddSchedule(ops.NewStopPoint("NJN", 2, ""))
	b := &ops.Train{Name: "B", Number: "B", MaxSpeed: units.KMPH(100), Stock: stock}
	b.AddSchedule(ops.NewStopPoint("NJN", 4, "").SetEntryTime(1))
	b.AddSchedule(ops.NewPassPoint("MID", -1, ""))
	b.AddSchedule(ops.NewStopPoint("WJN", 2, ""))
	for _, tr := range []*ops.Train{a, b} {
		if err := s.AddTrain(tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rec, err := record.New(&buf, s)
	if err != nil {
		t.Fatal(err)
	}
	c := &checker{t: t, s: s, rec: rec, buf: &buf, state: vizproto.NewState()}
	c.catchUp()
	s.Observer = c
	runErr := s.Run()
	if err := rec.Close(runErr); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	hello, msgs, err := vizproto.ReadAll(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	ha, hb := hello.World.Trains[0], hello.World.Trains[1]
	if ha.Forms != "B" || hb.FormedFrom != "A" || !ha.Schedule[1].Reverse {
		t.Errorf("hello: A forms %q, B formed from %q, A reverses at MID %v", ha.Forms, hb.FormedFrom, ha.Schedule[1].Reverse)
	}
	standing, setOff := map[string]bool{}, map[string]bool{}
	for _, m := range msgs {
		tm, ok := m.(*vizproto.TrainMsg)
		if !ok {
			continue
		}
		switch {
		case len(tm.Keys) == 1:
			// standing turned round (its phase may change meanwhile)
			standing[tm.Train] = true
			if f := tm.Fraction(tm.TStart + 1); f <= 0 || f >= 1 {
				t.Errorf("%s stands turned round at %.3f of %s, want partway", tm.Train, f, tm.Track)
			}
		case len(tm.Keys) > 1 && tm.Keys[0].Frac > 0:
			// setting off from there, without accelerating
			setOff[tm.Train] = true
		}
	}
	if !standing["A"] || !standing["B"] || !setOff["A"] || !setOff["B"] {
		t.Errorf("drawn standing turned round %v, setting off partway %v: want A (at MID) and B (at NJN) in both", standing, setOff)
	}
}

func ptr(v float64) *float64 { return &v }

// A run started from a state records its trains where they are from the
// first message: at any time from then on its replay shows what the
// original's does.
func TestRecordingFromAState(t *testing.T) {
	record := func(s *sim.Sim, hook func(*sim.Sim)) (*vizproto.HelloMsg, []vizproto.Message) {
		t.Helper()
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		if hook != nil {
			hook(s)
		}
		var buf bytes.Buffer
		rec, err := record.New(&buf, s)
		if err != nil {
			t.Fatal(err)
		}
		s.Observer = rec
		if err := rec.Close(s.Run()); err != nil {
			t.Fatal(err)
		}
		hello, msgs, err := vizproto.ReadAll(&buf)
		if err != nil {
			t.Fatal(err)
		}
		return hello, msgs
	}
	// a train that meets another at LPA, and one that reverses short of its
	// track's end, with and without accelerating
	single := func(stock *ops.Stock) func(*testing.T, *sim.State) *sim.Sim {
		return func(t *testing.T, start *sim.State) *sim.Sim {
			s := &sim.Sim{OutputDir: t.TempDir(), Start: start}
			s.SetWorld(worlds.BuildTpjKkdiWorld())
			for i, stops := range [][]string{{"TPJ", "PDKT", "KKDI"}, {"KKDI", "PDKT", "TPJ"}} {
				tr := &ops.Train{Name: "T", Number: fmt.Sprintf("T%d", i), MaxSpeed: units.KMPH(110), Stock: stock}
				for j, code := range stops {
					sp := ops.NewStopPoint(ids.StnCode(code), 5, []string{"1", "3"}[i])
					if j == 0 {
						sp.SetEntryTime(1)
					}
					tr.AddSchedule(sp)
				}
				if err := s.AddTrain(tr); err != nil {
					t.Fatal(err)
				}
			}
			return s
		}
	}
	junction := func(stock *ops.Stock) func(*testing.T, *sim.State) *sim.Sim {
		return func(t *testing.T, start *sim.State) *sim.Sim {
			s := &sim.Sim{OutputDir: t.TempDir(), Start: start}
			s.SetWorld(worlds.BuildJunctionWorld(2))
			tr := &ops.Train{Name: "R", Number: "R", MaxSpeed: units.KMPH(100), Stock: stock}
			tr.AddSchedule(ops.NewStopPoint("EJN", 2, "1").SetEntryTime(1))
			mid := ops.NewStopPoint("MID", 3, "")
			mid.Reverse = true
			tr.AddSchedule(mid)
			tr.AddSchedule(ops.NewStopPoint("NJN", 2, ""))
			if err := s.AddTrain(tr); err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	braking := &ops.Stock{LengthM: ptr(200.0), AccelMS2: ptr(0.3), BrakeMS2: ptr(0.4)}
	for name, build := range map[string]func(*testing.T, *sim.State) *sim.Sim{
		"line": single(nil), "line, braking": single(braking),
		"reversal": junction(&ops.Stock{LengthM: ptr(200.0)}), "reversal, braking": junction(braking),
	} {
		t.Run(name, func(t *testing.T) {
			var states []*sim.State
			_, whole := record(build(t, nil), func(s *sim.Sim) {
				for at := 2.0; at < 60; at += 3.7 {
					s.SaveStateAt(at, func(st *sim.State, err error) {
						if err == nil {
							states = append(states, st)
						}
					})
				}
			})
			if len(states) < 4 {
				t.Fatalf("%d states saved", len(states))
			}
			running, standing := 0, 0
			for _, st := range states {
				hello, rest := record(build(t, st), nil)
				if hello.T != math.Round(st.T*1e6)/1e6 {
					t.Errorf("state of %v: recording starts at %v", st.T, hello.T)
				}
				a, b := vizproto.NewState(), vizproto.NewState()
				i, j := 0, 0
				end := whole[len(whole)-1].Head().T
				for at := hello.T + 0.0005; at < end; at += 0.05 {
					for ; i < len(whole) && whole[i].Head().T <= at; i++ {
						a.Apply(whole[i])
					}
					for ; j < len(rest) && rest[j].Head().T <= at; j++ {
						b.Apply(rest[j])
					}
					for n, want := range a.Trains {
						got := b.Trains[n]
						if got.Track != want.Track || got.From != want.From || got.To != want.To || got.Phase != want.Phase {
							t.Fatalf("state of %v, at %v: %s replays as %+v, want %+v", st.T, at, n, got, want)
						}
						if want.Track == "" {
							continue
						}
						if f, w := got.Fraction(at), want.Fraction(at); math.Abs(f-w) > 5e-4 {
							t.Fatalf("state of %v, at %v: %s is at %.4f of %s, want %.4f", st.T, at, n, f, want.Track, w)
						}
						if want.Phase == "running" {
							running++
						} else {
							standing++
						}
					}
				}
			}
			if running == 0 || standing == 0 {
				t.Errorf("compared %d running and %d standing trains", running, standing)
			}
		})
	}
}

// A train that starts standing at an in-between station is drawn there at
// once, its front its length along the platform track, and the replay keeps
// up with the sim.
func TestStartRecorded(t *testing.T) {
	s := &sim.Sim{OutputDir: t.TempDir()}
	s.SetWorld(worlds.BuildJunctionWorld(2))
	a := &ops.Train{Name: "A", Number: "A", MaxSpeed: units.KMPH(100), Stock: &ops.Stock{LengthM: ptr(200.0)}}
	a.AddSchedule(ops.NewStopPoint("MID", 3, "1").SetEntryTime(5))
	a.AddSchedule(ops.NewStopPoint("WJN", 2, ""))
	if err := s.AddTrain(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rec, err := record.New(&buf, s)
	if err != nil {
		t.Fatal(err)
	}
	c := &checker{t: t, s: s, rec: rec, buf: &buf, state: vizproto.NewState()}
	c.catchUp()
	started := false
	s.Observer = sim.Observers{c, onEvent(func(ev des.Event[ops.RailwayEvent]) {
		if ev.Type != ops.TrainStarted {
			return
		}
		started = true
		m := c.state.Trains["A"]
		want := 200 / float64(a.CurrentTrack().Length)
		if m.Track != a.CurrentTrack().Id.String() || len(m.Keys) != 1 || math.Abs(m.Keys[0].Frac-want) > 1e-3 {
			t.Errorf("starts drawn as %+v, want its front %.3f along %s", m, want, a.CurrentTrack())
		}
	})}
	runErr := s.Run()
	if err := rec.Close(runErr); err != nil || runErr != nil {
		t.Fatal(err, runErr)
	}
	if !started {
		t.Error("no TRAIN_START")
	}
}

type onEvent func(des.Event[ops.RailwayEvent])

func (onEvent) Logged(slog.Level, string, []slog.Attr)      {}
func (f onEvent) AfterEvent(ev des.Event[ops.RailwayEvent]) { f(ev) }
