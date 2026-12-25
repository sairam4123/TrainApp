package kpi

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"trainapp/railway/infra"
	"trainapp/railway/kpi/report"
)

// Capacity consumption after UIC 406: the trains' blocking times on a group
// of tracks (a line section, a station, a junction), compressed as tightly
// as they go, as a share of a window.
//
// A train's blocking time on a track runs from the route grant that
// reserved the track to its release. As run, the whole of that counts; as
// planned, it starts no earlier than MaxSetupMin before the train's front
// enters the track, as real signalling would set the route.
//
// Each train's blocking times on a group are a rigid staircase. Each is
// shifted to the earliest time that keeps every track's order of trains,
// overlapping no other on any track they share; the compressed occupation
// runs from the first start to the last end.

// UIC406 is the capacity settings, the "uic406" part of the profile's kpi
// section. The profile gives every number; nothing defaults.
type UIC406 struct {
	// PeakMin is the peak window's length.
	PeakMin float64 `json:"peak_min"`
	// MaxSetupMin is how long before a train's front enters a track its
	// planned blocking time there may start.
	MaxSetupMin float64 `json:"max_setup_min"`
	// LineType names the limits the line sections are held to; "node" are
	// the stations' and junctions'.
	LineType string                   `json:"line_type"`
	Limits   map[string]report.Limits `json:"limits"`
	// Efficiency is IR's efficiency factor by line type, the share of a
	// section's maximum capacity that is usable; nil for no IR figure.
	Efficiency map[string]float64 `json:"efficiency,omitempty"`
}

// LimitsNode is the key of the stations' and junctions' limits.
const LimitsNode = "node"

func (u *UIC406) Validate() error {
	switch {
	case !(u.PeakMin > 0):
		return errors.New("kpi: uic406 peak_min must be over 0")
	case !(u.MaxSetupMin >= 0):
		return errors.New("kpi: uic406 max_setup_min must not be negative")
	}
	if _, ok := u.Limits[u.LineType]; !ok {
		return fmt.Errorf("kpi: uic406 line_type %q has no limits", u.LineType)
	}
	for name, l := range u.Limits {
		if !(l.PeakPct > 0 && l.DailyPct > 0) {
			return fmt.Errorf("kpi: uic406 limits %s must be over 0", name)
		}
	}
	if u.Efficiency != nil {
		if _, ok := u.Efficiency[u.LineType]; !ok {
			return fmt.Errorf("kpi: uic406 line_type %q has no efficiency", u.LineType)
		}
	}
	for name, e := range u.Efficiency {
		if !(e > 0 && e <= 1) {
			return fmt.Errorf("kpi: uic406 efficiency %s must be over 0 and at most 1", name)
		}
	}
	return nil
}

// limit is the group kind's limits, nil if the profile gives none.
func (u *UIC406) limit(kind string) *report.Limits {
	key := LimitsNode
	if kind == report.GroupSection {
		key = u.LineType
	}
	if l, ok := u.Limits[key]; ok {
		return &l
	}
	return nil
}

// dayMin is the daily window's least length.
const dayMin = 1440

// blockTime is a train's blocking time on one track.
type blockTime struct {
	track    string
	from, to float64
}

// staircase is one train's blocking times on a group.
type staircase []blockTime

func (st staircase) start() float64 {
	s := st[0].from
	for _, b := range st[1:] {
		s = min(s, b.from)
	}
	return s
}

// compress is the occupation of the staircases compressed: from the first
// start to the last end, with each placed as early as it can go while
// every track keeps its order. On each track the trains follow one another
// in the order their blocking times there start; each must start there no
// earlier than the one before it ends. That is a set of difference
// constraints between the staircases' starts, solved as a longest path.
//
// As run the constraints always hold for the trains as they ran, so the
// compressed occupation is never longer than the real one. As planned,
// solo runs may overlap so that two tracks order a pair both ways with no
// placement that keeps both; then it falls back to compressInOrder.
func compress(stairs []staircase) float64 {
	stairs = slices.DeleteFunc(slices.Clone(stairs), func(st staircase) bool { return len(st) == 0 })
	slices.SortStableFunc(stairs, func(a, b staircase) int { return cmp.Compare(a.start(), b.start()) })
	n := len(stairs)
	t0 := make([]float64, n)
	type use struct {
		train    int
		from, to float64 // from the train's start
		at       float64 // absolute start, which orders the track
	}
	byTrack := map[string][]use{}
	var tracks []string
	for i, st := range stairs {
		t0[i] = st.start()
		for _, b := range st {
			if _, ok := byTrack[b.track]; !ok {
				tracks = append(tracks, b.track)
			}
			byTrack[b.track] = append(byTrack[b.track], use{i, b.from - t0[i], b.to - t0[i], b.from})
		}
	}
	// edges: start[j] >= start[i] + w, for i before j on a track
	type edge struct {
		i, j int
		w    float64
	}
	var edges []edge
	for _, tr := range tracks {
		us := byTrack[tr]
		slices.SortStableFunc(us, func(a, b use) int { return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.to, b.to)) })
		for k := 1; k < len(us); k++ {
			// it follows the use before it by another train
			for p := k - 1; p >= 0; p-- {
				if us[p].train != us[k].train {
					edges = append(edges, edge{us[p].train, us[k].train, us[p].to - us[k].from})
					break
				}
			}
		}
	}
	start := make([]float64, n)
	settled := false
	for range n + 1 {
		changed := false
		for _, e := range edges {
			if v := start[e.i] + e.w; v > start[e.j]+1e-9 {
				start[e.j], changed = v, true
			}
		}
		if !changed {
			settled = true
			break
		}
	}
	if !settled {
		return compressInOrder(stairs)
	}
	end := 0.0
	for i, st := range stairs {
		for _, b := range st {
			end = max(end, start[i]+b.to-t0[i])
		}
	}
	return end
}

// compressInOrder is compress taking the trains whole, in the order they
// start: each as early as it overlaps no earlier one on any track they
// share. It can push a train behind one that started earlier but used a
// shared track later, so it serves only where the tracks' orders conflict.
func compressInOrder(stairs []staircase) float64 {
	free := map[string]float64{} // when each track is next free, from the compressed start
	end := 0.0
	for _, st := range stairs {
		t0 := st.start()
		at := 0.0
		for _, b := range st {
			if f, ok := free[b.track]; ok {
				at = max(at, f-(b.from-t0))
			}
		}
		for _, b := range st {
			e := at + b.to - t0
			free[b.track] = max(free[b.track], e)
			end = max(end, e)
		}
	}
	return end
}

// clip is the staircases' blocking times inside the window from a to b:
// cut at its edges, and those wholly outside left out.
func clip(stairs []staircase, a, b float64) []staircase {
	var out []staircase
	for _, st := range stairs {
		var in staircase
		for _, bt := range st {
			if from, to := max(bt.from, a), min(bt.to, b); to > from {
				in = append(in, blockTime{bt.track, from, to})
			}
		}
		if len(in) > 0 {
			out = append(out, in)
		}
	}
	return out
}

// consumption is the compressed occupation inside the window from a to b,
// as a share of it.
func consumption(stairs []staircase, a, b float64) float64 {
	if !(b > a) {
		return 0
	}
	return compress(clip(stairs, a, b)) / (b - a)
}

// peak is the worst window of length over the staircases: where it starts,
// and its consumption. The windows tried start at each blocking time's
// start.
func peak(stairs []staircase, length float64) (from, share float64) {
	from = -1
	for _, st := range stairs {
		for _, bt := range st {
			if c := consumption(stairs, bt.from, bt.from+length); from < 0 || c > share || c == share && bt.from < from {
				from, share = bt.from, c
			}
		}
	}
	return max(from, 0), share
}

// daily is the daily window: dayMin from the first blocking time's start,
// or to the last one's end if that is later.
func daily(stairs []staircase) (from, to float64) {
	first := true
	for _, st := range stairs {
		for _, bt := range st {
			if first {
				from, to, first = bt.from, bt.to, false
			}
			from, to = min(from, bt.from), max(to, bt.to)
		}
	}
	return from, max(to, from+dayMin)
}

// spans are the blocking times of a set of occupations, by train in the
// order they first appear, with the open ones closed at end. setup, if 0
// or more, caps how long before the front entered a blocking time starts.
type spans struct {
	trains []string
	by     map[string][]blockTime
}

// A track in an absolute block through a halt is blocked for as long as the
// train holds the block: from the first of its tracks to the last.
func blockingOf(w *infra.World, occs []occupation, end, setup float64) spans {
	type stay struct {
		block *infra.Block
		first int // index of its first blocking time
	}
	in := map[string]stay{} // the block each train was last in
	s := spans{by: map[string][]blockTime{}}
	for _, o := range occs {
		enter, _, leave := o.span(end)
		from := min(o.reserved, enter)
		if setup >= 0 {
			from = max(from, enter-setup)
		}
		if _, ok := s.by[o.train]; !ok {
			s.trains = append(s.trains, o.train)
		}
		s.by[o.train] = append(s.by[o.train], blockTime{o.track.String(), from, leave})
		b := w.BlockOf(o.track)
		if b == nil || in[o.train].block != b {
			in[o.train] = stay{b, len(s.by[o.train]) - 1}
		}
		if b == nil {
			continue
		}
		held := s.by[o.train][in[o.train].first:]
		for _, h := range held {
			from, leave = min(from, h.from), max(leave, h.to)
		}
		for i := range held {
			held[i].from, held[i].to = from, leave
		}
	}
	return s
}

// stairs are each train's staircase on the group, its tracks by group.
func (s spans) stairs(group map[string]string, name string) []staircase {
	var out []staircase
	for _, t := range s.trains {
		var st staircase
		for _, bt := range s.by[t] {
			if group[bt.track] == name {
				st = append(st, bt)
			}
		}
		if len(st) > 0 {
			out = append(out, st)
		}
	}
	return out
}

// measure is the consumption of the group's staircases over the daily
// window of all the view's, day, and the worst peak window.
func measure(stairs []staircase, day [2]float64, peakMin float64) report.Consumption {
	c := report.Consumption{Trains: len(stairs), WindowMin: day[1] - day[0]}
	from, share := peak(stairs, peakMin)
	c.PeakFromMin, c.PeakPct = from, 100*share
	c.PeakTrains = len(clip(stairs, from, from+peakMin))
	c.DailyPct = 100 * consumption(stairs, day[0], day[1])
	return c
}

// maxOf is how many trains of the same mix fit, if n trains take pct of a
// window, n×100/pct, scaled to a day from the daily window and to an hour
// from the peak; usable at the limits l (none if nil). Nil with no trains.
func maxOf(c report.Consumption, peakMin float64, l *report.Limits) *report.MaxCapacity {
	if c.Trains == 0 || !(c.DailyPct > 0) {
		return nil
	}
	m := &report.MaxCapacity{PerDay: float64(c.Trains) * dayMin / c.WindowMin * 100 / c.DailyPct}
	if c.PeakPct > 0 {
		m.PerHour = float64(c.PeakTrains) * 60 / peakMin * 100 / c.PeakPct
	}
	if l != nil {
		m.UsablePerDay = m.PerDay * l.DailyPct / 100
		m.UsablePerHour = m.PerHour * l.PeakPct / 100
	}
	return m
}

// headway is how soon a copy of the staircase can follow it: on each track
// the copy starts no earlier than the train ends there.
func headway(st staircase) float64 {
	from, to := map[string]float64{}, map[string]float64{}
	for _, b := range st {
		if f, ok := from[b.track]; !ok || b.from < f {
			from[b.track] = b.from
		}
		to[b.track] = max(to[b.track], b.to)
	}
	h := 0.0
	for tr, f := range from {
		h = max(h, to[tr]-f)
	}
	return h
}

// slowest is IR's capacity of a section from its trains' solo staircases
// (by train): the longest headway among the trains that run over the most
// of its blocks, 1440 or 60 min over it, usable at efficiency e. Nil if
// no train runs over it.
func slowest(trains []string, by map[string]staircase, blocks map[string]bool, e float64) *report.Headway {
	covers := func(st staircase) int {
		seen := map[string]bool{}
		for _, b := range st {
			if blocks[b.track] {
				seen[b.track] = true
			}
		}
		return len(seen)
	}
	most := 0
	for _, t := range trains {
		most = max(most, covers(by[t]))
	}
	var best *report.Headway
	for _, t := range trains {
		st := by[t]
		if len(st) == 0 || covers(st) < most {
			continue
		}
		if h := headway(st); h > 0 && (best == nil || h > best.HeadwayMin) {
			best = &report.Headway{Train: t, HeadwayMin: h}
		}
	}
	if best != nil {
		best.PerDay, best.PerHour = dayMin/best.HeadwayMin, 60/best.HeadwayMin
		best.UsablePerDay, best.UsablePerHour = best.PerDay*e, best.PerHour*e
	}
	return best
}

// lineCapacity is the lowest usable section figure of each method and
// view, with the section it comes from.
func lineCapacity(groups []report.GroupCapacity) *report.LineCapacity {
	lc := &report.LineCapacity{}
	pick := func(at **report.LineFigure, name string, m *report.MaxCapacity) {
		if m == nil {
			return
		}
		usable := func(m report.MaxCapacity) float64 { return cmp.Or(m.UsablePerDay, m.PerDay) }
		if *at == nil || usable(*m) < usable((*at).MaxCapacity) {
			*at = &report.LineFigure{Section: name, MaxCapacity: *m}
		}
	}
	for _, g := range groups {
		if g.Kind != report.GroupSection {
			continue
		}
		pick(&lc.Run, g.Name, g.Run.Max)
		if g.Plan != nil {
			pick(&lc.Plan, g.Name, g.Plan.Max)
		}
		if g.Headway != nil {
			pick(&lc.Headway, g.Name, &g.Headway.MaxCapacity)
		}
	}
	if lc.Run == nil && lc.Plan == nil && lc.Headway == nil {
		return nil
	}
	return lc
}

// groupOf is the capacity group a track is in before crossing sections
// are merged: its section, station or junction; false for a block no
// train ran.
func groupOf(tu TrackUse) (name, kind string, ok bool) {
	switch tu.Kind {
	case KindBlock:
		return tu.Section, report.GroupSection, tu.Section != ""
	case KindPlatform, KindThroat:
		return tu.Stn, report.GroupStation, tu.Stn != ""
	case KindJunction:
		return tu.Stn, report.GroupJunction, tu.Stn != ""
	}
	return "", "", false
}

// capacity fills u's capacity groups, in line order, from the run's
// occupations (closed at end) and, given free runs, the planned ones. On
// single line the sections run between crossing stations of w (names are
// its sections). Each track is labelled with its group.
func capacity(u *Utilization, cfg *UIC406, c *Collector, end float64, free map[string]FreeRun, w *infra.World, names sectionNames) {
	u.PeakMin = cfg.PeakMin
	var sections []string
	for _, tu := range u.Tracks {
		if tu.Kind == KindBlock && tu.Section != "" && !slices.Contains(sections, tu.Section) {
			sections = append(sections, tu.Section)
		}
	}
	merged := crossingSections(sections, blockPoints(w, names), names)
	group := map[string]string{}
	index := map[string]int{}
	blocks := map[string]map[string]bool{} // each group's blocks
	for i := range u.Tracks {
		tu := &u.Tracks[i]
		name, kind, ok := groupOf(*tu)
		if !ok {
			continue
		}
		var via []string
		if m, ok := merged[name]; ok {
			name, kind, via = m.name, report.GroupSection, m.via
		}
		tu.Group = name
		group[tu.Track] = name
		k, seen := index[name]
		if !seen {
			k = len(u.Capacity)
			index[name] = k
			u.Capacity = append(u.Capacity, report.GroupCapacity{Name: name, Kind: kind, Via: via, Limit: cfg.limit(kind)})
			blocks[name] = map[string]bool{}
		}
		u.Capacity[k].Tracks = append(u.Capacity[k].Tracks, tu.Track)
		if tu.Kind == KindBlock {
			blocks[name][tu.Track] = true
		}
	}

	run := blockingOf(w, c.occs, end, -1)
	var plan *spans
	alone := spans{by: map[string][]blockTime{}} // the whole of each solo run
	if free != nil {
		p := spans{by: map[string][]blockTime{}}
		// each train's solo run, in the order the run added them; those that
		// had left when a run was started from a state set a headway too
		trains := slices.Clone(run.trains)
		for _, o := range c.past {
			if !slices.Contains(trains, o.train) {
				trains = append(trains, o.train)
			}
		}
		for _, t := range trains {
			fr, ok := free[t]
			if !ok {
				continue
			}
			solo := blockingOf(w, fr.occs, fr.end, cfg.MaxSetupMin)
			alone.trains = append(alone.trains, solo.trains...)
			maps.Copy(alone.by, solo.by)
			if c.from != nil {
				// planned from the start of the run on, as it ran
				solo = blockingOf(w, occsFrom(fr.occs, fr.end, c.from.T), fr.end, cfg.MaxSetupMin)
			}
			for _, st := range solo.trains {
				p.trains = append(p.trains, st)
				p.by[st] = solo.by[st]
			}
		}
		plan = &p
	}
	all := func(s spans) [2]float64 {
		var stairs []staircase
		for _, t := range s.trains {
			stairs = append(stairs, s.by[t])
		}
		from, to := daily(stairs)
		return [2]float64{from, to}
	}
	runDay := all(run)
	var planDay [2]float64
	if plan != nil {
		planDay = all(*plan)
	}
	e, irFigure := cfg.Efficiency[cfg.LineType]
	for i := range u.Capacity {
		g := &u.Capacity[i]
		g.Run = measure(run.stairs(group, g.Name), runDay, cfg.PeakMin)
		g.Run.Max = maxOf(g.Run, cfg.PeakMin, g.Limit)
		if plan == nil {
			continue
		}
		p := measure(plan.stairs(group, g.Name), planDay, cfg.PeakMin)
		p.Max = maxOf(p, cfg.PeakMin, g.Limit)
		g.Plan = &p
		if irFigure && g.Kind == report.GroupSection {
			by := map[string]staircase{}
			for _, t := range alone.trains {
				for _, bt := range alone.by[t] {
					if group[bt.track] == g.Name {
						by[t] = append(by[t], bt)
					}
				}
			}
			g.Headway = slowest(alone.trains, by, blocks[g.Name], e)
		}
	}
	u.LineCapacity = lineCapacity(u.Capacity)
}
