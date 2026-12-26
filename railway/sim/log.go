package sim

import (
	"io"
	"log/slog"
	"math"
	"strings"
	"trainapp/des"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/interlocking"
	"trainapp/railway/ops"
	"trainapp/units"
)

// LogFormat selects how the run log is written. Both formats carry the same
// keys, so a log can be switched between them without changing its readers.
type LogFormat string

const (
	// LogText writes logfmt: one line of key=value pairs per entry, values
	// with spaces quoted. Easy to read and to split with grep/awk or any
	// logfmt parser. The default.
	LogText LogFormat = "text"
	// LogJSON writes one JSON object per line.
	LogJSON LogFormat = "json"
)

// Every log entry has these keys, in this order:
//
//	t      sim time in minutes, rounded to 0.001
//	level  INFO for events, WARN for trains that never finished, ERROR for a failed run
//	event  the event or dispatcher decision, e.g. TRACK_ENTER, ROUTE_WAIT
//
// followed by keys that depend on the entry:
//
//	train, name           the train's number and name (all train entries)
//	track, length_m       the track the train's front is on, or the track released
//	from, to, edges, path a granted route: start and end point, edge count, tracks in order
//	limit, until          a movement authority: last edge index and its track
//	station, pf, entry    a route request: target station, preferred platform, world entry or not
//	reason, blocked_by    why a request waits, and the tracks it waits on
//	released              the track whose release let a waiting request through
//	priority, delay       a waiting train's priority and minutes late (route waits, retries, stuck trains);
//	                      on PRIORITY_CHANGE, priority is the new base priority
//	phase, since          a train that never finished: its phase and when it started waiting
//	cycle, trains         a DEADLOCK: who waits for whom, and on what; the trains in it
//	kmph                  a train that accelerates or brakes: its speed as its front enters a track
//	                      (TRACK_ENTER) or runs through a pass (TRAIN_PASS)
//	running               a route granted to a running train, which asked for it on approach
//	err                   why the run failed
//
// Precedence entries (see precedence.go):
//
//	decision              the decision's id, e.g. hold:0452U>0451U@PDKT, pf:0453D@PDKT or defer:0452U>0451U@TPJ
//	kind                  overtake, cross, platform or manual
//	for                   the train it makes way for
//	at                    where the train is held: its station, or the track it stands on
//	gain, wait            minutes the other train saves; minutes the held one is expected to wait
//	trail, trail_to       minutes the other train would lose trailing it, never held, up to station trail_to
//	to                    a deferral: the station where the train is to be held instead
//	gain_here, wait_here  a deferral: gain and wait of holding it where it was let go
//	rule, source          the hold rule that decided it; auto or manual
//	status, held          how a hold ended (released, expired, overridden) and how long it lasted;
//	                      a deferral ends done (it got there), released or overridden
//	pf_from, pf_to        a platform change: timetabled platform and the one given
//	action                an override: release, hold, platform or disable
const (
	keyTime  = "t"
	keyEvent = "event"
)

// LogPath is where Run writes the log.
func (s *Sim) LogPath() string {
	if s.LogFormat == LogJSON {
		return s.outputPath("logs", "logs.jsonl")
	}
	return s.outputPath("logs", "logs.log")
}

// newLogger writes entries stamped with the sim time instead of the wall
// clock, so the same scenario always produces the same log. An Observer gets
// every entry too.
func (s *Sim) newLogger(w io.Writer) *slog.Logger {
	h := s.newHandler(w)
	if s.Observer != nil {
		h = slog.NewMultiHandler(h, &observerHandler{obs: s.Observer})
	}
	return slog.New(h)
}

func (s *Sim) newHandler(w io.Writer) slog.Handler {
	opts := &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) > 0 {
				return a
			}
			switch a.Key {
			case slog.TimeKey:
				return slog.Float64(keyTime, roundTime(s.CurTime()))
			case slog.MessageKey:
				a.Key = keyEvent
			}
			return a
		},
	}
	if s.LogFormat == LogJSON {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

func roundTime(t float64) float64 {
	return math.Round(t*1000) / 1000
}

func trainAttrs(t *ops.Train) []any {
	return []any{"train", t.Number, "name", t.Name}
}

func joinTracks(tracks []*infra.TrackSegment) string {
	names := make([]string, len(tracks))
	for i, t := range tracks {
		names[i] = t.String()
	}
	return strings.Join(names, ",")
}

// joinTrackIDs names the tracks the way the rest of the log does.
func (s *Sim) joinTrackIDs(tracks []ids.TrackID) string {
	names := make([]string, len(tracks))
	for i, id := range tracks {
		names[i] = id.String()
		if trk, ok := s.world.TrackGraph.GetTrack(id); ok {
			names[i] = trk.String()
		}
	}
	return strings.Join(names, ",")
}

func routeAttrs(route *interlocking.Route) []any {
	tracks := make([]*infra.TrackSegment, route.End())
	for i := range tracks {
		tracks[i] = route.Step(i).Edge.Track
	}
	return []any{
		"from", route.Path().InitPoint.Id.String(),
		"to", route.Step(route.End() - 1).To.Id.String(),
		"edges", route.End(),
		"path", joinTracks(tracks),
	}
}

func (s *Sim) logEvent(ev des.Event[ops.RailwayEvent]) {
	attrs := []any{"train", ev.TrainID}
	if tc, ok := s.trainCtrllers[ids.TrainID{Number: ev.TrainID}]; ok {
		attrs = trainAttrs(tc.train)
	}
	switch data := ev.Data.(type) {
	case *ops.Train:
		if trk := data.CurrentTrack(); trk != nil {
			attrs = append(attrs, "track", trk.String(), "length_m", int(trk.Length))
		}
		if tc, ok := s.trainCtrllers[data.ID()]; ok && ev.Type == ops.TrackEntered && tc.dynamic() {
			_, v := tc.position()
			attrs = append(attrs, "kmph", roundKmph(v))
		}
		switch ev.Type {
		case ops.TrainArrived:
			attrs = append(attrs, s.overhangAttrs(data)...)
		case ops.TrainStarted:
			attrs = append(attrs, "toward", data.FacingToward.Id.String())
			attrs = append(attrs, s.overhangAttrs(data)...)
		case ops.TrainForms:
			attrs = append(attrs, "forms", data.Number)
		case ops.TrainFormed:
			attrs = append(attrs, "from", s.FormedFrom(data))
		}
	case *infra.TrackSegment:
		attrs = append(attrs, "track", data.String())
	case *ops.MovementAuthority:
		attrs = append(attrs, "limit", data.Limit(), "until", data.Route().Step(data.Limit()).Edge.Track.String())
	case *interlocking.Route:
		attrs = append(attrs, routeAttrs(data)...)
		if tc, ok := s.trainCtrllers[data.Train()]; ok && ev.Type == ops.RouteGranted && tc.phase == phaseRunning {
			attrs = append(attrs, "running", true) // granted on approach
		}
	case priorityChange:
		attrs = append(attrs, "priority", data.to)
	case string:
		if ev.Type == ops.PrecedenceReview {
			attrs = append(attrs, "decision", data)
		}
	}
	s.log.Info(string(ev.Type), attrs...)
}

// overhangAttrs are how far a train arriving at a stop stands beyond the
// platform and the extra dwell that costs, if it does.
func (s *Sim) overhangAttrs(t *ops.Train) []any {
	stop, ok := t.CurrentStop()
	if !ok {
		return nil
	}
	stn, ok := s.world.GetStation(stop.StnCode)
	if !ok {
		return nil
	}
	over, extra := s.overhang(t, stop, platformOf(stn, t.CurrentTrack()))
	if over <= 0 {
		return nil
	}
	return []any{"overhang_m", int(math.Ceil(float64(over))), "extra_dwell", roundTime(extra)}
}

// logPass notes a train running through a pass without stopping.
func (s *Sim) logPass(t *ops.Train, sp *ops.SchedulePoint) {
	attrs := append(trainAttrs(t), "station", sp.StnCode.String(), "pf", sp.ActPfNo)
	if tc, ok := s.trainCtrllers[t.ID()]; ok {
		_, v := tc.position()
		attrs = append(attrs, "kmph", roundKmph(v))
	}
	s.log.Info("TRAIN_PASS", attrs...)
}

// roundKmph is a speed in km/h to one decimal.
func roundKmph(v units.MetersPerMin) float64 {
	return math.Round(v.InKMPH()*10) / 10
}

func (s *Sim) priorityAttrs(t *ops.Train) []any {
	return []any{"priority", s.Priority(t.ID()), "delay", roundTime(float64(t.Delay(s.CurTime())))}
}

func (s *Sim) logRouteWait(req *RouteRequest, blockers []ids.TrackID) {
	attrs := append(trainAttrs(req.Train),
		"station", req.Station.Code.String(), "pf", req.PrefPfNo, "entry", req.Entry,
		"reason", req.LastErr.Error(), "blocked_by", s.joinTrackIDs(blockers))
	s.log.Info("ROUTE_WAIT", append(attrs, s.priorityAttrs(req.Train)...)...)
}

func (s *Sim) logRouteRetryOK(req *RouteRequest, released *infra.TrackSegment) {
	attrs := append(trainAttrs(req.Train), "station", req.Station.Code.String())
	if released != nil {
		attrs = append(attrs, "released", released.String())
	}
	s.log.Info("ROUTE_RETRY_OK", append(attrs, s.priorityAttrs(req.Train)...)...)
}

func (s *Sim) trainByID(id ids.TrainID) *ops.Train {
	if tc, ok := s.trainCtrllers[id]; ok {
		return tc.train
	}
	return &ops.Train{Number: id.Number}
}

func roundMin(m units.Minutes) float64 { return roundTime(float64(m)) }

func (s *Sim) logHold(d *Decision) {
	attrs := append(trainAttrs(s.trainByID(d.Train)),
		"decision", d.ID, "kind", string(d.Kind), "for", d.For.Number, "at", d.At,
		"gain", roundMin(d.Gain), "wait", roundMin(d.Wait), "rule", d.Rule, "source", d.Source, "reason", d.Reason)
	if d.Trail > 0 {
		attrs = append(attrs, "trail", roundMin(d.Trail), "trail_to", d.TrailTo)
	}
	s.log.Info("PRECEDENCE_HOLD", attrs...)
}

func (s *Sim) logDefer(d *Decision) {
	attrs := append(trainAttrs(s.trainByID(d.Train)),
		"decision", d.ID, "for", d.For.Number, "at", d.At, "to", d.To,
		"gain", roundMin(d.Gain), "wait", roundMin(d.Wait), "gain_here", roundMin(d.GainHere), "wait_here", roundMin(d.WaitHere),
		"trail", roundMin(d.Trail), "trail_to", d.TrailTo, "rule", d.Rule, "reason", d.Reason)
	s.log.Info("PRECEDENCE_DEFERRED", attrs...)
}

func (s *Sim) logRelease(d *Decision) {
	attrs := append(trainAttrs(s.trainByID(d.Train)), "decision", d.ID, "status", d.Status)
	if d.Action == ActionHold {
		attrs = append(attrs, "held", roundTime(d.Ended-d.Since))
	}
	s.log.Info("PRECEDENCE_RELEASE", attrs...)
}

func (s *Sim) logPlatformChange(d *Decision) {
	attrs := append(trainAttrs(s.trainByID(d.Train)),
		"decision", d.ID, "station", d.At, "pf_from", d.PfFrom, "pf_to", d.PfTo, "for", d.For.Number, "reason", d.Reason, "source", d.Source)
	s.log.Info("PLATFORM_CHANGE", attrs...)
}

func (s *Sim) logSkipped(t *ops.Train, id string, c conflict, at, reason string) {
	attrs := append(trainAttrs(t),
		"decision", id, "kind", string(c.Kind), "for", c.For.Number, "at", at,
		"gain", roundMin(c.Saving), "wait", roundMin(c.Wait), "reason", reason)
	if c.trail > 0 {
		attrs = append(attrs, "trail", roundMin(units.Min(c.trail)), "trail_to", c.TrailTo)
	}
	s.log.Info("PRECEDENCE_SKIPPED", attrs...)
}

func (s *Sim) logOverride(o Override, status, reason string) {
	attrs := []any{"train", o.Train, "action", string(o.Action), "decision", o.Decision, "for", o.For,
		"station", o.Station, "pf", o.Pf, "status", status}
	if o.Until != "" {
		attrs = append(attrs, "until", o.Until)
	}
	if reason != "" {
		attrs = append(attrs, "reason", reason)
	}
	s.log.Info("PRECEDENCE_OVERRIDE", attrs...)
}

func (s *Sim) logDeadlock(d *Deadlock) {
	names := make([]string, len(d.Cycle))
	for i, id := range d.Trains() {
		names[i] = id.String()
	}
	s.log.Error("DEADLOCK", "since", roundTime(d.Since), "trains", strings.Join(names, ","), "cycle", d.String())
}

func (s *Sim) logStuck(st TrainStatus) {
	attrs := append(trainAttrs(st.Train), "phase", st.Phase)
	if w := st.Waiting; w != nil {
		attrs = append(attrs, "station", w.Station.Code.String(), "pf", w.PrefPfNo, "since", roundTime(w.Since), "reason", w.LastErr.Error())
	}
	attrs = append(attrs, "priority", st.Priority, "delay", roundTime(float64(st.Delay)))
	s.log.Warn("STUCK", attrs...)
}
