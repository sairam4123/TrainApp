package sim_test

import (
	"slices"
	"strings"
	"testing"
	"trainapp/railway/ops"
	"trainapp/railway/sim"
	"trainapp/units"
	"trainapp/worlds"
)

func at(m float64) *float64 { return &m }

// results runs the trains with the overrides and returns what became of each.
func results(t *testing.T, cfg *sim.PriorityConfig, trains []*ops.Train, overrides ...sim.Override) []sim.OverrideResult {
	t.Helper()
	s, _ := runWith(t, singleLine(), cfg, func(s *sim.Sim) {
		if err := s.ApplyOverrides(overrides); err != nil {
			t.Fatal(err)
		}
	}, trains...)
	got := s.OverrideResults()
	if len(got) != len(overrides) {
		t.Fatalf("%d results for %d overrides", len(got), len(overrides))
	}
	return got
}

func TestOverrideResults(t *testing.T) {
	t.Parallel()
	const held = "hold:P>X@LPA"
	hold := func(at *float64, train, forTrain, stn string) sim.Override {
		return sim.Override{T: at, Action: sim.OverrideHold, Train: train, For: forTrain, Station: stn}
	}
	pin := func(at *float64, train, stn, pf string) sim.Override {
		return sim.Override{T: at, Action: sim.OverridePlatform, Train: train, Station: stn, Pf: pf}
	}
	release := func(at *float64, id string) sim.Override {
		return sim.Override{T: at, Action: sim.OverrideRelease, Decision: id}
	}
	for _, c := range []struct {
		name    string
		o       sim.Override
		outcome sim.OverrideOutcome
		detail  string
	}{
		{"hold ended", release(at(22), held), sim.OutcomeTook, "P let go at LPA"},
		{"hold kept from being placed", release(nil, held), sim.OutcomeTook, "P not held for X at LPA"},
		{"release after it left", release(at(45), held), sim.OutcomeTooLate, "had its route already"},
		{"release of a hold there never was", release(nil, "hold:X>P@LPA"), sim.OutcomeNever, "release of X"},
		{"held", hold(nil, "P", "X", "WST"), sim.OutcomeTook, "P held for X at WST"},
		{"held after it left", hold(at(10), "P", "X", "WST"), sim.OutcomeTooLate, "P had its route already"},
		{"held for one that has gone", hold(at(30), "P", "X", "WST"), sim.OutcomeTooLate, "had its route already"},
		{"platform", pin(nil, "X", "EST", "1"), sim.OutcomeTook, "X put on pf 1 at EST"},
		{"timetabled platform", pin(nil, "X", "EST", "2"), sim.OutcomeTook, "X kept on pf 2 at EST"},
		{"platform once there", pin(at(5), "P", "WST", "2"), sim.OutcomeTooLate, "had its route already"},
		{"disable", sim.Override{Action: sim.OverrideDisable, Train: "P"}, sim.OutcomeTook, "P no longer held"},
		{"after the run", pin(at(500), "P", "EST", "2"), sim.OutcomeTooLate, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := results(t, precedenceConfig(), overtakeTrains(), c.o)[0]
			if got.Outcome != c.outcome || !strings.Contains(got.Detail, c.detail) {
				t.Errorf("%s: %s, want %s: …%s", got.Outcome, got.Detail, c.outcome, c.detail)
			}
		})
	}
}

// The operating rules stand: an override against them is refused, with why.
func TestOverridesRefused(t *testing.T) {
	t.Parallel()
	hold := func(train, forTrain, stn string) sim.Override {
		return sim.Override{Action: sim.OverrideHold, Train: train, For: forTrain, Station: stn}
	}
	refused := func(t *testing.T, r sim.OverrideResult, reason string) {
		t.Helper()
		if r.Outcome != sim.OutcomeRefused || !strings.Contains(r.Detail, reason) {
			t.Errorf("%s: %s, want refused: …%s", r.Outcome, r.Detail, reason)
		}
	}
	for reason, stay := range map[string]units.Minutes{"main_line_limit": 5, "no_refuge": 60} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			cfg := precedenceConfig()
			cfg.Precedence.MainLineMaxStayMin = stay
			// HLT has one track: X could never pass P there
			trains := overtakeTrains()
			trains[0] = testTrain("P", 20, 60, 1, stop{"WST", "1", 2, false}, stop{"LPA", "1", 2, false}, stop{"HLT", "1", 3, false}, stop{"EST", "1", 2, false})
			got := results(t, cfg, trains, hold("P", "X", "HLT"),
				sim.Override{Action: sim.OverrideRelease, Decision: "hold:P>X@WST"}, sim.Override{Action: sim.OverrideRelease, Decision: "hold:P>X@LPA"})
			refused(t, got[0], reason)
		})
	}
	t.Run("released by another", func(t *testing.T) {
		t.Parallel()
		got := results(t, precedenceConfig(), overtakeTrains(), sim.Override{Action: sim.OverrideRelease, Decision: "hold:P>X@WST"}, hold("P", "X", "WST"))
		refused(t, got[1], "another override released it")
	})
	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		got := results(t, precedenceConfig(), overtakeTrains(), sim.Override{Action: sim.OverrideDisable, Train: "P"}, hold("P", "X", "WST"))
		refused(t, got[1], "precedence is off")
	})
	t.Run("asked again", func(t *testing.T) {
		t.Parallel()
		pin := func(pf string) sim.Override {
			return sim.Override{Action: sim.OverridePlatform, Train: "X", Station: "EST", Pf: pf}
		}
		got := results(t, precedenceConfig(), overtakeTrains(), pin("1"), pin("2"))
		refused(t, got[0], "a later override")
		if got[1].Outcome != sim.OutcomeTook {
			t.Errorf("the later pin: %+v", got[1])
		}
	})
	t.Run("booked", func(t *testing.T) {
		t.Parallel()
		// X calls at LPA on its main while P is asked to take it
		trains := []*ops.Train{
			testTrain("P", 20, 100, 6, stop{"WST", "1", 2, false}, stop{"LPA", "2", 25, false}, stop{"HLT", "1", 0, true}, stop{"EST", "1", 2, false}),
			testTrain("X", 50, 100, 1, stop{"EST", "2", 2, false}, stop{"HLT", "1", 0, true}, stop{"LPA", "1", 4, false}, stop{"WST", "2", 2, false}),
		}
		r := results(t, precedenceConfig(), trains, sim.Override{Action: sim.OverridePlatform, Train: "P", Station: "LPA", Pf: "1"})[0]
		if r.Outcome != sim.OutcomeRefused || !(strings.Contains(r.Detail, "booked for X") || strings.Contains(r.Detail, "taken by X")) {
			t.Errorf("%+v", r)
		}
	})
}

// A run restarted from a state with overrides added logs what a run from the
// start with the same overrides goes on to log, and says the same of them:
// for each action, and again from a state of the restarted run.
func TestOverrideFromAState(t *testing.T) {
	t.Parallel()
	base := stateRun{world: singleLine, trains: lineTraffic, cfg: precedenceConfig}
	whole := base.sim(t, nil)
	if err := whole.Run(); err != nil {
		t.Fatal(err)
	}
	// a hold and a time to branch at, from the run itself
	var first *sim.Decision
	for _, d := range whole.Decisions() {
		if d.Action == sim.ActionHold && d.Since > 5 {
			first = &d
			break
		}
	}
	if first == nil {
		t.Fatal("no hold to override")
	}
	ot := first.Since - 0.0005
	train := first.Train.Number
	for name, o := range map[string]sim.Override{
		"release":  {T: &ot, Action: sim.OverrideRelease, Decision: first.ID},
		"platform": {T: &ot, Action: sim.OverridePlatform, Train: train, Station: "EST", Pf: "2"},
		"hold":     {T: &ot, Action: sim.OverrideHold, Train: first.For.Number, For: train, Station: "LPA"},
		"disable":  {T: &ot, Action: sim.OverrideDisable, Train: train},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			later := sim.Override{T: at(ot + 6), Action: sim.OverrideDisable, Train: first.For.Number}
			run := func(start *sim.State, saveAt float64, overrides ...sim.Override) (string, []sim.OverrideResult, *sim.State) {
				s := base.sim(t, start)
				if err := s.ApplyOverrides(overrides); err != nil {
					t.Fatal(err)
				}
				var st *sim.State
				if saveAt > 0 {
					s.SaveStateAt(saveAt, func(got *sim.State, err error) {
						if err != nil {
							t.Error(err)
						}
						st = got
					})
				}
				if err := s.Run(); err != nil {
					t.Fatal(err)
				}
				return readLog(t, s), s.OverrideResults(), st
			}
			same := func(what, whole, rest string, a, b []sim.OverrideResult) {
				t.Helper()
				if rest == "" || !strings.HasSuffix(whole, rest) {
					t.Errorf("%s: the log differs: %s", what, firstDifference(whole[max(len(whole)-len(rest), 0):], rest))
				}
				if !slices.EqualFunc(a, b, func(x, y sim.OverrideResult) bool {
					return x.Outcome == y.Outcome && x.Detail == y.Detail && x.At == y.At && x.Override.Same(y.Override)
				}) {
					t.Errorf("%s: results %+v, want %+v", what, b, a)
				}
			}
			_, _, s1 := run(nil, first.Since-1)
			want, wantRes, _ := run(nil, 0, o)
			b1, b1Res, _ := run(s1, 0, o)
			same("branch", want, b1, wantRes, b1Res)
			if (name == "release" || name == "disable") && b1Res[0].Outcome != sim.OutcomeTook {
				t.Errorf("%+v", b1Res[0])
			}

			// the branch's own branch, given the whole list
			_, _, s2 := run(s1, ot+5, o)
			want2, want2Res, _ := run(nil, 0, o, later)
			b2, b2Res, _ := run(s2, 0, o, later)
			same("branch of the branch", want2, b2, want2Res, b2Res)
		})
	}
}

// Stop leaves the run where it is once its state is saved.
func TestStop(t *testing.T) {
	t.Parallel()
	run := stateRun{world: singleLine, trains: overtakeTrains, cfg: precedenceConfig}
	s := run.sim(t, nil)
	var st *sim.State
	s.SaveStateAt(20, func(got *sim.State, err error) {
		if err != nil {
			t.Error(err)
		}
		st = got
		s.Stop()
	})
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if st == nil || s.CurTime() > 20 || strings.Contains(readLog(t, s), "STUCK") {
		t.Errorf("stopped at %.2f, state %v", s.CurTime(), st != nil)
	}
}

// With trailing on, the refuge choice leaves out a released hold before the
// rule is asked, and a released deferral holds the train where it stands.
func TestOverrideResultsWithTrailing(t *testing.T) {
	t.Parallel()
	run := func(o *sim.Override) (*sim.Sim, *eventLog) {
		return runWith(t, worlds.BuildTpjKkdiDoubleLineWorld(), irConfig(t, 60), func(s *sim.Sim) {
			if o != nil {
				if err := s.ApplyOverrides([]sim.Override{*o}); err != nil {
					t.Fatal(err)
				}
			}
		}, dlPair(t)...)
	}
	s, _ := run(nil)
	for _, action := range []string{sim.ActionHold, sim.ActionDefer} {
		i := slices.IndexFunc(s.Decisions(), func(d sim.Decision) bool { return d.Action == action })
		if i < 0 {
			t.Fatalf("no %s", action)
		}
		d := s.Decisions()[i]
		ot := d.Since - 0.0005
		got, _ := run(&sim.Override{T: &ot, Action: sim.OverrideRelease, Decision: d.ID})
		if r := got.OverrideResults()[0]; r.Outcome != sim.OutcomeTook {
			t.Errorf("%s released at %.2f: %+v", d.ID, ot, r)
		} else {
			t.Logf("%s: %s", d.ID, r.Detail)
		}
	}
}
