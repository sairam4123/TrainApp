package infra

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"trainapp/railway/ids"
	"trainapp/units"
)

type Station struct {
	Code ids.StnCode
	Name string
	// Halt marks a stopping place that is not a block station: on single
	// line, the line either side of it is one absolute block (see Block).
	Halt bool

	pfNoMapCache map[string]ids.TrackID
	platforms    map[ids.TrackID]*Platform

	// built by World.Finalize, see station_tracks.go
	area      map[ids.TrackID]struct{}
	mainFor   map[ids.TrackID]*Platform     // running line -> its main line
	mainRoute map[ids.TrackID][]ids.TrackID // running line -> the way onto its main line
	reaches   map[ids.TrackID][]ids.TrackID // running line -> the platform tracks it reaches
	class     map[ids.TrackID]TrackClass
	// a train can run through it; see RunsThrough
	runsThrough bool
}

type Platform struct {
	Id ids.TrackID

	PfNo   string
	Length units.Meters

	Track *TrackSegment

	// Islands names the physical platforms the track runs beside: two tracks
	// of a station with a name in common share one, so passengers walk
	// straight across. Empty if that is not known.
	Islands []string
}

// SharesPlatform reports whether the two tracks run either side of one
// physical platform, or are the same track.
func (pf *Platform) SharesPlatform(other *Platform) bool {
	return pf == other || slices.ContainsFunc(pf.Islands, func(name string) bool { return slices.Contains(other.Islands, name) })
}

func (stn *Station) Init() {
	stn.pfNoMapCache = make(map[string]ids.TrackID)
	stn.platforms = make(map[ids.TrackID]*Platform)
}

// NewStationPlatform registers track as platform pfNo. The track must already
// be in the graph. It panics if either the platform number or the track is
// already registered at this station.
func (stn *Station) NewStationPlatform(track *TrackSegment, pfNo string, length units.Meters) {
	if track.Id.IsZero() {
		panic(fmt.Sprintf("infra: station %s platform %s: add the track to the graph before registering it", stn.Code, pfNo))
	}
	if _, ok := stn.pfNoMapCache[pfNo]; ok {
		panic(fmt.Sprintf("infra: station %s already has a platform %s", stn.Code, pfNo))
	}
	if _, ok := stn.platforms[track.Id]; ok {
		panic(fmt.Sprintf("infra: track %s is already a platform of station %s", track, stn.Code))
	}
	pf := &Platform{
		Id:     track.Id,
		PfNo:   pfNo,
		Length: length,
		Track:  track,
	}
	stn.platforms[pf.Id] = pf
	stn.pfNoMapCache[pf.PfNo] = pf.Id
}

// AddIsland names a physical platform that platform pfNo's track runs beside
// (Platform.Islands). It panics if the station has no such platform.
func (stn *Station) AddIsland(pfNo, island string) {
	pf, ok := stn.PlatformNo(pfNo)
	if !ok {
		panic(fmt.Sprintf("infra: station %s has no platform %s", stn.Code, pfNo))
	}
	pf.Islands = append(pf.Islands, island)
}

// PlatformNo returns the station's platform with the number, if it has one.
func (stn *Station) PlatformNo(pfNo string) (*Platform, bool) {
	pf, ok := stn.platforms[stn.pfNoMapCache[pfNo]]
	return pf, ok
}

func (stn *Station) FindStnPlatform(pfNo string) *TrackSegment {
	pfTrackId, ok := stn.pfNoMapCache[pfNo]
	if !ok {
		return nil
	}
	pf, ok := stn.platforms[pfTrackId]
	if ok {
		return pf.Track
	}
	return nil
}

// Platforms returns the station's platforms ordered by platform number.
func (stn *Station) Platforms() []*Platform {
	return slices.SortedFunc(maps.Values(stn.platforms), func(a, b *Platform) int {
		return cmp.Or(cmp.Compare(len(a.PfNo), len(b.PfNo)), cmp.Compare(a.PfNo, b.PfNo))
	})
}

func (stn *Station) IsPlatform(trackId ids.TrackID) bool {
	_, ok := stn.platforms[trackId]
	return ok
}
