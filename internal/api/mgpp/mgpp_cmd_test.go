package mgpp

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/event"

	httpnet "github.com/czz/movian-go/internal/networking/http"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestMgppHandleBinaryHelloWithMissingClient(t *testing.T) {
	mgpp, clientConn := newTestMgppConnection(t)
	frameCh := readFrameAsync(clientConn)
	if err := MgppHandleBinary(mgpp, nil, []byte{MGPPCmdHello, MGPPVersion, 0}); err != nil {
		t.Fatal(err)
	}
	frame := <-frameCh
	if frame == nil {
		t.Fatal("hello reply frame was not read")
	}
	if frame[0] != 0x82 || frame[1] != 19 || frame[2] != MGPPCmdHello || frame[3] != MGPPVersion {
		t.Fatalf("unexpected hello frame: %x", frame)
	}
	if got := hex.EncodeToString(frame[4:20]); got != "00000000000000000000000000000000" {
		t.Fatalf("missing-client instance ID = %s, want zero ID", got)
	}
	if !mgpp.HelloedOK {
		t.Fatal("hello did not mark the connection ready")
	}
}

func TestMgppHandleBinaryHelloIncludesInstanceID(t *testing.T) {
	mgpp, clientConn := newTestMgppConnection(t)
	instanceID := [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	frameCh := readFrameAsync(clientConn)
	if err := MgppHandleBinary(mgpp, &instanceID, []byte{MGPPCmdHello, MGPPVersion, 0}); err != nil {
		t.Fatal(err)
	}
	frame := <-frameCh
	if frame == nil {
		t.Fatal("hello reply frame was not read")
	}
	wantID := hex.EncodeToString(instanceID[:])
	if got := hex.EncodeToString(frame[4:20]); got != wantID {
		t.Fatalf("hello instance ID = %s, want %s", got, wantID)
	}
}

func TestMgppHandleBinaryRejectsCommandsBeforeHello(t *testing.T) {
	mgpp := NewMgpp(nil, nil)
	frame := []byte{MGPPCmdUnsubscribe, 0, 0, 0, 0}
	if err := MgppHandleBinary(mgpp, nil, frame); err == nil {
		t.Fatal("valid unsubscribe accepted before hello")
	}
}

func TestMgppClientSubscriptionCannotRequestInternalCallbacks(t *testing.T) {
	tests := []struct {
		name string
		call func(*Mgpp) error
	}{
		{
			name: "binary",
			call: func(mgpp *Mgpp) error {
				frame := []byte{
					MGPPCmdSubscribe,
					1, 0, 0, 0, // subscription ID
					0, 0, 0, 0, // global property reference
					0x20, 0, // SubFlagInternal
				}
				mgpp.HelloedOK = true
				return MgppHandleBinary(mgpp, nil, frame)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mgpp, clientConn := newTestMgppConnection(t)
			mgpp.pm = propcore.NewPropManager()
			mgpp.pm.GetGlobal().CreateString("existing", "value")
			go func() { _, _ = io.Copy(io.Discard, clientConn) }()
			done := make(chan error, 1)
			go func() { done <- tc.call(mgpp) }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("subscribe failed: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("subscribe with client flags did not return")
			}
		})
	}
}

func TestMgppFiniWhileImageRequestsAreInFlight(t *testing.T) {
	pm := propcore.NewPropManager()
	for iteration := range 2000 {
		mgpp := NewMgpp(pm, nil)
		req := &MgppImageReq{ID: 1, URL: "test://no-backend", Mgpp: mgpp}
		mgpp.ImageReqs[req.ID] = req

		start := make(chan struct{})
		ready := sync.WaitGroup{}
		ready.Add(2)
		workerDone := make(chan any, 1)
		finiDone := make(chan struct{})
		go func() {
			ready.Done()
			<-start
			defer func() { workerDone <- recover() }()
			mgppImageReqDo(req, context.Background())
		}()
		go func() {
			ready.Done()
			<-start
			MgppFini(mgpp)
			close(finiDone)
		}()
		ready.Wait()
		close(start)

		if panicValue := <-workerDone; panicValue != nil {
			t.Fatalf("iteration %d: image worker panicked: %v", iteration, panicValue)
		}
		<-finiDone
	}
}

func TestMgppImageWorkerRemovesCompletedRequest(t *testing.T) {
	pm := propcore.NewPropManager()
	mgpp := NewMgpp(pm, nil)
	ctx, cancel := context.WithCancel(context.Background())
	req := &MgppImageReq{ID: 7, URL: "test://missing-backend", Mgpp: mgpp, Cancel: cancel}
	mgpp.ImageReqs[req.ID] = req

	mgppImageReqDo(req, ctx)
	if _, ok := mgpp.ImageReqs[req.ID]; ok {
		t.Fatal("completed image request remains in the connection map")
	}
	MgppFini(mgpp)
}

func TestMgppManySubscriptionsReceiveEveryAnswer(t *testing.T) {
	pm := propcore.NewPropManager()
	pm.GetGlobal().CreateString("jv", "value")
	courier := propcore.NewCourier("mgpp-many-test")
	stopPolling := make(chan struct{})
	pollingDone := make(chan struct{})
	go func() {
		defer close(pollingDone)
		for {
			select {
			case <-stopPolling:
				return
			default:
				if courier.Poll() == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}
	}()

	server := httpnet.NewHTTPServer()
	server.HTTPAddWebSocket("/ws", nil,
		func(hc *httpnet.HTTPConnection, _ any) int {
			mgpp := NewMgpp(pm, nil)
			mgpp.SetCourier(courier)
			mgpp.Conn = hc
			hc.HTTPSetOpaque(mgpp)
			return 0
		},
		func(hc *httpnet.HTTPConnection, opcode int, data []byte, length int, opaque any) int {
			if err := MgppHandleBinary(opaque.(*Mgpp), nil, data[:length]); err != nil {
				return 1
			}
			return 0
		},
		func(_ *httpnet.HTTPConnection, opaque any) { MgppFini(opaque.(*Mgpp)) }, nil)
	if err := server.Listen(0); err != nil {
		close(stopPolling)
		<-pollingDone
		t.Fatal(err)
	}
	defer func() {
		server.Close()
		close(stopPolling)
		<-pollingDone
		courier.Destroy()
	}()

	client, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(server.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := io.WriteString(client, "GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	send := func(payload []byte) error {
		frame := []byte{0x82, 0x80 | byte(len(payload)), 0, 0, 0, 0}
		return writeTestConn(client, append(frame, payload...))
	}
	if err := send([]byte{MGPPCmdHello, MGPPVersion, 0}); err != nil {
		t.Fatal(err)
	}
	for i := range 500 {
		payload := make([]byte, 15)
		payload[0] = MGPPCmdSubscribe
		binary.LittleEndian.PutUint32(payload[1:], uint32(i+1))
		payload[11] = 2
		copy(payload[12:], "jv\x00")
		if err := send(payload); err != nil {
			t.Fatal(err)
		}
	}

	if err := client.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for i := range 501 {
		opcode, payload, err := readMgppWebSocketFrame(reader)
		if err != nil {
			t.Fatalf("answer %d/501: %v", i+1, err)
		}
		if opcode != 2 || len(payload) == 0 {
			t.Fatalf("answer %d: opcode=%d payload=%x", i+1, opcode, payload)
		}
	}
}

func TestMgppSetPathComponentBoundary(t *testing.T) {
	pm := propcore.NewPropManager()
	mgpp := NewMgpp(pm, nil)

	path1024 := strings.TrimSuffix(strings.Repeat("x.", 1024), ".")
	if err := MgppSet(mgpp, 0, path1024, 1); err != nil {
		t.Fatalf("1,024-component SET path rejected: %v", err)
	}

	path1025 := strings.TrimSuffix(strings.Repeat("x.", 1025), ".")
	if err := MgppSet(mgpp, 0, path1025, 1); err == nil {
		t.Fatal("1,025-component SET path was accepted")
	}

	pathMillion := strings.TrimSuffix(strings.Repeat("x.", 1_000_000), ".")
	if err := MgppSet(mgpp, 0, pathMillion, 1); err == nil {
		t.Fatal("million-component SET path was accepted")
	}
}

func TestMgppSelectNotificationUsesZeroForUnexportedProperty(t *testing.T) {
	mgpp, clientConn := newTestMgppConnection(t)
	sub := &MgppSubscription{ID: 7, Mgpp: mgpp}
	frameCh := make(chan []byte, 1)
	go func() {
		frame := make([]byte, 12)
		_, err := io.ReadFull(clientConn, frame)
		if err != nil {
			frameCh <- nil
			return
		}
		frameCh <- frame
	}()

	mgppSubBinary(sub, propcore.EventSelectChild, (*propcore.Prop)(nil))
	frame := <-frameCh
	if len(frame) < 12 {
		t.Fatalf("short select notification frame: %x", frame)
	}
	if frame[2] != MGPPCmdNotify || frame[3] != MGPPSelectChild {
		t.Fatalf("unexpected select notification: %x", frame)
	}
	if got := binary.LittleEndian.Uint32(frame[8:12]); got != 0 {
		t.Fatalf("unexported selected property ID = %d, want 0", got)
	}
}

func TestMgppNoInitialUpdateThenAppSelectionSendsZeroPropertyID(t *testing.T) {
	pm := propcore.NewPropManager()
	mgpp, clientConn := newTestMgppConnection(t)
	mgpp.pm = pm
	mgpp.courier = propcore.NewCourier("mgpp-test")
	mgpp.HelloedOK = true
	global := pm.GetGlobal()
	global.CreateString("child", "value")

	frameCh := make(chan []byte, 1)
	go func() {
		frame := make([]byte, 12)
		_, err := io.ReadFull(clientConn, frame)
		if err != nil {
			frameCh <- nil
			return
		}
		frameCh <- frame
	}()
	subscribe := []byte{MGPPCmdSubscribe, 1, 0, 0, 0, 0, 0, 0, 0, 0, 2}
	if err := MgppHandleBinary(mgpp, nil, subscribe); err != nil {
		t.Fatal(err)
	}
	pm.SelectChild(global, "")
	if mgpp.courier.Poll() == 0 {
		t.Fatal("app-side selection did not notify the subscription")
	}
	frame := <-frameCh
	if len(frame) != 12 || binary.LittleEndian.Uint32(frame[8:12]) != 0 {
		t.Fatalf("selection notification did not use property ID zero: %x", frame)
	}
	MgppFini(mgpp)
	mgpp.courier.Destroy()
}

func TestMgppFiniDuringSubscriptionNotifications(t *testing.T) {
	pm := propcore.NewPropManager()
	mgpp := NewMgpp(pm, nil)
	hc, peer := httpnet.NewTestHTTPConnection(nil)
	mgpp.Conn = hc
	sub := &MgppSubscription{ID: 1, Active: true}
	mgpp.Subscriptions[sub.ID] = sub
	t.Cleanup(func() {
		_ = peer.Close()
		hc.ConnClose()
	})

	entered := make(chan struct{})
	release := make(chan struct{})
	callbackDone := make(chan any, 1)
	go func() {
		defer func() { callbackDone <- recover() }()
		mgpp.runSubscriptionCallback(sub, func(*MgppSubscription, any, ...any) {
			close(entered)
			<-release
			mgpp.mu.Lock()
			defer mgpp.mu.Unlock()
			mgpp.Props[2] = &MgppProp{ID: 2, Sub: sub}
		}, 1)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("subscription callback did not start")
	}

	finiDone := make(chan struct{})
	go func() {
		MgppFini(mgpp)
		close(finiDone)
	}()
	blocked := false
	select {
	case <-finiDone:
	case <-time.After(20 * time.Millisecond):
		blocked = true
	}
	close(release)
	panicValue := <-callbackDone
	<-finiDone
	if !blocked {
		t.Fatal("MgppFini did not wait for the in-flight subscription callback")
	}
	if panicValue != nil {
		t.Fatalf("subscription callback panicked during MgppFini: %v", panicValue)
	}
}

func writeTestConn(conn net.Conn, frame []byte) error {
	for len(frame) > 0 {
		n, err := conn.Write(frame)
		if err != nil {
			return err
		}
		frame = frame[n:]
	}
	return nil
}

func readMgppWebSocketFrame(reader *bufio.Reader) (byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return 0, nil, err
	}
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		var extended [2]byte
		if _, err := io.ReadFull(reader, extended[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(extended[:]))
	case 127:
		var extended [8]byte
		if _, err := io.ReadFull(reader, extended[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(extended[:])
	}
	if length > 1<<20 {
		return 0, nil, fmt.Errorf("unexpected large STPP test frame: %d", length)
	}
	payload := make([]byte, int(length))
	_, err := io.ReadFull(reader, payload)
	return header[0] & 15, payload, err
}

func TestMgppHandleBinaryMalformedCommandsDoNotPanic(t *testing.T) {
	if err := MgppHandleBinary(NewMgpp(nil, nil), nil, nil); err == nil {
		t.Fatal("empty binary frame accepted")
	}
	for _, cmd := range []byte{MGPPCmdHello, MGPPCmdSubscribe, MGPPCmdUnsubscribe, MGPPCmdSet, MGPPCmdEvent, MGPPCmdReqMove, MGPPCmdWantMoreChilds, MGPPCmdSelect, MGPPCmdImageLoad, MGPPCmdImageCancel} {
		for payloadLen := range 17 {
			mgpp := NewMgpp(nil, nil)
			mgpp.HelloedOK = true
			data := make([]byte, payloadLen+1)
			data[0] = cmd
			propRefOffset := -1
			switch cmd {
			case MGPPCmdSubscribe:
				propRefOffset = 4
			case MGPPCmdSet, MGPPCmdEvent, MGPPCmdReqMove, MGPPCmdSelect:
				propRefOffset = 0
			}
			if propRefOffset >= 0 && payloadLen >= propRefOffset+4 {
				for i := range 4 {
					data[1+propRefOffset+i] = 0xff
				}
			}
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("command %d, payload length %d panicked: %v", cmd, payloadLen, r)
					}
				}()
				_ = MgppHandleBinary(mgpp, nil, data)
			}()
		}
	}
}

func newTestMgppConnection(t *testing.T) (*Mgpp, net.Conn) {
	t.Helper()
	hc, clientConn := httpnet.NewTestHTTPConnection(nil)
	if err := clientConn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = clientConn.Close()
		hc.ConnClose()
	})
	mgpp := NewMgpp(nil, nil)
	mgpp.Conn = hc
	return mgpp, clientConn
}

func TestMgppHandleBinaryOpenURLRejectsTruncatedReferences(t *testing.T) {
	pm := propcore.NewPropManager()
	mgpp := NewMgpp(pm, nil)
	for _, flags := range []byte{0x04, 0x08} {
		data := appendTestPropRef(nil, 0)
		data = append(data, byte(event.EVENT_OPENURL), flags, 1, 2, 3)
		if err := mgppHandleBinaryEvent(mgpp, data); err == nil {
			t.Errorf("open URL flags %#x accepted a truncated property reference", flags)
		}
	}
}

func TestMgppBinarySetResolvesCNameVector(t *testing.T) {
	pm := propcore.NewPropManager()
	navigators := pm.CreateEx(pm.GetGlobal(), "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	username := pm.CreateEx(current, "username", nil, false, false)
	mgpp := NewMgpp(pm, nil)

	data := appendTestPropRef(nil, 0, "navigators", "current", "username")
	data = append(data, MGPPSetString, 0)
	data = append(data, "remote-user"...)
	if err := mgppHandleBinarySet(mgpp, data); err != nil {
		t.Fatalf("C-layout SET failed: %v", err)
	}
	if got := username.GetString(); got != "remote-user" {
		t.Fatalf("SET username = %q, want remote-user", got)
	}
}

func TestMgppBinarySetToggleInt(t *testing.T) {
	pm := propcore.NewPropManager()
	toggle := pm.CreateEx(pm.GetGlobal(), "toggle", nil, false, false)
	mgpp := NewMgpp(pm, nil)

	data := appendTestPropRef(nil, 0, "toggle")
	data = append(data, MGPPToggleInt)
	if err := mgppHandleBinarySet(mgpp, data); err != nil {
		t.Fatalf("C-layout TOGGLE_INT failed: %v", err)
	}
	if got := toggle.GetInt(); got != 1 {
		t.Fatalf("TOGGLE_INT changed value to %d, want 1", got)
	}
}

func TestMgppBinarySelectSelectsResolvedProperty(t *testing.T) {
	pm := propcore.NewPropManager()
	navigators := pm.CreateEx(pm.GetGlobal(), "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	pages := pm.CreateEx(current, "pages", nil, false, false)
	home := pm.CreateEx(pages, "home", nil, false, false)
	mgpp := NewMgpp(pm, nil)

	data := appendTestPropRef(nil, 0, "navigators", "current", "pages", "home")
	if err := mgppHandleBinarySelect(mgpp, data); err != nil {
		t.Fatalf("C-layout SELECT failed: %v", err)
	}
	if got := pages.GetSelectedChild(); got != home {
		t.Fatalf("selected child = %p, want home %p", got, home)
	}
}

func TestMgppBinaryEventDispatchesCActionVectorToNamedSink(t *testing.T) {
	pm := propcore.NewPropManager()
	navigators := pm.CreateEx(pm.GetGlobal(), "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	eventSink := pm.CreateEx(current, "eventSink", nil, false, false)
	mgpp := NewMgpp(pm, nil)

	var gotType event.EventType
	var gotActions []event.ActionType
	sub := eventSink.Subscribe(func(_ any, propEvent propcore.EventType, args ...any) {
		if propEvent != propcore.EventExtEvent || len(args) == 0 {
			return
		}
		got, ok := args[0].(*event.Event)
		if !ok {
			t.Errorf("event sink received %T, want *event.Event", args[0])
			return
		}
		gotType = got.Type
		gotActions = append([]event.ActionType(nil), got.Actions...)
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(sub) })

	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_ACTION_VECTOR), 4)
	data = append(data, "Back"...)
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("C-layout EVENT failed: %v", err)
	}
	if gotType != event.EVENT_ACTION_VECTOR {
		t.Fatalf("event type = %d, want action vector", gotType)
	}
	if len(gotActions) != 1 || gotActions[0] != event.ACTION_NAV_BACK {
		t.Fatalf("action vector = %v, want [Back]", gotActions)
	}
}

func TestMgppBinaryOpenURLResolvesCNameVector(t *testing.T) {
	pm := propcore.NewPropManager()
	navigators := pm.CreateEx(pm.GetGlobal(), "navigators", nil, false, false)
	current := pm.CreateEx(navigators, "current", nil, false, false)
	item := pm.CreateEx(current, "item", nil, false, false)
	eventSink := pm.CreateEx(current, "eventSink", nil, false, false)
	mgpp := NewMgpp(pm, nil)

	var gotURL string
	var gotItem any
	sub := eventSink.Subscribe(func(_ any, propEvent propcore.EventType, args ...any) {
		if propEvent != propcore.EventExtEvent || len(args) == 0 {
			return
		}
		e, ok := args[0].(*event.Event)
		if ok && e.Type == event.EVENT_OPENURL && e.OpenURL != nil {
			gotURL = e.OpenURL.URL
			gotItem = e.OpenURL.ItemModel
		}
	}, nil, propcore.SubFlagInternal|propcore.SubNoInitialUpdate)
	t.Cleanup(func() { pm.Unsubscribe(sub) })

	data := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	data = append(data, byte(event.EVENT_OPENURL), 0x05)
	data = appendTestCString(data, "discovered:")
	data = appendTestPropRef(data, 0, "navigators", "current", "item")
	if err := mgppHandleBinaryEvent(mgpp, data); err != nil {
		t.Fatalf("C-layout open URL EVENT failed: %v", err)
	}
	if gotURL != "discovered:" || gotItem != item {
		t.Fatalf("open URL = (%q, %p), want (discovered:, %p)", gotURL, gotItem, item)
	}
}
func TestMgppBinaryControlFramesRejectMalformedNameVectors(t *testing.T) {
	mgpp := NewMgpp(propcore.NewPropManager(), nil)
	for _, tc := range []struct {
		name string
		call func([]byte) error
	}{
		{name: "set", call: func(data []byte) error { return mgppHandleBinarySet(mgpp, data) }},
		{name: "event", call: func(data []byte) error { return mgppHandleBinaryEvent(mgpp, data) }},
		{name: "select", call: func(data []byte) error { return mgppHandleBinarySelect(mgpp, data) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, data := range [][]byte{
				{0, 0, 0, 0},            // no name-vector terminator
				{0, 0, 0, 0, 3, 'a'},    // truncated component
				{0, 0, 0, 0, 1, 'a', 1}, // missing final terminator
			} {
				if err := tc.call(data); err == nil {
					t.Errorf("malformed frame %x was accepted", data)
				}
			}
		})
	}
}

func FuzzMgppBinaryControlNameVectorFrames(f *testing.F) {
	set := appendTestPropRef(nil, 0, "navigators", "current", "username")
	set = append(set, MGPPSetString, 0)
	set = append(set, "remote-user"...)
	action := appendTestPropRef(nil, 0, "navigators", "current", "eventSink")
	action = append(action, byte(event.EVENT_ACTION_VECTOR), 4)
	action = append(action, "Back"...)
	selectFrame := appendTestPropRef(nil, 0, "navigators", "current", "pages", "home")
	capturedOpenURL, _ := hex.DecodeString("05000000000a6e6176696761746f72730763757272656e74096576656e7453696e6b000e050b646973636f76657265643a0200000000")
	for _, seed := range [][]byte{set, action, selectFrame, capturedOpenURL} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		mgpp := NewMgpp(propcore.NewPropManager(), nil)
		_ = mgppHandleBinarySet(mgpp, data)
		_ = mgppHandleBinaryEvent(mgpp, data)
		_ = mgppHandleBinarySelect(mgpp, data)
	})
}

func appendTestPropRef(dst []byte, propRef uint32, components ...string) []byte {
	var ref [4]byte
	binary.LittleEndian.PutUint32(ref[:], propRef)
	dst = append(dst, ref[:]...)
	for _, component := range components {
		dst = append(dst, byte(len(component)))
		dst = append(dst, component...)
	}
	return append(dst, 0)
}

func appendTestCString(dst []byte, value string) []byte {
	if len(value) < 0xff {
		dst = append(dst, byte(len(value)))
	} else {
		dst = append(dst, 0xff)
		var length [4]byte
		binary.LittleEndian.PutUint32(length[:], uint32(len(value)))
		dst = append(dst, length[:]...)
	}
	return append(dst, value...)
}

func TestMgppDecodeStringSupportsCShortAndExtendedLengths(t *testing.T) {
	for _, value := range []string{"discovered:", strings.Repeat("x", 0xff)} {
		encoded := appendTestCString(nil, value)
		got, rest, err := mgppDecodeString(encoded)
		if err != nil || got != value || len(rest) != 0 {
			t.Fatalf("decode C string length %d = (%q, %x, %v)", len(value), got, rest, err)
		}
	}
}

func TestMgppDecodeRejectsOverflowingStringLengths(t *testing.T) {
	// C strings use 0xff followed by a 32-bit length; action vectors use a
	// one-byte length. Both encodings must reject payloads larger than the frame.
	extended := []byte{0xff, 0xff, 0xff, 0xff, 0xff}
	if got, rest, err := mgppDecodeString(extended); err == nil || got != "" || len(rest) != len(extended) {
		t.Fatalf("malformed extended string decoded as %q, remaining %d bytes, error %v", got, len(rest), err)
	}

	em := event.NewEventManager(propcore.NewPropManager())
	if got := mgppDecodeStringVector(extended, em); got != nil {
		t.Fatalf("malformed 255-byte action vector decoded %d actions", len(got))
	}
	if got, err := decodeStringVector(extended); err != nil || len(got) != 0 {
		t.Fatalf("malformed SUBSCRIBE string vector decoded %d names, error %v", len(got), err)
	}
	truncated := []byte{5, 'R'}
	if got, rest, err := mgppDecodeString(truncated); err == nil || got != "" || len(rest) != len(truncated) {
		t.Fatalf("truncated string decoded as %q, remaining %d bytes, error %v", got, len(rest), err)
	}
	if got := mgppDecodeStringVector(truncated, em); got != nil {
		t.Fatalf("truncated C-layout action vector decoded %d actions", len(got))
	}
}

func TestMgppDecodeStringVectorBoundsLargeFrameWork(t *testing.T) {
	const stride = len("Right") + 1
	data := make([]byte, 10<<20)
	for i := 0; i+stride <= len(data); i += stride {
		data[i] = byte(stride - 1)
		copy(data[i+1:i+stride], "Right")
	}
	em := event.NewEventManager(propcore.NewPropManager())
	var actions []event.ActionType
	allocations := testing.AllocsPerRun(1, func() {
		actions = mgppDecodeStringVector(data, em)
	})
	if len(actions) != mgppMaxSetPathComponents {
		t.Fatalf("10 MiB action vector decoded %d actions, want limit %d", len(actions), mgppMaxSetPathComponents)
	}
	if max := float64(mgppMaxSetPathComponents*4 + 20); allocations > max {
		t.Fatalf("10 MiB action vector used %.0f allocations, want at most %.0f", allocations, max)
	}
}

func TestMgppDecodeStringVectorLimitsActionCount(t *testing.T) {
	em := event.NewEventManager(propcore.NewPropManager())
	encode := func(count int) []byte {
		const stride = len("Right") + 1
		data := make([]byte, count*stride+1)
		for i := range count {
			data[i*stride] = byte(stride - 1)
			copy(data[i*stride+1:(i+1)*stride], "Right")
		}
		return data
	}

	if actions := mgppDecodeStringVector(encode(2), em); len(actions) != 2 {
		t.Fatalf("normal C-layout action vector decoded %d actions, want 2", len(actions))
	}
	if actions := mgppDecodeStringVector(encode(mgppMaxSetPathComponents+1), em); len(actions) != mgppMaxSetPathComponents {
		t.Fatalf("oversized C-layout action vector decoded %d actions, want limit %d", len(actions), mgppMaxSetPathComponents)
	}
}

func TestMgppSubscribeNameVectorComponentLimit(t *testing.T) {
	encode := func(count int) []byte {
		data := make([]byte, count*2+1)
		for i := range count {
			data[i*2] = 1
			data[i*2+1] = 'x'
		}
		return data
	}

	names, err := decodeStringVector(encode(mgppMaxSetPathComponents))
	if err != nil || len(names) != mgppMaxSetPathComponents {
		t.Fatalf("1024-component vector decoded %d names, err=%v", len(names), err)
	}
	if names, err = decodeStringVector(encode(mgppMaxSetPathComponents + 1)); err == nil || len(names) != 0 {
		t.Fatalf("1025-component vector returned %d names, err=%v; want refusal", len(names), err)
	}
}

func TestMgppSubscribeNameVectorBoundsLargeFrameAllocations(t *testing.T) {
	data := make([]byte, 10<<20)
	for offset := 0; offset+1 < len(data); offset += 2 {
		data[offset] = 1
		data[offset+1] = 'x'
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	names, err := decodeStringVector(data)
	runtime.ReadMemStats(&after)
	if err == nil || len(names) != 0 {
		t.Fatalf("10 MiB SUBSCRIBE vector returned %d names, err=%v; want refusal", len(names), err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Fatalf("10 MiB SUBSCRIBE vector allocated %d bytes, want at most 1 MiB", allocated)
	}
}

func TestMgppBinarySubscribeRejectsOverlongNameVector(t *testing.T) {
	data := make([]byte, 10+2*(mgppMaxSetPathComponents+1)+1)
	binary.LittleEndian.PutUint32(data[0:4], 1)
	for i := range mgppMaxSetPathComponents + 1 {
		data[10+i*2] = 1
		data[11+i*2] = 'x'
	}
	mgpp := NewMgpp(propcore.NewPropManager(), nil)
	err := mgppHandleBinarySub(mgpp, data)
	if err == nil || !strings.Contains(err.Error(), "1024") {
		t.Fatalf("1025-component SUBSCRIBE error did not report the component limit (err nil=%t)", err == nil)
	}
	if len(mgpp.Subscriptions) != 0 {
		t.Fatalf("rejected SUBSCRIBE created %d subscriptions", len(mgpp.Subscriptions))
	}
}

func TestMgppBinaryEventRejectsTruncatedOpenURLStrings(t *testing.T) {
	mgpp := NewMgpp(propcore.NewPropManager(), nil)
	data := appendTestPropRef(nil, 0)
	data = append(data, byte(event.EVENT_OPENURL), 0x01, 9, 'x')
	if err := mgppHandleBinaryEvent(mgpp, data); err == nil {
		t.Fatal("truncated C-layout open URL string was accepted")
	}
}

func readFrameAsync(conn io.Reader) <-chan []byte {
	frameCh := make(chan []byte, 1)
	go func() {
		frame := make([]byte, 2+19)
		_, err := io.ReadFull(conn, frame)
		if err != nil {
			frameCh <- nil
			return
		}
		frameCh <- frame
	}()
	return frameCh
}
