package mgpp_test

import (
	"encoding/hex"
	"testing"

	"github.com/czz/movian-go/internal/api/mgpp"
	"github.com/czz/movian-go/internal/event"
	navigatorcore "github.com/czz/movian-go/internal/navigator"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestCapturedCOpenURLFrameOpensCurrentNavigator(t *testing.T) {
	pm := propcore.NewPropManager()
	ns := navigatorcore.NewNavigatorSystem(pm, nil)
	ns.StartNavigator(event.NewEventManager(pm))
	t.Cleanup(ns.Fini)
	current := pm.GetGlobal().GetChild("navigators").GetChild("current")
	pm.Link(ns.DefaultNavigator().PropRoot(), current, nil, false, false)

	item := pm.CreateEx(pm.GetGlobal(), "capturedItem", nil, false, false)
	mgppConn := mgpp.NewMgpp(pm, nil)
	mgppConn.HelloedOK = true
	mgppConn.Props[2] = &mgpp.MgppProp{ID: 2, Prop: item}

	frame, err := hex.DecodeString("05000000000a6e6176696761746f72730763757272656e74096576656e7453696e6b000e050b646973636f76657265643a0200000000")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgpp.MgppHandleBinary(mgppConn, nil, frame); err != nil {
		t.Fatalf("captured C EVENT failed: %v", err)
	}
	ns.ProcessNavCourier()
	if got := ns.GetCurrentURL(); got != "discovered:" {
		t.Fatalf("navigator current URL = %q, want discovered:", got)
	}
}
