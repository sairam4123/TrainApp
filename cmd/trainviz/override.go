package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"trainapp/visualization/bin"
	"trainapp/visualization/branch"
	"trainapp/visualization/tui"
	"trainapp/visualization/vizproto"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Overriding a decision of a recorded run, and running on from there (see
// visualization/branch): trainviz override, and a in the replay viewer.

const buildTrainapp = "make build-trainapp"

// branchFlags say what a recording is a run of, and with what to run it.
type branchFlags struct{ scenario, rule, bin *string }

func addBranchFlags(fs *flag.FlagSet) branchFlags {
	return branchFlags{
		scenario: fs.String("scenario", "", "the scenario file the recording is a run of, to override its decisions; empty to go by its name: sl-6-profile.ndjson is scenarios/sl-6.json"),
		rule:     fs.String("rule", "", "with -scenario, the precedence rule it was run under (trainapp -rule)"),
		bin:      fs.String("bin", "", "folder trainapp is in; empty for next to this command, dist/ or $PATH"),
	}
}

func (b branchFlags) open(rec string) (*branch.Set, error) {
	trainapp, err := bin.Find("trainapp", *b.bin, buildTrainapp)
	if err != nil {
		return nil, err
	}
	return branch.Open(rec, *b.scenario, *b.rule, trainapp)
}

func overrideMain(args []string) {
	fs := flag.NewFlagSet("trainviz override", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), `usage: trainviz override run.ndjson                              list its decisions, and the branches made
       trainviz override run.ndjson -decision ID                 list what else could be done there
       trainviz override run.ndjson -decision ID ACTION          do it, and compare
       trainviz override run.ndjson -train N -at T [ACTION]      the same where no decision was made
ACTION is one of -release, -hold-for N, -pf N and -disable.`)
		fs.PrintDefaults()
	}
	decision := fs.String("decision", "", "the decision to override, by its id")
	at := fs.Float64("at", -1, "with -train, when, in sim minutes; with -decision, which one if it was made more than once: the nearest")
	train := fs.String("train", "", "the train to act on where no decision was made")
	station := fs.String("station", "", "with -train, the station to hold it at or choose its platform at; empty for where it stands and its next")
	rel := fs.Bool("release", false, "let the train go; for a deferral, hold it where it was let go")
	holdFor := fs.String("hold-for", "", "hold the train until this one has left")
	pf := fs.String("pf", "", "give the train this platform")
	disable := fs.Bool("disable", false, "never hold or move the train, for the rest of the run")
	width := fs.Int("width", 120, "width of the comparison in columns")
	bf := addBranchFlags(fs)
	// the recording may come first
	var rec string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		rec, args = args[0], args[1:]
	}
	fs.Parse(args)
	if rec == "" && fs.NArg() > 0 {
		rec = fs.Arg(0)
	} else if fs.NArg() > 0 {
		rec = ""
	}
	if rec == "" || (*decision != "" && *train != "") || (*train != "" && *at < 0) {
		fs.Usage()
		os.Exit(2)
	}
	var want []string
	if *rel {
		want = append(want, "-release")
	}
	if *holdFor != "" {
		want = append(want, "-hold-for "+*holdFor)
	}
	if *pf != "" {
		want = append(want, "-pf "+*pf)
	}
	if *disable {
		want = append(want, "-disable")
	}
	if len(want) > 1 {
		log.Fatalf("one action at a time: %s", strings.Join(want, ", "))
	}

	set, err := bf.open(rec)
	if err != nil {
		log.Fatal(err)
	}
	hello, msgs, err := branch.Read(rec)
	if err != nil {
		log.Fatal(err)
	}
	var choices []branch.Choice
	switch {
	case *decision != "":
		d, n := findDecision(msgs, *decision, *at)
		if n == 0 {
			log.Fatalf("the run made no decision %s: list them with trainviz override %s", *decision, rec)
		}
		if n > 1 && *at < 0 {
			fmt.Printf("%s was made %d times: this is the first, at t=%.2f; -at picks another\n", d.ID, n, d.Since)
		}
		fmt.Printf("t=%.2f %s %s\n", d.Since, d.Train, decisionSummary(d))
		choices = branch.ForDecision(&hello.World, msgs, d)
	case *train != "":
		if hello.World.Train(*train) == nil {
			log.Fatalf("no train %s in %s", *train, rec)
		}
		if choices = branch.ForTrain(&hello.World, msgs, *train, *at, *station); len(choices) == 0 {
			log.Fatalf("nothing can be done with %s at t=%.2f: it has finished, or does not call at %s after that", *train, *at, tui.ValueOr(*station, "any station"))
		}
	case len(want) > 0:
		log.Fatal("say what to override: -decision, or -train and -at")
	default:
		listDecisions(set, msgs)
		return
	}
	if len(want) == 0 {
		w := 0
		for _, c := range choices {
			w = max(w, ansi.StringWidth(c.Flag))
		}
		for _, c := range choices {
			fmt.Printf("  %s  %s\n", fit(c.Flag, w), c.Text)
		}
		return
	}
	i := slices.IndexFunc(choices, func(c branch.Choice) bool { return c.Flag == want[0] })
	if i < 0 {
		log.Fatalf("%s cannot be done there: leave it out to see what can", want[0])
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	made, err := set.Make(ctx, choices[i].Fork, func(what string) { fmt.Println(what + "…") })
	if err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(exitInterrupted)
		}
		log.Fatal(err)
	}
	if made.Warning != "" {
		fmt.Println("warning: " + made.Warning)
	}
	fmt.Println()
	for _, r := range made.Results() {
		fmt.Println(r)
	}
	fmt.Printf("\n%s against %s, unchanged:\n\n", made.Rec, made.BaseRec)
	compareMain([]string{"-print", "-width", fmt.Sprint(*width), made.BaseRec, made.Rec})
}

// findDecision is the decision with the id, the one made nearest to at if it
// was made more than once (the first if at < 0), and how many there are.
func findDecision(msgs []vizproto.Message, id string, at float64) (vizproto.DecisionMsg, int) {
	var out vizproto.DecisionMsg
	n := 0
	for _, d := range branch.Decisions(msgs) {
		if d.ID != id {
			continue
		}
		if n == 0 || (at >= 0 && abs64(d.Since-at) < abs64(out.Since-at)) {
			out = d
		}
		n++
	}
	return out, n
}

func listDecisions(set *branch.Set, msgs []vizproto.Message) {
	ds := branch.Decisions(msgs)
	if len(ds) == 0 {
		fmt.Println("the run made no decisions: act on a train with -train and -at")
	}
	for _, d := range ds {
		fmt.Printf("t=%8.2f  %-28s %s %s\n", d.Since, d.ID, d.Train, decisionSummary(d))
	}
	bs := set.Branches()
	if len(bs) == 0 {
		return
	}
	fmt.Println("\nbranches:")
	for _, b := range bs {
		line := fmt.Sprintf("  %-4s %s", b.ID, b.Title)
		if b.Parent != "" {
			line += ", from " + b.Parent
		}
		var became []string
		for _, o := range b.Overrides {
			if t := o.OutcomeText(); t != "" && !slices.Contains(became, t) {
				became = append(became, t)
			}
		}
		if b.Failed != "" {
			became = []string{"the run failed"}
		}
		line += ": " + strings.Join(became, ", ")
		if set.Stale(b) {
			line += " (stale: the scenario or the run has changed since)"
		}
		fmt.Printf("%s\n       trainviz compare %s %s\n", line, set.BaseOf(b), set.RecOf(b.ID))
	}
}

// overrider is the viewer's side of it: the choices panel, and the branch
// being run.
type overrider struct {
	open func() (*branch.Set, error) // nil if the recording's file is not known
	exe  string                      // this command, to open the comparison with

	title   string // the choices panel's, "" if it does not show
	choices []branch.Choice
	sel     int
	off     int

	cancel context.CancelFunc // set while a branch runs
	what   string             // what is being run
	stage  string
	msgs   chan tea.Msg
}

type (
	branchStageMsg string
	branchDoneMsg  struct {
		made *branch.Made
		err  error
	}
	compareDoneMsg struct{ err error }
)

func (o *overrider) showing() bool { return o.title != "" }
func (o *overrider) running() bool { return o.cancel != nil }

func (o *overrider) close() { o.title, o.choices = "", nil }

// next waits for the running branch's next message.
func (o *overrider) next() tea.Cmd {
	msgs := o.msgs
	return func() tea.Msg { return <-msgs }
}

// askOverride opens the choices for the picked decision or, with none, for
// the selected train now.
func (m *model) askOverride() {
	o := &m.over
	switch {
	case o.open == nil:
		m.note = "overriding needs the recording's file (trainviz replay)"
		return
	case o.running():
		m.note = "one override at a time: ctrl+x stops the one running"
		return
	}
	m.playing = false
	w, msgs := m.rep.world, m.rep.msgs
	var title string
	var choices []branch.Choice
	if d, ok := m.pickedDecision(); ok {
		title = fmt.Sprintf("override · t=%.2f %s %s", d.Since, d.Train, decisionSummary(d))
		choices = branch.ForDecision(w, msgs, d)
	} else if t := m.selectedTrain(); t != "" {
		title = fmt.Sprintf("override · %s at t=%.2f", t, m.rep.t)
		if choices = branch.ForTrain(w, msgs, t, m.rep.t, ""); len(choices) == 0 {
			m.note = t + " has finished"
			return
		}
	} else {
		m.note = "pick a decision (d, then enter or ↑↓), or select a train with tab first"
		return
	}
	if _, err := o.open(); err != nil {
		m.note = err.Error()
		return
	}
	o.title, o.choices, o.sel, o.off = title, choices, 0, 0
}

// overrideKey takes the keys while the choices show.
func (m *model) overrideKey(key string) tea.Cmd {
	o := &m.over
	switch key {
	case "esc", "a", "q":
		o.close()
	case "ctrl+c":
		m.interrupted = true
		return tea.Quit
	case "enter":
		c := o.choices[o.sel]
		o.close()
		return m.startOverride(c.Fork)
	default:
		tableMove(key, &o.sel, len(o.choices), m.pageRows())
	}
	return nil
}

func (m *model) startOverride(f branch.Fork) tea.Cmd {
	o := &m.over
	set, err := o.open()
	if err != nil {
		m.note = err.Error()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	msgs := make(chan tea.Msg, 8) // more than a branch sends
	o.cancel, o.what, o.stage, o.msgs = cancel, f.Title, "", msgs
	go func() {
		made, err := set.Make(ctx, f, func(what string) {
			select {
			case msgs <- branchStageMsg(what):
			default: // nobody is reading any more
			}
		})
		msgs <- branchDoneMsg{made, err}
	}()
	return o.next()
}

// overrideUpdate takes in what the running branch sends. The comparison opens
// if the override took effect; if not, the two runs are the same, and the key
// line says why.
func (m *model) overrideUpdate(msg tea.Msg) tea.Cmd {
	o := &m.over
	switch msg := msg.(type) {
	case branchStageMsg:
		o.stage = string(msg)
		return o.next()
	case branchDoneMsg:
		o.cancel()
		o.cancel = nil
		switch {
		case errors.Is(msg.err, context.Canceled):
			m.note = "override stopped"
			return nil
		case msg.err != nil:
			m.note = msg.err.Error()
			return nil
		}
		m.note = strings.Join(msg.made.Results(), "; ")
		if msg.made.Warning != "" {
			m.note += "; " + msg.made.Warning
		}
		if !msg.made.Took() || o.exe == "" {
			return nil
		}
		m.playing = false
		return tea.ExecProcess(exec.Command(o.exe, "compare", msg.made.BaseRec, msg.made.Rec), func(err error) tea.Msg { return compareDoneMsg{err} })
	case compareDoneMsg:
		if isInterrupt(msg.err) {
			m.interrupted = true
			return tea.Quit
		}
		if msg.err != nil {
			m.note = "trainviz compare: " + msg.err.Error()
		}
	}
	return nil
}

// overrideLines are the choices in h lines, w wide.
func (o *overrider) lines(w, h int) []string {
	t := table{header: " what to do instead"}
	for _, c := range o.choices {
		t.rows = append(t.rows, fit(" "+c.Text, w))
	}
	return t.lines(o.sel, true, &o.off, h)
}
