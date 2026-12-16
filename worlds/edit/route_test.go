package edit_test

import (
	"testing"
	"trainapp/railway/ops"
	"trainapp/worlds"
	"trainapp/worlds/edit"
)

// On the junction world EJN -> NJN turns back at MID: without reversing
// there is no path, with it the path runs onto a MID platform track and back
// off it the way it came.
func TestTrainPathReverses(t *testing.T) {
	s, err := worlds.BuildJunctionWorld(2).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	pts := []ops.PointSpec{{Stn: "EJN", Kind: ops.SpStop}, {Stn: "MID", Kind: ops.SpStop}, {Stn: "NJN", Kind: ops.SpStop}}
	if _, err := edit.TrainPath(s, pts); err == nil {
		t.Fatal("a path EJN MID NJN without reversing")
	}
	pts[1].Reverse = true
	path, err := edit.TrainPath(s, pts)
	if err != nil {
		t.Fatal(err)
	}
	turned := false
	for i := 2; i < len(path); i++ {
		if path[i] == path[i-2] {
			turned = true
		}
	}
	if !turned {
		t.Errorf("path %v never runs back over a track", path)
	}
}
