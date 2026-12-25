package infra_test

import (
	"testing"
	"trainapp/railway/infra"
	"trainapp/worlds"
)

func TestBlocksRunThroughHalts(t *testing.T) {
	w := worlds.BuildTpjKkdiSingleLineWorld()
	s, err := w.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Build()
	if err != nil {
		t.Fatal(err)
	}
	for name, w := range map[string]*infra.World{"built": w, "from its snapshot": saved} {
		blocks := map[*infra.Block]bool{}
		for _, trk := range w.TrackGraph.ListTracks() {
			if b := w.BlockOf(trk); b != nil {
				blocks[b] = true
				if len(w.SwitchBlocksOn(trk)) > 0 {
					t.Errorf("%s: %s has a switch, but is in a block", name, trk)
				}
			}
		}
		if len(blocks) != 2 {
			t.Errorf("%s: %d blocks, want PDKT-TYM and CTND-KKDI", name, len(blocks))
		}
		for b := range blocks {
			if len(b.Tracks) != 3 {
				t.Errorf("%s: block %s has %d tracks, want 3", name, b.Name, len(b.Tracks))
			}
		}
	}
}

// With no halt marked, as in the double line and in world files saved before
// the mark, there are no blocks.
func TestNoBlocksWithoutHalts(t *testing.T) {
	sl := worlds.BuildTpjKkdiSingleLineWorld()
	for _, stn := range sl.ListStations() {
		stn.Halt = false
	}
	if err := sl.Finalize(); err != nil {
		t.Fatal(err)
	}
	for name, w := range map[string]*infra.World{"double line": worlds.BuildTpjKkdiDoubleLineWorld(), "unmarked": sl} {
		for _, trk := range w.TrackGraph.ListTracks() {
			if b := w.BlockOf(trk); b != nil {
				t.Errorf("%s: %s is in block %s", name, trk, b.Name)
			}
		}
	}
}
