package ops

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"trainapp/railway/ids"
	"trainapp/units"
)

// Schedule files.
//
// A schedule file lists the trains to run as JSON:
//
//	{"trains": [{"number": "0451U", "name": "Train1Up", "class": "Passenger",
//	  "max_speed_kmph": 110, "points": [
//	    {"stn": "TPJ", "kind": "stop", "dwell": 5, "pf": "1", "arr": 1},
//	    {"stn": "KRMG", "kind": "pass"},
//	    {"stn": "PDKT", "kind": "stop", "arr": 40, "dep": 42, "min_dwell": 1}]}]}
//
// A train may give a "stock", e.g. {"coaches": 24}, overriding its class's
// rolling stock in the profile (see Stock), and an "entry_kmph", the speed it
// comes into the world at if slower than line speed.
//
// A train may give "forms", the number of the train its rake forms at the
// end of its run (see CheckLinks).
//
// A stop gives either a dwell, and the train leaves once it has stood that
// long, or an arr and a dep to keep to, with an optional min_dwell it stands
// even when late. A pass may give an arr, the time it is due through;
// without one it is untimed. pf is the preferred platform; left out, the
// dispatcher picks. The first point's arr is when the train enters the world,
// or starts standing at a station away from the world's edge (which takes a
// stop, not a pass), and is required; an untimed stop takes no arr anywhere else. Times are in
// minutes.

// ScheduleFile is a schedule file's contents, as written: the trains as
// specs, not yet checked or made into Trains (TrainSpec.Train does that).
// An editor works on these.
type ScheduleFile struct {
	Trains []TrainSpec `json:"trains"`
}

// TrainSpec is a train in a schedule file.
type TrainSpec struct {
	Number       string      `json:"number"`
	Name         string      `json:"name,omitempty"`
	Class        string      `json:"class,omitempty"`
	Priority     int         `json:"priority,omitempty"`
	MaxSpeedKmph float64     `json:"max_speed_kmph"`
	Stock        *Stock      `json:"stock,omitempty"`
	EntryKmph    float64     `json:"entry_kmph,omitempty"`
	Forms        string      `json:"forms,omitempty"`
	Points       []PointSpec `json:"points"`
}

// PointSpec is a point of a train in a schedule file. Unset times are nil.
type PointSpec struct {
	Stn      string            `json:"stn"`
	Kind     SchedulePointKind `json:"kind"` // SpStop or SpPass
	Pf       string            `json:"pf,omitempty"`
	Arr      *float64          `json:"arr,omitempty"`
	Dep      *float64          `json:"dep,omitempty"`
	Dwell    *float64          `json:"dwell,omitempty"`
	MinDwell *float64          `json:"min_dwell,omitempty"`
	// Reverse: the train changes ends here (SchedulePoint.Reverse).
	Reverse bool `json:"reverse,omitempty"`
}

// LoadTrains reads the trains from a schedule file.
func LoadTrains(path string) ([]*Train, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	trains, err := ReadTrains(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return trains, nil
}

// ReadSchedule reads a schedule file's contents as written, without
// checking the trains.
func ReadSchedule(r io.Reader) (ScheduleFile, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var file ScheduleFile
	err := dec.Decode(&file)
	return file, err
}

// LoadSchedule reads a schedule file as written (ReadSchedule).
func LoadSchedule(path string) (ScheduleFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return ScheduleFile{}, err
	}
	defer f.Close()
	file, err := ReadSchedule(f)
	if err != nil {
		return file, fmt.Errorf("%s: %w", path, err)
	}
	return file, nil
}

// ReadTrains reads the trains from a schedule file's contents. It reports
// everything wrong it can find, rather than stopping at the first.
func ReadTrains(r io.Reader) ([]*Train, error) {
	file, err := ReadSchedule(r)
	if err != nil {
		return nil, err
	}
	var trains []*Train
	var errs []error
	for i, spec := range file.Trains {
		t, err := spec.Train()
		if err != nil {
			errs = append(errs, fmt.Errorf("train %d (%s): %w", i, spec.Number, err))
			continue
		}
		trains = append(trains, t)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if err := CheckLinks(trains); err != nil {
		return nil, err
	}
	return trains, nil
}

// CheckLinks checks the trains' rake links (Train.Forms): each names a train
// among them, no train is formed by two, the train formed starts where the
// other ends, both stop there, and no rake goes round in a circle.
func CheckLinks(trains []*Train) error {
	byNumber := map[string]*Train{}
	for _, t := range trains {
		byNumber[t.Number] = t
	}
	formedBy := map[string]string{}
	var errs []error
	for _, a := range trains {
		if a.Forms == "" {
			continue
		}
		b, ok := byNumber[a.Forms]
		if !ok {
			errs = append(errs, fmt.Errorf("train %s forms %s, which is not in the schedule", a.Number, a.Forms))
			continue
		}
		if other, ok := formedBy[b.Number]; ok {
			errs = append(errs, fmt.Errorf("train %s is formed by both %s and %s", b.Number, other, a.Number))
			continue
		}
		formedBy[b.Number] = a.Number
		if len(a.schedule) == 0 || len(b.schedule) == 0 {
			continue // Validate reports it
		}
		last, first := a.schedule[len(a.schedule)-1], b.schedule[0]
		switch {
		case last.StnCode != first.StnCode:
			errs = append(errs, fmt.Errorf("train %s forms %s, but ends at %s and %s starts at %s", a.Number, b.Number, last.StnCode, b.Number, first.StnCode))
		case last.IsPass() || first.IsPass():
			errs = append(errs, fmt.Errorf("train %s forms %s at %s: both must stop there", a.Number, b.Number, last.StnCode))
		}
	}
	for _, a := range trains {
		seen := map[string]bool{a.Number: true}
		for t := a; t.Forms != ""; {
			next, ok := byNumber[t.Forms]
			if !ok {
				break
			}
			if seen[next.Number] {
				if next == a {
					errs = append(errs, fmt.Errorf("train %s: its rake links go round in a circle", a.Number))
				}
				break
			}
			seen[next.Number] = true
			t = next
		}
	}
	return errors.Join(errs...)
}

// Train makes the spec a train, reporting everything wrong with it.
func (spec TrainSpec) Train() (*Train, error) {
	t := &Train{
		Number: spec.Number, Name: spec.Name, Class: spec.Class, Priority: spec.Priority,
		MaxSpeed: units.KMPH(spec.MaxSpeedKmph), Stock: spec.Stock, EntrySpeed: units.KMPH(spec.EntryKmph),
		Forms: spec.Forms,
	}
	var errs []error
	if spec.EntryKmph < 0 {
		errs = append(errs, errors.New("entry_kmph must not be negative"))
	}
	if spec.Stock != nil {
		if err := spec.Stock.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("stock: %w", err))
		}
	}
	if len(spec.Points) == 0 {
		errs = append(errs, errors.New("no points"))
	} else if spec.Points[0].Arr == nil {
		errs = append(errs, errors.New("the first point needs an arr, when the train enters"))
	}
	for k, p := range spec.Points {
		sp, err := p.Point(k == 0)
		if err != nil {
			errs = append(errs, fmt.Errorf("point %d (%s): %w", k, p.Stn, err))
			continue
		}
		t.AddSchedule(sp)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return t, t.Validate()
}

// Point makes the spec a schedule point; first says it is the train's
// first, its entry.
func (p PointSpec) Point(first bool) (*SchedulePoint, error) {
	var errs []error
	for _, v := range []struct {
		name string
		v    *float64
	}{{"arr", p.Arr}, {"dep", p.Dep}, {"dwell", p.Dwell}, {"min_dwell", p.MinDwell}} {
		if v.v != nil && !(*v.v >= 0) {
			errs = append(errs, fmt.Errorf("%s must not be negative", v.name))
		}
	}
	if p.Stn == "" {
		errs = append(errs, errors.New("no stn"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	sp, err := p.point(ids.StnCode(p.Stn), first)
	if err != nil {
		return nil, err
	}
	if p.Reverse {
		if sp.IsPass() {
			return nil, errors.New("a pass cannot reverse")
		}
		sp.Reverse = true
	}
	return sp, nil
}

func (p PointSpec) point(stn ids.StnCode, first bool) (*SchedulePoint, error) {
	switch p.Kind {
	case SpPass:
		if p.Dep != nil || p.Dwell != nil || p.MinDwell != nil {
			return nil, errors.New("a pass takes only an arr")
		}
		return NewPassPoint(stn, value(p.Arr, -1), p.Pf), nil
	case SpStop:
		if p.Dep != nil {
			switch {
			case p.Arr == nil:
				return nil, errors.New("a dep needs an arr")
			case *p.Dep < *p.Arr:
				return nil, errors.New("dep is before arr")
			case p.Dwell != nil:
				return nil, errors.New("a stop with arr and dep takes a min_dwell, not a dwell")
			}
			sp := NewArrDepPoint(stn, *p.Arr, *p.Dep, p.Pf)
			if p.MinDwell != nil {
				sp.WithMinDwell(*p.MinDwell)
			}
			return sp, nil
		}
		switch {
		case p.Dwell == nil:
			return nil, errors.New("a stop needs a dwell, or an arr and a dep")
		case p.MinDwell != nil:
			return nil, errors.New("min_dwell needs an arr and a dep")
		case p.Arr != nil && !first:
			return nil, errors.New("an arr without a dep is only for the first point, the entry")
		}
		sp := NewStopPoint(stn, *p.Dwell, p.Pf)
		if p.Arr != nil {
			sp.SetEntryTime(*p.Arr)
		}
		return sp, nil
	}
	return nil, fmt.Errorf("kind %q, want %s or %s", p.Kind, SpStop, SpPass)
}

// WriteTrains writes the trains' schedules, as planned, as a schedule file.
func WriteTrains(w io.Writer, trains []*Train) error {
	file := ScheduleFile{Trains: []TrainSpec{}}
	for _, t := range trains {
		spec, err := SpecOf(t)
		if err != nil {
			return err
		}
		file.Trains = append(file.Trains, spec)
	}
	return WriteSchedule(w, file)
}

// ScheduleHash identifies the trains' schedules as planned, whatever
// disruptions they have and however far they have run: two sets of trains
// have the same hash when a run would plan them the same. A train with a class
// takes its priority from the profile, so its own is left out.
func ScheduleHash(trains []*Train) (string, error) {
	type planned struct {
		TrainSpec
		Halts []int // the points that are halts, which a schedule file does not say
	}
	var all []planned
	for _, t := range trains {
		spec, err := SpecOf(t)
		if err != nil {
			return "", err
		}
		if t.Class != "" {
			spec.Priority = 0
		}
		if t.lateEntry {
			spec.Points[0].Arr = timeOf(t.plannedEntry)
		}
		p := planned{TrainSpec: spec}
		for k, sp := range t.schedule {
			if sp.halt {
				p.Halts = append(p.Halts, k)
			}
		}
		all = append(all, p)
	}
	b, err := json.Marshal(all)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

// WriteSchedule writes a schedule file.
func WriteSchedule(w io.Writer, file ScheduleFile) error {
	if file.Trains == nil {
		file.Trains = []TrainSpec{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(file)
}

// SpecOf is a train's schedule, as planned, as a schedule file has it.
func SpecOf(t *Train) (TrainSpec, error) {
	spec := TrainSpec{
		Number: t.Number, Name: t.Name, Class: t.Class, Priority: t.Priority,
		MaxSpeedKmph: t.MaxSpeed.InKMPH(), Stock: t.Stock, EntryKmph: t.EntrySpeed.InKMPH(), Forms: t.Forms, Points: []PointSpec{},
	}
	for _, sp := range t.schedule {
		p := PointSpec{Stn: string(sp.StnCode), Pf: sp.SpPfNo, Kind: SpStop, Reverse: sp.Reverse}
		switch sp.kind {
		case SpPass:
			p.Kind, p.Arr = SpPass, timeOf(sp.ArrTime)
		case SpStop:
			p.Arr, p.Dep, p.MinDwell = timeOf(sp.ArrTime), timeOf(sp.DeptTime), timeOf(sp.DwellTime)
		case SpDwell:
			p.Arr, p.Dwell = timeOf(sp.ArrTime), timeOf(sp.DwellTime)
		default:
			return spec, fmt.Errorf("train %s: %s: unknown kind %q", t.Number, sp.StnCode, sp.kind)
		}
		spec.Points = append(spec.Points, p)
	}
	return spec, nil
}

// timeOf is a time to write: nil when it is unset (negative).
func timeOf(t float64) *float64 {
	if t < 0 {
		return nil
	}
	return &t
}

func value(v *float64, unset float64) float64 {
	if v == nil {
		return unset
	}
	return *v
}
