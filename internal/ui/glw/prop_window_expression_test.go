package glw

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/czz/movian-go/internal/asyncio"
	miscpkg "github.com/czz/movian-go/internal/misc"
	propcore "github.com/czz/movian-go/internal/prop"
	propproxy "github.com/czz/movian-go/internal/prop/proxy"
	"github.com/czz/movian-go/internal/trace"
)

func TestRemoteWindowExpressionReceivesLateRows(t *testing.T) {
	testRemoteWindowExpression(t, false)
}

func TestRemoteWindowExpressionReplacesSource(t *testing.T) {
	testRemoteWindowExpression(t, true)
}

func testRemoteWindowExpression(t *testing.T, replaceSource bool) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	pm, em, gr := setupHTTPEventRoot(t)
	oldClasses := glwClasses.lhFirst
	registerDummy()
	defer func() { glwClasses.lhFirst = oldClasses }()
	propproxy.SetPropManager(pm)
	propproxy.SetEventManager(em)
	defer propproxy.SetPropManager(nil)
	defer propproxy.SetEventManager(nil)
	gr.grCourier = propcore.NewCourier("window-expression-test")
	defer gr.grCourier.Destroy()
	gr.grTokenPool = miscpkg.PoolCreate("tokens", int(unsafe.Sizeof(Token{})), miscpkg.PoolZeroMem)
	defer gr.grTokenPool.PoolDestroy()
	gr.grClonePool = miscpkg.PoolCreate("clones", int(unsafe.Sizeof(glwClone{})), miscpkg.PoolZeroMem)
	defer gr.grClonePool.PoolDestroy()
	aio := asyncio.NewAsyncIO()
	aio.SetTraceSystem(trace.NewTraceSystem(pm))
	aio.StartEarly()
	aio.Start()
	status := pm.CreateRoot("status")
	ppc := propproxy.NewProxyConnection(aio, "stpp://127.0.0.1:"+strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), status)
	remote := ppc.GetRoot()
	defer pm.RefDec(remote)
	defer ppc.Close()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	hello := []byte{propproxy.MGPPCmdHello, propproxy.MGPPVersion}
	hello = append(hello, make([]byte, 16)...)
	response := append([]byte("HTTP/1.1 101 Switching Protocols\r\n\r\n"), 0x82, byte(len(hello)))
	if _, err := conn.Write(append(response, hello...)); err != nil {
		t.Fatal(err)
	}
	readPlayTrackTestFrame(t, reader)

	scope := glwScopeCreate()
	scope.gsRoots[glwRootSelf].P = pm.RefInc(remote)
	defer glwScopeRelease(scope)
	parent := gr.grUniverse
	gr.grDestroyerQueue.tqhLast = &gr.grDestroyerQueue.tqhFirst
	parent.glwClass = &glwClass{gcName: "test-parent", gcFlags: glwCanHideChilds}
	parent.glwScope = scope
	parent.glwChilds.tqhLast = &parent.glwChilds.tqhFirst
	file := miscpkg.RstrAllocStr("window-expression-test.view")
	defer miscpkg.RstrRelease(file)
	sof := glwViewTokenAlloc(gr)
	sof.typ = tokenStart
	sof.file = miscpkg.RstrDup(file)
	var ei errorinfoT
	last := glwViewLexer(gr, `cloner(propWindow(select($ui.windowChoice, $self.other, $self.nodes), 0, 3), dummy, { $clone.kind = $self.type; $clone.title = $self.metadata.title; });`, &ei, file, sof)
	if last == nil {
		t.Fatalf("lexer: %s", ei.error)
	}
	end := glwViewTokenAlloc(gr)
	end.typ = tokenEnd
	end.file = miscpkg.RstrDup(file)
	last.next = end
	if glwViewPreproc(gr, sof, &ei, 0) != 0 || glwViewParse(sof, &ei, gr) != 0 {
		t.Fatalf("parse: %s", ei.error)
	}
	ec := &glwViewEvalContext{gr: gr, w: parent, scope: scope, ei: &ei, sublist: &parent.glwPropSubscriptions}
	if glwViewEvalBlock(sof, ec, nil) != 0 {
		t.Fatalf("evaluate: %s", ei.error)
	}
	glwViewFreeChain(gr, sof)
	defer glwPropSubscriptionDestroyList(gr, &parent.glwPropSubscriptions)
	defer glwViewFreeChain(gr, parent.glwDynamicExpressions)

	_, frame := readPlayTrackTestFrame(t, reader)
	if len(frame) < 11 || frame[0] != propproxy.MGPPCmdSubscribe {
		t.Fatalf("window subscription = %x", frame)
	}
	// M7's STPP server does not serialize its direct child-vector event.
	direct := binary.LittleEndian.Uint16(frame[9:11])&propcore.SubFlagInternal != 0
	id := binary.LittleEndian.Uint32(frame[1:5])
	setDir := []byte{propproxy.MGPPCmdNotify, propproxy.MGPPSetDir, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(setDir[2:], id)
	if err := writeProxyTestFrame(conn, setDir); err != nil {
		t.Fatal(err)
	}
	add := make([]byte, 26)
	add[0], add[1] = propproxy.MGPPCmdNotify, propproxy.MGPPAddChilds
	binary.LittleEndian.PutUint32(add[2:], id)
	for i := range 5 {
		binary.LittleEndian.PutUint32(add[6+4*i:], uint32(100+i))
	}
	if !direct {
		if err := writeProxyTestFrame(conn, add); err != nil {
			t.Fatal(err)
		}
	}

	// Each row expression subscribes to both fields on the remote row.
	type frameResult struct {
		payload []byte
		err     error
	}
	frames := make(chan frameResult, 64)
	go func() {
		for {
			var header [2]byte
			if _, err := io.ReadFull(reader, header[:]); err != nil {
				frames <- frameResult{err: err}
				return
			}
			length := int(header[1] & 0x7f)
			if length == 126 {
				var ext [2]byte
				if _, err := io.ReadFull(reader, ext[:]); err != nil {
					frames <- frameResult{err: err}
					return
				}
				length = int(binary.BigEndian.Uint16(ext[:]))
			}
			payload := make([]byte, length)
			_, err := io.ReadFull(reader, payload)
			frames <- frameResult{payload, err}
			if err != nil {
				return
			}
		}
	}()
	for i := range 6 {
		deadline := time.NewTimer(5 * time.Second)
		ticker := time.NewTicker(time.Millisecond)
	waitFrame:
		for {
			select {
			case result := <-frames:
				if result.err != nil {
					t.Fatal(result.err)
				}
				frame = result.payload
				break waitFrame
			case <-ticker.C:
				gr.grCourier.Poll()
			case <-deadline.C:
				t.Fatalf("only %d row subscriptions arrived", i)
			}
		}
		ticker.Stop()
		deadline.Stop()
		if frame[0] != propproxy.MGPPCmdSubscribe {
			t.Fatalf("unexpected frame: %x", frame)
		}
		value := "directory"
		if strings.Contains(string(frame[11:]), "title") {
			value = "Readable title"
		}
		notify := make([]byte, 7+len(value))
		notify[0], notify[1] = propproxy.MGPPCmdNotify, propproxy.MGPPSetString
		copy(notify[2:6], frame[1:5])
		copy(notify[7:], value)
		if err := writeProxyTestFrame(conn, notify); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		gr.grCourier.Poll()
		count, ready := 0, 0
		for child := parent.glwChilds.tqhFirst; child != nil; child = child.glwParentLinkNext {
			if child.glwClone == nil {
				continue
			}
			count++
			root := child.glwClone.cCloneRoot
			kind := pm.CreateEx(root, "kind", nil, false, false)
			title := pm.CreateEx(root, "title", nil, false, false)
			if kind.GetString() == "directory" && title.GetString() == "Readable title" {
				ready++
			}
		}
		if count == 3 && ready == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("clones = %d, with type and title = %d; want 3", count, ready)
		}
		time.Sleep(time.Millisecond)
	}

	if !replaceSource {
		return
	}
	choice := pm.CreateEx(gr.grPropUi, "windowChoice", nil, false, false)
	pm.SetIntEx(choice, nil, 1)
	deadline = time.Now().Add(5 * time.Second)
	oldUnsubscribed, newSubscribed := false, false
	for !oldUnsubscribed || !newSubscribed {
		gr.grCourier.Poll()
		select {
		case result := <-frames:
			if result.err != nil {
				t.Fatal(result.err)
			}
			payload := result.payload
			if len(payload) >= 5 && payload[0] == propproxy.MGPPCmdUnsubscribe && binary.LittleEndian.Uint32(payload[1:5]) == id {
				oldUnsubscribed = true
			}
			if len(payload) >= 11 && payload[0] == propproxy.MGPPCmdSubscribe && strings.Contains(string(payload[11:]), "other") {
				newSubscribed = true
			}
		default:
			if time.Now().After(deadline) {
				t.Fatalf("source replacement: old unsubscribed=%t, new subscribed=%t", oldUnsubscribed, newSubscribed)
			}
			time.Sleep(time.Millisecond)
		}
	}
}
