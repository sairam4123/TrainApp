// Package branch overrides a decision of a recorded run and runs on from
// there. It runs trainapp: the run up to just before the decision, saving a
// state, and then two runs from it, one with nothing changed and one with the
// override. Their KPIs both count from the state, so the two compare fairly.
//
// The runs are branches of the recording and are kept beside it, for
// run.ndjson in run.branches/:
//
//	s1.state.json                     a state saved before a decision
//	b0.ndjson, .kpi.json, .log        run on from it with nothing changed
//	b1.ndjson, .kpi.json, .log        run on from it with the override
//	b1.overrides.json                 every override of b1 since the start
//	branches.json                     what each is, and of what
//
// A branch is a recording like any other, and can be branched itself.
//
// It does not link the sim (trainviz uses it).
package branch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"trainapp/railway/kpi/report"
	"trainapp/visualization/bin"
	"trainapp/visualization/vizproto"
)

// Offset is how long before a decision its override applies, in minutes. It
// must come before the decision and after all that led to it: the events of a
// chain are 0.001 min apart, and a recorded time is rounded, up or down, to
// 0.000001.
const Offset = 0.0005

// before is how long before the decision the state is saved, in minutes.
const before = 1.0

// Fork is an override to try: where the run is to branch, and what is
// changed there.
type Fork struct {
	// T is when the overrides apply, in sim minutes; the start of the run if
	// it is not after it.
	T float64
	// Decision and Since are the decision overridden, if one is.
	Decision string
	Since    float64
	Title    string // e.g. "let 16618 go at NMN"
	// Overrides are what to do; their T is set from the fork's.
	Overrides []report.Override
}

// State is a saved state, or the start of the run (File "").
type State struct {
	ID     string  `json:"id"`
	Parent string  `json:"parent,omitempty"` // the branch it is of; "" for the recording
	Fork   float64 `json:"fork"`             // the Fork.T it was saved for
	T      float64 `json:"t"`
	File   string  `json:"file,omitempty"`
	Base   string  `json:"base"` // the branch run on from it with nothing changed
}

// Branch is a run on from a state.
type Branch struct {
	ID       string    `json:"id"`
	Parent   string    `json:"parent,omitempty"` // the branch it is of; "" for the recording
	State    string    `json:"state"`
	Title    string    `json:"title"`
	Decision string    `json:"decision,omitempty"`
	Made     time.Time `json:"made"`
	// Overrides are those it added, and what became of each. All are its
	// parent's too, as given.
	Overrides []report.Override `json:"overrides,omitempty"`
	All       []report.Override `json:"all_overrides,omitempty"`
	Failed    string            `json:"failed,omitempty"` // why the run failed, if it did
}

// index is branches.json.
type index struct {
	Scenario string    `json:"scenario"` // the scenario file, from the branches' folder
	Rule     string    `json:"rule,omitempty"`
	States   []*State  `json:"states"`
	Branches []*Branch `json:"branches"`
}

// Set is a recording to branch, with the branches already made of it and of
// the run it is itself a branch of.
type Set struct {
	Rec      string // the recording to branch
	Scenario string // its scenario file
	Rule     string // its rule, "" for the profile's
	Trainapp string // the command

	root  string // the run all are branches of
	dir   string
	id    string // Rec's own id, "" if it is the root
	index index
}

const dirSuffix = ".branches"

// ruleSuffixes end the names of the recordings the apps make, after the
// scenario's (runs.Files).
var ruleSuffixes = map[string]string{"-profile": "", "-thresholds": "thresholds", "-weighted": "weighted", "-off": "off"}

// Open finds what the recording is of: the scenario and rule given or, with
// no scenario, those its name says, e.g. sl-6-profile.ndjson is
// scenarios/sl-6.json under the profile's rule.
func Open(rec, scenario, rule, trainapp string) (*Set, error) {
	s := &Set{Rec: rec, Scenario: scenario, Rule: rule, Trainapp: trainapp, root: rec}
	name := strings.TrimSuffix(filepath.Base(rec), ".ndjson")
	if dir := filepath.Dir(rec); strings.HasSuffix(dir, dirSuffix) && bin.IsFile(filepath.Join(dir, "branches.json")) {
		s.root, s.id = strings.TrimSuffix(dir, dirSuffix)+".ndjson", name
	}
	s.dir = strings.TrimSuffix(s.root, ".ndjson") + dirSuffix
	data, err := os.ReadFile(filepath.Join(s.dir, "branches.json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &s.index); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Join(s.dir, "branches.json"), err)
		}
		if s.Scenario == "" {
			s.Scenario, s.Rule = filepath.Join(s.dir, s.index.Scenario), s.index.Rule
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if s.id != "" && s.branch(s.id) == nil {
		return nil, fmt.Errorf("%s is not in %s", name, filepath.Join(s.dir, "branches.json"))
	}
	if s.Scenario == "" {
		for suffix, r := range ruleSuffixes {
			if sc, ok := strings.CutSuffix(name, suffix); ok {
				s.Scenario, s.Rule = filepath.Join("scenarios", sc+".json"), r
			}
		}
	}
	if !bin.IsFile(s.Scenario) {
		return nil, fmt.Errorf("cannot tell which scenario %s is a run of: give it with -scenario (and -rule)", rec)
	}
	if s.Rule == "off" {
		return nil, errors.New("the run had precedence off (-rule off): there is nothing to override")
	}
	return s, nil
}

func (s *Set) branch(id string) *Branch {
	for _, b := range s.index.Branches {
		if b.ID == id {
			return b
		}
	}
	return nil
}

func (s *Set) state(id string) *State {
	for _, st := range s.index.States {
		if st.ID == id {
			return st
		}
	}
	return nil
}

// Branches are those made so far, the unchanged runs left out.
func (s *Set) Branches() []*Branch {
	return slices.DeleteFunc(slices.Clone(s.index.Branches), func(b *Branch) bool {
		return slices.ContainsFunc(s.index.States, func(st *State) bool { return st.Base == b.ID })
	})
}

// RecOf is a branch's recording, or for "" the run all are branches of.
func (s *Set) RecOf(id string) string {
	if id == "" {
		return s.root
	}
	return s.file(id + ".ndjson")
}

// BaseOf is the unchanged run the branch compares with.
func (s *Set) BaseOf(b *Branch) string {
	if st := s.state(b.State); st != nil {
		return s.RecOf(st.Base)
	}
	return ""
}

func (s *Set) file(name string) string { return filepath.Join(s.dir, name) }

// Stale reports whether the scenario or the run it branched from has changed
// since the branch was made.
func (s *Set) Stale(b *Branch) bool {
	if b.Parent != "" {
		if p := s.branch(b.Parent); p == nil || p.Made.After(b.Made) || s.Stale(p) {
			return true
		}
	}
	return s.changedSince(b.Made, append(s.scenarioFiles(), s.root))
}

func (s *Set) changedSince(t time.Time, files []string) bool {
	return slices.ContainsFunc(files, func(p string) bool {
		fi, err := os.Stat(p)
		return err != nil || fi.ModTime().After(t)
	})
}

// scenarioFiles are the files the scenario is made of.
func (s *Set) scenarioFiles() []string {
	out := []string{s.Scenario}
	data, err := os.ReadFile(s.Scenario)
	if err != nil {
		return out
	}
	var sc struct{ World, Schedule, Timetable, Profile string }
	if json.Unmarshal(data, &sc) != nil {
		return out
	}
	if filepath.Ext(sc.World) != ".json" {
		sc.World = "" // a built-in world
	}
	for _, p := range []string{sc.World, sc.Schedule, sc.Timetable, sc.Profile} {
		if p != "" && !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(s.Scenario), p)
		}
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Set) save() error {
	abs := func(p string) string { a, _ := filepath.Abs(p); return a }
	rel, err := filepath.Rel(abs(s.dir), abs(s.Scenario))
	if err != nil {
		rel = abs(s.Scenario)
	}
	s.index.Scenario, s.index.Rule = rel, s.Rule
	data, err := json.MarshalIndent(s.index, "", " ")
	if err != nil {
		return err
	}
	tmp := s.file("branches.json.tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.file("branches.json"))
}

// Made is a branch just made and the unchanged run to compare it with.
type Made struct {
	Branch          *Branch
	BaseRec, Rec    string
	Warning         string // the recording is not quite what the scenario now runs to
	ReusedStateFrom string // the state's id, if an earlier branch's was used
}

// Took reports whether every override took effect.
func (m *Made) Took() bool {
	return !slices.ContainsFunc(m.Branch.Overrides, func(o report.Override) bool { return o.Outcome != report.OverrideTook })
}

// Results are what became of the overrides, a line each.
func (m *Made) Results() []string {
	var out []string
	for _, o := range m.Branch.Overrides {
		out = append(out, o.OutcomeText()+": "+o.Detail)
	}
	return out
}

// Make runs the fork. step, if not nil, is told what it is doing.
func (s *Set) Make(ctx context.Context, f Fork, step func(string)) (*Made, error) {
	if step == nil {
		step = func(string) {}
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, err
	}
	var inherited []report.Override
	if p := s.branch(s.id); p != nil {
		inherited = p.All
	}
	out := &Made{}
	st := s.reusable(f)
	if st != nil {
		out.ReusedStateFrom = st.ID
	} else {
		var err error
		if st, err = s.makeState(ctx, f, inherited, step); err != nil {
			return nil, err
		}
	}
	base := s.branch(st.Base)
	out.BaseRec = s.RecOf(base.ID)
	var err error
	if out.Warning, err = s.checkBase(f, st, out.BaseRec); err != nil {
		return nil, err
	}

	b := &Branch{ID: s.nextID("b"), Parent: s.id, State: st.ID, Title: f.Title, Decision: f.Decision}
	added := slices.Clone(f.Overrides)
	for i := range added {
		added[i].T = nil
		if f.T >= 2*Offset { // the sim's first moment
			t := f.T
			added[i].T = &t
		}
	}
	b.All = append(slices.Clone(inherited), added...)
	step("running on with the override")
	rep, err := s.run(ctx, b.ID, st, b.All)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		b.Failed, b.Overrides, b.Made = err.Error(), added, time.Now()
		s.index.Branches = append(s.index.Branches, b)
		return nil, errors.Join(fmt.Errorf("the run with the override failed (%s): %w", s.RecOf(b.ID), err), s.save())
	}
	if n := len(rep.Overrides) - len(added); n >= 0 {
		b.Overrides = rep.Overrides[n:]
	}
	out.Branch, out.Rec = b, s.RecOf(b.ID)
	b.Made = time.Now()
	s.index.Branches = append(s.index.Branches, b)
	return out, s.save()
}

// nextID is the first unused id with the prefix: s1, or b0 for a branch.
func (s *Set) nextID(prefix string) string {
	n := 0
	if prefix == "s" {
		n = 1
	}
	for ; ; n++ {
		id := fmt.Sprint(prefix, n)
		if s.branch(id) == nil && s.state(id) == nil {
			return id
		}
	}
}

// reusable is a state saved earlier for the same place in the same run, nil
// if there is none or something has changed since.
func (s *Set) reusable(f Fork) *State {
	for _, st := range s.index.States {
		if st.Parent != s.id || math.Abs(st.Fork-f.T) > 1e-7 {
			continue
		}
		b := s.branch(st.Base)
		if b == nil || b.Failed != "" || s.Stale(b) || s.changedSince(b.Made, []string{s.Trainapp, s.Rec}) || !bin.IsFile(s.RecOf(b.ID)) || (st.File != "" && !bin.IsFile(s.file(st.File))) {
			continue
		}
		return st
	}
	return nil
}

// makeState saves a state for the fork and runs on from it unchanged.
func (s *Set) makeState(ctx context.Context, f Fork, inherited []report.Override, step func(string)) (*State, error) {
	st := &State{ID: s.nextID("s"), Parent: s.id, Fork: f.T}
	// from the start or, for a branch, its own state
	from := &State{}
	if p := s.branch(s.id); p != nil {
		if from = s.state(p.State); from == nil {
			return nil, fmt.Errorf("%s has no state %s", s.id, p.State)
		}
	}
	st.T, st.File = from.T, from.File
	step("running up to the decision")
	// the first settled moment from a minute before; if that comes too late,
	// from a minute sooner
	for at := f.T - before; at > from.T; at -= before {
		file := st.ID + ".state.json"
		args := []string{"-save-state", s.file(file), "-state-at", fmt.Sprintf("%.6f", at), "-state-only"}
		if err := s.trainapp(ctx, "", from, inherited, args); err != nil {
			return nil, err
		}
		var head struct{ T float64 }
		data, err := os.ReadFile(s.file(file))
		if err == nil {
			err = json.Unmarshal(data, &head)
		}
		if err != nil {
			return nil, err
		}
		if head.T < f.T-2*Offset {
			st.T, st.File = head.T, file
			break
		}
		os.Remove(s.file(file))
	}

	b := &Branch{ID: s.nextID("b"), Parent: s.id, State: st.ID, Title: "unchanged", All: inherited}
	st.Base = b.ID
	step("running on with nothing changed")
	if _, err := s.run(ctx, b.ID, st, inherited); err != nil {
		return nil, fmt.Errorf("the run with nothing changed failed: %w", err)
	}
	b.Made = time.Now()
	s.index.States = append(s.index.States, st)
	s.index.Branches = append(s.index.Branches, b)
	return st, s.save()
}

// run runs on from the state with the overrides, to branch id's files.
func (s *Set) run(ctx context.Context, id string, st *State, overrides []report.Override) (*report.Report, error) {
	kpi := s.file(id + ".kpi.json")
	os.Remove(kpi)
	if err := s.trainapp(ctx, id, st, overrides, []string{"-record", s.RecOf(id), "-kpi", kpi}); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(kpi)
	if err != nil {
		return nil, err
	}
	var reports map[string]*report.Report
	if err := json.Unmarshal(data, &reports); err != nil {
		return nil, fmt.Errorf("%s: %w", kpi, err)
	}
	if reports["run"] == nil {
		return nil, fmt.Errorf("%s has no run", kpi)
	}
	return reports["run"], nil
}

// trainapp runs trainapp on the scenario from the state. With an id, the
// overrides and the log are kept as its files.
func (s *Set) trainapp(ctx context.Context, id string, st *State, overrides []report.Override, args []string) error {
	// its own folder for the log, which would else go over another run's
	tmp, err := os.MkdirTemp(s.dir, "run-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	args = append([]string{"-scenario", s.Scenario, "-rule", s.Rule, "-progress=false", "-out", tmp}, args...)
	if st.File != "" {
		args = append(args, "-state", s.file(st.File))
	}
	if len(overrides) > 0 {
		path := filepath.Join(tmp, "overrides.json")
		if id != "" {
			path = s.file(id + ".overrides.json")
		}
		if err := writeOverrides(path, overrides); err != nil {
			return err
		}
		args = append(args, "-overrides", path)
	}
	out, err := exec.CommandContext(ctx, s.Trainapp, args...).CombinedOutput()
	if id != "" {
		os.Rename(filepath.Join(tmp, "logs", "logs.log"), s.file(id+".log"))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	if bytes.Contains(out, []byte("flag provided but not defined")) {
		return fmt.Errorf("%s is older than this command: make build-trainapp", s.Trainapp)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return fmt.Errorf("trainapp: %w: %s", err, lines[len(lines)-1])
}

// writeOverrides writes an overrides file for trainapp -overrides, without
// what became of them.
func writeOverrides(path string, overrides []report.Override) error {
	plain := make([]report.Override, len(overrides))
	for i, o := range overrides {
		o.Outcome, o.Detail, o.AtMin = "", "", 0
		plain[i] = o
	}
	data, err := json.MarshalIndent(map[string]any{"overrides": plain}, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// checkBase checks that the unchanged run goes on as the recording does. If
// it does not make the decision to be overridden, the recording is of
// something else than the scenario now is.
func (s *Set) checkBase(f Fork, st *State, baseRec string) (warning string, err error) {
	_, was, err := Read(s.Rec)
	if err != nil {
		return "", err
	}
	_, is, err := Read(baseRec)
	if err != nil {
		return "", err
	}
	if f.Decision != "" && !slices.ContainsFunc(is, func(m vizproto.Message) bool {
		d, ok := m.(*vizproto.DecisionMsg)
		return ok && d.ID == f.Decision && math.Abs(d.Since-f.Since) < 1e-5
	}) {
		return "", fmt.Errorf("run again, the scenario does not make %s at t=%.2f: %s was recorded before it or trainapp changed. Record it again", f.Decision, f.Since, s.Rec)
	}
	a, b := events(was), events(is)
	if n := len(a) - len(b); n >= 0 && slices.Equal(a[n:], b) && (n == 0 || eventTime(was, n-1) <= st.T) {
		return "", nil
	}
	return fmt.Sprintf("run again, the scenario differs from %s: the comparison is with the new run", s.Rec), nil
}

func events(msgs []vizproto.Message) []string {
	var out []string
	for _, m := range msgs {
		if e, ok := m.(*vizproto.EventMsg); ok {
			out = append(out, fmt.Sprint(e.T, e.Event, e.Train, e.Fields))
		}
	}
	return out
}

// eventTime is when the n-th event was.
func eventTime(msgs []vizproto.Message, n int) float64 {
	for _, m := range msgs {
		if _, ok := m.(*vizproto.EventMsg); ok {
			if n == 0 {
				return m.Head().T
			}
			n--
		}
	}
	return 0
}

// Read reads a recording.
func Read(path string) (*vizproto.HelloMsg, []vizproto.Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	hello, msgs, err := vizproto.ReadAll(f)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return hello, msgs, nil
}
