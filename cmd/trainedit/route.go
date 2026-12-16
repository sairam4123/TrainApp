package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
)

// pattern is a run of trains at a fixed interval along a picked route, both
// ways if asked.
type pattern struct {
	route      pickedRoute // the way out, its stops, its first entry
	interval   float64
	count      int
	both       bool
	offset     float64 // the first return train enters this long after the first one out
	classes    []string
	upNumber   string // e.g. 045{n}U
	downNumber string
	kmph       float64
}

// expand turns a pattern into trains: count each way, the n-th entering
// the route's entry + n·interval, cycling through the classes, numbered by
// the number patterns ({n} is 1, 2, ...). Trains back run the way reversed,
// stopping where the trains out stop, on any platform.
func (pt pattern) expand() ([]ops.TrainSpec, error) {
	if pt.count < 1 {
		return nil, errors.New("a pattern needs at least one train")
	}
	if !strings.Contains(pt.upNumber, "{n}") || (pt.both && !strings.Contains(pt.downNumber, "{n}")) {
		return nil, errors.New("a number pattern needs {n} for the train's place in the run")
	}
	out := pt.route.way.Stations
	back := slices.Clone(out)
	slices.Reverse(back)
	var trains []ops.TrainSpec
	add := func(stations []string, platforms bool, number string, i int, entry float64) error {
		r := pt.route
		r.entry = entry
		pts, err := r.points(stations, platforms)
		if err != nil {
			return err
		}
		t := ops.TrainSpec{Number: strings.ReplaceAll(number, "{n}", strconv.Itoa(i+1)), MaxSpeedKmph: pt.kmph, Points: pts}
		if len(pt.classes) > 0 {
			t.Class = pt.classes[i%len(pt.classes)]
		}
		trains = append(trains, t)
		return nil
	}
	first := pt.route.entry
	for i := range pt.count {
		if err := add(out, true, pt.upNumber, i, first+float64(i)*pt.interval); err != nil {
			return nil, err
		}
		if pt.both {
			if err := add(back, false, pt.downNumber, i, first+pt.offset+float64(i)*pt.interval); err != nil {
				return nil, err
			}
		}
	}
	return trains, nil
}

// trainProblems lists what is wrong with a train: what the schedule file's
// rules say (ops), and what the world says (stations and platforms that are
// not there). At is the point it is about, -1 for the train.
type trainProblem struct {
	at   int
	text string
}

func checkTrain(s *infra.Snapshot, t ops.TrainSpec) []trainProblem {
	var out []trainProblem
	if _, err := t.Train(); err != nil {
		for _, line := range strings.Split(err.Error(), "\n") {
			at := -1
			var k int
			if _, e := fmt.Sscanf(line, "point %d", &k); e == nil {
				at = k
			}
			out = append(out, trainProblem{at, line})
		}
	}
	if t.Number == "" {
		out = append(out, trainProblem{-1, "a train needs a number"})
	}
	pfs := map[string][]string{}
	for _, st := range s.Stations {
		pfs[st.Code] = []string{}
		for _, p := range st.Platforms {
			pfs[st.Code] = append(pfs[st.Code], p.No)
		}
	}
	for k, p := range t.Points {
		no, ok := pfs[p.Stn]
		switch {
		case p.Stn == "":
		case !ok:
			out = append(out, trainProblem{k, fmt.Sprintf("point %d: the world has no station %s", k, p.Stn)})
		case p.Pf != "" && !slices.Contains(no, p.Pf):
			out = append(out, trainProblem{k, fmt.Sprintf("point %d: %s has no platform %s", k, p.Stn, p.Pf)})
		}
	}
	return out
}

// linkProblems are what is wrong with the train's rake link (forms), among
// all the trains: the train it names must be there, start where it ends,
// both stopping there, and be formed by no other.
func linkProblems(all []ops.TrainSpec, t ops.TrainSpec) []trainProblem {
	if t.Forms == "" {
		return nil
	}
	if t.Forms == t.Number {
		return []trainProblem{{-1, "it forms itself"}}
	}
	i := slices.IndexFunc(all, func(b ops.TrainSpec) bool { return b.Number == t.Forms })
	if i < 0 {
		return []trainProblem{{-1, fmt.Sprintf("forms %s, which is not in the schedule", t.Forms)}}
	}
	var out []trainProblem
	b := all[i]
	if n := len(t.Points); n > 0 && len(b.Points) > 0 {
		last, first := t.Points[n-1], b.Points[0]
		switch {
		case last.Stn != first.Stn:
			out = append(out, trainProblem{n - 1, fmt.Sprintf("forms %s, but ends at %s and %s starts at %s", t.Forms, last.Stn, t.Forms, first.Stn)})
		case last.Kind == ops.SpPass || first.Kind == ops.SpPass:
			out = append(out, trainProblem{n - 1, fmt.Sprintf("forms %s at %s: both must stop there", t.Forms, last.Stn)})
		}
	}
	for _, o := range all {
		if o.Number != t.Number && o.Forms == t.Forms {
			out = append(out, trainProblem{-1, fmt.Sprintf("%s is formed by %s too", t.Forms, o.Number)})
			break
		}
	}
	return out
}

// formedFrom is the train whose rake forms t, "" if none.
func formedFrom(all []ops.TrainSpec, t ops.TrainSpec) string {
	for _, o := range all {
		if o.Forms != "" && o.Forms == t.Number {
			return o.Number
		}
	}
	return ""
}

// reverses reports whether the train changes ends anywhere.
func reverses(t ops.TrainSpec) bool {
	return slices.ContainsFunc(t.Points, func(p ops.PointSpec) bool { return p.Reverse })
}

// entry is when a train enters, its first point's arr; -1 if it has none.
func entry(t ops.TrainSpec) float64 {
	if len(t.Points) > 0 && t.Points[0].Arr != nil {
		return *t.Points[0].Arr
	}
	return -1
}
