package glw

import (
	"testing"

	"github.com/czz/movian-go/internal/api/httpcontrol"
	eventpkg "github.com/czz/movian-go/internal/event"
	"github.com/czz/movian-go/internal/gconf"
	httpnet "github.com/czz/movian-go/internal/networking/http"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestHTTPReloadDataReachesNavigatorWhileWakingScreensaver(t *testing.T) {
	pm := propcore.NewPropManager()
	em := eventpkg.NewEventManager(pm)

	oldPM, oldEM := glwDeps.pm, glwDeps.em
	oldGconf, oldRoot := glwDeps.gconf, glwDeps.activeRoot
	t.Cleanup(func() {
		glwDeps.pm = oldPM
		glwDeps.em = oldEM
		glwDeps.gconf = oldGconf
		glwDeps.activeRoot = oldRoot
	})
	glwDeps.pm = pm
	glwDeps.em = em
	glwDeps.gconf = gconf.New()

	gr := &glwRoot{
		grPropUi:                 pm.CreateRootEx("ui", false),
		grPropNav:                pm.CreateRootEx("nav", false),
		grKeyboardMode:           1,
		grScreensaverForceEnable: 1,
	}
	gr.grUniverse = &Glw{glwRoot: gr, glwClass: &glwClass{}}
	gr.grCurrentFocus = &Glw{glwRoot: gr}
	glwDeps.activeRoot = gr

	uiSink := pm.CreateEx(gr.grPropUi, "eventSink", nil, false, false)
	navSink := pm.CreateEx(gr.grPropNav, "eventSink", nil, false, false)

	uiSub := pm.Subscribe(uiSink, glwEventsink, gr, propcore.SubNoInitialUpdate|propcore.SubFlagInternal)
	navReceived := false
	navSub := pm.Subscribe(navSink, func(_ any, typ propcore.EventType, args ...any) {
		if typ == propcore.EventExtEvent && len(args) > 0 {
			e, ok := args[0].(*eventpkg.Event)
			navReceived = ok && e.IsAction(eventpkg.ACTION_RELOAD_DATA)
		}
	}, nil, propcore.SubNoInitialUpdate|propcore.SubFlagInternal)
	t.Cleanup(uiSub.Unsubscribe)
	t.Cleanup(navSub.Unsubscribe)

	SetEventManager(em)
	h := httpcontrol.NewHTTPControlHandler(em, "", "", "", "", "", "")
	if status := h.Action(nil, "ReloadData", nil, httpnet.HTTPCmd(0)); status != 200 {
		t.Fatalf("HTTP Action status = %d, want 200", status)
	}
	if !navReceived {
		t.Fatal("ReloadData did not reach the navigator through the UI event path")
	}
}
