package glw

import (
	"testing"

	"github.com/czz/movian-go/internal/api/httpcontrol"
	eventpkg "github.com/czz/movian-go/internal/event"
	"github.com/czz/movian-go/internal/gconf"
	miscpkg "github.com/czz/movian-go/internal/misc"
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

func setupHTTPEventRoot(t *testing.T) (*propcore.PropManager, *eventpkg.EventManager, *glwRoot) {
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
	glwDeps.gconf = gconf.New()

	gr := &glwRoot{
		grPropUi:  pm.CreateRootEx("ui", false),
		grPropNav: pm.CreateRootEx("nav", false),
	}
	gr.grUniverse = &Glw{glwRoot: gr, glwClass: &glwClass{}}
	glwDeps.activeRoot = gr

	uiSink := pm.CreateEx(gr.grPropUi, "eventSink", nil, false, false)
	uiSub := pm.Subscribe(uiSink, glwEventsink, gr, propcore.SubNoInitialUpdate|propcore.SubFlagInternal)
	t.Cleanup(uiSub.Unsubscribe)
	SetEventManager(em)

	return pm, em, gr
}

type capturingRemoteEventSink struct {
	actions []eventpkg.ActionType
}

func (s *capturingRemoteEventSink) ProxySendExtEvent(_ *propcore.Prop, event propcore.ExtEvent) {
	if e := eventpkg.ExtArg(event); e != nil {
		s.actions = append(s.actions, e.Actions...)
	}
}

func remoteEventSink(t *testing.T, pm *propcore.PropManager) (*propcore.Prop, *capturingRemoteEventSink, *glwScope) {
	t.Helper()
	remoteRoot := pm.CreateRootEx("remoteGlobal", false)
	navigators := pm.CreateEx(remoteRoot, "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	remoteSink := pm.CreateEx(current, "eventSink", nil, false, false)
	remoteSink.SetPropType(propcore.PropTypeProxy)
	sender := &capturingRemoteEventSink{}
	remoteSink.SetProxyConnection(sender)
	scope := &glwScope{
		gsRoots: [glwRootStatic]propRootT{
			glwRootCore: {P: remoteRoot, Name: "core"},
		},
	}
	return remoteSink, sender, scope
}

func addFocusedChild(parent *Glw, name string, scope *glwScope) *Glw {
	child := &Glw{
		glwRoot:   parent.glwRoot,
		glwClass:  &glwClass{gcName: name},
		glwParent: parent,
		glwScope:  scope,
	}
	parent.glwFlags |= glwInFocusPath
	parent.glwFocused = child
	return child
}

func addStppBackMap(playfield *Glw, target *propcore.Prop) *GlwEventMap {
	gem := glwEventMapDeliverEventCreate(target, nil)
	gem.gemFilter = miscpkg.RstrAllocStr("back")
	gem.gemFile = miscpkg.RstrAllocStr("glwskins/flat/pages/stpp.view")
	gem.gemLine = 60
	gem.gemFinal = 1
	glwEventMapAdd(playfield, gem)
	return gem
}

func TestStppViewBackEventMapDispatchesThroughFocusedTree(t *testing.T) {
	pm, em, gr := setupHTTPEventRoot(t)
	remoteSink, sender, scope := remoteEventSink(t, pm)

	gr.grUniverse.glwFlags |= glwInFocusPath
	playfield := addFocusedChild(gr.grUniverse, "playfield", scope)
	focusedItem := addFocusedChild(playfield, "page-item", scope)
	gr.grCurrentFocus = focusedItem
	backMap := addStppBackMap(playfield, remoteSink)
	t.Cleanup(func() { glwEventMapDestroy(gr, backMap) })

	innerMapFired := false
	innerMap := &GlwEventMap{
		gemFilter: miscpkg.RstrAllocStr("back"),
		gemFire: func(_ *Glw, _ *GlwEventMap, _ *eventpkg.Event) {
			innerMapFired = true
		},
		gemDtor: func(*glwRoot, *GlwEventMap) {},
	}
	glwEventMapAdd(focusedItem, innerMap)
	t.Cleanup(func() { glwEventMapDestroy(gr, innerMap) })

	h := httpcontrol.NewHTTPControlHandler(em, "", "", "", "", "", "")
	if status := h.Action(nil, "Back", nil, httpnet.HTTPCmd(0)); status != 200 {
		t.Fatalf("HTTP Back status = %d, want 200", status)
	}
	if !innerMapFired {
		t.Fatal("focused page event map did not receive Back before stpp.view's playfield map")
	}
	if len(sender.actions) != 1 || sender.actions[0] != eventpkg.ACTION_NAV_BACK {
		t.Fatalf("stpp.view Back map sent %v, want [ACTION_NAV_BACK]", sender.actions)
	}
}

func TestBackSpaceInRemoteTextFieldDeletesWithoutRemoteAction(t *testing.T) {
	pm, em, gr := setupHTTPEventRoot(t)
	remoteSink, sender, scope := remoteEventSink(t, pm)

	gr.grUniverse.glwFlags |= glwInFocusPath
	playfield := addFocusedChild(gr.grUniverse, "playfield", scope)
	textClass := &glwClass{gcName: "text", gcBubbleEvent: glwTextBitmapEvent}
	field := &GlwTextBitmap{
		w: Glw{
			glwRoot:   gr,
			glwClass:  textClass,
			glwParent: playfield,
			glwScope:  scope,
		},
		gtbUcBuffer: []uint32{'a', 'b', 0},
		gtbUcLen:    2,
		gtbUcSize:   3,
		gtbEditPtr:  2,
		gtbMaxlines: 2,
	}
	playfield.glwFlags |= glwInFocusPath
	playfield.glwFocused = &field.w
	gr.grCurrentFocus = &field.w
	backMap := addStppBackMap(playfield, remoteSink)
	t.Cleanup(func() { glwEventMapDestroy(gr, backMap) })

	em.EventToUI(em.CreateActionMulti([]eventpkg.ActionType{
		eventpkg.ACTION_BS,
		eventpkg.ACTION_NAV_BACK,
	}).AsEvent())

	if field.gtbUcLen != 1 || field.gtbUcBuffer[0] != 'a' {
		t.Fatalf("text after BackSpace = len %d, buffer %v; want len 1, buffer [97]", field.gtbUcLen, field.gtbUcBuffer[:field.gtbUcLen])
	}
	if len(sender.actions) != 0 {
		t.Fatalf("remote actions after text BackSpace = %v, want none", sender.actions)
	}
}
