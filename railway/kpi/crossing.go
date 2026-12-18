package kpi

import (
	"slices"
	"strings"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
)

// Crossing sections. On single line, opposing trains cross only at a
// station with a loop. A station with one platform track is only a block
// point: an opposing train has to wait at the crossing station on either
// side until the whole stretch is clear. So on single line a capacity
// group runs from one crossing station to the next, with the blocks and
// station tracks of every block point between. On double line trains on
// one line don't oppose each other, and every station ends a section.

// blockPoints are the stations of w that end no section: each between two
// neighbouring stations, joined to each by one running line, with fewer
// than two platform tracks that trains from all of its lines can reach.
// The line's ends and junction stations always end sections.
func blockPoints(w *infra.World, names sectionNames) map[string]bool {
	nb := map[string]map[string]bool{}
	for k, n := range names.lines {
		if n == 0 {
			continue
		}
		for _, p := range [][2]string{{k[0], k[1]}, {k[1], k[0]}} {
			if nb[p[0]] == nil {
				nb[p[0]] = map[string]bool{}
			}
			nb[p[0]][p[1]] = true
		}
	}
	out := map[string]bool{}
	for _, stn := range w.ListStations() {
		code := stn.Code.String()
		if len(nb[code]) != 2 {
			continue
		}
		single := true
		for b := range nb[code] {
			single = single && !names.multi(code, b)
		}
		if single && crossingTracks(stn) < 2 {
			out[code] = true
		}
	}
	return out
}

// crossingTracks is how many of the station's platform tracks trains from
// every one of its running lines can reach.
func crossingTracks(stn *infra.Station) int {
	lines := stn.Lines()
	count := map[ids.TrackID]int{}
	for _, l := range lines {
		for _, pf := range stn.PlatformsFrom(l) {
			count[pf]++
		}
	}
	n := 0
	for _, c := range count {
		if c == len(lines) {
			n++
		}
	}
	return n
}

// crossingGroup is a section group on single line, from one crossing
// station to the next: its name, by its crossing stations as a section is
// named, and the block points it runs through, in line order.
type crossingGroup struct {
	name string
	via  []string
}

// crossingSections merges each run of single-line sections and block
// points between two crossing stations into one group. sections are the
// sections' names, as Loss.At; a single line's is "A–B". It maps each
// merged section's name, and each block point's code, to its group.
func crossingSections(sections []string, points map[string]bool, names sectionNames) map[string]crossingGroup {
	parent := map[string]string{}
	var find func(string) string
	find = func(k string) string {
		if p := parent[k]; p != k {
			parent[k] = find(p)
		}
		return parent[k]
	}
	add := func(k string) {
		if _, ok := parent[k]; !ok {
			parent[k] = k
		}
	}
	for _, sec := range sections {
		a, b, ok := strings.Cut(sec, "–")
		if !ok {
			continue
		}
		for _, end := range []string{a, b} {
			if points[end] {
				add(sec)
				add(end)
				parent[find(sec)] = find(end)
			}
		}
	}
	members := map[string][]string{}
	for k := range parent {
		members[find(k)] = append(members[find(k)], k)
	}
	out := map[string]crossingGroup{}
	for _, ms := range members {
		var ends, via []string
		for _, m := range ms {
			if points[m] {
				via = append(via, m)
				continue
			}
			a, b, _ := strings.Cut(m, "–")
			for _, e := range []string{a, b} {
				if !points[e] {
					ends = append(ends, e)
				}
			}
		}
		slices.Sort(ends)
		ends = slices.Compact(ends)
		if len(ends) != 2 {
			continue // a loop of block points, or a branch: leave it in pieces
		}
		slices.SortFunc(via, func(a, b string) int { return names.rank[a] - names.rank[b] })
		g := crossingGroup{name: names.name(ends[0], ends[1]), via: via}
		for _, m := range ms {
			out[m] = g
		}
	}
	return out
}
