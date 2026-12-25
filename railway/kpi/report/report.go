// Package report holds a run's KPIs as trainapp -kpi writes them, for the
// apps that read them back (trainviz, traindemo) without linking the sim.
// Package kpi works them out.
package report

import "strings"

// Track kinds.
const (
	KindBlock    = "block"    // a running line between stations, outside every station's area
	KindPlatform = "platform" // a station's platform track, loops and main lines alike
	KindThroat   = "throat"   // any other track in a station's area: points and approaches
	KindJunction = "junction" // a switch or diamond of a junction on the line, outside every station's area
)

// Utilization is how much of the run each track was occupied, from the
// first train entering the world to the last leaving it (the window).
type Utilization struct {
	FromMin   float64      `json:"from_min"`
	ToMin     float64      `json:"to_min"`
	Blocks    Summary      `json:"blocks"`
	Platforms Summary      `json:"platforms"`
	Stations  []StationUse `json:"stations"`
	Tracks    []TrackUse   `json:"tracks"`
	// Bands are the profile's capacity_color_band, lowest first, which
	// trainviz colours the tracks by.
	Bands []CapacityBand `json:"capacity_color_band,omitempty"`
	// Capacity is the UIC 406 capacity consumption of each line section,
	// station and junction, in line order; empty if the profile has no
	// kpi.uic406 section. PeakMin is its peak window's length.
	Capacity []GroupCapacity `json:"capacity,omitempty"`
	PeakMin  float64         `json:"peak_min,omitempty"`
	// LineCapacity is the line's capacity: the lowest section's, by each
	// method and view. Nil without capacity groups.
	LineCapacity *LineCapacity `json:"line_capacity,omitempty"`
}

// Kinds of capacity group.
const (
	GroupSection  = "section"  // a line section: the blocks of one running line between two stations
	GroupStation  = "station"  // a station's area: its throats and platform tracks
	GroupJunction = "junction" // a junction's switches and diamonds
)

// On single line a section group runs from one crossing station to the
// next: a station where opposing trains can cross, with two platform tracks
// its line's trains can use, or an end of the line. It holds the blocks
// and the station tracks of every station between, which are only block
// points (Via). On double line every station ends a section.

// GroupCapacity is the UIC 406 capacity consumption of one group of tracks:
// the trains' blocking times on it, compressed as tightly as they go, over
// a window. Run is measured from the run as it went, Plan from each train's
// run alone (nil without free-running times). Limit is the profile's for
// the group's kind, nil if it gives none.
type GroupCapacity struct {
	Name string `json:"name"` // a section as Loss.At, or its crossing stations; else the station's or junction's code
	Kind string `json:"kind"` // GroupSection, GroupStation or GroupJunction
	// Via are the stations a section runs through that are not crossing
	// stations, in line order; their tracks are in the section's.
	Via    []string     `json:"via,omitempty"`
	Tracks []string     `json:"tracks"`
	Run    Consumption  `json:"run"`
	Plan   *Consumption `json:"plan,omitempty"`
	Limit  *Limits      `json:"limit,omitempty"`
	// Headway is IR's line capacity of a section, from its slowest
	// train's headway; nil for nodes, and without free-running times or
	// the profile's efficiency.
	Headway *Headway `json:"headway,omitempty"`
}

// MaxCapacity is how many trains a group could carry at most: at 100% of
// the window (PerDay, PerHour) and at what is usable, the profile's limit
// or efficiency (Usable…; 0 without one).
type MaxCapacity struct {
	PerDay        float64 `json:"per_day"`
	PerHour       float64 `json:"per_hour"`
	UsablePerDay  float64 `json:"usable_per_day"`
	UsablePerHour float64 `json:"usable_per_hour"`
}

// Headway is a section's capacity after IR (Scott's formula): 1440 min, or
// 60, over the headway of its slowest train, its solo staircase compressed
// against a copy of itself; usable at the profile's efficiency factor.
type Headway struct {
	Train      string  `json:"train"`
	HeadwayMin float64 `json:"headway_min"`
	MaxCapacity
}

// LineCapacity is the lowest usable section capacity by each method: from
// the consumption as run (Run) and as planned (Plan), and from the
// headway. Each is nil where no section has one.
type LineCapacity struct {
	Run     *LineFigure `json:"run,omitempty"`
	Plan    *LineFigure `json:"plan,omitempty"`
	Headway *LineFigure `json:"headway,omitempty"`
}

// LineFigure is the section that sets the line's capacity, and the figure.
type LineFigure struct {
	Section string `json:"section"`
	MaxCapacity
}

// Consumption is how much of a window the compressed blocking times take.
// The peak is the worst window of Utilization.PeakMin, from PeakFromMin;
// the daily window is 1440 min from the first train's entry, or to the
// last one's exit if that is later (WindowMin). Percentages, 0 to 100 and
// more where the trains do not fit.
type Consumption struct {
	Trains      int     `json:"trains"`
	PeakFromMin float64 `json:"peak_from_min"`
	PeakPct     float64 `json:"peak_pct"`
	DailyPct    float64 `json:"daily_pct"`
	WindowMin   float64 `json:"window_min"`
	// PeakTrains are the trains with blocking time in the peak window.
	PeakTrains int `json:"peak_trains"`
	// Max is how many trains of the same mix the group could carry: the
	// trains over the share they take, a day from the daily window, an
	// hour from the peak; nil with no trains.
	Max *MaxCapacity `json:"max,omitempty"`
}

// Limits are the capacity consumption a group should stay within, in
// percent.
type Limits struct {
	PeakPct  float64 `json:"peak_pct"`
	DailyPct float64 `json:"daily_pct"`
}

// Over is whether c goes over the limits l, which may be nil.
func (c Consumption) Over(l *Limits) bool {
	return l != nil && (c.PeakPct > l.PeakPct+1e-9 || c.DailyPct > l.DailyPct+1e-9)
}

// Critical is the group of kind with the highest run peak against its
// peak limit (or, without limits, the highest run peak); nil if none.
// Kind "node" matches stations and junctions alike.
func (u Utilization) Critical(kind string) *GroupCapacity {
	var best *GroupCapacity
	score := func(g *GroupCapacity) float64 {
		if g.Limit != nil && g.Limit.PeakPct > 0 {
			return g.Run.PeakPct / g.Limit.PeakPct
		}
		return g.Run.PeakPct / 100
	}
	for i := range u.Capacity {
		g := &u.Capacity[i]
		if g.Kind != kind && !(kind == "node" && g.Kind != GroupSection) {
			continue
		}
		if best == nil || score(g) > score(best) {
			best = g
		}
	}
	return best
}

// Band is the band an occupancy, a share of the window, falls in, as an
// index into Bands; -1 if it is under every band.
func (u Utilization) Band(occupancy float64) int {
	return bandOf(len(u.Bands), func(i int) float64 { return u.Bands[i].OverPct }, 100*occupancy)
}

// Summary sums up the tracks of one kind. Occupancies are shares of the
// window, 0 to 1.
type Summary struct {
	Tracks        int     `json:"tracks"`
	MeanOccupancy float64 `json:"mean_occupancy"`
	MinOccupancy  float64 `json:"min_occupancy"`
	MaxOccupancy  float64 `json:"max_occupancy"`
	// MeanStanding is the share of the window a train stood on one of the
	// tracks, on average; StandingMin the minutes trains stood on them in
	// all. On blocks, that is trains standing in section.
	MeanStanding float64 `json:"mean_standing"`
	StandingMin  float64 `json:"standing_min"`
}

// StationUse is how busy a station's platform tracks were.
type StationUse struct {
	Stn       string  `json:"stn"`
	Platforms int     `json:"platforms"`
	Occupancy float64 `json:"occupancy"` // mean over its platform tracks
	// StandingMin is the minutes trains stood on its platform tracks: their
	// dwells and their waits.
	StandingMin float64 `json:"standing_min"`
}

// TrackUse is how one track was used. A train is running on it until its
// front reaches the far end, then standing until it leaves.
type TrackUse struct {
	Track         string  `json:"track"`
	Kind          string  `json:"kind"` // KindBlock, KindPlatform, KindThroat or KindJunction
	Stn           string  `json:"stn,omitempty"`
	Pf            string  `json:"pf,omitempty"`
	Entries       int     `json:"entries"`
	OccupiedMin   float64 `json:"occupied_min"`
	RunningMin    float64 `json:"running_min"`
	StandingMin   float64 `json:"standing_min"`
	Occupancy     float64 `json:"occupancy"`
	Running       float64 `json:"running"`
	Standing      float64 `json:"standing"`
	TrainsPerHour float64 `json:"trains_per_hour"`
	// Section is the section a block is part of, named as Loss.At; empty
	// for other tracks.
	Section string `json:"section,omitempty"`
	// Group is the capacity group the track is in (GroupCapacity.Name):
	// its section, station or junction. Empty for a block no train ran.
	Group string `json:"group,omitempty"`
	// Split is what the occupied minutes went on, by cause: CauseFree and
	// CauseDwell are needed, the rest lost. They sum to OccupiedMin.
	Split []Share `json:"split,omitempty"`
}

// Report is a run's KPIs.
type Report struct {
	// StartMin is when the run started, if it was started from a saved
	// state; nil for a whole run. Everything is then measured from it: the
	// delays leave out what each train had lost by then
	// (Train.StartDelayMin) and are negative where one made up time, and
	// only the minutes after it count. FinishedBefore are the trains that
	// had left by then: in PerTrain, but not counted anywhere.
	StartMin       *float64 `json:"start_min,omitempty"`
	FinishedBefore int      `json:"finished_before,omitempty"`

	Trains     int      `json:"trains"`
	Finished   int      `json:"finished"`
	Unfinished []string `json:"unfinished,omitempty"`
	// Delay is against free-running time; nil without Options.Free.
	Delay *Stats `json:"delay,omitempty"`
	// Lateness is against the timetable, for timed trains; nil if none.
	Lateness *Stats `json:"lateness,omitempty"`
	// Disruption splits the delay; nil without disruptions.
	Disruption *Split `json:"disruption,omitempty"`
	// LongestWait is the longest single wait of any train; nil if none.
	LongestWait *Wait   `json:"longest_wait,omitempty"`
	WaitMin     float64 `json:"wait_min"` // every train's waits, in all
	// Holds and PlatformChanges are precedence's decisions; HeldMin is how
	// long the holds lasted in all.
	Holds           int         `json:"holds"`
	HeldMin         float64     `json:"held_min"`
	PlatformChanges int         `json:"platform_changes"`
	Utilization     Utilization `json:"utilization"`
	PerTrain        []Train     `json:"per_train"`
	// DelayBands are the profile's delay_color_band, lowest first, which
	// trainviz colours the trains' delays by.
	DelayBands []DelayBand `json:"delay_color_band,omitempty"`
	// StationDelays are how late the trains were at each station, in line
	// order; BlockDelays the delay they gained on each block. Empty without
	// free-running times.
	StationDelays []StationDelay `json:"station_delays,omitempty"`
	BlockDelays   []BlockDelay   `json:"block_delays,omitempty"`
	// ParetoPct is the profile's pareto_pct: the share of the minutes, in
	// percent, a Pareto chart marks off its vital few at. 0 in older files;
	// see Pareto.
	ParetoPct float64 `json:"pareto_pct,omitempty"`
	// Overrides are the operator's overrides of precedence decisions, those
	// before StartMin included, and what became of each.
	Overrides []Override `json:"overrides,omitempty"`
}

// What became of an override, as sim.OverrideOutcome.
const (
	OverrideTook    = "took_effect"
	OverrideRefused = "refused"
	OverrideTooLate = "too_late"
	OverrideNever   = "never_came_up"
)

// Override is an operator's override and what became of it. Its first
// fields are an overrides file's.
type Override struct {
	T        *float64 `json:"t,omitempty"`
	Action   string   `json:"action"`
	Decision string   `json:"decision,omitempty"`
	Train    string   `json:"train,omitempty"`
	For      string   `json:"for,omitempty"`
	Station  string   `json:"station,omitempty"`
	Pf       string   `json:"pf,omitempty"`
	Until    string   `json:"until,omitempty"`

	Outcome string  `json:"outcome,omitempty"`
	Detail  string  `json:"detail,omitempty"`
	AtMin   float64 `json:"at_min,omitempty"` // when that was settled
}

// OutcomeText is the outcome in words: "took effect".
func (o Override) OutcomeText() string { return strings.ReplaceAll(o.Outcome, "_", " ") }

// DefaultParetoPct is where a Pareto chart is cut without pareto_pct.
const DefaultParetoPct = 80

// Pareto is ParetoPct, or DefaultParetoPct if the file has none.
func (r *Report) Pareto() float64 {
	if r.ParetoPct > 0 {
		return r.ParetoPct
	}
	return DefaultParetoPct
}

// Causes: why a train lost time, or what a track's occupied time went on.
const (
	CauseDisruption = "disruption"   // primary delay: Kind is the disruption's kind
	CauseHeld       = "held"         // a precedence hold: Kind is the hold's kind
	CauseSignal     = "signal stop"  // stopped at a signal, not held
	CauseStation    = "station wait" // standing past the dwell, not held
	CauseEntry      = "entry"        // waiting to enter the world, not held
	CauseRunning    = "running"      // a delay: slower running (Kind RunSection) or a longer dwell (RunDwell) than running free
	CauseRake       = "rake late"    // a train formed from another's rake: that train came in late, or the turnaround ran past its time

	// for occupancy only
	CauseFree   = "free running"   // the time running free takes: needed
	CauseDwell  = "dwell"          // the planned dwell: needed
	CauseSlower = "slower running" // running, or standing on the line, beyond that
)

// Kinds of CauseRunning.
const (
	RunSection = "section"
	RunDwell   = "dwell"
)

// Where a loss happened.
const (
	WhereStation = "station"
	WhereSection = "section"
	WhereEntry   = "entry"
)

// Loss is a piece of a train's delay: where, why, and how many minutes. A
// finished train's losses sum to its DelayMin; Min is negative where it
// made up time.
type Loss struct {
	Cause string `json:"cause"`
	// Kind is the hold's or the disruption's kind, e.g. "overtake" or
	// "stand"; for CauseRunning, RunSection or RunDwell.
	Kind string `json:"kind,omitempty"`
	// For is the train waited for, or made way for.
	For   string `json:"for,omitempty"`
	Where string `json:"where"` // WhereStation, WhereSection or WhereEntry
	// At is the station, the section ("PDKT–KKDI" on a single line, else
	// "PDKT→KKDI"), or for an entry the station entered at.
	At string `json:"at"`
	// Track is the track it happened on, by name; empty for an entry.
	Track   string  `json:"track,omitempty"`
	FromMin float64 `json:"from_min"`
	Min     float64 `json:"min"`
}

// Share is a part of a track's occupied minutes, by cause.
type Share struct {
	Cause string  `json:"cause"`
	Kind  string  `json:"kind,omitempty"`
	Min   float64 `json:"min"`
}

// Call is a train at one point of its schedule. Times are -1 and the
// measures nil where the train never got there, and the delays nil without
// free-running times.
type Call struct {
	Stn    string  `json:"stn"`
	Pass   bool    `json:"pass,omitempty"`
	ArrMin float64 `json:"arr_min"`
	DepMin float64 `json:"dep_min"`
	// DelayMin is how much later than running free the train was here: on
	// arriving, but at its first point on leaving, as arriving there is
	// getting onto the line.
	DelayMin *float64 `json:"delay_min,omitempty"`
	// ApproachMin is the delay it gained on the way here from its last
	// point (at its first, getting onto the line), and StationMin the delay
	// it gained here, from arriving to leaving.
	ApproachMin *float64 `json:"approach_min,omitempty"`
	StationMin  *float64 `json:"station_min,omitempty"`
	// LateMin is how late it was here against the timetable, early counting
	// as on time; nil where the timetable gives no time.
	LateMin *float64 `json:"late_min,omitempty"`
}

// StationDelay is how late the trains were at one station.
type StationDelay struct {
	Stn string `json:"stn"`
	// Calls are the calls measured, Stops and Passes of them.
	Calls  int `json:"calls"`
	Stops  int `json:"stops"`
	Passes int `json:"passes"`
	// Punctual is the share of the calls no later than each of the
	// thresholds, as for the run.
	Punctual []Punctuality `json:"punctual"`
	MeanMin  float64       `json:"mean_min"`
	Worst    string        `json:"worst,omitempty"`
	WorstMin float64       `json:"worst_min"`
	// ApproachMin and StationMin are the delay gained on the way here and
	// standing here, by all the trains.
	ApproachMin float64 `json:"approach_min"`
	StationMin  float64 `json:"station_min"`
	// LateCalls are the calls the timetable gives a time for, and
	// LatePunctual the share of them on time against it.
	LateCalls    int           `json:"late_calls,omitempty"`
	LatePunctual []Punctuality `json:"late_punctual,omitempty"`
}

// BlockDelay is the delay trains gained on one block: how much longer they
// took over it than running free.
type BlockDelay struct {
	Track     string  `json:"track"`
	Trains    int     `json:"trains"`
	GainedMin float64 `json:"gained_min"`
	Worst     string  `json:"worst,omitempty"`
	WorstMin  float64 `json:"worst_min"`
}

// DelayBand is the band a delay in minutes falls in, as an index into
// DelayBands; -1 if it is under every band.
func (r *Report) DelayBand(min float64) int {
	return bandOf(len(r.DelayBands), func(i int) float64 { return r.DelayBands[i].OverMin }, min)
}

// Stats sums up the delays of the finished trains it counts.
type Stats struct {
	Trains   int     `json:"trains"`
	TotalMin float64 `json:"total_min"`
	MeanMin  float64 `json:"mean_min"`
	// WeightedMeanMin weights each train's delay by its base priority (all
	// alike if no train has one).
	WeightedMeanMin float64       `json:"weighted_mean_min"`
	Punctual        []Punctuality `json:"punctual"`
	// Worst is the train with the largest delay, empty if none has any.
	Worst    string  `json:"worst,omitempty"`
	WorstMin float64 `json:"worst_min"`
}

// Punctuality is the share of trains, 0 to 1, no later than WithinMin.
type Punctuality struct {
	WithinMin float64 `json:"within_min"`
	Trains    int     `json:"trains"`
	Share     float64 `json:"share"`
}

// Split is the delay against free-running time, split into the disruptions'
// own minutes and the rest.
type Split struct {
	PrimaryMin     float64 `json:"primary_min"`
	ReactionaryMin float64 `json:"reactionary_min"`
}

// Wait kinds.
const (
	WaitEntry   = "entry"   // waiting to enter the world
	WaitSignal  = "signal"  // stopped at a signal
	WaitStation = "station" // standing at a station past its dwell, e.g. held for another train
	WaitRake    = "rake"    // a train formed from another's rake, waiting for that train to come in
)

// Wait is a train standing longer than its schedule asks.
type Wait struct {
	Train   string  `json:"train"`
	Kind    string  `json:"kind"`
	At      string  `json:"at"` // the station, or for a signal the track stood on
	FromMin float64 `json:"from_min"`
	Min     float64 `json:"min"`
	// Cause is why: CauseHeld, CauseSignal, CauseStation, CauseEntry or CauseRake, by
	// most of its minutes; For the train it waited for or made way for.
	Cause string `json:"cause,omitempty"`
	For   string `json:"for,omitempty"`
}

// Train is one train's KPIs. Times are -1 and the measures nil where the
// train never got that far.
type Train struct {
	Train    string `json:"train"`
	Class    string `json:"class,omitempty"`
	Priority int    `json:"priority"`
	Finished bool   `json:"finished"`
	// EntryMin is the planned entry, before any disruption.
	EntryMin   float64  `json:"entry_min"`
	ExitMin    float64  `json:"exit_min"`
	JourneyMin float64  `json:"journey_min"`
	FreeRunMin *float64 `json:"free_run_min,omitempty"`
	DelayMin   *float64 `json:"delay_min,omitempty"`
	LateMin    *float64 `json:"late_min,omitempty"`
	// StartDelayMin and StartLateMin are the delay and the lateness the
	// train had when the run was started from a state (Report.StartMin),
	// which DelayMin and LateMin leave out. LeftBefore is set if it had
	// left the world by then.
	StartDelayMin *float64 `json:"start_delay_min,omitempty"`
	StartLateMin  *float64 `json:"start_late_min,omitempty"`
	LeftBefore    bool     `json:"left_before,omitempty"`
	PrimaryMin    float64  `json:"primary_min,omitempty"`
	WaitMin       float64  `json:"wait_min"`
	Waits         []Wait   `json:"waits,omitempty"`
	Calls         []Call   `json:"calls,omitempty"`
	// Losses split DelayMin by place and cause; empty without it.
	Losses []Loss `json:"losses,omitempty"`
}

// CapacityBand is how busy a track is that was occupied OverPct percent of
// the run or more, up to the next band.
type CapacityBand struct {
	OverPct float64 `json:"over_pct"`
	Name    string  `json:"name"`
	// Color is an ANSI 256-colour number, e.g. "42"; empty for trainviz's
	// own, by the band's place in the list.
	Color string `json:"color,omitempty"`
}

// DelayBand is how late a train is that was OverMin minutes late or more,
// up to the next band. It only names and colours the delay, unlike the
// sim's delay bands, which change priorities.
type DelayBand struct {
	OverMin float64 `json:"over_min"`
	Name    string  `json:"name"`
	Color   string  `json:"color,omitempty"` // as CapacityBand's
}

// bandOf is the last of n bands, lowest first, whose start v reaches; -1 if
// it is under them all.
func bandOf(n int, from func(int) float64, v float64) int {
	band := -1
	for i := range n {
		if v >= from(i)-1e-9 {
			band = i
		}
	}
	return band
}
