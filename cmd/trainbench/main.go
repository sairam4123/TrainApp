// Command trainbench runs benchmark scenarios under several precedence rules
// and prints their KPIs side by side.
//
//	trainbench [-rules thresholds,weighted,off] [scenario.json ...]
//	trainbench -against old-bench.json [scenario.json ...]   ... and the change since
//	trainbench -diff old-bench.json new-bench.json           compare two runs' files only
//
// With no scenarios it runs every scenarios/*.json; see package scenario for
// the file format. Each rule replaces the profile's precedence rule; "off"
// runs without precedence.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
	"trainapp/railway/kpi"
	"trainapp/railway/kpi/report"
	"trainapp/railway/ops"
	"trainapp/railway/scenario"
	"trainapp/railway/sim"
	"trainapp/visualization/compare"
	"trainapp/worlds"
)

// bench is a scenario to run, with its free-running times.
type bench struct {
	*scenario.Scenario
	free map[string]kpi.FreeRun
}

// setup builds a fresh world, trains and profile for one run, with the rule
// in place of the profile's ("" keeps it). The trains are as planned, with
// no disruptions.
func (sc *bench) setup(rule string) (*sim.Sim, []*ops.Train, error) {
	w, err := worlds.Load(sc.WorldName())
	if err != nil {
		return nil, nil, err
	}
	trains, err := ops.LoadTrains(sc.SchedulePath())
	if err != nil {
		return nil, nil, err
	}
	s := &sim.Sim{}
	s.SetWorld(w)
	sc.Configure(s)
	if p := sc.ProfilePath(); p != "" {
		if s.Priorities, err = sim.LoadPriorityConfig(p); err != nil {
			return nil, nil, err
		}
	}
	if err := scenario.ApplyRule(s.Priorities, rule); err != nil {
		return nil, nil, err
	}
	return s, trains, nil
}

// freeRunning works out the scenario's free-running times.
func (sc *bench) freeRunning() error {
	s, trains, err := sc.setup("")
	if err != nil {
		return err
	}
	sc.free, err = kpi.FreeRunning(s.World(), s.Priorities, trains)
	return err
}

// result is one scenario run under one rule, as the -out file has it.
type result = report.BenchRun

func (sc *bench) run(rule, logDir string) result {
	r := result{Scenario: sc.Name, Rule: rule}
	start := time.Now()
	rep, err := sc.runReport(rule, filepath.Join(logDir, sc.Name+"-"+rule))
	if err != nil {
		r.Err = err.Error()
	}
	r.Report, r.WallSec = rep, time.Since(start).Seconds()
	return r
}

func (sc *bench) runReport(rule, outputDir string) (*kpi.Report, error) {
	s, trains, err := sc.setup(rule)
	if err != nil {
		return nil, err
	}
	if err := ops.ApplyDisruptions(trains, sc.Disruptions); err != nil {
		return nil, err
	}
	cfg, err := kpi.ConfigOf(s.Priorities)
	if err != nil {
		return nil, err
	}
	s.OutputDir = outputDir
	for _, t := range trains {
		if err := s.AddTrain(t); err != nil {
			return nil, err
		}
	}
	if err := s.Init(); err != nil {
		return nil, err
	}
	coll := kpi.NewCollector()
	s.Observer = coll
	runErr := s.Run()
	return kpi.Compute(s, coll, kpi.Options{Config: cfg, Free: sc.free, Disruptions: sc.Disruptions}), runErr
}

func main() {
	rules := flag.String("rules", "thresholds,weighted,off", "precedence rules to run each scenario under, comma-separated: a hold rule's name, or off")
	outPath := flag.String("out", "logs/bench.json", "also write every run's KPIs to this file (JSON); empty for none")
	logDir := flag.String("logs", "logs/bench", "directory for the runs' logs, one subdirectory per run")
	jobs := flag.Int("j", runtime.NumCPU(), "runs to do at once")
	against := flag.String("against", "", "a bench file written earlier (-out, or traindemo's baseline) to compare the runs with, row by row")
	diff := flag.Bool("diff", false, "compare two bench files, old.json new.json, without running anything")
	flag.Parse()

	if *diff {
		if flag.NArg() != 2 {
			log.Fatal("usage: trainbench -diff old.json new.json")
		}
		old, err := report.ReadBench(flag.Arg(0))
		if err != nil {
			log.Fatal(err)
		}
		new, err := report.ReadBench(flag.Arg(1))
		if err != nil {
			log.Fatal(err)
		}
		if err := printDiff(os.Stdout, flag.Arg(0), compare.Bench(old, new)); err != nil {
			log.Fatal(err)
		}
		return
	}
	var old []result
	if *against != "" {
		var err error
		if old, err = report.ReadBench(*against); err != nil {
			log.Fatal(err)
		}
	}

	var scenarios []*bench
	var loaded []*scenario.Scenario
	var err error
	if flag.NArg() == 0 {
		if loaded, err = scenario.LoadDir("scenarios"); err != nil {
			log.Fatal(err)
		}
	}
	for _, p := range flag.Args() {
		sc, err := scenario.Load(p)
		if err != nil {
			log.Fatal(err)
		}
		loaded = append(loaded, sc)
	}
	for _, sc := range loaded {
		scenarios = append(scenarios, &bench{Scenario: sc})
	}
	ruleList := strings.Split(*rules, ",")

	sem := make(chan struct{}, max(*jobs, 1))
	parallel := func(n int, do func(i int)) {
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				sem <- struct{}{}
				defer func() { <-sem }()
				do(i)
			})
		}
		wg.Wait()
	}

	freeErrs := make([]error, len(scenarios))
	parallel(len(scenarios), func(i int) {
		if err := scenarios[i].freeRunning(); err != nil {
			freeErrs[i] = fmt.Errorf("%s: free running: %w", scenarios[i].Name, err)
		}
	})
	if err := errors.Join(freeErrs...); err != nil {
		log.Print(err)
	}

	results := make([]result, len(scenarios)*len(ruleList))
	parallel(len(results), func(i int) {
		sc, rule := scenarios[i/len(ruleList)], ruleList[i%len(ruleList)]
		results[i] = sc.run(rule, *logDir)
		fmt.Fprintf(os.Stderr, "%s, %s: done in %.1fs\n", sc.Name, rule, results[i].WallSec)
	})

	if err := printTable(os.Stdout, results); err != nil {
		log.Fatal(err)
	}
	if *outPath != "" {
		f, err := os.Create(*outPath)
		if err != nil {
			log.Fatal(err)
		}
		if err := errors.Join(report.WriteBench(f, results), f.Close()); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("\nKPIs written to %s\n", *outPath)
	}
	if old != nil {
		fmt.Println()
		if err := printDiff(os.Stdout, *against, compare.Bench(old, results)); err != nil {
			log.Fatal(err)
		}
	}
}

// diffColumns are the figures printDiff shows, as in printTable; on time is
// the widest threshold's.
var diffColumns = []struct{ key, head string }{
	{"finished", "done"}, {"delay_total", "delay"}, {"delay_mean", "mean"}, {"delay_weighted", "weighted"}, {"on_time", "punctual"},
	{"reactionary", "reactionary"}, {"wait_total", "wait"}, {"holds", "holds"}, {"block_occ_mean", "block occ"}, {"cap_section_peak", "critical section"}, {"cap_node_peak", "critical node"}, {"line_cap_run", "line capacity"}, {"standing", "in section"}, {"wall", "wall"},
}

// printDiff prints the runs in both files a row each: each figure in the
// new run, with its change since the old; then the runs in one file only.
// On a terminal, a change is green where it is better and red where worse.
func printDiff(w *os.File, oldPath string, d compare.BenchDiff) error {
	color := isTerminal(w)
	paint := func(text string, verdict int) string {
		if !color {
			return text
		}
		// every cell's codes are as long, not to throw the columns out
		code := map[int]string{1: "32", -1: "31", 0: "39"}[verdict]
		return "\x1b[" + code + "m" + text + "\x1b[39m"
	}
	fmt.Fprintf(w, "against %s: Δ is this run less that one; — where it does not compare (other trains) or a run has no figure\n", oldPath)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	heads := []string{"scenario", "rule", "trains"}
	for _, c := range diffColumns {
		heads = append(heads, c.head, "Δ")
	}
	fmt.Fprintln(tw, strings.Join(heads, "\t")+"\t")
	for _, p := range d.Pairs {
		row := []string{p.Scenario, p.Rule, p.Kind.String()}
		if p.Figures == nil {
			row[2] = "error: " + cmp.Or(p.New.Err, p.Old.Err, "no report")
			fmt.Fprintln(tw, strings.Join(row, "\t")+"\t")
			continue
		}
		for _, c := range diffColumns {
			f, ok := diffFigure(p.Figures, c.key)
			if !ok {
				row = append(row, "-", paint("-", 0))
				continue
			}
			row = append(row, f.Text(1), paint(f.DeltaText(1), f.Verdict(1)))
		}
		fmt.Fprintln(tw, strings.Join(row, "\t")+"\t")
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, only := range []struct {
		what string
		runs []result
	}{{"only in " + oldPath, d.OnlyOld}, {"only in this run", d.OnlyNew}} {
		if len(only.runs) == 0 {
			continue
		}
		var names []string
		for _, r := range only.runs {
			names = append(names, r.Scenario+" "+compare.RuleLabel(r.Rule))
		}
		fmt.Fprintf(w, "%s: %s\n", only.what, strings.Join(names, ", "))
	}
	return nil
}

// diffFigure finds a column's figure; "on_time" is the widest threshold's.
func diffFigure(figs []compare.Figure, key string) (compare.Figure, bool) {
	if key != "on_time" {
		return compare.Find(figs, key)
	}
	var last compare.Figure
	found := false
	for _, f := range figs {
		if strings.HasPrefix(f.Key, "on_time_") {
			last, found = f, true
		}
	}
	return last, found
}

// isTerminal reports whether f is a terminal, to colour the changes, unless
// NO_COLOR is set.
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
}

// printTable prints one row per run.
func printTable(w *os.File, results []result) error {
	var within []string
	for _, r := range results {
		if r.Report != nil && r.Report.Delay != nil {
			for _, p := range r.Report.Delay.Punctual {
				within = append(within, fmt.Sprintf("%g", p.WithinMin))
			}
			break
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintf(tw, "scenario\trule\tdone\tdelay\tmean\tweighted\tpunctual <=%s\treactionary\tworst\twait\tlongest wait\tholds\tblock occ\tcritical section run/plan\tcritical node run/plan\tline capacity run/plan/IR\tin section\twall\t\n",
		strings.Join(within, "/"))
	for _, r := range results {
		rep := r.Report
		if rep == nil {
			fmt.Fprintf(tw, "%s\t%s\terror: %s\t\n", r.Scenario, r.Rule, r.Err)
			continue
		}
		row := []string{r.Scenario, r.Rule, fmt.Sprintf("%d/%d", rep.Finished, rep.Trains)}
		if d := rep.Delay; d != nil {
			var shares []string
			for _, p := range d.Punctual {
				shares = append(shares, fmt.Sprintf("%.0f", 100*p.Share))
			}
			worst := "-"
			if d.Worst != "" {
				worst = fmt.Sprintf("%s %.1f", d.Worst, d.WorstMin)
			}
			row = append(row, fmt.Sprintf("%.1f", d.TotalMin), fmt.Sprintf("%.1f", d.MeanMin), fmt.Sprintf("%.1f", d.WeightedMeanMin),
				strings.Join(shares, "/")+"%", reactionary(rep), worst)
		} else {
			row = append(row, "-", "-", "-", "-", "-", "-")
		}
		longest := "-"
		if lw := rep.LongestWait; lw != nil {
			longest = fmt.Sprintf("%s %.1f@%s", lw.Train, lw.Min, lw.At)
		}
		b := rep.Utilization.Blocks
		row = append(row, fmt.Sprintf("%.1f", rep.WaitMin), longest, fmt.Sprint(rep.Holds),
			fmt.Sprintf("%.0f%%", 100*b.MeanOccupancy), critical(rep, report.GroupSection), critical(rep, "node"), lineCapacity(rep),
			fmt.Sprintf("%.1f", b.StandingMin), fmt.Sprintf("%.1fs", r.WallSec))
		if r.Err != "" {
			row = append(row, "error: "+r.Err)
		}
		fmt.Fprintln(tw, strings.Join(row, "\t")+"\t")
	}
	return tw.Flush()
}

// critical is the UIC 406 critical group of kind ("node" for stations
// and junctions): its name and peak as run and as planned; "-" without
// capacity.
func critical(rep *kpi.Report, kind string) string {
	g := rep.Utilization.Critical(kind)
	if g == nil {
		return "-"
	}
	plan := "-"
	if g.Plan != nil {
		plan = fmt.Sprintf("%.0f", g.Plan.PeakPct)
	}
	return fmt.Sprintf("%s %.0f/%s%%", g.Name, g.Run.PeakPct, plan)
}

// lineCapacity is the line's usable trains a day by consumption as run
// and as planned, and by IR's headway, with the section that sets the
// first; "-" without capacity.
func lineCapacity(rep *kpi.Report) string {
	lc := rep.Utilization.LineCapacity
	if lc == nil {
		return "-"
	}
	fig := func(f *report.LineFigure) string {
		if f == nil {
			return "-"
		}
		return fmt.Sprintf("%.0f", f.UsablePerDay)
	}
	s := fig(lc.Run) + "/" + fig(lc.Plan) + "/" + fig(lc.Headway)
	if lc.Run != nil {
		s += " " + lc.Run.Section
	}
	return s
}

func reactionary(rep *kpi.Report) string {
	if rep.Disruption == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f", rep.Disruption.ReactionaryMin)
}
