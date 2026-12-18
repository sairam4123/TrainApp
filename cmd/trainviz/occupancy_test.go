package main

import (
	"strings"
	"testing"
	"trainapp/railway/kpi"
	"trainapp/visualization/schematic"

	tea "charm.land/bubbletea/v2"
)

func TestOccupancySchematic(t *testing.T) {
	m := newKPIModel(t)
	press(m, "4")
	fits(t, m)
	s := screen(m)
	for _, want := range []string{"occupancy · occupied", "capacity bands", "light", "moderate", "blocks", "TPJ", "%"} {
		if !strings.Contains(s, want) {
			t.Errorf("occupancy page lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "km)") {
		t.Errorf("a block shows its length, not its share:\n%s", s)
	}
	if !strings.Contains(m.render(), "38;5;") {
		t.Error("no track drawn in a heat colour")
	}
	press(m, "m")
	if !strings.Contains(screen(m), "occupancy · standing") {
		t.Errorf("m does not change the metric:\n%s", screen(m))
	}
}

func TestOccupancyTables(t *testing.T) {
	m := newKPIModel(t)
	press(m, "4", "v")
	fits(t, m)
	s := screen(m)
	for _, want := range []string{"measured over", "capacity bands", "blocks · by line order", "stations · by line order", "platform tracks · TPJ", "trains/h"} {
		if !strings.Contains(s, want) {
			t.Errorf("occupancy tables lack %q:\n%s", want, s)
		}
	}
	// moving through the stations shows each one's platform tracks
	press(m, "tab")
	if m.st.oFocus != tableStations {
		t.Fatalf("focus %d after tab, want the stations", m.st.oFocus)
	}
	press(m, "j")
	if stn := m.st.selectedStation(); stn == "TPJ" || !strings.Contains(screen(m), "platform tracks · "+stn) {
		t.Errorf("platform tracks of %s not shown:\n%s", stn, screen(m))
	}
	press(m, "t")
	fits(t, m)
	if !strings.Contains(screen(m), "throats · by") {
		t.Errorf("t does not show the throats:\n%s", screen(m))
	}
	press(m, "c")
	if !strings.Contains(screen(m), "blocks · by occupied") {
		t.Errorf("c does not sort:\n%s", screen(m))
	}

	// back to the blocks, and a block on the schematic
	for m.st.oFocus != tableBlocks {
		press(m, "tab")
	}
	block := m.st.occTracks(tableBlocks)[0]
	press(m, "enter")
	if m.st.table || m.st.focus != m.st.trackID[block.Track] {
		t.Errorf("enter on %s: table %v, focus %q", block.Track, m.st.table, m.st.focus)
	}
	press(m, "esc")
	if m.st.focus != "" {
		t.Error("esc keeps the track picked out")
	}
}

func newCapacityModel(t *testing.T) *model {
	t.Helper()
	cfg := bandedConfig()
	cfg.UIC406 = &kpi.UIC406{PeakMin: 120, MaxSetupMin: 2, LineType: "mixed", Limits: map[string]kpi.Limits{
		"mixed": {PeakPct: 75, DailyPct: 60}, "node": {PeakPct: 75, DailyPct: 60},
	}, Efficiency: map[string]float64{"mixed": 0.7}}
	hello, msgs, r := recordingWithKPIs(t, cfg)
	d, err := schematic.Build(&hello.World)
	if err != nil {
		t.Fatal(err)
	}
	rep := newReplay(hello, msgs)
	m := newModel(d, rep)
	m.st.set(r, rep)
	m.name = "test-run"
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	return m
}

func TestCapacityIsTheDefaultMetric(t *testing.T) {
	m := newCapacityModel(t)
	press(m, "4")
	fits(t, m)
	s := screen(m)
	for _, want := range []string{"occupancy · capacity (UIC 406) · as run", "critical", "section", "node", "peak, by capacity band", "TPJ→PDKT", "line cap.", "/day usable", "IR"} {
		if !strings.Contains(s, want) {
			t.Errorf("capacity schematic lacks %q:\n%s", want, s)
		}
	}
	press(m, "p")
	if !strings.Contains(screen(m), "capacity (UIC 406) · as planned") {
		t.Errorf("p does not show the plan:\n%s", screen(m))
	}
	// m runs through the track metrics and back to capacity
	for _, want := range []string{"occupancy · occupied", "occupancy · standing", "occupancy · trains per hour", "occupancy · capacity"} {
		press(m, "m")
		if !strings.Contains(screen(m), want) {
			t.Errorf("after m, want %q:\n%s", want, screen(m))
		}
	}
}

func TestCapacityTable(t *testing.T) {
	m := newCapacityModel(t)
	press(m, "4", "v")
	fits(t, m)
	s := screen(m)
	for _, want := range []string{"capacity (UIC 406), peak 120 min", "run peak", "plan peak", "limit", "75/60%", "critical", "max/day", "usable/day", "IR max/day", "IR usable/day"} {
		if !strings.Contains(s, want) {
			t.Errorf("capacity tables lack %q:\n%s", want, s)
		}
	}
	if m.st.oFocus != tableCapacity {
		t.Fatalf("focus %d, want the capacity table first", m.st.oFocus)
	}
	press(m, "enter")
	if m.st.table || m.st.focus == "" {
		t.Errorf("enter on a group: table %v, focus %q", m.st.table, m.st.focus)
	}
}
