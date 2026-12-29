package mgpp

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/czz/movian-go/internal/event"
	propcore "github.com/czz/movian-go/internal/prop"
)

func binaryEventSink(t *testing.T) (*propcore.PropManager, *Mgpp, *propcore.Prop) {
	t.Helper()
	pm := propcore.NewPropManager()
	navigators := pm.CreateEx(pm.GetGlobal(), "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	eventSink := pm.CreateEx(current, "eventSink", nil, false, false)
	return pm, NewMgpp(pm, nil), eventSink
}

func TestMgppBinarySetRejectsGoOnlySetTypes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setType byte
		payload string
	}{
		{name: "directory", setType: MGPPSetDir},
		{name: "uri", setType: MGPPSetURI, payload: "file:///remote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pm := propcore.NewPropManager()
			target := pm.CreateEx(pm.GetGlobal(), "target", nil, false, false)
			pm.SetStringEx(target, nil, "unchanged", propcore.StringType(0))
			mgpp := NewMgpp(pm, nil)

			data := appendTestPropRef(nil, 0, "target")
			data = append(data, tc.setType)
			data = append(data, tc.payload...)
			if err := mgppHandleBinarySet(mgpp, data); err == nil {
				t.Fatalf("C-incompatible SET type %d was accepted", tc.setType)
			}
			if got := target.GetType(); got != propcore.PropTypeString {
				t.Fatalf("rejected SET changed property type to %v", got)
			}
			if got := target.GetString(); got != "unchanged" {
				t.Fatalf("rejected SET changed string to %q", got)
			}
		})
	}
}

func TestMgppBinarySetDecodesCScalarTypes(t *testing.T) {
	pm := propcore.NewPropManager()
	mgpp := NewMgpp(pm, nil)
	integer := pm.CreateEx(pm.GetGlobal(), "integer", nil, false, false)
	floating := pm.CreateEx(pm.GetGlobal(), "floating", nil, false, false)
	void := pm.CreateEx(pm.GetGlobal(), "void", nil, false, false)

	intData := appendTestPropRef(nil, 0, "integer")
	intData = append(intData, MGPPSetInt, 0xef, 0xff, 0xff, 0xff)
	if err := mgppHandleBinarySet(mgpp, intData); err != nil {
		t.Fatalf("C-layout SET_INT failed: %v", err)
	}
	if got := integer.GetInt(); got != -17 {
		t.Fatalf("SET_INT = %d, want -17", got)
	}

	floatData := appendTestPropRef(nil, 0, "floating")
	floatData = append(floatData, MGPPSetFloat)
	var floatBits [4]byte
	binary.LittleEndian.PutUint32(floatBits[:], math.Float32bits(3.5))
	floatData = append(floatData, floatBits[:]...)
	if err := mgppHandleBinarySet(mgpp, floatData); err != nil {
		t.Fatalf("C-layout SET_FLOAT failed: %v", err)
	}
	if got := floating.GetFloat(); got != 3.5 {
		t.Fatalf("SET_FLOAT = %v, want 3.5", got)
	}

	pm.SetIntEx(void, nil, 9)
	voidData := appendTestPropRef(nil, 0, "void")
	voidData = append(voidData, MGPPSetVoid)
	if err := mgppHandleBinarySet(mgpp, voidData); err != nil {
		t.Fatalf("C-layout SET_VOID failed: %v", err)
	}
	if got := void.GetType(); got != propcore.PropTypeVoid {
		t.Fatalf("SET_VOID type = %v, want void", got)
	}
}

func subscribeBinaryEvent(t *testing.T, pm *propcore.PropManager, eventSink *propcore.Prop, callback func(*event.Event)) {
	t.Helper()
	sub := eventSink.Subscribe(func(_ any, typ propcore.EventType, args ...any) {
		if typ != propcore.EventExtEvent || len(args) == 0 {
			return
		}
		e, ok := args[0].(*event.Event)
		if !ok {
			t.Errorf("event sink got %T, want *event.Event", args[0])
			return
		}
		callback(e)
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(sub) })
}

func TestMgppBinaryEventDecodesPlayTrack(t *testing.T) {
	pm, mgpp, eventSink := binaryEventSink(t)
	track := pm.CreateEx(pm.GetGlobal(), "track", nil, false, false)
	source := pm.CreateEx(pm.GetGlobal(), "source", nil, false, false)
	var gotType event.EventType
	var gotTrack, gotSource *propcore.Prop
	var gotMode int
	subscribeBinaryEvent(t, pm, eventSink, func(e *event.Event) {
		gotType = e.Type
		if args := e.PlayTrack; args != nil {
			gotTrack, _ = args.Track.(*propcore.Prop)
			gotSource, _ = args.Source.(*propcore.Prop)
			gotMode = args.Mode
		}
	})

	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_PLAYTRACK), 1)
	data = appendTestPropRef(data, 0, "track")
	data = appendTestPropRef(data, 0, "source")
	data = append(data, 2)
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("C-layout PLAYTRACK failed: %v", err)
	}
	if gotType != event.EVENT_PLAYTRACK || gotTrack != track || gotSource != source || gotMode != 2 {
		t.Fatalf("PLAYTRACK = (type %d, track %p, source %p, mode %d), want (%d, %p, %p, 2)",
			gotType, gotTrack, gotSource, gotMode, event.EVENT_PLAYTRACK, track, source)
	}
}

func TestMgppBinaryEventPlayTrackWithUnresolvedSourceDispatches(t *testing.T) {
	pm, mgpp, eventSink := binaryEventSink(t)
	track := pm.CreateEx(pm.GetGlobal(), "track", nil, false, false)
	var gotType event.EventType
	var gotTrack, gotSource *propcore.Prop
	var gotMode int
	subscribeBinaryEvent(t, pm, eventSink, func(e *event.Event) {
		gotType = e.Type
		if args := e.PlayTrack; args != nil {
			gotTrack, _ = args.Track.(*propcore.Prop)
			gotSource, _ = args.Source.(*propcore.Prop)
			gotMode = args.Mode
		}
	})

	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_PLAYTRACK), 1)
	data = appendTestPropRef(data, 0, "track")
	data = appendTestPropRef(data, 0, "missingSource")
	data = append(data, 2, 0xff, 0xee)
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("PLAYTRACK with unresolved source: %v", err)
	}
	if gotType != event.EVENT_PLAYTRACK || gotTrack != track || gotSource != nil || gotMode != 0 {
		t.Fatalf("PLAYTRACK = (type %d, track %p, source %p, mode %d), want (%d, %p, nil, 0)",
			gotType, gotTrack, gotSource, gotMode, event.EVENT_PLAYTRACK, track)
	}
}

func TestMgppBinaryEventRejectsUnresolvedPlayTrack(t *testing.T) {
	_, mgpp, _ := binaryEventSink(t)
	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_PLAYTRACK), 0)
	data = appendTestPropRef(data, 0, "missingTrack")
	if err := mgppHandleBinaryEvent(mgpp, data); err == nil {
		t.Fatal("PLAYTRACK with unresolved track was accepted")
	}
}

func TestMgppBinaryEventDecodesDynamicAction(t *testing.T) {
	pm, mgpp, eventSink := binaryEventSink(t)
	var gotType event.EventType
	var gotPayload string
	var gotActions []event.ActionType
	subscribeBinaryEvent(t, pm, eventSink, func(e *event.Event) {
		gotType, gotPayload = e.Type, e.Payload
		gotActions = append(gotActions[:0], e.Actions...)
	})

	for _, tc := range []struct {
		name       string
		action     string
		wantType   event.EventType
		wantText   string
		wantAction event.ActionType
	}{
		{name: "custom", action: "vendor.custom-reset", wantType: event.EVENT_DYNAMIC_ACTION, wantText: "vendor.custom-reset"},
		{name: "known", action: "Back", wantType: event.EVENT_ACTION_VECTOR, wantAction: event.ACTION_NAV_BACK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
			data = append(data, byte(event.EVENT_DYNAMIC_ACTION))
			data = append(data, tc.action...)
			if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
				t.Fatalf("C-layout DYNAMIC_ACTION failed: %v", err)
			}
			if gotType != tc.wantType || gotPayload != tc.wantText {
				t.Fatalf("DYNAMIC_ACTION = (%d, %q), want (%d, %q)",
					gotType, gotPayload, tc.wantType, tc.wantText)
			}
			if tc.wantAction == 0 {
				if len(gotActions) != 0 {
					t.Fatalf("DYNAMIC_ACTION actions = %v, want none", gotActions)
				}
			} else if len(gotActions) != 1 || gotActions[0] != tc.wantAction {
				t.Fatalf("DYNAMIC_ACTION actions = %v, want [%d]", gotActions, tc.wantAction)
			}
		})
	}
}

func TestMgppBinaryEventDecodesSelectTracks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  event.EventType
		manual byte
		id     string
	}{
		{name: "audio", event: event.EVENT_SELECT_AUDIO_TRACK, manual: 1, id: "ac3"},
		{name: "subtitle", event: event.EVENT_SELECT_SUBTITLE_TRACK, manual: 0, id: "eng"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pm, mgpp, eventSink := binaryEventSink(t)
			var gotType event.EventType
			var gotManual bool
			var gotID string
			subscribeBinaryEvent(t, pm, eventSink, func(e *event.Event) {
				gotType = e.Type
				if selected, ok := event.ConcreteOf(e).(*event.EventSelectTrack); ok {
					gotManual, gotID = selected.Manual, selected.ID
				}
			})

			data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
			data = append(data, byte(tc.event), tc.manual)
			data = appendTestCString(data, tc.id)
			if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
				t.Fatalf("C-layout %s track EVENT failed: %v", tc.name, err)
			}
			if gotType != tc.event || gotManual != (tc.manual != 0) || gotID != tc.id {
				t.Fatalf("%s track = (%d, %t, %q), want (%d, %t, %q)",
					tc.name, gotType, gotManual, gotID, tc.event, tc.manual != 0, tc.id)
			}
		})
	}
}

func TestMgppBinaryOpenURLFlagsZeroSendsNothing(t *testing.T) {
	pm, mgpp, eventSink := binaryEventSink(t)
	received := 0
	subscribeBinaryEvent(t, pm, eventSink, func(*event.Event) { received++ })

	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_OPENURL), 0)
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("empty OpenURL EVENT failed: %v", err)
	}
	if received != 0 {
		t.Fatalf("flags-zero OpenURL sent %d event(s), want none", received)
	}
}

func TestMgppBinaryEventActionVectorStopsAtPathComponentLimit(t *testing.T) {
	pm, mgpp, eventSink := binaryEventSink(t)
	got := -1
	subscribeBinaryEvent(t, pm, eventSink, func(e *event.Event) { got = len(e.Actions) })

	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_ACTION_VECTOR))
	for range mgppMaxSetPathComponents + 1 {
		data = append(data, 4)
		data = append(data, "Back"...)
	}
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("C-layout action vector failed: %v", err)
	}
	if got != mgppMaxSetPathComponents {
		t.Fatalf("decoded %d actions, want cap %d", got, mgppMaxSetPathComponents)
	}
}

func TestMgppBinaryNameVectorDoesNotUseChildIndexing(t *testing.T) {
	pm := propcore.NewPropManager()
	pages := pm.CreateEx(pm.GetGlobal(), "pages", nil, false, false)
	first := pm.CreateEx(pages, "first", nil, false, false)
	mgpp := NewMgpp(pm, nil)

	data := appendTestPropRef(nil, 0, "pages", "*0")
	if err := mgppHandleBinarySelect(mgpp, data); err == nil {
		t.Fatal("C-layout SELECT accepted *0 as a child index")
	}
	if got := pages.GetSelectedChild(); got != nil {
		t.Fatalf("SELECT by *0 selected %p, want no selection (first child %p)", got, first)
	}
}

func linkedBinaryEventSink(t *testing.T) (*propcore.PropManager, *Mgpp, *propcore.Prop, *propcore.Prop) {
	t.Helper()
	pm, mgpp, eventSink := binaryEventSink(t)
	exported := pm.CreateEx(pm.GetGlobal(), "exportedEventSink", nil, false, false)
	if pm.Link(eventSink, exported, nil, false, false) != 0 {
		t.Fatal("Link exported event sink failed")
	}
	mgpp.Props[1] = &MgppProp{ID: 1, Prop: exported}
	return pm, mgpp, eventSink, exported
}

func TestMgppBinaryActionEventOnLinkedExport(t *testing.T) {
	pm, mgpp, eventSink, _ := linkedBinaryEventSink(t)
	received := 0
	subscribeBinaryEvent(t, pm, eventSink, func(*event.Event) { received++ })

	data := appendTestPropRef(nil, 1) // empty name vector: the exported link itself
	data = append(data, byte(event.EVENT_ACTION_VECTOR), 4)
	data = append(data, "Back"...)
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("linked action EVENT failed: %v", err)
	}
	if received != 1 {
		t.Fatalf("linked action delivered %d events, want 1", received)
	}
}

func TestMgppBinaryOpenURLEventOnLinkedExport(t *testing.T) {
	pm, mgpp, eventSink, _ := linkedBinaryEventSink(t)
	received := 0
	subscribeBinaryEvent(t, pm, eventSink, func(*event.Event) { received++ })

	data := appendTestPropRef(nil, 1) // empty name vector: the exported link itself
	data = append(data, byte(event.EVENT_OPENURL), 1)
	data = appendTestCString(data, "discovered:")
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("linked OpenURL EVENT failed: %v", err)
	}
	if received != 1 {
		t.Fatalf("linked OpenURL delivered %d events, want 1", received)
	}
}

func TestMgppBinaryPlayTrackEventOnLinkedExport(t *testing.T) {
	pm, mgpp, eventSink, _ := linkedBinaryEventSink(t)
	track := pm.CreateEx(pm.GetGlobal(), "track", nil, false, false)
	received := 0
	subscribeBinaryEvent(t, pm, eventSink, func(*event.Event) { received++ })

	data := appendTestPropRef(nil, 1) // empty name vector: the exported link itself
	data = append(data, byte(event.EVENT_PLAYTRACK), 0)
	data = appendTestPropRef(data, 0, "track")
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("linked PLAYTRACK EVENT failed: %v", err)
	}
	if received != 1 {
		t.Fatalf("linked PLAYTRACK delivered %d events, want 1 (track %p)", received, track)
	}
}
