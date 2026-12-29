package glw

import (
	"bufio"
	"encoding/hex"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/czz/movian-go/internal/asyncio"
	eventpkg "github.com/czz/movian-go/internal/event"
	miscpkg "github.com/czz/movian-go/internal/misc"
	propproxy "github.com/czz/movian-go/internal/prop/proxy"
	"github.com/czz/movian-go/internal/trace"
)

func TestPlayTrackFromSourceSendsCCompatibleProxyFrame(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpListener := listener.(*net.TCPListener)
	if err := tcpListener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	pm, em, gr := setupHTTPEventRoot(t)
	propproxy.SetPropManager(pm)
	propproxy.SetEventManager(em)
	t.Cleanup(func() {
		propproxy.SetPropManager(nil)
		propproxy.SetEventManager(nil)
	})

	aio := asyncio.NewAsyncIO()
	aio.SetTraceSystem(trace.NewTraceSystem(pm))
	aio.StartEarly()
	aio.Start()
	addr := tcpListener.Addr().(*net.TCPAddr)
	status := pm.CreateEx(pm.GetGlobal(), "proxyStatus", nil, false, false)
	ppc := propproxy.NewProxyConnection(aio, "stpp://127.0.0.1:"+strconv.Itoa(addr.Port), status)
	remoteRoot := ppc.GetRoot()
	t.Cleanup(func() {
		ppc.Close()
		pm.RefDec(remoteRoot)
	})

	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverConn.Close() })
	if err := serverConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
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
	hello[0], hello[1] = propproxy.MGPPCmdHello, propproxy.MGPPVersion
	response := append([]byte("HTTP/1.1 101 Switching Protocols\r\n\r\n"), 0x82, byte(len(hello)))
	response = append(response, hello...)
	if _, err := serverConn.Write(response); err != nil {
		t.Fatalf("write websocket upgrade and HELLO: %v", err)
	}
	opcode, payload := readPlayTrackTestFrame(t, reader)
	if opcode != 2 || len(payload) < 2 || payload[0] != propproxy.MGPPCmdHello {
		t.Fatalf("client HELLO frame opcode=%d payload=%x", opcode, payload)
	}

	playqueue := pm.CreateEx(remoteRoot, "playqueue", nil, false, false)
	eventSink := pm.CreateEx(playqueue, "eventSink", nil, false, false)
	track := pm.CreateEx(remoteRoot, "track", nil, false, false)
	source := pm.CreateEx(remoteRoot, "source", nil, false, false)

	gr.grTokenPool = miscpkg.PoolCreate("playtrack-test", int(unsafe.Sizeof(Token{})), miscpkg.PoolZeroMem)
	t.Cleanup(func() { gr.grTokenPool.PoolDestroy() })
	scope := &glwScope{}
	playfield := addFocusedChild(gr.grUniverse, "playfield", scope)
	focusedItem := addFocusedChild(playfield, "audio item", scope)
	gr.grCurrentFocus = focusedItem

	ec := &glwViewEvalContext{gr: gr, w: focusedItem, scope: scope}
	playCall := &Token{}
	trackArg := &Token{typ: tokenPropertyRef, tProp: track}
	sourceArg := &Token{typ: tokenPropertyRef, tProp: source}
	if got := glwfPlayTrackFromSource(ec, playCall, []*Token{trackArg, sourceArg}, 2); got != 0 {
		t.Fatalf("playTrackFromSource returned %d", got)
	}
	playMapToken := ec.stack
	if playMapToken == nil || playMapToken.typ != tokenGem {
		t.Fatalf("playTrackFromSource result = %#v, want event map", playMapToken)
	}
	playMap := playMapToken.tGem
	filter := &Token{typ: tokenCstring, tCstring: "activate"}
	if got := glwfOnEvent(ec, &Token{}, []*Token{filter, playMapToken}, 2); got != 0 {
		t.Fatalf("onEvent(playTrackFromSource) returned %d", got)
	}
	t.Cleanup(func() { glwEventMapDestroy(gr, playMap) })

	deliver := glwEventMapDeliverEventCreate(eventSink, nil)
	deliver.gemFilter = miscpkg.RstrAllocStr("playTrackFromSource")
	glwEventMapAdd(playfield, deliver)
	t.Cleanup(func() { glwEventMapDestroy(gr, deliver) })

	activate := em.CreateActionMulti([]eventpkg.ActionType{eventpkg.ACTION_ACTIVATE})
	glwEventToWidget(gr.grUniverse, &activate.Event)
	activate.Release()

	opcode, got := readPlayTrackTestFrame(t, reader)
	if opcode != 2 {
		t.Fatalf("outbound opcode = %d, want binary", opcode)
	}
	want, err := hex.DecodeString("050000000009706c61797175657565096576656e7453696e6b000f010000000005747261636b000000000006736f757263650000")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("playTrackFromSource frame = %x, want C prop_proxy_send_event bytes %x", got, want)
	}
}

func readPlayTrackTestFrame(t *testing.T, reader *bufio.Reader) (int, []byte) {
	t.Helper()
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		t.Fatalf("read websocket frame header: %v", err)
	}
	if header[1]&0x80 != 0 {
		t.Fatal("proxy client frame unexpectedly masked")
	}
	length := int(header[1] & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Fatalf("read websocket frame length: %v", err)
		}
		length = int(ext[0])<<8 | int(ext[1])
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Fatalf("read websocket frame payload: %v", err)
	}
	return int(header[0] & 0x0f), payload
}
