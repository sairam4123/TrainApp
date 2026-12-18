package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"trainapp/railway/kpi/report"
	"trainapp/visualization/schematic"
	"trainapp/visualization/tui"
)

// The occupancy page's default metric: UIC 406 capacity consumption, by
// line section, station and junction, as run or (p) as planned. The tracks
// are coloured by their group's peak, by the profile's capacity bands.

// hasCapacity is whether the report measures capacity consumption.
func (s *stats) hasCapacity() bool {
	return s.rep != nil && len(s.rep.Utilization.Capacity) > 0
}

// hasPlan is whether the report measures it as planned too.
func (s *stats) hasPlan() bool {
	return s.hasCapacity() && s.rep.Utilization.Capacity[0].Plan != nil
}

// metricName names the metric the schematic is coloured by.
func (s *stats) metricName() string {
	if s.capacity {
		return "capacity (UIC 406) · " + s.viewName()
	}
	return metrics[s.metric].name
}

// viewName is the capacity view shown: as run or as planned.
func (s *stats) viewName() string {
	if s.plan && s.hasPlan() {
		return "as planned"
	}
	return "as run"
}

// nextMetric moves to the next metric: capacity first, then the track
// metrics, round again.
func (s *stats) nextMetric() {
	switch {
	case s.capacity:
		s.capacity, s.metric = false, 0
	case s.metric == len(metrics)-1 && s.hasCapacity():
		s.capacity = true
	default:
		s.metric = (s.metric + 1) % len(metrics)
	}
}

// consumption is the group's figures in the view shown; nil if the view
// has none.
func (s *stats) consumption(g report.GroupCapacity) *report.Consumption {
	if s.plan && s.hasPlan() {
		return g.Plan
	}
	return &g.Run
}

// groups are the capacity groups some train used, in line order, or by
// peak in the view shown if the sort is not line order.
func (s *stats) groups() []report.GroupCapacity {
	var out []report.GroupCapacity
	for _, g := range s.rep.Utilization.Capacity {
		if g.Run.Trains > 0 || g.Plan != nil && g.Plan.Trains > 0 {
			out = append(out, g)
		}
	}
	if s.oSort != 0 {
		peak := func(g report.GroupCapacity) float64 {
			if c := s.consumption(g); c != nil {
				return c.PeakPct
			}
			return 0
		}
		slices.SortStableFunc(out, func(a, b report.GroupCapacity) int { return cmp.Compare(peak(b), peak(a)) })
	}
	return out
}

// group is the capacity group by name.
func (s *stats) group(name string) (report.GroupCapacity, bool) {
	for _, g := range s.rep.Utilization.Capacity {
		if g.Name == name {
			return g, true
		}
	}
	return report.GroupCapacity{}, false
}

// capColor is the colour of a consumption in percent, by the capacity
// bands.
func (s *stats) capColor(pctV float64) string { return s.occColor(pctV / 100) }

// capPct writes a consumption in percent, coloured.
func (s *stats) capPct(pctV float64) string {
	return colored(s.capColor(pctV), fmt.Sprintf("%.0f%%", pctV))
}

// capacityHeat colours each track some train used by its group's peak,
// and notes each station's on its code.
func (s *stats) capacityHeat() (map[string]schematic.Heat, map[string]schematic.Heat) {
	heat, notes := map[string]schematic.Heat{}, map[string]schematic.Heat{}
	for _, tu := range s.rep.Utilization.Tracks {
		id, ok := s.trackID[tu.Track]
		if !ok || tu.Entries == 0 || tu.Group == "" {
			continue
		}
		g, ok := s.group(tu.Group)
		if !ok {
			continue
		}
		c := s.consumption(g)
		if c == nil {
			continue
		}
		h := schematic.Heat{Color: s.capColor(c.PeakPct), Level: c.PeakPct / 100, Label: fmt.Sprintf("%.0f%%", c.PeakPct)}
		heat[id] = h
		if g.Kind == report.GroupStation {
			notes[g.Name] = h
		}
	}
	return heat, notes
}

// occHeat is what the occupancy schematic is coloured by: the tracks, and
// the stations' notes.
func (s *stats) occHeat() (map[string]schematic.Heat, map[string]schematic.Heat) {
	if s.rep != nil && s.capacity {
		return s.capacityHeat()
	}
	return s.heat(), nil
}

// limitText writes a group's limits, peak/daily; "—" without them.
func limitText(l *report.Limits) string {
	if l == nil {
		return "—"
	}
	return fmt.Sprintf("%.0f/%.0f%%", l.PeakPct, l.DailyPct)
}

// overMark marks a consumption over its limits.
func overMark(c *report.Consumption, l *report.Limits) string {
	if c != nil && c.Over(l) {
		return colored("203", "over")
	}
	return ""
}

// criticalPanel names the critical section and node, in the view shown:
// the peak against its limit, and when the peak window starts.
func (s *stats) criticalPanel() panel {
	u := s.rep.Utilization
	lines := []string{}
	for _, k := range []struct{ kind, name string }{{report.GroupSection, "section"}, {"node", "node"}} {
		g := s.critical(k.kind)
		if g == nil {
			lines = append(lines, tui.Figure(k.name, "—"))
			continue
		}
		c := s.consumption(*g)
		limit := ""
		if g.Limit != nil {
			limit = fmt.Sprintf(" of %.0f%%", g.Limit.PeakPct)
		}
		lines = append(lines,
			tui.Figure(k.name, g.Name),
			tui.Figure("  peak", s.capPct(c.PeakPct)+limit+" "+overMark(c, g.Limit)),
			tui.Figure("  from", clock(c.PeakFromMin)))
	}
	lines = append(lines, s.lineCapacityLines()...)
	return panel{title: fmt.Sprintf("critical · %s, peak %g min", s.viewName(), u.PeakMin), lines: lines}
}

// lineFigure is the line's capacity by consumption in the view shown.
func (s *stats) lineFigure() *report.LineFigure {
	lc := s.rep.Utilization.LineCapacity
	switch {
	case lc == nil:
		return nil
	case s.plan && s.hasPlan():
		return lc.Plan
	}
	return lc.Run
}

// lineCapacityLines are the line's capacity, the lowest section's, by
// consumption in the view shown and by IR's headway.
func (s *stats) lineCapacityLines() []string {
	lc := s.rep.Utilization.LineCapacity
	if lc == nil {
		return nil
	}
	var lines []string
	if f := s.lineFigure(); f != nil {
		lines = append(lines,
			tui.Figure("line cap.", fmt.Sprintf("%.0f/day usable (%.0f max)", f.UsablePerDay, f.PerDay)),
			tui.Figure("", fmt.Sprintf("%s/h · %s", perHour(f.UsablePerHour), f.Section)))
	}
	if f := lc.Headway; f != nil {
		lines = append(lines,
			tui.Figure("  IR", fmt.Sprintf("%.0f/day usable (%.0f max)", f.UsablePerDay, f.PerDay)),
			tui.Figure("", fmt.Sprintf("%s/h · %s", perHour(f.UsablePerHour), f.Section)))
	}
	return lines
}

// perHour writes trains an hour, to a tenth below 10.
func perHour(n float64) string {
	if n < 10 {
		return fmt.Sprintf("%.1f", n)
	}
	return fmt.Sprintf("%.0f", n)
}

// groupName is a group's name, with the block points a section runs
// through.
func groupName(g report.GroupCapacity) string {
	if len(g.Via) > 0 {
		return g.Name + " via " + strings.Join(g.Via, ", ")
	}
	return g.Name
}

// critical is the group of kind ("node" for stations and junctions) with
// the highest peak against its limit in the view shown; nil if none.
func (s *stats) critical(kind string) *report.GroupCapacity {
	u := s.rep.Utilization
	if !(s.plan && s.hasPlan()) {
		return u.Critical(kind)
	}
	// as planned: the same, by the plan's peak
	alt := u
	alt.Capacity = nil
	for _, g := range u.Capacity {
		g.Run = *g.Plan
		alt.Capacity = append(alt.Capacity, g)
	}
	c := alt.Critical(kind)
	if c == nil {
		return nil
	}
	g, _ := s.group(c.Name)
	return &g
}

// capacityKeyPanel is the colour key for capacity: the bands, with how
// many groups' peaks are in each.
func (s *stats) capacityKeyPanel() panel {
	u := s.rep.Utilization
	groups := s.groups()
	in := func(band int) int {
		n := 0
		for _, g := range groups {
			if c := s.consumption(g); c != nil && u.Band(c.PeakPct/100) == band {
				n++
			}
		}
		return n
	}
	var lines []string
	for i, b := range u.Bands {
		upTo := "+"
		if i+1 < len(u.Bands) {
			upTo = fmt.Sprintf("–%g", u.Bands[i+1].OverPct)
		}
		lines = append(lines, colored(cmp.Or(b.Color, rampColor(i, len(u.Bands))), "■ ")+fit(b.Name, 11)+fit(fmt.Sprintf("%g%s%%", b.OverPct, upTo), 9)+count(in(i), "group"))
	}
	if len(u.Bands) == 0 {
		for i := range rampSteps {
			lines = append(lines, colored(rampColor(i, rampSteps), "■ ")+fmt.Sprintf("%d–%d%%", 100*i/rampSteps, 100*(i+1)/rampSteps))
		}
	}
	return panel{title: "peak, by capacity band", lines: append(lines, dim.Render("─ not used"))}
}

func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// capacitySide is the boxes beside the schematic for capacity: the key,
// the critical groups, and the groups' peaks.
func (s *stats) capacitySide(w, h int) []string {
	var out []string
	for _, p := range []panel{s.capacityKeyPanel(), s.criticalPanel()} {
		out = append(out, p.draw(w, len(p.lines)+2)...)
	}
	widths := []int{max(w-24, 8), 6, 6, 8}
	right := []bool{false, true, true, true}
	t := table{header: cols(widths, right, " group", "peak", "daily", ""), empty: " no groups"}
	for _, g := range s.groups() {
		c := s.consumption(g)
		if c == nil {
			continue
		}
		t.rows = append(t.rows, cols(widths, right, " "+g.Name, s.capPct(c.PeakPct), fmt.Sprintf("%.0f%%", c.DailyPct), overMark(c, g.Limit)))
	}
	off := 0
	rest := h - len(out)
	if h <= 0 {
		rest = 0
	} else if rest < 4 {
		return out[:h]
	}
	return append(out, tableBox("capacity · "+s.viewName(), t, -1, false, &off, w, rest)...)
}

// capacityTable is a row per group: its peak and daily consumption as run
// and as planned, against its limits, and the most trains it could carry:
// from its consumption in the view shown, and for sections IR's figure.
func (s *stats) capacityTable() table {
	widths := []int{18, 9, 7, 15, 7, 7, 7, 10, 11}
	right := []bool{false, false, true, false, true, true, true, true, true}
	maxW := []int{9, 11, 5, 11, 14}
	maxR := []bool{true, true, true, true, true}
	t := table{header: cols(widths, right, " group", "kind", "trains", "run peak", "", "from", "daily", "plan peak", "plan daily") + "  " + fit("limit", 13) +
		cols(maxW, maxR, "max/day", "usable/day", "/h", "IR max/day", "IR usable/day"), empty: " no groups"}
	for _, g := range s.groups() {
		plan := []string{"—", "—"}
		if g.Plan != nil {
			plan = []string{s.capPct(g.Plan.PeakPct), fmt.Sprintf("%.0f%%", g.Plan.DailyPct)}
		}
		over := overMark(&g.Run, g.Limit)
		if over == "" {
			over = overMark(g.Plan, g.Limit)
		}
		mx := []string{"—", "—", "—", "", ""}
		if c := s.consumption(g); c != nil && c.Max != nil {
			mx[0], mx[1], mx[2] = fmt.Sprintf("%.0f", c.Max.PerDay), fmt.Sprintf("%.0f", c.Max.UsablePerDay), perHour(c.Max.PerHour)
		}
		if h := g.Headway; h != nil {
			mx[3], mx[4] = fmt.Sprintf("%.0f", h.PerDay), fmt.Sprintf("%.0f", h.UsablePerDay)
		} else if g.Kind == report.GroupSection {
			mx[3], mx[4] = "—", "—"
		}
		t.rows = append(t.rows, cols(widths, right, " "+groupName(g), g.Kind, fmt.Sprint(g.Run.Trains),
			bar(g.Run.PeakPct/100, 13, s.capColor(g.Run.PeakPct)), s.capPct(g.Run.PeakPct), clock(g.Run.PeakFromMin),
			fmt.Sprintf("%.0f%%", g.Run.DailyPct), plan[0], plan[1])+"  "+fit(limitText(g.Limit), 8)+" "+fit(over, 4)+
			cols(maxW, maxR, mx...))
		t.faint = append(t.faint, g.Run.Trains == 0)
	}
	return t
}

// showGroup goes to the schematic on the group's first track a train used.
func (m *model) showGroup(g report.GroupCapacity) {
	for _, tr := range g.Tracks {
		for _, tu := range m.st.rep.Utilization.Tracks {
			if tu.Track == tr && tu.Entries > 0 {
				m.showTrack(m.st.trackID[tr])
				return
			}
		}
	}
}
