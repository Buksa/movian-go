package glw

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/czz/movian-go/internal/asyncio"
	miscpkg "github.com/czz/movian-go/internal/misc"
	propcore "github.com/czz/movian-go/internal/prop"
	propproxy "github.com/czz/movian-go/internal/prop/proxy"
	"github.com/czz/movian-go/internal/trace"
)

func TestPropWindowKeepsOutputUntilSourceChanges(t *testing.T) {
	pm, _, gr := setupHTTPEventRoot(t)
	gr.grTokenPool = miscpkg.PoolCreate("window-eval-test", int(unsafe.Sizeof(Token{})), miscpkg.PoolZeroMem)
	defer gr.grTokenPool.PoolDestroy()
	ec := &glwViewEvalContext{gr: gr, w: gr.grUniverse}
	call := &Token{}
	source := pm.CreateRoot("first")
	replacement := pm.CreateRoot("second")
	first := &Token{typ: tokenPropertyRef, tProp: source}
	start := &Token{typ: tokenInt}
	length := &Token{typ: tokenInt, tInt: 3}
	eval := func(arg *Token) *propcore.Prop {
		t.Helper()
		if glwfPropWindow(ec, call, []*Token{arg, start, length}, 3) != 0 {
			t.Fatal("propWindow failed")
		}
		return evalPop(ec).tProp
	}
	out := eval(first)
	for range 4 {
		pm.SetParentEx(pm.CreateRoot("row"), source, nil, "")
	}
	if got := len(out.GetChildren()); got != 3 {
		t.Fatalf("first output has %d rows, want 3", got)
	}
	if got := eval(first); got != out {
		t.Fatal("re-evaluation replaced the output for the same source")
	}
	newOut := eval(&Token{typ: tokenPropertyRef, tProp: replacement})
	if newOut == out || !out.IsDestroyed() {
		t.Fatal("changing source did not destroy and replace the old output")
	}
	start.tInt = 1
	movedOut := eval(&Token{typ: tokenPropertyRef, tProp: replacement})
	if movedOut == newOut || !newOut.IsDestroyed() {
		t.Fatal("changing start did not replace the output")
	}
	length.tInt = 2
	shortOut := eval(&Token{typ: tokenPropertyRef, tProp: replacement})
	if shortOut == movedOut || !movedOut.IsDestroyed() {
		t.Fatal("changing length did not replace the output")
	}
	glwfPropWindowDtor(gr, call)
	glwfPropWindowDtor(gr, call)
	if !shortOut.IsDestroyed() {
		t.Fatal("destructor did not destroy the new output")
	}
	glwViewFreeChain(gr, ec.alloc)
}

func TestWindowRowSubscriptionsResolveThroughRealProxy(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	pm, em, gr := setupHTTPEventRoot(t)
	propproxy.SetPropManager(pm)
	gr.grCourier = propcore.NewCourier("window-row-proxy-test")
	t.Cleanup(gr.grCourier.Destroy)
	propproxy.SetEventManager(em)
	t.Cleanup(func() {
		propproxy.SetPropManager(nil)
		propproxy.SetEventManager(nil)
	})

	aio := asyncio.NewAsyncIO()
	aio.SetTraceSystem(trace.NewTraceSystem(pm))
	aio.StartEarly()
	aio.Start()
	status := pm.CreateEx(pm.GetGlobal(), "proxyStatus", nil, false, false)
	ppc := propproxy.NewProxyConnection(aio, "stpp://127.0.0.1:"+strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), status)
	remoteRoot := ppc.GetRoot()
	t.Cleanup(func() {
		ppc.Close()
		pm.RefDec(remoteRoot)
	})

	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(server)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read proxy upgrade request: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	hello := []byte{propproxy.MGPPCmdHello, propproxy.MGPPVersion}
	hello = append(hello, make([]byte, 16)...)
	response := append([]byte("HTTP/1.1 101 Switching Protocols\r\n\r\n"), 0x82, byte(len(hello)))
	response = append(response, hello...)
	if _, err := server.Write(response); err != nil {
		t.Fatalf("write websocket upgrade and HELLO: %v", err)
	}
	if opcode, payload := readPlayTrackTestFrame(t, reader); opcode != 2 || len(payload) < 2 || payload[0] != propproxy.MGPPCmdHello {
		t.Fatalf("client HELLO opcode=%d payload=%x", opcode, payload)
	}

	scope := &glwScope{gsNumRoots: 1}
	scope.gsRoots[0] = propRootT{P: remoteRoot, Name: "remote"}
	ec := &glwViewEvalContext{scope: scope}
	w := &Glw{glwRoot: gr}
	nodes := pm.GetByName([]string{"remote", "nodes"}, 0, scope.gsRoots[:1], nil)
	if nodes == nil {
		t.Fatal("remote nodes path did not resolve")
	}
	dst := pm.CreateRoot("window")
	pw := pm.PropWindowCreate(dst, nodes, 0, 3, 0)
	t.Cleanup(pw.Destroy)
	pm.RefDec(nodes)
	frameOpcode, frame := readPlayTrackTestFrame(t, reader)
	if frameOpcode != 2 || len(frame) < 5 || frame[0] != propproxy.MGPPCmdSubscribe {
		t.Fatalf("window subscribe frame opcode=%d payload=%x", frameOpcode, frame)
	}
	subID := binary.LittleEndian.Uint32(frame[1:5])
	add := make([]byte, 10)
	add[0] = propproxy.MGPPCmdNotify
	add[1] = propproxy.MGPPAddChilds
	binary.LittleEndian.PutUint32(add[2:6], subID)
	binary.LittleEndian.PutUint32(add[6:10], 17)
	if err := writeProxyTestFrame(server, add); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(dst.GetChildren()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	children := dst.GetChildren()
	if len(children) != 1 {
		t.Fatalf("window children = %d, want one remote row", len(children))
	}
	scope.gsRoots[0] = propRootT{P: children[0], Name: "self"}
	innerNodes := pm.GetByName([]string{"self", "nodes"}, 1, scope.gsRoots[:1], nil)
	if innerNodes == nil {
		t.Fatal("nested nodes path on projected row did not resolve")
	}
	innerDst := pm.CreateRoot("inner-window")
	innerWindow := pm.PropWindowCreate(innerDst, innerNodes, 0, 3, 0)
	t.Cleanup(innerWindow.Destroy)
	pm.RefDec(innerNodes)
	frameOpcode, frame = readPlayTrackTestFrame(t, reader)
	if frameOpcode != 2 || len(frame) < 5 || frame[0] != propproxy.MGPPCmdSubscribe {
		t.Fatalf("nested window subscribe frame opcode=%d payload=%x", frameOpcode, frame)
	}
	innerSubID := binary.LittleEndian.Uint32(frame[1:5])
	addInner := make([]byte, 22)
	addInner[0] = propproxy.MGPPCmdNotify
	addInner[1] = propproxy.MGPPAddChilds
	binary.LittleEndian.PutUint32(addInner[2:6], innerSubID)
	for i, id := range []uint32{21, 22, 23, 24} {
		binary.LittleEndian.PutUint32(addInner[6+4*i:], id)
	}
	if err := writeProxyTestFrame(server, addInner); err != nil {
		t.Fatal(err)
	}
	innerDeadline := time.Now().Add(5 * time.Second)
	for len(innerDst.GetChildren()) < 3 && time.Now().Before(innerDeadline) {
		time.Sleep(time.Millisecond)
	}
	innerChildren := innerDst.GetChildren()
	if len(innerChildren) != 3 {
		t.Fatalf("nested window children = %d, want first three", len(innerChildren))
	}
	scope.gsRoots[0] = propRootT{P: innerChildren[0], Name: "self"}

	values := make(chan string, 2)
	var rowSubs []*propcore.Subscription
	for _, path := range [][]string{{"self", "type"}, {"self", "metadata", "title"}} {
		sub := subscribeByNameVector(0, func(_ any, event propcore.EventType, args ...any) {
			if event == propcore.EventSetRString && len(args) > 0 {
				if value, ok := args[0].(string); ok {
					values <- value
				}
			}
		}, nil, path, ec, w)
		if sub == nil {
			t.Fatalf("GLW failed to subscribe %v on a window row", path)
		}
		rowSubs = append(rowSubs, sub)
		t.Cleanup(sub.Unsubscribe)
		frameOpcode, frame = readPlayTrackTestFrame(t, reader)
		if frameOpcode != 2 || len(frame) < 5 || frame[0] != propproxy.MGPPCmdSubscribe {
			t.Fatalf("row subscribe %v frame opcode=%d payload=%x", path, frameOpcode, frame)
		}
		value := path[len(path)-1]
		notify := make([]byte, 7+len(value))
		notify[0] = propproxy.MGPPCmdNotify
		notify[1] = propproxy.MGPPSetString
		binary.LittleEndian.PutUint32(notify[2:6], binary.LittleEndian.Uint32(frame[1:5]))
		notify[6] = 0
		copy(notify[7:], value)
		if err := writeProxyTestFrame(server, notify); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		deadline := time.Now().Add(5 * time.Second)
		for {
			select {
			case value := <-values:
				if value == "" {
					t.Fatal("remote row subscription delivered an empty value")
				}
				goto received
			default:
			}
			gr.grCourier.Poll()
			if time.Now().After(deadline) {
				t.Fatal("GLW window row subscription did not receive remote value")
			}
			time.Sleep(time.Millisecond)
		}
	received:
	}

	del := make([]byte, 10)
	del[0] = propproxy.MGPPCmdNotify
	del[1] = propproxy.MGPPDelChild
	binary.LittleEndian.PutUint32(del[2:6], innerSubID)
	binary.LittleEndian.PutUint32(del[6:10], 21)
	if err := writeProxyTestFrame(server, del); err != nil {
		t.Fatal(err)
	}
	deleteDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deleteDeadline) {
		current := innerDst.GetChildren()
		if len(current) == 2 && current[0] == innerChildren[1] {
			break
		}
		time.Sleep(time.Millisecond)
	}
	current := innerDst.GetChildren()
	if len(current) != 2 || current[0] != innerChildren[1] || current[1] != innerChildren[2] {
		t.Fatalf("remote delete did not leave the remaining window rows: %v", current)
	}
	for _, sub := range rowSubs {
		sub.Unsubscribe()
	}
	for range 2 {
		opcode, payload := readPlayTrackTestFrame(t, reader)
		if opcode != 2 || len(payload) < 1 || payload[0] != propproxy.MGPPCmdUnsubscribe {
			t.Fatalf("destroyed row sent opcode=%d payload=%x, want unsubscribe only", opcode, payload)
		}
	}
	innerWindow.Destroy()
	opcode, payload := readPlayTrackTestFrame(t, reader)
	if opcode != 2 || len(payload) < 1 || payload[0] != propproxy.MGPPCmdUnsubscribe {
		t.Fatalf("closing nested window sent opcode=%d payload=%x, want source unsubscribe only", opcode, payload)
	}
	pw.Destroy()
	opcode, payload = readPlayTrackTestFrame(t, reader)
	if opcode != 2 || len(payload) < 1 || payload[0] != propproxy.MGPPCmdUnsubscribe {
		t.Fatalf("closing outer window sent opcode=%d payload=%x, want source unsubscribe only", opcode, payload)
	}
}

func writeProxyTestFrame(conn net.Conn, payload []byte) error {
	if len(payload) >= 126 {
		return errors.New("test frame payload exceeds short-frame limit")
	}
	frame := make([]byte, 2+len(payload))
	frame[0] = 0x82
	frame[1] = byte(len(payload))
	copy(frame[2:], payload)
	n, err := conn.Write(frame)
	if err != nil {
		return err
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	return nil
}
