package ecmascript

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/asyncio"
	"github.com/czz/movian-go/internal/gaftape"
	netcore "github.com/czz/movian-go/internal/networking/core"
	wspkg "github.com/czz/movian-go/internal/networking/websocket"
	propcore "github.com/czz/movian-go/internal/prop"
	"github.com/czz/movian-go/internal/task"
	"github.com/czz/movian-go/internal/trace"
)

func TestWebSocketClientInputHTTPHeaderIsBounded(t *testing.T) {
	ewc := &esWebsocketClient{}
	q := bytes.NewBuffer(bytes.Repeat([]byte{'x'}, 64*1024+1))
	if got := esWebsocketClientInputHttp(ewc, q); got != -1 {
		t.Fatalf("incomplete header result = %d, want fatal error -1", got)
	}

	ewc = &esWebsocketClient{}
	q = bytes.NewBufferString("HTTP/1.1 101 Switching Protocols\r\n")
	line := append([]byte("X: "), bytes.Repeat([]byte{'x'}, 8192)...)
	line = append(line, []byte("\r\n")...)
	for range 8 {
		q.Write(line)
	}
	if got := esWebsocketClientInputHttp(ewc, q); got != -1 {
		t.Fatalf("many-header result = %d, want fatal error -1", got)
	}
}

func TestWebSocketClientInputRejectsEmptyHTTPStatus(t *testing.T) {
	q := bytes.NewBufferString("HTTP/1.1 \r\n")
	if got := esWebsocketClientInputHttp(&esWebsocketClient{}, q); got != -1 {
		t.Fatalf("HTTP parser result = %d, want fatal error -1", got)
	}
}

func TestWebSocketClientCreateValidatesCRLFAndDefaultPath(t *testing.T) {
	oldAsyncIO := esEnv.asyncIO
	esEnv.asyncIO = &asyncio.AsyncIO{}
	t.Cleanup(func() { esEnv.asyncIO = oldAsyncIO })

	_, ctx, _ := newWebsocketInputContext(t)
	for _, test := range []struct {
		url, protocol string
		wantError     bool
		wantPath      string
	}{
		{"ws://host/path", "movian-v1", false, "/path"},
		{"ws://host", "movian-v1", false, "/"},
		{"ws://host/path\rInjected: yes", "", true, ""},
		{"ws://host/path\nInjected: yes", "", true, ""},
		{"ws://host/path", "safe\rInjected: yes", true, ""},
		{"ws://host/path", "safe\nInjected: yes", true, ""},
	} {
		ctx.PushCFunction(esWebsocketClientCreate, 3)
		ctx.PushString(test.url)
		ctx.PushString(test.protocol)
		ctx.PushObject()
		got := ctx.PCall(3)
		if test.wantError {
			if got != gaftape.GAF_EXEC_ERROR {
				t.Errorf("clientCreate(%q, %q) = %d, want TypeError",
					test.url, test.protocol, got)
			} else if message := ctx.ToString(-1); !strings.Contains(message, "Invalid WebSocket URL or subprotocol") {
				t.Errorf("clientCreate(%q, %q) error = %q, want URL/subprotocol TypeError",
					test.url, test.protocol, message)
			}
		} else if got != gaftape.GAF_EXEC_SUCCESS {
			t.Errorf("clientCreate(%q, %q) = %d, want success",
				test.url, test.protocol, got)
		} else {
			resource := EsResourceGet(ctx, -1, esResourceWebsocketClient).(*ESResource)
			ewc := resource.Data.(*esWebsocketClient)
			if ewc.path != test.wantPath {
				t.Errorf("clientCreate(%q) path = %q, want %q",
					test.url, ewc.path, test.wantPath)
			}
		}
		ctx.Pop()
	}
}

func TestWebSocketClientDestroyReleasesHeldRefs(t *testing.T) {
	ewc := &esWebsocketClient{connectionRef: true}
	ewc.super.erRefcount.Store(3) // root, connection, and queued destroy task
	esWebsocketClientDestroyTask(ewc)
	if got := ewc.super.erRefcount.Load(); got != 1 {
		t.Fatalf("remaining refcount = %d, want only the root ref", got)
	}
}

func TestWebSocketClientDestroyStartsGracefulClose(t *testing.T) {
	ewc := &esWebsocketClient{
		connection:    &asyncio.AsyncIOFD{},
		connectionRef: true,
		state:         ewcConnected,
	}
	ewc.timer.Setup(&asyncio.AsyncIO{}, esWebsocketTimeout, ewc)
	ewc.super.erRefcount.Store(2) // root and queued destroy task

	esWebsocketClientDestroyTask(ewc)

	if ewc.state != ewcClosing || !ewc.timer.IsArmed() {
		t.Fatalf("after destroy state=%d timer=%t, want closing with timer",
			ewc.state, ewc.timer.IsArmed())
	}
	if !ewc.connectionRef {
		t.Fatal("destroy released the live connection before close timeout")
	}
}

func TestWebSocketClientNetDestroyReleasesDNSRef(t *testing.T) {
	ewc := &esWebsocketClient{
		dnsRef:    true,
		dnsLookup: &asyncio.DNSReq{},
	}
	ewc.super.erRefcount.Store(2) // root and DNS request ref
	esWebsocketClientNetDestroy(ewc)
	if got := ewc.super.erRefcount.Load(); got != 1 {
		t.Fatalf("remaining refcount = %d, want only the root ref", got)
	}
	if ewc.dnsRef || ewc.dnsLookup != nil {
		t.Fatal("DNS request ownership was not cleared")
	}
}

func TestWebSocketClientInputDrainsRemoteClose(t *testing.T) {
	aio := &asyncio.AsyncIO{}
	ewc := &esWebsocketClient{state: ewcConnected, closeReceived: false}
	ewc.timer.Setup(aio, esWebsocketTimeout, ewc)
	ewc.super.erRefcount.Store(2) // root and live connection
	ewc.connectionRef = true

	esWebsocketClientInput(ewc, []byte{0x88, 0x05, 0x03, 0xf0, 'b', 'a', 'd'})
	if ewc.state != ewcClosing || !ewc.timer.IsArmed() {
		t.Fatalf("after remote close state=%d timer=%t, want closing with timer",
			ewc.state, ewc.timer.IsArmed())
	}

	ewc.closeReceived = false // avoid scheduling an ECMAScript callback in this unit test
	esWebsocketTimeout(ewc)
	if ewc.state != ewcClosed || ewc.connectionRef {
		t.Fatalf("after timeout state=%d connectionRef=%t, want closed and released",
			ewc.state, ewc.connectionRef)
	}
}

func TestWebSocketClientInputRecordsRemoteClose(t *testing.T) {
	ewc := &esWebsocketClient{}
	data := []byte{0x03, 0xf0, 'b', 'a', 'd'}
	esWebsocketClientInputWs(ewc, 8, data, len(data))
	if !ewc.closeReceived || ewc.closeStatus != 1008 || ewc.closeMessage != "bad" {
		t.Fatalf("close = %t/%d/%q, want true/1008/bad",
			ewc.closeReceived, ewc.closeStatus, ewc.closeMessage)
	}
}

type websocketInputEvent struct {
	text   string
	binary []byte
}

func newWebsocketInputContext(t *testing.T) (*ESContext, *gaftape.Context, *task.TaskSystem) {
	t.Helper()
	oldTasks := esEnv.tasks
	tasks := task.NewTaskSystem()
	esEnv.tasks = tasks
	t.Cleanup(func() { esEnv.tasks = oldTasks })

	heap := gaftape.CreateHeap(nil, nil, nil, nil, nil)
	ctx := gaftape.NewMainContext(heap)
	ec := &ESContext{ecGaf: ctx, ecHeap: heap, ecThread: ctx}
	ec.ecRefcount.Store(1)
	ctx.Ec = ec
	EsResourceLink(&ESResource{}, ec, 1)

	ctx.PushGlobalStash()
	ctx.PushObject()
	ctx.PutPropString(-2, "roots")
	ctx.Pop()
	return ec, ctx, tasks
}

func addWebsocketInputHandler(ctx *gaftape.Context, resource any,
	events chan<- websocketInputEvent) {
	obj := ctx.PushObject()
	ctx.PushCFunction(func(ctx *gaftape.Context) int {
		if ctx.IsString(0) {
			events <- websocketInputEvent{text: ctx.ToString(0)}
		} else {
			events <- websocketInputEvent{binary: bytes.Clone(ctx.GetBuffer(0))}
		}
		return 0
	}, 1)
	ctx.PutPropString(obj, "onInput")
	ctx.PushCFunction(func(*gaftape.Context) int { return 0 }, 2)
	ctx.PutPropString(obj, "onClose")
	EsRootRegister(ctx, obj, resource)
	ctx.Pop()
}

func receiveWebsocketInput(t *testing.T, events <-chan websocketInputEvent) websocketInputEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WebSocket onInput callback")
		return websocketInputEvent{}
	}
}

func waitForWebsocketTasks(t *testing.T, tasks *task.TaskSystem, group *task.TaskGroup) {
	t.Helper()
	done := make(chan struct{})
	tasks.RunInGroup(func(any) { close(done) }, nil, group)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WebSocket tasks")
	}
}

func TestWebSocketServerInputCopiesExactlyLength(t *testing.T) {
	ec, ctx, tasks := newWebsocketInputContext(t)
	events := make(chan websocketInputEvent, 1)
	ewsc := &esWebsocketServerConnection{taskGroup: tasks.GroupCreate()}
	ewsc.super.erCtx = ec
	ewsc.super.erRefcount.Store(1)
	addWebsocketInputHandler(ctx, ewsc, events)

	payload := make([]byte, 5)
	copy(payload, "hello")
	if got := ewsInput(nil, 1, payload, len(payload), ewsc); got != 0 {
		t.Fatalf("ewsInput result = %d, want success", got)
	}
	if got := receiveWebsocketInput(t, events); got.text != "hello" {
		t.Fatalf("server input event = %#v, want text hello", got)
	}
	waitForWebsocketTasks(t, tasks, ewsc.taskGroup)
	tasks.GroupDestroy(ewsc.taskGroup)
	EsRootUnregister(ctx, ewsc)
}

func TestWebSocketClientInputDeliversTextAndBinaryInOrder(t *testing.T) {
	ec, ctx, tasks := newWebsocketInputContext(t)
	events := make(chan websocketInputEvent, 2)
	ewc := &esWebsocketClient{
		state:     ewcConnected,
		taskGroup: tasks.GroupCreate(),
	}
	ewc.super.erClass = &ESResourceClass{}
	ewc.super.erCtx = ec
	ewc.super.erRefcount.Store(1)
	addWebsocketInputHandler(ctx, ewc, events)

	input := []byte{0x81, 0x05, 'h', 'e', 'l', 'l', 'o', 0x82, 0x03, 0x00, 0x01, 0x02}
	esWebsocketClientInput(ewc, input)
	text := receiveWebsocketInput(t, events)
	binary := receiveWebsocketInput(t, events)
	if text.text != "hello" || text.binary != nil {
		t.Fatalf("first input event = %#v, want text hello", text)
	}
	if !bytes.Equal(binary.binary, []byte{0, 1, 2}) || binary.text != "" {
		t.Fatalf("second input event = %#v, want binary 00 01 02", binary)
	}
	if ewc.state != ewcConnected || ewc.inq.Len() != 0 {
		t.Fatalf("client state=%d buffered=%d, want connected with empty input",
			ewc.state, ewc.inq.Len())
	}
	waitForWebsocketTasks(t, tasks, ewc.taskGroup)
	tasks.GroupDestroy(ewc.taskGroup)
	EsRootUnregister(ctx, ewc)
}
func newPluginWebSocketLoopback(t *testing.T, protocol string) (*esWebsocketClient, net.Conn, *bufio.Reader, *asyncio.AsyncIO, string) {
	t.Helper()

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpListener, ok := listener.(*net.TCPListener)
	if !ok {
		_ = listener.Close()
		t.Fatalf("listener type = %T, want *net.TCPListener", listener)
	}
	if err := tcpListener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		_ = listener.Close()
		t.Fatalf("set listener accept deadline: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	aio := pluginLoopbackAsyncIO()

	ewc := &esWebsocketClient{
		hostname: "127.0.0.1",
		path:     "/",
		protocol: protocol,
		state:    ewcConnecting,
	}
	ewc.timer.Setup(&asyncio.AsyncIO{}, esWebsocketTimeout, ewc)

	addr := listener.Addr().(*net.TCPAddr)
	na := &netcore.NetAddr{
		Family: 4,
		Port:   uint16(addr.Port),
		Addr:   [16]byte{127, 0, 0, 1},
	}
	connected := make(chan string, 1)
	connectStarted := make(chan struct{})
	aio.RunTask(func(any) {
		ewc.connection = aio.Connect("ecmascript/websocket-test", na,
			func(_ any, err string) {
				esWebsocketClientConnected(ewc, err)
				connected <- err
			}, ewcReadCB, ewc, 5000, nil, ewc.hostname)
		close(connectStarted)
	}, nil)
	select {
	case <-connectStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out scheduling asyncio WebSocket connect")
	}

	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		done := make(chan struct{})
		aio.RunTask(func(any) {
			ewc.timer.Disarm()
			if ewc.connection != nil {
				ewc.connection.Close()
				ewc.connection = nil
			}
			close(done)
		}, nil)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("timed out closing asyncio WebSocket connection")
		}
		_ = serverConn.Close()
	})

	select {
	case err := <-connected:
		if err != "" {
			t.Fatalf("asyncio WebSocket connect: %s", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for asyncio WebSocket connect callback")
	}

	if err := serverConn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(serverConn)
	var request strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read WebSocket handshake request: %v", err)
		}
		request.WriteString(line)
		if line == "\r\n" {
			break
		}
	}
	return ewc, serverConn, reader, aio, request.String()
}

var pluginLoopbackAsyncIO = sync.OnceValue(func() *asyncio.AsyncIO {
	aio := asyncio.NewAsyncIO()
	aio.SetTraceSystem(trace.NewTraceSystem(propcore.NewPropManager()))
	aio.StartEarly()
	aio.Start()
	return aio
})

func readPluginWebSocketFrame(t *testing.T, reader *bufio.Reader) (int, bool, []byte) {
	t.Helper()

	var head [2]byte
	if _, err := io.ReadFull(reader, head[:]); err != nil {
		t.Fatalf("read WebSocket frame header: %v", err)
	}
	length := int(head[1] & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Fatalf("read WebSocket frame length: %v", err)
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Fatalf("read WebSocket frame length: %v", err)
		}
		length64 := binary.BigEndian.Uint64(ext[:])
		if length64 > uint64(^uint(0)>>1) {
			t.Fatalf("WebSocket frame payload too large: %d", length64)
		}
		length = int(length64)
	}
	masked := head[1]&0x80 != 0
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(reader, mask[:]); err != nil {
			t.Fatalf("read WebSocket frame mask: %v", err)
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Fatalf("read WebSocket frame payload: %v", err)
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%len(mask)]
		}
	}
	return int(head[0] & 0x0f), masked, payload
}

func TestWebSocketClientLoopbackMasksHeartbeatAndPong(t *testing.T) {
	ewc, serverConn, reader, aio, _ := newPluginWebSocketLoopback(t, "")
	ewc.state = ewcConnected
	ewc.alive = true

	triggered := make(chan struct{})
	aio.RunTask(func(any) {
		esWebsocketTimeout(ewc)
		close(triggered)
	}, nil)
	select {
	case <-triggered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out triggering heartbeat handler")
	}

	opcode, masked, payload := readPluginWebSocketFrame(t, reader)
	if opcode != wspkg.WSOpcodePing || !masked || !bytes.Equal(payload, []byte{0, 0, 0, 0}) {
		t.Fatalf("heartbeat frame opcode=%d masked=%t payload=%x, want masked ping with four zero bytes",
			opcode, masked, payload)
	}

	pingPayload := []byte("echo-ping")
	if _, err := serverConn.Write(append([]byte{0x89, byte(len(pingPayload))}, pingPayload...)); err != nil {
		t.Fatalf("write incoming PING: %v", err)
	}
	opcode, masked, payload = readPluginWebSocketFrame(t, reader)
	if opcode != wspkg.WSOpcodePong || !masked || !bytes.Equal(payload, pingPayload) {
		t.Fatalf("PONG frame opcode=%d masked=%t payload=%q, want masked pong echo %q",
			opcode, masked, payload, pingPayload)
	}
}

func TestWebSocketClientLoopbackEchoesCloseMasked(t *testing.T) {
	ewc, serverConn, reader, _, _ := newPluginWebSocketLoopback(t, "")
	ewc.state = ewcConnected

	const closeStatus = uint16(1000)
	closeFrame := []byte{0x88, 0x02, byte(closeStatus >> 8), byte(closeStatus & 0xff)}
	if _, err := serverConn.Write(closeFrame); err != nil {
		t.Fatalf("write incoming close: %v", err)
	}

	opcode, masked, payload := readPluginWebSocketFrame(t, reader)
	if opcode != wspkg.WSOpcodeClose || !masked || len(payload) < 2 ||
		binary.BigEndian.Uint16(payload[:2]) != closeStatus {
		t.Fatalf("close frame opcode=%d masked=%t payload=%x, want masked close status %d",
			opcode, masked, payload, closeStatus)
	}
}

func TestWebSocketClientLoopbackCloseTimeoutClosesConnection(t *testing.T) {
	ewc, serverConn, reader, aio, _ := newPluginWebSocketLoopback(t, "")
	ec, _, tasks := newWebsocketInputContext(t)
	ewc.super.erClass = esResourceWebsocketClient
	ewc.super.erCtx = ec
	ewc.super.Data = ewc
	ewc.super.erZombie = true
	ewc.super.erRefcount.Store(2) // root and connection-attempt reference
	ewc.connectionRef = true
	ewc.taskGroup = tasks.GroupCreate()
	t.Cleanup(func() { tasks.GroupDestroy(ewc.taskGroup) })

	timerReady := make(chan struct{})
	aio.RunTask(func(any) {
		ewc.state = ewcConnected
		ewc.timer.Setup(aio, esWebsocketTimeout, ewc)
		close(timerReady)
	}, nil)
	select {
	case <-timerReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out setting up WebSocket close timer")
	}

	if _, err := serverConn.Write([]byte{0x88, 0x02, 0x03, 0xe8}); err != nil {
		t.Fatalf("write incoming close: %v", err)
	}
	opcode, masked, payload := readPluginWebSocketFrame(t, reader)
	if opcode != wspkg.WSOpcodeClose || !masked || len(payload) < 2 ||
		binary.BigEndian.Uint16(payload[:2]) != 1000 {
		t.Fatalf("close echo opcode=%d masked=%t payload=%x, want masked close status 1000",
			opcode, masked, payload)
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		t.Fatalf("client connection after close timeout = %v, want EOF", err)
	}
	waitForWebsocketTasks(t, tasks, ewc.taskGroup)
	if got := ewc.super.erRefcount.Load(); got != 1 {
		t.Fatalf("remaining resource refcount = %d, want root ref only", got)
	}
}

func TestWebSocketClientLoopbackDestroySendsMaskedClose(t *testing.T) {
	ewc, _, reader, aio, _ := newPluginWebSocketLoopback(t, "")
	ec, ctx, tasks := newWebsocketInputContext(t)
	oldAsyncIO := esEnv.asyncIO
	esEnv.asyncIO = aio
	t.Cleanup(func() { esEnv.asyncIO = oldAsyncIO })

	ewc.state = ewcConnected
	ewc.taskGroup = tasks.GroupCreate()
	ewc.super.erClass = esResourceWebsocketClient
	ewc.super.Data = ewc
	EsResourceLink(&ewc.super, ec, 0)
	root := ctx.PushObject()
	EsRootRegister(ctx, root, ewc)
	ctx.Pop()

	destroyed := make(chan struct{})
	aio.RunTask(func(any) {
		esWebsocketClientDestroy(&ewc.super)
		close(destroyed)
	}, nil)
	select {
	case <-destroyed:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out triggering public WebSocket destroy")
	}
	destroyTaskDone := make(chan struct{})
	aio.RunTask(func(any) { close(destroyTaskDone) }, nil)
	select {
	case <-destroyTaskDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WebSocket destroy task")
	}
	if ewc.hostname != "" {
		t.Fatalf("destroy task did not finalize resource: hostname=%q", ewc.hostname)
	}

	opcode, masked, payload := readPluginWebSocketFrame(t, reader)
	if opcode != wspkg.WSOpcodeClose || !masked || len(payload) < 2 ||
		binary.BigEndian.Uint16(payload[:2]) != 1000 {
		t.Fatalf("destroy close frame opcode=%d masked=%t payload=%x, want masked close status 1000",
			opcode, masked, payload)
	}
}

func TestWebSocketClientDestroyWhileResolvingReleasesDNSRef(t *testing.T) {
	aio := pluginLoopbackAsyncIO()
	ec, ctx, tasks := newWebsocketInputContext(t)
	oldAsyncIO := esEnv.asyncIO
	esEnv.asyncIO = aio
	t.Cleanup(func() { esEnv.asyncIO = oldAsyncIO })

	ewc := &esWebsocketClient{
		hostname:  "127.0.0.1",
		state:     ewcConnecting,
		dnsLookup: &asyncio.DNSReq{},
		dnsRef:    true,
		taskGroup: tasks.GroupCreate(),
	}
	ewc.super.erClass = esResourceWebsocketClient
	ewc.super.Data = ewc
	EsResourceLink(&ewc.super, ec, 0)
	EsResourceRetain(&ewc.super) // DNS request reference
	root := ctx.PushObject()
	EsRootRegister(ctx, root, ewc)
	ctx.Pop()

	destroyed := make(chan struct{})
	aio.RunTask(func(any) {
		esWebsocketClientDestroy(&ewc.super)
		close(destroyed)
	}, nil)
	select {
	case <-destroyed:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out triggering destroy during DNS resolution")
	}
	destroyTaskDone := make(chan struct{})
	aio.RunTask(func(any) { close(destroyTaskDone) }, nil)
	select {
	case <-destroyTaskDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DNS destroy task")
	}

	if ewc.dnsRef || ewc.dnsLookup != nil || ewc.super.erRefcount.Load() != 0 {
		t.Fatalf("DNS destroy leaves dnsRef=%t lookup=%v refcount=%d, want released",
			ewc.dnsRef, ewc.dnsLookup, ewc.super.erRefcount.Load())
	}
}

func TestWebSocketClientLoopbackRejectsMalformedHTTPResponse(t *testing.T) {
	for _, test := range []struct {
		name     string
		response []byte
	}{
		{
			name:     "empty status",
			response: []byte("HTTP/1.1 \r\n"),
		},
		{
			name: "header exceeds limit",
			response: append(
				[]byte("HTTP/1.1 101 Switching Protocols\r\nX: "),
				bytes.Repeat([]byte{'x'}, 64*1024)...,
			),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ewc, serverConn, reader, _, _ := newPluginWebSocketLoopback(t, "")
			ec, _, tasks := newWebsocketInputContext(t)
			ewc.super.erClass = esResourceWebsocketClient
			ewc.super.erCtx = ec
			ewc.super.Data = ewc
			ewc.super.erZombie = true
			ewc.super.erRefcount.Store(1)
			ewc.taskGroup = tasks.GroupCreate()
			t.Cleanup(func() { tasks.GroupDestroy(ewc.taskGroup) })

			if _, err := serverConn.Write(test.response); err != nil {
				t.Fatalf("write malformed HTTP response: %v", err)
			}
			if _, err := reader.ReadByte(); err != io.EOF {
				t.Fatalf("client connection after malformed response = %v, want EOF", err)
			}
		})
	}
}

func TestWebSocketClientLoopbackHandshakeSubprotocolHeader(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol string
		wantLine string
	}{
		{name: "configured", protocol: "movian-v1", wantLine: "Sec-WebSocket-Protocol: movian-v1\r\n"},
		{name: "unset"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, _, _, request := newPluginWebSocketLoopback(t, test.protocol)
			if got := strings.Contains(request, "Sec-WebSocket-Protocol: "); got != (test.wantLine != "") {
				t.Fatalf("protocol header presence = %t, want %t; request=%q",
					got, test.wantLine != "", request)
			}
			if test.wantLine != "" && !strings.Contains(request, test.wantLine) {
				t.Fatalf("handshake request missing %q: %q", test.wantLine, request)
			}
		})
	}
}
