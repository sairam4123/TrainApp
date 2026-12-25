package kpi

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// Print writes the report for a person to read, headed by title.
func Print(w io.Writer, title string, r *Report) error {
	u := r.Utilization
	fmt.Fprintf(w, "KPIs, %s: %d/%d trains finished, t=%.1f-%.1f\n", title, r.Finished, r.Trains, u.FromMin, u.ToMin)
	if r.StartMin != nil {
		behind := 0.0
		for _, t := range r.PerTrain {
			if t.StartDelayMin != nil && t.DelayMin != nil {
				behind += *t.StartDelayMin
			}
		}
		fmt.Fprintf(w, "  only from t=%.1f on, where the run was started; left out: %.1f min of delay the trains had by then, and %s that had finished\n",
			*r.StartMin, behind, count(r.FinishedBefore, "train"))
	}
	if len(r.Unfinished) > 0 {
		fmt.Fprintf(w, "  not finished, left out of delay: %s\n", strings.Join(r.Unfinished, ", "))
	}
	printStats(w, "delay against free running", r.Delay)
	printStats(w, "lateness against the timetable", r.Lateness)
	if d := r.Disruption; d != nil {
		fmt.Fprintf(w, "  disruptions: %.1f min primary delay, %.1f min reactionary\n", d.PrimaryMin, d.ReactionaryMin)
	}
	fmt.Fprintf(w, "  waits: %.1f min in all", r.WaitMin)
	if lw := r.LongestWait; lw != nil {
		fmt.Fprintf(w, "; longest %s %.1f min at %s (%s, from t=%.1f)", lw.Train, lw.Min, lw.At, lw.Kind, lw.FromMin)
	}
	fmt.Fprintln(w)
	if r.Holds > 0 || r.PlatformChanges > 0 {
		fmt.Fprintf(w, "  precedence: %s lasting %.1f min in all, %s\n", count(r.Holds, "hold"), r.HeldMin, count(r.PlatformChanges, "platform change"))
	}
	b := u.Blocks
	fmt.Fprintf(w, "  blocks: %.0f%% occupied on average (%.0f-%.0f%%), %.1f%% standing (%.1f min in section)\n",
		100*b.MeanOccupancy, 100*b.MinOccupancy, 100*b.MaxOccupancy, 100*b.MeanStanding, b.StandingMin)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "    block\toccupied\trunning\tstanding\ttrains/h\t")
	if len(u.Bands) > 0 {
		fmt.Fprint(tw, "band\t")
	}
	fmt.Fprintln(tw)
	for _, tu := range u.Tracks {
		if tu.Kind != KindBlock || tu.Entries == 0 {
			continue
		}
		fmt.Fprintf(tw, "    %s\t%.0f%%\t%.0f%%\t%.1f%%\t%.1f\t", tu.Track, 100*tu.Occupancy, 100*tu.Running, 100*tu.Standing, tu.TrainsPerHour)
		if len(u.Bands) > 0 {
			name := "-"
			if b := u.Band(tu.Occupancy); b >= 0 {
				name = u.Bands[b].Name
			}
			fmt.Fprint(tw, name+"\t")
		}
		fmt.Fprintln(tw)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	parts := make([]string, len(u.Stations))
	for i, su := range u.Stations {
		parts[i] = fmt.Sprintf("%s %.0f%%", su.Stn, 100*su.Occupancy)
	}
	if _, err := fmt.Fprintf(w, "  platform tracks occupied: %s\n", strings.Join(parts, ", ")); err != nil {
		return err
	}
	if err := printCapacity(w, u); err != nil {
		return err
	}
	return printStations(w, r.StationDelays)
}

// printCapacity is the UIC 406 capacity consumption of each group the
// trains used, as run and as planned, against its limits.
func printCapacity(w io.Writer, u Utilization) error {
	if len(u.Capacity) == 0 {
		return nil
	}
	fmt.Fprintf(w, "  capacity consumption (UIC 406), peak %g min and daily:\n", u.PeakMin)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "    group\tkind\ttrains\trun peak\tfrom\trun daily\tplan peak\tplan daily\tlimit\t\trun max/usable\tplan max/usable\tIR max/usable\t")
	for _, g := range u.Capacity {
		if g.Run.Trains == 0 && (g.Plan == nil || g.Plan.Trains == 0) {
			continue
		}
		plan := "-\t-"
		if g.Plan != nil {
			plan = fmt.Sprintf("%.0f%%\t%.0f%%", g.Plan.PeakPct, g.Plan.DailyPct)
		}
		limit, over := "-", ""
		if g.Limit != nil {
			limit = fmt.Sprintf("%.0f/%.0f%%", g.Limit.PeakPct, g.Limit.DailyPct)
			if g.Run.Over(g.Limit) || g.Plan != nil && g.Plan.Over(g.Limit) {
				over = "over"
			}
		}
		planMax, ir := "-", "-"
		if g.Plan != nil {
			planMax = perDay(g.Plan.Max)
		}
		if g.Headway != nil {
			ir = perDay(&g.Headway.MaxCapacity)
		}
		name := g.Name
		if len(g.Via) > 0 {
			name += " via " + strings.Join(g.Via, ", ")
		}
		fmt.Fprintf(tw, "    %s\t%s\t%d\t%.0f%%\t%s\t%.0f%%\t%s\t%s\t%s\t%s\t%s\t%s\t\n",
			name, g.Kind, g.Run.Trains, g.Run.PeakPct, clock(g.Run.PeakFromMin), g.Run.DailyPct, plan, limit, over,
			perDay(g.Run.Max), planMax, ir)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	lc := u.LineCapacity
	if lc == nil {
		return nil
	}
	fmt.Fprintln(w, "  line capacity, trains a day usable (max), the lowest section:")
	for _, f := range []struct {
		label string
		fig   *LineFigure
	}{{"as run (UIC 406)", lc.Run}, {"as planned (UIC 406)", lc.Plan}, {"IR headway", lc.Headway}} {
		if f.fig != nil {
			fmt.Fprintf(w, "    %-21s %.0f/day (%.0f max), %.1f/h  %s\n", f.label, f.fig.UsablePerDay, f.fig.PerDay, f.fig.UsablePerHour, f.fig.Section)
		}
	}
	return nil
}

// perDay is a maximum capacity as max/usable trains a day, - if none.
func perDay(m *MaxCapacity) string {
	if m == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f/%.0f", m.PerDay, m.UsablePerDay)
}

// clock is a time in minutes from midnight as hh:mm, past a day as +1d.
func clock(min float64) string {
	m := int(min + 0.5)
	s := fmt.Sprintf("%02d:%02d", m/60%24, m%60)
	if d := m / 1440; d > 0 {
		s += fmt.Sprintf("+%dd", d)
	}
	return s
}

// printStations is the delay at each station: how many calls were on time,
// how late they were, and the delay gained on the way there and standing
// there.
func printStations(w io.Writer, stations []StationDelay) error {
	if len(stations) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "    station\tcalls\t")
	for _, p := range stations[0].Punctual {
		fmt.Fprintf(tw, "≤%g min\t", p.WithinMin)
	}
	fmt.Fprintln(tw, "mean\tworst\tgained before\tgained at\t")
	for _, sd := range stations {
		fmt.Fprintf(tw, "    %s\t%d\t", sd.Stn, sd.Calls)
		for _, p := range sd.Punctual {
			fmt.Fprintf(tw, "%.0f%%\t", 100*p.Share)
		}
		fmt.Fprintf(tw, "%.1f\t%.1f\t%.1f\t%.1f\t\n", sd.MeanMin, sd.WorstMin, sd.ApproachMin, sd.StationMin)
	}
	fmt.Fprintln(w, "  delay at the stations, in minutes against free running:")
	return tw.Flush()
}

func printStats(w io.Writer, name string, st *Stats) {
	if st == nil {
		return
	}
	fmt.Fprintf(w, "  %s: %.1f min in all, %.1f a train, %.1f priority-weighted", name, st.TotalMin, st.MeanMin, st.WeightedMeanMin)
	if st.Worst != "" {
		fmt.Fprintf(w, "; worst %s %.1f min", st.Worst, st.WorstMin)
	}
	fmt.Fprintln(w)
	if len(st.Punctual) == 0 {
		return
	}
	parts := make([]string, len(st.Punctual))
	for i, p := range st.Punctual {
		parts[i] = fmt.Sprintf("%.0f%% within %g min", 100*p.Share, p.WithinMin)
	}
	fmt.Fprintf(w, "    punctual: %s\n", strings.Join(parts, ", "))
}

// WriteJSON writes v (a report, or reports keyed by name) as indented JSON.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}
