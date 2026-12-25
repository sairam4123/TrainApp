package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"trainapp/visualization/branch"
	"trainapp/visualization/schematic"
	"trainapp/visualization/vizproto"

	tea "charm.land/bubbletea/v2"
)

// Picking a decision in the viewer, choosing something else and running it.
func TestOverrideInTheViewer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	trainapp := filepath.Join(dir, "trainapp")
	if out, err := exec.Command("go", "build", "-o", trainapp, "../trainapp").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	rec, scenario := filepath.Join(dir, "overtake-profile.ndjson"), "../../scenarios/overtake.json"
	if out, err := exec.Command(trainapp, "-scenario", scenario, "-record", rec, "-out", dir, "-progress=false").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	load := func(rec, scenario string) *model {
		hello, msgs, err := branch.Read(rec)
		if err != nil {
			t.Fatal(err)
		}
		d, err := schematic.Build(&hello.World)
		if err != nil {
			t.Fatal(err)
		}
		m := newModel(d, newReplay(hello, msgs))
		m.over.open = func() (*branch.Set, error) { return branch.Open(rec, scenario, "", trainapp) }
		m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		return m
	}
	m := load(rec, scenario)

	press(m, "a")
	if m.over.showing() || !strings.Contains(m.note, "pick a decision") {
		t.Errorf("with nothing picked: %q", m.note)
	}
	press(m, "d", "enter")
	for i := 0; i < 10 && (m.picked == nil || m.picked.Action != "hold"); i++ {
		press(m, "enter")
	}
	if m.picked == nil || m.picked.Action != "hold" {
		t.Fatal("no hold picked")
	}
	press(m, "a")
	s := screen(m)
	for _, want := range []string{"override · t=", "let it go now, not held for S1", "never hold or move it", "enter run on with it"} {
		if !strings.Contains(s, want) {
			t.Errorf("the choices lack %q:\n%s", want, s)
		}
	}
	press(m, "esc")
	if m.over.showing() || m.picked == nil {
		t.Error("esc did not just close the choices")
	}

	press(m, "a")
	cmd := m.overrideKey("enter")
	if !m.over.running() || !strings.Contains(screen(m), "ctrl+x stop") {
		t.Errorf("not running:\n%s", screen(m))
	}
	for cmd != nil {
		cmd = m.overrideUpdate(cmd())
	}
	if m.over.running() || !strings.Contains(m.note, "took effect") {
		t.Fatalf("ended with %q", m.note)
	}

	// the branch replays: where P1 stands is known though it arrived before
	b := load(filepath.Join(dir, "overtake-profile.branches", "b1.ndjson"), "")
	if b.rep.start <= 0 {
		t.Fatalf("the branch starts at %v", b.rep.start)
	}
	press(b, "end")
	calls := b.rep.calls("P1")
	if !calls[0].Before || calls[len(calls)-1].Arr < 0 {
		t.Errorf("P1's calls: %+v", calls)
	}

	// and compares with the unchanged run, saying what was done
	c := newCompareModel(t, []string{filepath.Join(dir, "overtake-profile.branches", "b0.ndjson"), filepath.Join(dir, "overtake-profile.branches", "b1.ndjson")}, 0, 1)
	if s := cmpScreen(c); !strings.Contains(s, "overrides") || !strings.Contains(s, "took effect") {
		t.Errorf("the comparison does not say what was overridden:\n%s", s)
	}

	// with a train selected and no decision picked, its choices now
	press(m, "d", "home", "tab")
	press(m, "a")
	if s := screen(m); !strings.Contains(s, "override · "+m.selectedTrain()+" at t=") {
		t.Errorf("no choices for the train:\n%s", s)
	}
}

// The arrows reach every decision of the run from the start of playback, and
// enter passes over none made at the same moment as another.
func TestPickDecisions(t *testing.T) {
	m := newReplayModel(t)
	var end float64
	var train string
	for _, msg := range m.rep.msgs {
		end = msg.Head().T
	}
	train = m.rep.trains[0]
	for _, id := range []string{"b", "a", "c"} { // the pane lists them by id
		d := &vizproto.DecisionMsg{ID: id, Train: train, Action: "platform", Since: end}
		d.T, d.Type = end, vizproto.TypeDecision
		m.rep.msgs = append(m.rep.msgs, d)
	}
	all := branch.Decisions(m.rep.msgs)

	press(m, "d")
	for i, d := range all {
		press(m, "enter")
		if m.picked == nil || m.picked.ID != d.ID || m.picked.Since != d.Since {
			t.Fatalf("enter %d picked %+v, not %s", i, m.picked, d.ID)
		}
	}
	press(m, "enter")
	if m.note != "no more decisions" {
		t.Errorf("after the last: %q", m.note)
	}

	press(m, "home", "esc")
	seen := map[string]bool{}
	for range 3 * len(all) {
		press(m, "up")
		if m.picked != nil {
			seen[m.picked.ID] = true
		}
	}
	for range all {
		press(m, "down")
		seen[m.picked.ID] = true
	}
	for _, d := range all {
		if !seen[d.ID] {
			t.Errorf("the arrows do not reach %s", d.ID)
		}
	}
	if !strings.Contains(m.note, "no more decisions below") {
		t.Errorf("at the bottom row: %q", m.note)
	}
}
