package prop

import (
	"sync/atomic"
	"testing"
)

// A subscription gives its lock manager reference back once. A notifier that
// passed the active check just before another goroutine unsubscribed must not
// bring the freed subscription back and release its owner a second time.
// The owner can be a media pipe.
func TestNoSecondReleaseAfterUnsubscribe(t *testing.T) {
	var retains, releases atomic.Int32
	lm := &Lockmgr{Fn: func(_ any, op LockmgrOp) int {
		switch op {
		case LockmgrRetain:
			retains.Add(1)
		case LockmgrRelease:
			releases.Add(1)
		}
		return 0
	}}
	pm := NewPropManager()
	p := pm.CreateRoot("r")
	c := NewCourier("test")
	sub := p.Subscribe(func(any, EventType, ...any) {}, nil,
		SubCourier{C: c}, SubLockmgr{L: lm}, SubNoInitialUpdate)
	sub.Unsubscribe()

	// What such a late notifier does next (notifyValueProp has no check).
	notifyValueProp(sub, p, false)
	c.Poll()

	if retains.Load() != 1 || releases.Load() != 1 {
		t.Fatalf("retains %d, releases %d, want 1 and 1", retains.Load(), releases.Load())
	}
}

type countedEvent struct{ refs atomic.Int32 }

func (e *countedEvent) AddRef()  { e.refs.Add(1) }
func (e *countedEvent) Release() { e.refs.Add(-1) }

// notifySub owns the reference SendExtEvent took for it, whether or not the
// notification is delivered.
func TestDroppedNotificationReleasesItsEvent(t *testing.T) {
	for name, active := range map[string]bool{
		"unsubscribed":                        false,
		"unsubscribed after the active check": true,
	} {
		pm := NewPropManager()
		sub := pm.CreateRoot("r").Subscribe(func(any, EventType, ...any) {}, nil,
			SubCourier{C: NewCourier("test")}, SubNoInitialUpdate)
		sub.Unsubscribe()
		sub.active.Store(active)

		e := &countedEvent{}
		e.AddRef() // as SendExtEvent does
		notifySub(sub, EventExtEvent, nil, e)
		if n := e.refs.Load(); n != 0 {
			t.Errorf("%s: %d event references left", name, n)
		}
	}
}
