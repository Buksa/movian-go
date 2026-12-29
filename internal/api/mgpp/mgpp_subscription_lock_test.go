package mgpp

import (
	"testing"
	"time"

	"github.com/czz/movian-go/internal/htsmsg"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestMgppDropsSubscriptionCallbackAfterUnsubscribe(t *testing.T) {
	mgpp, _ := newTestMgppConnection(t)
	pm := propcore.NewPropManager()
	mgpp.pm = pm
	sub := &MgppSubscription{ID: 1, Active: true, Mgpp: mgpp}
	mgpp.Subscriptions[sub.ID] = sub
	parent := pm.GetGlobal()
	child := parent.CreateString("child", "value")

	mgpp.stateMu.Lock()
	launched := make(chan struct{})
	callbackDone := make(chan struct{})
	go func() {
		close(launched)
		mgpp.runSubscriptionCallback(sub, mgppSubJSON, propcore.EventAddChild, child, parent)
		close(callbackDone)
	}()
	<-launched

	ssDestroy(mgpp, sub)
	mgpp.stateMu.Unlock()
	<-callbackDone

	mgpp.mu.Lock()
	defer mgpp.mu.Unlock()
	if len(mgpp.Props) != 0 {
		t.Fatalf("late add notification exported %d properties after unsubscribe", len(mgpp.Props))
	}
}

func TestMgppJSONSubscriptionCallbackWaitsForStateMu(t *testing.T) {
	mgpp, _ := newTestMgppConnection(t)
	pm := propcore.NewPropManager()
	courier := propcore.NewCourier("mgpp-json-lock-test")
	mgpp.pm = pm
	mgpp.courier = courier
	defer courier.Destroy()
	defer MgppFini(mgpp)

	stateMuHeld := false
	defer func() {
		if stateMuHeld {
			mgpp.stateMu.Unlock()
		}
	}()

	global := pm.GetGlobal()
	beforeProp := global.CreateString("before", "before")
	watchedProp := global.CreateString("watched", "initial")
	afterProp := global.CreateString("after", "after")

	beforeDispatched := make(chan struct{}, 1)
	afterDispatched := make(chan struct{}, 1)
	notify := func(ch chan struct{}) func(any, propcore.EventType, ...any) {
		return func(any, propcore.EventType, ...any) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	beforeProp.Subscribe(notify(beforeDispatched), nil, int(propcore.SubNoInitialUpdate), propcore.SubCourier{C: courier})
	afterProp.Subscribe(notify(afterDispatched), nil, int(propcore.SubNoInitialUpdate), propcore.SubCourier{C: courier})

	msg, err := htsmsg.DeserializeJSON(`[1,7,0,"watched"]`)
	if err != nil {
		t.Fatal(err)
	}
	defer msg.Release()
	if err := MgppHandleJSON(mgpp, msg); err != nil {
		t.Fatalf("JSON subscribe with a non-empty path: %v", err)
	}
	courier.Poll()

	mgpp.stateMu.Lock()
	stateMuHeld = true
	pm.SetStringEx(beforeProp, nil, "before event", propcore.StringUTF8)
	pm.SetStringEx(watchedProp, nil, "watched event", propcore.StringUTF8)
	pm.SetStringEx(afterProp, nil, "after event", propcore.StringUTF8)
	if pending := courier.PendingCount(); pending < 3 {
		t.Fatalf("courier has %d pending notifications, want at least 3", pending)
	}

	pollDone := make(chan struct{})
	go func() {
		courier.Poll()
		close(pollDone)
	}()

	select {
	case <-beforeDispatched:
	case <-time.After(time.Second):
		t.Fatal("courier did not dispatch the notification before the JSON subscription")
	}

	select {
	case <-afterDispatched:
		t.Fatal("JSON subscription callback did not wait for stateMu")
	case <-time.After(250 * time.Millisecond):
	}
	select {
	case <-pollDone:
		t.Fatal("courier poll completed while stateMu was held")
	default:
	}

	mgpp.stateMu.Unlock()
	stateMuHeld = false
	select {
	case <-afterDispatched:
	case <-time.After(time.Second):
		t.Fatal("notification after the JSON subscription was not dispatched after stateMu unlocked")
	}
	select {
	case <-pollDone:
	case <-time.After(time.Second):
		t.Fatal("courier poll did not finish after stateMu unlocked")
	}
}
