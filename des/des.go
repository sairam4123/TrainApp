package des

import (
	"cmp"
	"container/heap"
	"fmt"
	"math"
	"slices"
)

const MinDeltaTime = 0.001

// EventID identifies a scheduled event, so it can be cancelled. The zero
// value is never issued.
type EventID uint64

type Event[T comparable] struct {
	Time      float64
	CreatedAt float64
	Type      T
	Data      any
	TrainID   string

	seq uint64 // insertion order, breaks ties between events at the same time
}

// ID is the id Add returned for the event.
func (e Event[T]) ID() EventID {
	return EventID(e.seq)
}

type EventQueue[T comparable] []Event[T]

func (pq EventQueue[T]) Len() int {
	return len(pq)
}

// Less orders by time, then by insertion order, so events scheduled for the
// same instant are processed first-in first-out.
func (pq EventQueue[T]) Less(i, j int) bool {
	if pq[i].Time != pq[j].Time {
		return pq[i].Time < pq[j].Time
	}
	return pq[i].seq < pq[j].seq
}

func (pq EventQueue[T]) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
}

func (pq *EventQueue[T]) Push(x any) {
	*pq = append(*pq, x.(Event[T]))
}

func (pq *EventQueue[T]) Pop() any {
	old := *pq
	n := len(old)

	item := old[n-1]
	old[n-1] = Event[T]{} // drop the reference to Data
	*pq = old[:n-1]

	return item
}

type DES[T comparable] struct {
	eq      EventQueue[T]
	CurTime float64

	nextSeq uint64
	// pending holds the ids of the queued events that have not been
	// cancelled. A cancelled event stays in eq until it reaches the front,
	// where NextEvent drops it.
	pending map[EventID]struct{}
}

func (d *DES[T]) Init() {
	heap.Init(&d.eq)
	d.pending = map[EventID]struct{}{}
}

// Add schedules an event and returns its id. It returns an error, and
// schedules nothing, when the time is not finite or is less than MinDeltaTime
// after the current time.
func (d *DES[T]) Add(eventTime float64, evtype T, data any, trainId string) (EventID, error) {
	if math.IsNaN(eventTime) || math.IsInf(eventTime, 0) {
		return 0, fmt.Errorf("des: event %v for %q has non-finite time %v", evtype, trainId, eventTime)
	}
	if eventTime < d.CurTime+MinDeltaTime {
		return 0, fmt.Errorf("des: event %v for %q at %.4f is before the earliest allowed time %.4f", evtype, trainId, eventTime, d.CurTime+MinDeltaTime)
	}

	d.nextSeq++
	heap.Push(&d.eq, Event[T]{
		Time:      eventTime,
		CreatedAt: d.CurTime,
		Type:      evtype,
		Data:      data,
		TrainID:   trainId,
		seq:       d.nextSeq,
	})
	id := EventID(d.nextSeq)
	d.pending[id] = struct{}{}
	return id, nil
}

// Cancel stops a scheduled event from being delivered. It reports whether the
// event was still pending: false if it has already been delivered or
// cancelled, or was never scheduled.
func (d *DES[T]) Cancel(id EventID) bool {
	if _, ok := d.pending[id]; !ok {
		return false
	}
	delete(d.pending, id)
	return true
}

// Len is the number of events still to be delivered, not counting cancelled
// ones.
func (d *DES[T]) Len() int {
	return len(d.pending)
}

// NextEvent delivers the earliest pending event and moves the clock to its
// time. Cancelled events are skipped and do not move the clock.
func (d *DES[T]) NextEvent() (Event[T], bool) {
	for d.eq.Len() > 0 {
		event := heap.Pop(&d.eq).(Event[T])
		if _, ok := d.pending[event.ID()]; !ok {
			continue // cancelled
		}
		delete(d.pending, event.ID())
		d.CurTime = event.Time
		return event, true
	}
	return Event[T]{}, false
}

// Peek is the time of the earliest pending event, without delivering it. It
// reports false if there is none.
func (d *DES[T]) Peek() (float64, bool) {
	for d.eq.Len() > 0 {
		if _, ok := d.pending[d.eq[0].ID()]; ok {
			return d.eq[0].Time, true
		}
		heap.Pop(&d.eq) // cancelled
	}
	return 0, false
}

// Pending lists the events still to be delivered, in the order they will be.
func (d *DES[T]) Pending() []Event[T] {
	out := make([]Event[T], 0, len(d.pending))
	for _, ev := range d.eq {
		if _, ok := d.pending[ev.ID()]; ok {
			out = append(out, ev)
		}
	}
	slices.SortFunc(out, func(a, b Event[T]) int {
		return cmp.Or(cmp.Compare(a.Time, b.Time), cmp.Compare(a.seq, b.seq))
	})
	return out
}

// Restore starts the queue over at time now with the events given, as
// Pending listed them: events at the same time keep their order. It returns
// their new ids. An event may be due sooner than Add would allow, but not
// before now.
func (d *DES[T]) Restore(now float64, events []Event[T]) ([]EventID, error) {
	if math.IsNaN(now) || math.IsInf(now, 0) {
		return nil, fmt.Errorf("des: cannot start at time %v", now)
	}
	for _, ev := range events {
		if math.IsNaN(ev.Time) || math.IsInf(ev.Time, 0) || ev.Time < now {
			return nil, fmt.Errorf("des: event %v for %q at %v cannot follow a start at %v", ev.Type, ev.TrainID, ev.Time, now)
		}
	}
	*d = DES[T]{CurTime: now}
	d.Init()
	out := make([]EventID, len(events))
	for i, ev := range events {
		d.nextSeq++
		ev.seq = d.nextSeq
		heap.Push(&d.eq, ev)
		out[i] = ev.ID()
		d.pending[out[i]] = struct{}{}
	}
	return out, nil
}
