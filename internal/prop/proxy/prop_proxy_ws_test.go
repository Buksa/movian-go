package proxy

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/asyncio"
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
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read proxy upgrade request: %v", err)
		}
		if line == "\r\n" {
			break
		}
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
