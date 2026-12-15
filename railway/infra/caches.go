package infra

import "trainapp/railway/ids"

// worldCache holds answers about the layout that cost a search to work out
// and never change while the layout does not: the ranked paths between two
// places, and whether a station can be reached the right way from a
// position. A World keeps one, shared by every sim run on it (the main run,
// the free-running runs of each train alone, trainbench's runs under each
// rule), so each answer is searched for once. It is dropped whenever the
// world or its track graph changes.
type worldCache struct {
	gen      uint64 // TrackGraph.gen it was built for
	ranked   map[rankedKey][]RankedPath
	rightWay map[rightWayKey]bool
}

type rankedKey struct {
	from ids.PointID
	via  ids.TrackID
	to   ids.TrackID
}

type rightWayKey struct {
	start positionKey
	stn   ids.StnCode
	call  bool
}

// dropCaches forgets every cached answer; the world has changed.
func (w *World) dropCaches() {
	w.cacheMu.Lock()
	w.cache = nil
	w.cacheMu.Unlock()
}

// cached returns the world's cache, a fresh one if the track graph has
// changed since it was built. The caller must hold cacheMu.
func (w *World) cached() *worldCache {
	w.TrackGraph.reachMu.Lock()
	gen := w.TrackGraph.gen
	w.TrackGraph.reachMu.Unlock()
	if w.cache == nil || w.cache.gen != gen {
		w.cache = &worldCache{gen: gen, ranked: map[rankedKey][]RankedPath{}, rightWay: map[rightWayKey]bool{}}
	}
	return w.cache
}

func (w *World) lookupRanked(k rankedKey) ([]RankedPath, bool) {
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	r, ok := w.cached().ranked[k]
	return r, ok
}

// storeRanked keeps r for k and returns what is kept: the first answer
// stored, should another sim have stored one meanwhile (both are the same).
func (w *World) storeRanked(k rankedKey, r []RankedPath) []RankedPath {
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	c := w.cached()
	if old, ok := c.ranked[k]; ok {
		return old
	}
	c.ranked[k] = r
	return r
}

func (w *World) lookupRightWay(k rightWayKey) (bool, bool) {
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	r, ok := w.cached().rightWay[k]
	return r, ok
}

func (w *World) storeRightWay(k rightWayKey, r bool) {
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	w.cached().rightWay[k] = r
}
