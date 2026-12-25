package branch

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"trainapp/railway/kpi/report"
	"trainapp/visualization/tui"
	"trainapp/visualization/vizproto"
)

// The actions, as in an overrides file (sim.OverrideAction).
const (
	release  = "release"
	hold     = "hold"
	platform = "platform"
	disable  = "disable"
)

// Choice is something else to do at a point of the run. Flag is how the
// command asks for it, e.g. "-pf 1".
type Choice struct {
	Flag string
	Text string // e.g. "keep it on pf 1"
	Fork Fork
}

// Decisions are the run's decisions as each ended up, in the order made.
func Decisions(msgs []vizproto.Message) []vizproto.DecisionMsg {
	type key struct {
		id    string
		since float64
	}
	var out []vizproto.DecisionMsg
	at := map[key]int{}
	for _, m := range msgs {
		d, ok := m.(*vizproto.DecisionMsg)
		if !ok {
			continue
		}
		k := key{d.ID, d.Since}
		if i, ok := at[k]; ok {
			out[i] = *d
			continue
		}
		at[k] = len(out)
		out = append(out, *d)
	}
	return out
}

// activeHolds are the holds on the train where it stands at time t.
func activeHolds(msgs []vizproto.Message, train string, t float64) []vizproto.DecisionMsg {
	var out []vizproto.DecisionMsg
	for _, d := range Decisions(msgs) {
		if d.Action == hold && d.Train == train && d.Since <= t+1e-6 && (d.Active() || d.Ended > t+1e-6) {
			out = append(out, d)
		}
	}
	return out
}

func releases(held []vizproto.DecisionMsg) (out []report.Override, names string) {
	var ns []string
	for _, d := range held {
		out = append(out, report.Override{Action: release, Decision: d.ID})
		ns = append(ns, d.For)
	}
	return out, strings.Join(ns, ", ")
}

// ForDecision is what else could be done where the decision was made.
func ForDecision(w *vizproto.World, msgs []vizproto.Message, d vizproto.DecisionMsg) []Choice {
	c := chooser{w: w, msgs: msgs, train: d.Train, now: d.Since, fork: Fork{T: d.Since - Offset, Decision: d.ID, Since: d.Since}}
	switch d.Action {
	case hold:
		rel, names := releases(activeHolds(msgs, d.Train, d.Since))
		c.add("-release", "let it go now, not held for "+names, fmt.Sprintf("let %s go at %s", d.Train, d.At), rel...)
		c.holds(d.At, " instead", rel)
	case platform:
		c.platforms(d.At, d.PfFrom, d.PfTo)
	case "defer":
		c.add("-release", fmt.Sprintf("hold it here for %s, not at %s", d.For, d.To), fmt.Sprintf("hold %s at %s for %s", d.Train, d.At, d.For),
			report.Override{Action: release, Decision: d.ID})
	}
	c.disable()
	return c.out
}

// ForTrain is what could be done with the train at time t, where no decision
// was made: at the station given, or where it stands and its next stop.
func ForTrain(w *vizproto.World, msgs []vizproto.Message, train string, t float64, station string) []Choice {
	wt := w.Train(train)
	if wt == nil {
		return nil
	}
	// just after what had happened by then
	c := chooser{w: w, msgs: msgs, train: train, now: t, fork: Fork{T: t + Offset}}
	st := vizproto.NewState()
	n := 0
	for ; n < len(msgs) && msgs[n].Head().T <= t; n++ {
		st.Apply(msgs[n])
	}
	tr, known := st.Trains[train]
	if known && tr.Phase == "exited" {
		return nil
	}
	if held := activeHolds(msgs, train, t); len(held) > 0 {
		rel, names := releases(held)
		c.add("-release", "let it go now, not held for "+names, fmt.Sprintf("let %s go at %s", train, held[0].At), rel...)
	}
	// where it stands, or stops next; and the stop its next route leads to
	calls := vizproto.Calls(w, msgs[:n], train)
	k := slices.IndexFunc(calls, func(x vizproto.Call) bool { return x.Dep < 0 && !x.Before })
	if k < 0 {
		c.disable()
		return c.out
	}
	stands := calls[k].Arr >= 0 || calls[k].Pf != ""
	stop, next := wt.Schedule[k].Stn, wt.Schedule[k].Stn
	if stands {
		if next = ""; k+1 < len(wt.Schedule) {
			next = wt.Schedule[k+1].Stn
		}
	}
	if station != "" {
		if !slices.ContainsFunc(wt.Schedule[k:], func(p vizproto.SchedulePoint) bool { return p.Stn == station }) {
			return nil
		}
		stop, next = station, station
	}
	if !stands || k+1 < len(wt.Schedule) { // else it has nowhere left to go
		c.holds(stop, "", nil)
	}
	if next != "" && !(stands && next == wt.Schedule[k].Stn) {
		pf := ""
		for _, p := range wt.Schedule[k:] {
			if p.Stn == next {
				pf = p.Pf
				break
			}
		}
		c.platforms(next, pf, "")
	}
	c.disable()
	return c.out
}

// chooser gathers the choices at one point of the run.
type chooser struct {
	w     *vizproto.World
	msgs  []vizproto.Message
	train string
	now   float64
	fork  Fork
	out   []Choice
}

func (c *chooser) add(flag, text, title string, overrides ...report.Override) {
	f := c.fork
	f.Title, f.Overrides = title, overrides
	c.out = append(c.out, Choice{Flag: flag, Text: text, Fork: f})
}

func (c *chooser) disable() {
	c.add("-disable", "never hold or move it, for the rest of the run", "never hold or move "+c.train, report.Override{Action: disable, Train: c.train})
}

// holds offers holding the train at the station for each train still to
// leave it, the first to leave first, with first done before.
func (c *chooser) holds(stn, instead string, first []report.Override) {
	if !slices.ContainsFunc(c.w.Stations, func(s vizproto.Station) bool { return s.Code == stn }) {
		return // held on the line
	}
	type other struct {
		number string
		leaves float64
	}
	var others []other
	for _, t := range c.w.Trains {
		if t.Number == c.train || slices.ContainsFunc(first, func(o report.Override) bool {
			return strings.Contains(o.Decision, ">"+t.Number+"@")
		}) {
			continue
		}
		calls := vizproto.Calls(c.w, c.msgs, t.Number)
		for k, p := range t.Schedule {
			if p.Stn != stn {
				continue
			}
			// a hold is for the train's first stop there
			if x := calls[k]; !x.Before && (x.Dep < 0 || x.Dep > c.now) {
				others = append(others, other{t.Number, cmp.Or(max(x.Dep, 0), math.Inf(1))})
			}
			break
		}
	}
	slices.SortStableFunc(others, func(a, b other) int { return cmp.Compare(a.leaves, b.leaves) })
	for _, o := range others {
		text := fmt.Sprintf("hold it at %s until %s has left%s", stn, o.number, instead)
		if !math.IsInf(o.leaves, 1) {
			text += fmt.Sprintf(" (it left at %s)", tui.Clock(o.leaves))
		}
		c.add("-hold-for "+o.number, text, fmt.Sprintf("hold %s at %s for %s", c.train, stn, o.number),
			append(slices.Clone(first), report.Override{Action: hold, Train: c.train, For: o.number, Station: stn})...)
	}
}

// platforms offers the station's platforms but the one it got, the
// timetabled one first.
func (c *chooser) platforms(stn, timetabled, got string) {
	i := slices.IndexFunc(c.w.Stations, func(s vizproto.Station) bool { return s.Code == stn })
	if i < 0 {
		return
	}
	pfs := slices.Clone(c.w.Stations[i].Platforms)
	slices.SortStableFunc(pfs, func(a, b vizproto.Platform) int {
		first := func(p vizproto.Platform) int {
			if p.No == timetabled {
				return 0
			}
			return 1
		}
		return cmp.Compare(first(a), first(b))
	})
	for _, pf := range pfs {
		if pf.No == got {
			continue
		}
		verb := "use"
		if pf.No == timetabled {
			verb = "keep to"
		}
		text := fmt.Sprintf("%s pf %s at %s", verb, pf.No, stn)
		if pf.Class != "" {
			text += " (" + pf.Class + ")"
		}
		c.add("-pf "+pf.No, text, fmt.Sprintf("%s on pf %s at %s", c.train, pf.No, stn),
			report.Override{Action: platform, Train: c.train, Station: stn, Pf: pf.No})
	}
}
