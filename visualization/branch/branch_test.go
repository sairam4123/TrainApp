package branch_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"trainapp/railway/kpi/report"
	"trainapp/railway/sim"
	"trainapp/visualization/branch"
	"trainapp/visualization/vizproto"
)

// recorded builds trainapp and records the overtake scenario with it, as
// traindemo would, and returns the recording and the command.
func recorded(t *testing.T) (rec, trainapp, scenario string) {
	t.Helper()
	dir := t.TempDir()
	trainapp = filepath.Join(dir, "trainapp")
	if out, err := exec.Command("go", "build", "-o", trainapp, "../../cmd/trainapp").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	scenario, _ = filepath.Abs("../../scenarios/overtake.json")
	rec = filepath.Join(dir, "overtake-profile.ndjson")
	if out, err := exec.Command(trainapp, "-scenario", scenario, "-record", rec, "-out", dir, "-progress=false").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return rec, trainapp, scenario
}

func pick(t *testing.T, cs []branch.Choice, flag string) branch.Fork {
	t.Helper()
	i := slices.IndexFunc(cs, func(c branch.Choice) bool { return c.Flag == flag })
	if i < 0 {
		t.Fatalf("no choice %s in %+v", flag, cs)
	}
	return cs[i].Fork
}

func events(t *testing.T, rec string) []string {
	t.Helper()
	_, msgs, err := branch.Read(rec)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		if e, ok := m.(*vizproto.EventMsg); ok {
			b, _ := json.Marshal(e)
			out = append(out, string(b))
		}
	}
	return out
}

func TestBranch(t *testing.T) {
	t.Parallel()
	rec, trainapp, scenario := recorded(t)
	hello, msgs, err := branch.Read(rec)
	if err != nil {
		t.Fatal(err)
	}
	var held vizproto.DecisionMsg
	for _, d := range branch.Decisions(msgs) {
		if d.Action == "hold" {
			held = d
		}
	}
	if held.ID == "" {
		t.Fatal("no hold to override")
	}
	set, err := branch.Open(rec, scenario, "", trainapp)
	if err != nil {
		t.Fatal(err)
	}
	open := branch.ForDecision(&hello.World, msgs, held)
	made, err := set.Make(t.Context(), pick(t, open, "-release"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if made.Warning != "" || !made.Took() || made.ReusedStateFrom != "" {
		t.Errorf("%+v: %v", made, made.Results())
	}
	was, base, now := events(t, rec), events(t, made.BaseRec), events(t, made.Rec)
	if len(base) == 0 || len(base) >= len(was) || !slices.Equal(was[len(was)-len(base):], base) {
		t.Errorf("the unchanged run is not the rest of the recording")
	}
	if slices.Equal(base, now) {
		t.Error("the override changed nothing")
	}

	// from the start with the same overrides: the same run
	whole := filepath.Join(filepath.Dir(rec), "whole.ndjson")
	list := strings.TrimSuffix(made.Rec, ".ndjson") + ".overrides.json"
	if out, err := exec.Command(trainapp, "-scenario", scenario, "-overrides", list, "-record", whole, "-out", t.TempDir(), "-progress=false").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if ev := events(t, whole); !slices.Equal(ev[len(ev)-len(now):], now) {
		t.Error("the branch is not the rest of a run from the start with its overrides")
	}

	// another at the same decision uses the same state, also from a new Set
	if set, err = branch.Open(rec, scenario, "", trainapp); err != nil {
		t.Fatal(err)
	}
	second, err := set.Make(t.Context(), pick(t, open, "-disable"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.ReusedStateFrom != "s1" || second.BaseRec != made.BaseRec || second.Branch.ID != "b2" {
		t.Errorf("the second override: %+v", second)
	}

	// a branch of the branch, its scenario read back
	sub, err := branch.Open(made.Rec, "", "", trainapp)
	if err != nil {
		t.Fatal(err)
	}
	bhello, bmsgs, err := branch.Read(made.Rec)
	if err != nil {
		t.Fatal(err)
	}
	third, err := sub.Make(t.Context(), pick(t, branch.ForTrain(&bhello.World, bmsgs, held.Train, held.Since+1, ""), "-disable"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if third.Branch.Parent != "b1" || len(third.Branch.All) != 2 || len(third.Branch.Overrides) != 1 || third.Warning != "" {
		t.Errorf("branch of the branch: %+v, %q", third.Branch, third.Warning)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(made.Rec), "run-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}

	// the run is recorded again: all are stale
	if n := len(sub.Branches()); n != 3 || sub.Stale(sub.Branches()[0]) {
		t.Errorf("%d branches, or stale already", n)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(rec, later, later); err != nil {
		t.Fatal(err)
	}
	for _, b := range sub.Branches() {
		if !sub.Stale(b) {
			t.Errorf("%s is not stale", b.ID)
		}
	}
}

// A decision in the first minute is branched from the start of the run, and
// one the scenario no longer makes is refused.
func TestBranchFromTheStart(t *testing.T) {
	t.Parallel()
	rec, trainapp, scenario := recorded(t)
	hello, msgs, err := branch.Read(rec)
	if err != nil {
		t.Fatal(err)
	}
	set, err := branch.Open(rec, scenario, "", trainapp)
	if err != nil {
		t.Fatal(err)
	}
	made, err := set.Make(t.Context(), pick(t, branch.ForTrain(&hello.World, msgs, hello.World.Trains[0].Number, 0, ""), "-disable"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events(t, rec), events(t, made.BaseRec)) || !made.Took() || made.Warning != "" {
		t.Errorf("%+v", made)
	}
	_, err = set.Make(t.Context(), branch.Fork{T: 5, Decision: "hold:A>B@C", Since: 5}, nil)
	if err == nil || !strings.Contains(err.Error(), "does not make hold:A>B@C") {
		t.Errorf("a decision never made: %v", err)
	}
}

func TestOpenGoesByTheName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll("scenarios", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("scenarios/sl-6.json", []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := branch.Open("logs/sl-6-weighted.ndjson", "", "", "trainapp"); err != nil || s.Scenario != "scenarios/sl-6.json" || s.Rule != "weighted" {
		t.Errorf("%+v, %v", s, err)
	}
	for _, name := range []string{"sl-6-off.ndjson", "run.ndjson", "sl-7-profile.ndjson"} {
		if _, err := branch.Open(name, "", "", "trainapp"); err == nil {
			t.Errorf("%s was opened", name)
		}
	}
}

// The report's overrides are written as trainapp -overrides reads them.
func TestOverridesReadBack(t *testing.T) {
	at := 3.5
	in := report.Override{T: &at, Action: "hold", Decision: "d", Train: "A", For: "B", Station: "C", Pf: "1", Until: "left"}
	data, err := json.Marshal(map[string]any{"overrides": []report.Override{in}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "o.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := sim.LoadOverrides(path)
	if err != nil {
		t.Fatal(err)
	}
	want := sim.Override{T: &at, Action: "hold", Decision: "d", Train: "A", For: "B", Station: "C", Pf: "1", Until: "left"}
	if len(got) != 1 || !got[0].Same(want) {
		t.Errorf("%+v", got)
	}
}
