package proxy

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/api/mgpp"
	"github.com/czz/movian-go/internal/asyncio"
	"github.com/czz/movian-go/internal/event"
	"github.com/czz/movian-go/internal/misc"
	netcore "github.com/czz/movian-go/internal/networking/core"
	propcore "github.com/czz/movian-go/internal/prop"
	"github.com/czz/movian-go/internal/trace"
)

func TestPPCInputRejectsLongUnterminatedHeader(t *testing.T) {
	ppc := &ProxyConnection{}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.handshakeTimer.Setup(&asyncio.AsyncIO{}, ppcHandshakeTimeout, ppc)

	var q misc.HtsbufQueue
	q.HtsbufQueueSetup(0)
	q.Append(make([]byte, 10000))
	ppcInput(ppc, &q)

	if !ppc.dead {
		t.Fatal("ppcInput accepted an oversized unterminated HTTP header")
	}
}

const proxyWebSocket64MiBLimit = 64 * 1024 * 1024

func TestWSParseRejectsOversizedLength(t *testing.T) {
	for _, length := range []uint64{1 << 63, 1 << 32, 64*1024*1024 + 1} {
		frame := make([]byte, 10)
		frame[0] = 0x82
		frame[1] = 0x7f
		binary.BigEndian.PutUint64(frame[2:], length)

		var q misc.HtsbufQueue
		q.HtsbufQueueSetup(0)
		q.Append(frame)
		if got := wsParse(&q, nil, nil, &wsState{}); got != 1 {
			t.Errorf("wsParse(%d) = %d, want fatal error 1", length, got)
		}
	}
}

func TestWSParseUses64MiBFrameLimit(t *testing.T) {
	const payloadSize = 10*1024*1024 + 1
	frame := make([]byte, 10+payloadSize)
	frame[0] = 0x82
	frame[1] = 0x7f
	binary.BigEndian.PutUint64(frame[2:10], payloadSize)

	var q misc.HtsbufQueue
	q.HtsbufQueueSetup(0)
	q.Append(frame)
	gotLength := 0
	if got := wsParse(&q, func(_ any, opcode int, data []byte) int {
		if opcode != 2 {
			t.Errorf("opcode = %d, want binary", opcode)
		}
		gotLength = len(data)
		return 0
	}, nil, &wsState{}); got != 0 {
		t.Fatalf("wsParse result = %d, want success", got)
	}
	if gotLength != payloadSize {
		t.Fatalf("delivered payload length = %d, want %d", gotLength, payloadSize)
	}

	oversized := make([]byte, 10)
	oversized[0] = 0x82
	oversized[1] = 0x7f
	binary.BigEndian.PutUint64(oversized[2:], proxyWebSocket64MiBLimit+1)
	q.Flush()
	q.Append(oversized)
	if got := wsParse(&q, nil, nil, &wsState{}); got != 1 {
		t.Fatalf("64 MiB + 1 frame result = %d, want fatal error 1", got)
	}
}

func TestWSParseUses64MiBFragmentedMessageLimit(t *testing.T) {
	var q misc.HtsbufQueue
	q.HtsbufQueueSetup(0)
	q.Append([]byte{0x80, 0x01, 0x01})
	state := &wsState{opcode: 2, packet: make([]byte, 10*1024*1024)}
	gotLength := 0
	if got := wsParse(&q, func(_ any, opcode int, data []byte) int {
		if opcode != 2 {
			t.Errorf("opcode = %d, want binary", opcode)
		}
		gotLength = len(data)
		return 0
	}, nil, state); got != 0 {
		t.Fatalf("wsParse result = %d, want success", got)
	}
	if gotLength != 10*1024*1024+1 {
		t.Fatalf("delivered message length = %d, want %d",
			gotLength, 10*1024*1024+1)
	}

	q.Flush()
	q.Append([]byte{0x80, 0x01, 0x01})
	state = &wsState{opcode: 2, packet: make([]byte, proxyWebSocket64MiBLimit)}
	if got := wsParse(&q, func(_ any, _ int, _ []byte) int { return 0 }, nil, state); got != 1 {
		t.Fatalf("64 MiB + 1 fragmented message result = %d, want fatal error 1", got)
	}
}

func TestImageLoaderAfterDisconnectReturnsConnectionLost(t *testing.T) {
	ppc := &ProxyConnection{}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.disconnect(false)

	image, err := ppc.ImageLoader("image:test", nil, nil, nil, nil)
	if err == nil || err.Error() != "Connection lost" {
		t.Fatalf("ImageLoader error = %v, want Connection lost", err)
	}
	if image != nil || len(ppc.imageReqs) != 0 {
		t.Fatalf("ImageLoader returned image=%v queued requests=%d, want none",
			image, len(ppc.imageReqs))
	}
}

func TestWSParseRejectsInvalidControlFrames(t *testing.T) {
	for _, frame := range [][]byte{
		{0x89, 126, 0, 126}, // ping payload exceeds 125 bytes
		{0x09, 0},           // fragmented ping
	} {
		var q misc.HtsbufQueue
		q.HtsbufQueueSetup(0)
		q.Append(frame)
		if got := wsParse(&q, nil, nil, &wsState{}); got != 1 {
			t.Errorf("wsParse(%x) = %d, want fatal error 1", frame, got)
		}
	}
}

func TestPPCInputDisconnectsForRejectedHello(t *testing.T) {
	ownInstance := []byte("0123456789abcdef")
	oldRunningInstance := proxyDeps.runningInstance
	proxyDeps.runningInstance = ownInstance
	t.Cleanup(func() { proxyDeps.runningInstance = oldRunningInstance })

	for _, test := range []struct {
		name      string
		version   byte
		includeID bool
		wantError string
	}{
		{
			name:      "wrong version",
			version:   MGPPVersion + 1,
			wantError: "Incompatible version 4",
		},
		{
			name:      "self connection",
			version:   MGPPVersion,
			includeID: true,
			wantError: "Refusing connection to myself",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			aio := &asyncio.AsyncIO{}
			pm := propcore.NewPropManager()
			ppc := &ProxyConnection{
				errorProp: pm.CreateEx(pm.GetGlobal(), "error", nil, false, false),
			}
			ppc.imageCond = sync.NewCond(&ppc.mu)
			ppc.handshakeTimer.Setup(aio, ppcHandshakeTimeout, ppc)
			ppc.handshakeTimer.ArmDeltaSec(10)

			hello := []byte{MGPPCmdHello, test.version}
			if test.includeID {
				hello = append(hello, ownInstance...)
				hello = append(hello, 0)
			}
			var q misc.HtsbufQueue
			q.HtsbufQueueSetup(0)
			q.Append([]byte("HTTP/1.1 101 Switching Protocols\r\n\r\n"))
			wsAppendHdr(&q, 2, len(hello))
			q.Append(hello)

			ppcInput(ppc, &q)

			if got := ppc.errorProp.GetString(); got != test.wantError {
				t.Errorf("error = %q, want %q", got, test.wantError)
			}
			if !ppc.dead {
				t.Error("rejected HELLO did not disconnect")
			}
			if ppc.handshakeTimer.IsArmed() {
				t.Error("rejected HELLO left handshake timer armed")
			}
		})
	}
}

func TestProxyReleaseSchedulesReleaseTask(t *testing.T) {
	ppc := &ProxyConnection{
		refCount: 1,
		aio:      proxyTestAsyncIO(),
		ws:       wsState{packet: []byte{0x01}},
	}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.handshakeTimer.Setup(&asyncio.AsyncIO{}, ppcHandshakeTimeout, ppc)

	ppc.Release()
	done := make(chan struct{})
	ppc.aio.RunTask(func(any) { close(done) }, nil)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for scheduled proxy Release task")
	}

	if !ppc.dead || ppc.ws.packet != nil {
		t.Fatalf("release leaves dead=%t packet=%v, want disconnected and empty",
			ppc.dead, ppc.ws.packet)
	}
}

var proxyTestAsyncIO = sync.OnceValue(func() *asyncio.AsyncIO {
	aio := asyncio.NewAsyncIO()
	aio.SetTraceSystem(trace.NewTraceSystem(propcore.NewPropManager()))
	aio.StartEarly()
	aio.Start()
	return aio
})

func TestProxyConnectedArmsHandshakeTimer(t *testing.T) {
	ppc := &ProxyConnection{conn: &asyncio.AsyncIOFD{}}
	ppc.handshakeTimer.Setup(&asyncio.AsyncIO{}, ppcHandshakeTimeout, ppc)

	ppcConnected(ppc, "")

	if !ppc.handshakeTimer.IsArmed() {
		t.Fatal("successful proxy connect left handshake timer disarmed")
	}
}
func TestProxyControlFramesRoundTripThroughMgpp(t *testing.T) {
	pm := propcore.NewPropManager()
	navigators := pm.CreateEx(pm.GetGlobal(), "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	username := pm.CreateEx(current, "username", nil, false, false)
	eventSink := pm.CreateEx(current, "eventSink", nil, false, false)
	pages := pm.CreateEx(current, "pages", nil, false, false)
	home := pm.CreateEx(pages, "home", nil, false, false)
	item := pm.CreateEx(current, "item", nil, false, false)
	parent := pm.CreateEx(current, "parent", nil, false, false)

	oldPM, oldEM := proxyDeps.pm, proxyDeps.em
	proxyDeps.pm = pm
	em := event.NewEventManager(pm)
	proxyDeps.em = em
	t.Cleanup(func() {
		proxyDeps.pm, proxyDeps.em = oldPM, oldEM
	})

	ppc := &ProxyConnection{
		refCount:   1,
		aio:        proxyTestAsyncIO(),
		subTrees:   make(map[*propcore.Subscription]map[uint32]*propcore.Prop),
		subTargets: make(map[*propcore.Subscription]*propcore.Prop),
		meta:       make(map[*propcore.Prop]*proxyMeta),
	}
	ppc.outq.HtsbufQueueSetup(0)
	username.SetProxyID(0)
	eventSink.SetProxyID(0)
	home.SetProxyID(0)
	item.SetProxyID(0)
	parent.SetProxyID(0)
	ppc.meta[username] = &proxyMeta{pfx: []string{"navigators", "current", "username"}}
	ppc.meta[eventSink] = &proxyMeta{pfx: []string{"navigators", "current", "eventSink"}}
	ppc.meta[home] = &proxyMeta{pfx: []string{"navigators", "current", "pages", "home"}}
	ppc.meta[item] = &proxyMeta{pfx: []string{"navigators", "current", "item"}}
	ppc.meta[parent] = &proxyMeta{pfx: []string{"navigators", "current", "parent"}}

	server := mgpp.NewMgpp(pm, nil)
	server.HelloedOK = true

	ppc.ProxySetString(username, "remote-user", 0)
	frame := takeProxyTestPayload(t, ppc)
	if err := mgpp.MgppHandleBinary(server, nil, frame); err != nil {
		t.Fatalf("proxy SET round-trip failed: %v", err)
	}
	if got := username.GetString(); got != "remote-user" {
		t.Fatalf("proxy SET value = %q, want remote-user", got)
	}

	received := false
	sub := eventSink.Subscribe(func(_ any, propEvent propcore.EventType, args ...any) {
		if propEvent != propcore.EventExtEvent || len(args) == 0 {
			return
		}
		e, ok := args[0].(*event.Event)
		if !ok || e.Type != event.EVENT_ACTION_VECTOR ||
			len(e.Actions) != 1 || e.Actions[0] != event.ACTION_NAV_BACK {
			t.Errorf("proxy EVENT payload = %#v, want Back action", args[0])
			return
		}
		received = true
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(sub) })

	action := em.CreateActionMulti([]event.ActionType{event.ACTION_NAV_BACK})
	ppc.ProxySendExtEvent(eventSink, event.BaseEvent(action))
	action.Release()
	frame = takeProxyTestPayload(t, ppc)
	if err := mgpp.MgppHandleBinary(server, nil, frame); err != nil {
		t.Fatalf("proxy EVENT round-trip failed: %v", err)
	}
	if !received {
		t.Fatal("proxy EVENT did not reach the named event sink")
	}
	pm.Unsubscribe(sub)

	var gotOpenURL *event.EventOpenURL
	openURLSub := eventSink.Subscribe(func(_ any, propEvent propcore.EventType, args ...any) {
		if propEvent != propcore.EventExtEvent || len(args) == 0 {
			return
		}
		e, ok := args[0].(*event.Event)
		if ok && e.Type == event.EVENT_OPENURL {
			got, ok := event.ConcreteOf(e).(*event.EventOpenURL)
			if !ok {
				t.Errorf("proxy OPENURL event is %T, want *event.EventOpenURL", event.ConcreteOf(e))
				return
			}
			gotOpenURL = got
		}
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(openURLSub) })

	openURL := em.CreateOpenURLArgs(&event.EventOpenURLArgs{
		URL:         "file:///remote",
		View:        "view:test",
		ItemModel:   item,
		ParentModel: parent,
		How:         "replace",
		ParentURL:   "file:///parent",
	})
	ppc.ProxySendExtEvent(eventSink, event.BaseEvent(openURL))
	openURL.Release()
	frame = takeProxyTestPayload(t, ppc)
	if err := mgpp.MgppHandleBinary(server, nil, frame); err != nil {
		t.Fatalf("proxy OPENURL round-trip failed: %v", err)
	}
	if gotOpenURL == nil || gotOpenURL.URL != "file:///remote" || gotOpenURL.View != "view:test" ||
		gotOpenURL.ItemModel != item || gotOpenURL.ParentModel != parent ||
		gotOpenURL.How != "replace" || gotOpenURL.ParentURL != "file:///parent" {
		t.Fatalf("proxy OPENURL = %#v, want all six C fields", gotOpenURL)
	}

	var gotTrackID string
	var gotTrackManual bool
	trackSub := eventSink.Subscribe(func(_ any, propEvent propcore.EventType, args ...any) {
		if propEvent != propcore.EventExtEvent || len(args) == 0 {
			return
		}
		e, ok := args[0].(*event.Event)
		if !ok || e.Type != event.EVENT_SELECT_AUDIO_TRACK {
			return
		}
		selected, ok := event.ConcreteOf(e).(*event.EventSelectTrack)
		if !ok {
			t.Errorf("proxy SELECT_AUDIO_TRACK event is %T, want *event.EventSelectTrack", event.ConcreteOf(e))
			return
		}
		gotTrackID, gotTrackManual = selected.ID, selected.Manual
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(trackSub) })

	trackEvent := em.CreateSelectTrack("ac3", event.EVENT_SELECT_AUDIO_TRACK, true)
	ppc.ProxySendExtEvent(eventSink, event.BaseEvent(trackEvent))
	trackEvent.Release()
	frame = takeProxyTestPayload(t, ppc)
	if err := mgpp.MgppHandleBinary(server, nil, frame); err != nil {
		t.Fatalf("proxy SELECT_AUDIO_TRACK round-trip failed: %v", err)
	}
	if gotTrackID != "ac3" || !gotTrackManual {
		t.Fatalf("proxy SELECT_AUDIO_TRACK = (%q, %t), want (ac3, true)", gotTrackID, gotTrackManual)
	}

	ppc.ProxySelect(home)
	frame = takeProxyTestPayload(t, ppc)
	if err := mgpp.MgppHandleBinary(server, nil, frame); err != nil {
		t.Fatalf("proxy SELECT round-trip failed: %v", err)
	}
	if got := pages.GetSelectedChild(); got != home {
		t.Fatalf("proxy SELECT child = %p, want home %p", got, home)
	}
}

func TestPropWindowRemoteProxyLifecycle(t *testing.T) {
	pm := propcore.NewPropManager()
	oldPM := proxyDeps.pm
	proxyDeps.pm = pm
	t.Cleanup(func() { proxyDeps.pm = oldPM })

	ppc := &ProxyConnection{
		refCount:   1,
		aio:        proxyTestAsyncIO(),
		subTrees:   make(map[*propcore.Subscription]map[uint32]*propcore.Prop),
		subTargets: make(map[*propcore.Subscription]*propcore.Prop),
		meta:       make(map[*propcore.Prop]*proxyMeta),
	}
	ppc.outq.HtsbufQueueSetup(0)
	ppc.imageCond = sync.NewCond(&ppc.mu)
	root := pm.CreateRoot("remote")
	root.SetProxyID(1)
	root.SetPropType(propcore.PropTypeProxy)
	root.SetProxyConnection(ppc)
	ppc.root = root
	ppc.meta[root] = &proxyMeta{}
	nodes := ppc.ProxyGetByName(root, []string{"nodes"}, false)

	dst := pm.CreateRoot("window")
	pw := pm.PropWindowCreate(dst, nodes, 1, 3, 0)
	if len(ppc.subs) != 1 {
		t.Fatalf("proxy subscriptions = %d, want 1", len(ppc.subs))
	}
	sub := ppc.subs[0]
	add := func(ids ...uint32) {
		data := make([]byte, 5+4*len(ids))
		data[0] = MGPPAddChilds
		wr32LE(data[1:5], sub.GetProxySubID())
		for i, id := range ids {
			wr32LE(data[5+4*i:], id)
		}
		ppc.wsInputNotify(data)
	}
	addBefore := func(before uint32, ids ...uint32) {
		data := make([]byte, 9+4*len(ids))
		data[0] = MGPPAddChildsBefore
		wr32LE(data[1:5], sub.GetProxySubID())
		wr32LE(data[5:9], before)
		for i, id := range ids {
			wr32LE(data[9+4*i:], id)
		}
		ppc.wsInputNotify(data)
	}
	del := func(id uint32) {
		data := make([]byte, 9)
		data[0] = MGPPDelChild
		wr32LE(data[1:5], sub.GetProxySubID())
		wr32LE(data[5:], id)
		ppc.wsInputNotify(data)
	}
	windowIDs := func() []uint32 {
		children := dst.GetChildren()
		ids := make([]uint32, len(children))
		for i, child := range children {
			origin := child.GetOriginator()
			if origin != nil {
				ids[i] = origin.GetProxyID()
			}
		}
		return ids
	}

	add(10, 11, 12, 13, 14)
	if got := windowIDs(); len(got) != 3 || got[0] != 11 || got[1] != 12 || got[2] != 13 {
		t.Fatalf("window IDs = %v, want [11 12 13]", got)
	}
	if ppc.findPropOnSubLocked(sub, 11) == nil {
		t.Fatal("before child 11 is missing from the proxy subscription")
	}
	addBefore(11, 30)
	if got := windowIDs(); len(got) != 3 || got[0] != 30 || got[1] != 11 || got[2] != 12 {
		t.Fatalf("window IDs after add-before = %v, want [30 11 12]", got)
	}
	del(12)
	if got := windowIDs(); len(got) != 2 || got[0] != 30 || got[1] != 11 {
		t.Fatalf("window IDs after in-window delete = %v, want [30 11]", got)
	}
	del(10)
	if got := windowIDs(); len(got) != 2 || got[0] != 30 || got[1] != 11 {
		t.Fatalf("window IDs after before-window delete = %v, want [30 11]", got)
	}

	ppc.wsInputNotify([]byte{MGPPSetVoid, byte(sub.GetProxySubID()), 0, 0, 0})
	if got := dst.GetChildren(); len(got) != 0 {
		t.Fatalf("window after clear has %d children, want 0", len(got))
	}
	add(20, 21, 22)
	if got := windowIDs(); len(got) != 2 || got[0] != 21 || got[1] != 22 {
		t.Fatalf("window after clear/re-add = %v, want [21 22]", got)
	}

	ppc.disconnect(false)
	if got := windowIDs(); len(got) != 2 || got[0] != 21 || got[1] != 22 {
		t.Fatalf("window after disconnect = %v, want [21 22]", got)
	}
	pw.Destroy()
	if nodes.IsDestroyed() || root.IsDestroyed() {
		t.Fatal("destroying window destroyed a proxy source owned by the remote tree")
	}
	if got := dst.GetChildren(); len(got) != 0 {
		t.Fatalf("window after destroy has %d children, want 0", len(got))
	}
	pm.Destroy0(dst)
	pm.Destroy0(nodes)
	pm.Destroy0(root)
}

func TestProxyAddChildSelectedUsesSubscribedRootWithoutValueProp(t *testing.T) {
	pm := propcore.NewPropManager()
	oldPM := proxyDeps.pm
	proxyDeps.pm = pm
	t.Cleanup(func() { proxyDeps.pm = oldPM })

	ppc := &ProxyConnection{
		refCount:   1,
		aio:        proxyTestAsyncIO(),
		subTrees:   make(map[*propcore.Subscription]map[uint32]*propcore.Prop),
		subTargets: make(map[*propcore.Subscription]*propcore.Prop),
		meta:       make(map[*propcore.Prop]*proxyMeta),
	}
	ppc.outq.HtsbufQueueSetup(0)
	root := pm.CreateEx(pm.GetGlobal(), "remote", nil, false, false)
	root.SetProxyID(0)
	root.SetPropType(propcore.PropTypeProxy)
	root.SetProxyConnection(ppc)
	ppc.root = root
	ppc.meta[root] = &proxyMeta{}

	type notification struct {
		event  propcore.EventType
		child  *propcore.Prop
		parent *propcore.Prop
	}
	got := make(chan notification, 2)
	sub := root.Subscribe(func(_ any, propEvent propcore.EventType, args ...any) {
		if len(args) < 2 {
			return
		}
		switch propEvent {
		case propcore.EventAddChild:
			child, _ := args[0].(*propcore.Prop)
			parent, _ := args[1].(*propcore.Prop)
			got <- notification{event: propEvent, child: child, parent: parent}
		case propcore.EventSelectChild:
			child, _ := args[0].(*propcore.Prop)
			parent, _ := args[1].(*propcore.Prop)
			got <- notification{event: propEvent, child: child, parent: parent}
		}
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)

	ppc.wsInputNotify([]byte{MGPPSetDir, byte(sub.GetProxySubID()), 0, 0, 0})
	ppc.wsInputNotify([]byte{MGPPAddChildSelected, byte(sub.GetProxySubID()), 0, 0, 0, 1, 0, 0, 0})

	var first *propcore.Prop
	select {
	case event := <-got:
		if event.event != propcore.EventAddChild || event.parent != root || event.child == nil {
			t.Fatalf("selected child notification = %#v, want child added under root %p",
				event, root)
		}
		first = event.child
	default:
		t.Fatal("selected child notification did not reach the subscriber")
	}
	if got := root.GetSelectedChild(); got != first {
		t.Fatalf("selected child = %p, notification child = %p", got, first)
	}

	ppc.mu.Lock()
	second := ppc.propProxyMake(2, sub, nil, nil)
	ppc.mu.Unlock()

	ppc.wsInputNotify([]byte{MGPPSelectChild, byte(sub.GetProxySubID()), 0, 0, 0, 2, 0, 0, 0})
	select {
	case event := <-got:
		if event.event != propcore.EventSelectChild || event.parent != root || event.child != second {
			t.Fatalf("selection notification = %#v, want second child %p under root %p",
				event, second, root)
		}
	default:
		t.Fatal("selection change did not reach the subscriber")
	}
	if got := root.GetSelectedChild(); got != second {
		t.Fatalf("selected child after change = %p, want second child %p", got, second)
	}
}

func takeProxyTestPayload(t *testing.T, ppc *ProxyConnection) []byte {
	t.Helper()
	ppc.mu.Lock()
	wire := append([]byte(nil), ppc.outq.Bytes()...)
	ppc.outq.HtsbufQueueSetup(0)
	ppc.mu.Unlock()

	if len(wire) < 2 || wire[0] != 0x82 || wire[1]&0x80 != 0 {
		t.Fatalf("proxy wire frame header = %x, want unmasked binary frame", wire)
	}
	length := int(wire[1] & 0x7f)
	headerLen := 2
	if length == 126 {
		if len(wire) < 4 {
			t.Fatalf("short extended proxy frame: %x", wire)
		}
		length = int(binary.BigEndian.Uint16(wire[2:4]))
		headerLen = 4
	} else if length == 127 {
		t.Fatalf("unexpected oversized proxy test frame: %x", wire)
	}
	if len(wire) != headerLen+length {
		t.Fatalf("proxy frame length = %d, header says %d", len(wire), length)
	}
	return wire[headerLen:]
}
func TestProxyLoopbackConnectWiresInputAndStopsHandshakeTimer(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpListener := listener.(*net.TCPListener)
	if err := tcpListener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		_ = listener.Close()
		t.Fatalf("set listener accept deadline: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	aio := proxyTestAsyncIO()
	addr := listener.Addr().(*net.TCPAddr)
	ppc := &ProxyConnection{
		refCount: 2, // DNS request + caller
		aio:      aio,
		hostname: "127.0.0.1",
		port:     addr.Port,
	}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.handshakeTimer.Setup(aio, ppcHandshakeTimeout, ppc)

	na := &netcore.NetAddr{
		Family: 4,
		Port:   uint16(addr.Port),
		Addr:   [16]byte{127, 0, 0, 1},
	}
	started := make(chan struct{})
	aio.RunTask(func(any) {
		ppcConnect(ppc, asyncio.DNSStatusCompleted, na)
		close(started)
	}, nil)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out starting proxy connection")
	}

	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatalf("accept proxy connection: %v", err)
	}
	t.Cleanup(func() {
		done := make(chan struct{})
		aio.RunTask(func(any) {
			if ppc.conn != nil {
				ppc.conn.Close()
				ppc.conn = nil
			}
			close(done)
		}, nil)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("timed out closing proxy connection")
		}
		_ = serverConn.Close()
	})
	if err := serverConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set proxy connection deadline: %v", err)
	}

	reader := bufio.NewReader(serverConn)
	var request strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read proxy upgrade request: %v", err)
		}
		request.WriteString(line)
		if line == "\r\n" {
			break
		}
	}
	if !strings.HasPrefix(request.String(), "GET /api/stpp HTTP/1.1\r\n") {
		t.Fatalf("proxy upgrade request = %q, want /api/stpp", request.String())
	}

	hello := make([]byte, 18)
	hello[0] = MGPPCmdHello
	hello[1] = MGPPVersion
	response := []byte("HTTP/1.1 101 Switching Protocols\r\n\r\n")
	response = append(response, 0x82, byte(len(hello)))
	response = append(response, hello...)
	if _, err := serverConn.Write(response); err != nil {
		t.Fatalf("write proxy upgrade and HELLO: %v", err)
	}

	opcode, payload := readProxyTestFrame(t, reader)
	if opcode != 2 || len(payload) != 3 || payload[0] != MGPPCmdHello ||
		payload[1] != MGPPVersion {
		t.Fatalf("proxy HELLO frame opcode=%d payload=%x, want binary HELLO", opcode, payload)
	}

	if _, err := serverConn.Write([]byte{0x89, 0x01, 'p'}); err != nil {
		t.Fatalf("write proxy PING: %v", err)
	}
	opcode, payload = readProxyTestFrame(t, reader)
	if opcode != 10 || string(payload) != "p" {
		t.Fatalf("proxy PONG opcode=%d payload=%q, want PONG p", opcode, payload)
	}

	processed := make(chan struct{})
	aio.RunTask(func(any) { close(processed) }, nil)
	select {
	case <-processed:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for proxy input callback")
	}
	if ppc.handshakeTimer.IsArmed() || ppc.wsOpen != 2 {
		t.Fatalf("proxy state open=%d timer=%t, want open and timer disarmed",
			ppc.wsOpen, ppc.handshakeTimer.IsArmed())
	}
}

func readProxyTestFrame(t *testing.T, reader *bufio.Reader) (int, []byte) {
	t.Helper()
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		t.Fatalf("read proxy WebSocket frame header: %v", err)
	}
	if header[1]&0x80 != 0 {
		t.Fatal("proxy client frame unexpectedly masked")
	}
	length := int(header[1] & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Fatalf("read proxy WebSocket frame length: %v", err)
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Fatalf("read proxy WebSocket frame payload: %v", err)
	}
	return int(header[0] & 0x0f), payload
}

func TestProxyHandshakeTimerStopsAfterHello(t *testing.T) {
	ppc := &ProxyConnection{conn: &asyncio.AsyncIOFD{}}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.handshakeTimer.Setup(&asyncio.AsyncIO{}, ppcHandshakeTimeout, ppc)
	ppcConnected(ppc, "")
	if !ppc.handshakeTimer.IsArmed() {
		t.Fatal("connected proxy left the handshake timer disarmed")
	}

	hello := make([]byte, 18)
	hello[0] = MGPPCmdHello
	hello[1] = MGPPVersion
	var q misc.HtsbufQueue
	q.HtsbufQueueSetup(0)
	q.Append([]byte("HTTP/1.1 101 Switching Protocols\r\n\r\n"))
	wsAppendHdr(&q, 2, len(hello))
	q.Append(hello)
	ppcInput(ppc, &q)

	if ppc.handshakeTimer.IsArmed() || ppc.wsOpen != 2 {
		t.Fatalf("hello leaves timer armed=%t websocket state=%d, want disarmed/open",
			ppc.handshakeTimer.IsArmed(), ppc.wsOpen)
	}
}

func TestProxyHandshakeTimeoutDisconnects(t *testing.T) {
	aio := &asyncio.AsyncIO{}
	ppc := &ProxyConnection{}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.handshakeTimer.Setup(aio, ppcHandshakeTimeout, ppc)
	ppc.handshakeTimer.ArmDeltaSec(10)

	ppcHandshakeTimeout(ppc)
	if !ppc.dead || ppc.handshakeTimer.IsArmed() {
		t.Fatalf("timeout leaves dead=%t timer=%t, want disconnected and disarmed",
			ppc.dead, ppc.handshakeTimer.IsArmed())
	}
}
func TestProxyHandshakeTimeoutFiresFromTimer(t *testing.T) {
	aio := proxyTestAsyncIO()
	ppc := &ProxyConnection{}
	ppc.imageCond = sync.NewCond(&ppc.mu)
	ppc.handshakeTimer.Setup(aio, ppcHandshakeTimeout, ppc)

	dead := make(chan struct{})
	go func() {
		ppc.mu.Lock()
		for !ppc.dead {
			ppc.imageCond.Wait()
		}
		ppc.mu.Unlock()
		close(dead)
	}()

	armed := make(chan struct{})
	aio.RunTask(func(any) {
		ppc.handshakeTimer.ArmDeltaSec(1)
		close(armed)
	}, nil)
	select {
	case <-armed:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out arming proxy handshake timeout")
	}
	select {
	case <-dead:
	case <-time.After(5 * time.Second):
		t.Fatal("proxy handshake timer did not invoke its timeout callback")
	}
}
