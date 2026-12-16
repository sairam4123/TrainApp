package ops_test

import (
	"testing"
	"trainapp/railway/ids"
	"trainapp/railway/infra"
	"trainapp/railway/ops"
	"trainapp/units"
)

// line builds points p0..pn joined by edges of the given lengths, west to
// east, and returns the steps that run them eastward.
func line(lengths ...units.Meters) []infra.Step {
	pts := make([]*infra.TrackPoint, len(lengths)+1)
	for i := range pts {
		pts[i] = &infra.TrackPoint{Id: ids.PointID{StnCode: "X", Type: "P", Seq: string(rune('0' + i))}}
	}
	steps := make([]infra.Step, len(lengths))
	for i, l := range lengths {
		e := &infra.GraphEdge{Track: &infra.TrackSegment{Length: l}, From: pts[i], To: pts[i+1]}
		steps[i] = infra.Step{Edge: e, From: pts[i], To: pts[i+1]}
	}
	return steps
}

// run puts a train of length L on steps from the start of the first, with its
// front odo metres along.
func run(L units.Meters, odo float64, steps []infra.Step) *ops.Train {
	t := &ops.Train{Number: "1", Length: L}
	start := 0.0
	for _, s := range steps {
		if start > odo {
			break
		}
		t.MoveFront(start)
		t.EnterStep(nil, s)
		start += float64(s.Edge.Track.Length)
	}
	t.MoveFront(odo)
	return t
}

func TestReverse(t *testing.T) {
	steps := line(100, 300, 200) // p0 -AB- p1 -BC- p2 -CD- p3

	t.Run("across two tracks", func(t *testing.T) {
		tr := run(250, 450, steps) // front 50 m into CD, rear 100 m into BC
		if !tr.Reverse() {
			t.Fatal("Reverse refused a train wholly in the world")
		}
		head, _ := tr.Head()
		rear, _ := tr.Rear()
		// the new front is where the old rear was: 100 m from p1, so 200 m
		// along BC run back from p2
		if head.Step.Edge != steps[1].Edge || head.Step.From != steps[1].To || head.Offset != 200 {
			t.Errorf("head %s->%s +%v, want BC from p2 +200", head.Step.From.Id, head.Step.To.Id, head.Offset)
		}
		// the new rear is where the old front was: 50 m from p2, so 150 m
		// along CD run back from p3
		if rear.Step.Edge != steps[2].Edge || rear.Step.From != steps[2].To || rear.Offset != 150 {
			t.Errorf("rear %s->%s +%v, want CD from p3 +150", rear.Step.From.Id, rear.Step.To.Id, rear.Offset)
		}
		if got := len(tr.Body()); got != 2 {
			t.Errorf("body has %d steps, want 2: AB was behind the rear", got)
		}
		if tr.FacingToward != steps[1].From {
			t.Errorf("facing %v, want p1", tr.FacingToward)
		}
		// the rear leaves CD once the front has run the train's length past
		// CD's far end, as before
		if got, want := tr.ClearPoint(tr.Body()[0]), tr.Odometer()+50; got != want {
			t.Errorf("rear clears CD at %v, want %v", got, want)
		}
	})

	t.Run("twice is where it was", func(t *testing.T) {
		tr := run(250, 450, steps)
		h0, _ := tr.Head()
		r0, _ := tr.Rear()
		tr.Reverse()
		tr.Reverse()
		h, _ := tr.Head()
		r, _ := tr.Rear()
		if h != h0 || r != r0 {
			t.Errorf("after two reversals head %v rear %v, want %v %v", h, r, h0, r0)
		}
	})

	t.Run("no length", func(t *testing.T) {
		tr := run(0, 150, steps[:2]) // 50 m into BC
		tr.Reverse()
		head, _ := tr.Head()
		if head.Step.Edge != steps[1].Edge || head.Step.To != steps[1].From || head.Offset != 250 {
			t.Errorf("head %s->%s +%v, want BC to p1 +250", head.Step.From.Id, head.Step.To.Id, head.Offset)
		}
	})

	t.Run("rear outside", func(t *testing.T) {
		tr := run(250, 100, steps[:1])
		before := tr.Body()[0]
		if tr.Reverse() {
			t.Error("reversed a train still entering the world")
		}
		if tr.Body()[0] != before {
			t.Error("a refused reversal changed the body")
		}
	})
}
