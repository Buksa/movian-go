package prop_test

import (
	"fmt"
	"testing"

	"github.com/czz/movian-go/internal/event"
	propcore "github.com/czz/movian-go/internal/prop"
)

func sendLinkedAction(t *testing.T, chainLen int) {
	t.Helper()
	pm := propcore.NewPropManager()
	root := pm.CreateEx(pm.GetGlobal(), "root", nil, false, false)
	linked := root
	for i := range chainLen {
		next := pm.CreateEx(pm.GetGlobal(), fmt.Sprintf("linked%d", i), nil, false, false)
		if pm.Link(linked, next, nil, false, false) != 0 {
			t.Fatal("Link failed")
		}
		linked = next
	}

	calls := 0
	sub := root.Subscribe(func(_ any, typ propcore.EventType, _ ...any) {
		if typ == propcore.EventExtEvent {
			calls++
		}
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(sub) })

	e := event.NewEventManager(pm).CreateActionStr("Back")
	pm.SendExtEvent(linked, e)
	e.Release()
	if calls != 1 {
		t.Fatalf("originator subscriber called %d times, want once", calls)
	}
}

func TestSendExtEventThroughOneLink(t *testing.T) {
	sendLinkedAction(t, 1)
}

func TestSendExtEventThroughTwoLinks(t *testing.T) {
	sendLinkedAction(t, 2)
}
