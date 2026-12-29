package http

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWebSocketSendDoesNotWaitForSlowPeer(t *testing.T) {
	hc, peer := NewTestHTTPConnection(nil)
	t.Cleanup(func() {
		_ = peer.Close()
		hc.ConnClose()
	})

	start := time.Now()
	for range 1000 {
		hc.WebSocketSend(1, []byte("queued"), 6)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("WebSocketSend waited for slow peer: %v", elapsed)
	}
	hc.wsMu.Lock()
	closed := hc.wsClosed
	hc.wsMu.Unlock()
	if closed {
		t.Fatal("healthy-sized burst was rejected for frame count")
	}
}

func TestWebSocketSendBoundsQueuedBytes(t *testing.T) {
	hc, peer := NewTestHTTPConnection(nil)
	defer hc.ConnClose()
	defer peer.Close()

	payload := make([]byte, 1024*1024)
	for range 20 {
		hc.WebSocketSend(1, payload, len(payload))
	}
	hc.wsMu.Lock()
	closed := hc.wsClosed
	hc.wsMu.Unlock()
	if !closed {
		t.Fatal("slow peer did not close after the queued byte bound was exceeded")
	}
}

func TestWebSocketSendPreservesMessageOrderAndClose(t *testing.T) {
	hc, peer := NewTestHTTPConnection(nil)
	defer hc.ConnClose()

	frames := make(chan []byte, 1)
	go func() {
		got := make([]byte, 7)
		_, err := io.ReadFull(peer, got)
		if err != nil {
			frames <- nil
			return
		}
		frames <- got
	}()
	hc.WebSocketSend(1, []byte("a"), 1)
	hc.WebSocketSend(8, []byte{0x03, 0xE8}, 2)
	hc.WebSocketSend(8, []byte{0x03, 0xE9}, 2)
	got := <-frames
	want := []byte{0x81, 1, 'a', 0x88, 2, 0x03, 0xE8}
	if string(got) != string(want) {
		t.Fatalf("frames = %x, want %x", got, want)
	}
	hc.ConnClose()
	hc.ConnClose()
}

func dialTestWebSocket(t *testing.T, s *HTTPServer) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, err = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("websocket upgrade status %q, error %v", status, err)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	return conn, reader
}

func readTestWebSocketFrame(reader *bufio.Reader) (byte, []byte, error) {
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
	if length > 16<<20 {
		return 0, nil, fmt.Errorf("test frame too large: %d", length)
	}
	payload := make([]byte, int(length))
	_, err := io.ReadFull(reader, payload)
	return header[0] & 15, payload, err
}

func sendTestWebSocketTrigger(t *testing.T, conn net.Conn) {
	t.Helper()
	if _, err := conn.Write([]byte{0x81, 0x81, 0, 0, 0, 0, 'x'}); err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketHealthyClientReceivesLargeBurstsInOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		frames int
		size   int
	}{
		{name: "1000-small", frames: 1000, size: 32},
		{name: "100-64KiB", frames: 100, size: 64 << 10},
		{name: "one-11MiB", frames: 1, size: 11 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := NewHTTPServer()
			server.HTTPAddWebSocket("/ws", nil, nil,
				func(hc *HTTPConnection, _ int, _ []byte, _ int, _ any) int {
					for i := range tc.frames {
						payload := make([]byte, tc.size)
						binary.BigEndian.PutUint32(payload, uint32(i))
						hc.WebSocketSend(2, payload, len(payload))
					}
					return 0
				}, nil, nil)
			if err := server.Listen(0); err != nil {
				t.Fatal(err)
			}
			defer server.Close()

			conn, reader := dialTestWebSocket(t, server)
			if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
				t.Fatal(err)
			}
			sendTestWebSocketTrigger(t, conn)
			for i := range tc.frames {
				opcode, payload, err := readTestWebSocketFrame(reader)
				if err != nil {
					t.Fatalf("frame %d/%d: %v", i, tc.frames, err)
				}
				if opcode != 2 || len(payload) != tc.size {
					t.Fatalf("frame %d: opcode=%d size=%d, want binary size %d", i, opcode, len(payload), tc.size)
				}
				if got := binary.BigEndian.Uint32(payload); got != uint32(i) {
					t.Fatalf("frame %d arrived at position %d", got, i)
				}
			}
		})
	}
}

func TestWebSocketQueueStorageCompactsAsWriterDrains(t *testing.T) {
	hc, peer := NewTestHTTPConnection(nil)
	defer peer.Close()
	defer hc.ConnClose()

	const frames = 1000
	readFrame := func() {
		t.Helper()
		var got [3]byte
		if _, err := io.ReadFull(peer, got[:]); err != nil {
			t.Fatal(err)
		}
		if string(got[:]) != string([]byte{0x81, 1, 'x'}) {
			t.Fatalf("unexpected WebSocket frame: %x", got)
		}
	}
	waitWriterBlocked := func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			hc.wsMu.Lock()
			blocked := len(hc.wsQueue) > 0 && hc.wsQueueHead == len(hc.wsQueue)
			hc.wsMu.Unlock()
			if blocked {
				return
			}
			time.Sleep(time.Microsecond)
		}
		t.Fatal("WebSocket writer did not reach the next queued frame")
	}

	hc.WebSocketSend(1, []byte("x"), 1)
	waitWriterBlocked()
	maxQueueLen := 0
	for i := 1; i < frames; i++ {
		hc.WebSocketSend(1, []byte("x"), 1)
		hc.wsMu.Lock()
		if len(hc.wsQueue) > maxQueueLen {
			maxQueueLen = len(hc.wsQueue)
		}
		hc.wsMu.Unlock()
		readFrame()
		waitWriterBlocked()
	}
	readFrame()
	if maxQueueLen > 2 {
		t.Fatalf("stale queue entries grew with drained frames: max length %d", maxQueueLen)
	}
}

func TestWebSocketWriterStopsAfterClientCloses(t *testing.T) {
	server := NewHTTPServer()
	server.HTTPAddWebSocket("/ws", nil, nil,
		func(hc *HTTPConnection, _ int, _ []byte, _ int, _ any) int {
			hc.WebSocketSend(2, []byte("reply"), 5)
			return 0
		}, nil, nil)
	if err := server.Listen(0); err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	time.Sleep(50 * time.Millisecond)
	before := runtime.NumGoroutine()
	for range 200 {
		conn, reader := dialTestWebSocket(t, server)
		sendTestWebSocketTrigger(t, conn)
		if opcode, payload, err := readTestWebSocketFrame(reader); err != nil || opcode != 2 || string(payload) != "reply" {
			t.Fatalf("read reply: opcode=%d payload=%q err=%v", opcode, payload, err)
		}
		_ = conn.Close()
	}

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("writer goroutines did not end: before=%d after=%d", before, after)
	}
}

func TestWebSocketServerShutdownSendsCloseAndEndsWriter(t *testing.T) {
	server := NewHTTPServer()
	sent := make(chan struct{})
	server.HTTPAddWebSocket("/ws", nil, nil,
		func(hc *HTTPConnection, _ int, _ []byte, _ int, _ any) int {
			for range 65 {
				hc.WebSocketSend(2, []byte("reply"), 5)
			}
			close(sent)
			return 0
		}, nil, nil)
	if err := server.Listen(0); err != nil {
		t.Fatal(err)
	}
	conn, reader := dialTestWebSocket(t, server)
	sendTestWebSocketTrigger(t, conn)
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("server callback did not queue its burst")
	}

	done := make(chan struct{})
	go func() {
		server.Close()
		close(done)
	}()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for i := range 65 {
		opcode, payload, err := readTestWebSocketFrame(reader)
		if err != nil || opcode != 2 || string(payload) != "reply" {
			t.Fatalf("shutdown frame %d: opcode=%d payload=%q err=%v", i, opcode, payload, err)
		}
	}
	opcode, payload, err := readTestWebSocketFrame(reader)
	if err != nil || opcode != 8 || string(payload) != string([]byte{3, 0xE9}) {
		t.Fatalf("shutdown close frame opcode=%d payload=%x err=%v", opcode, payload, err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("server shutdown waited for a WebSocket read loop")
	}
}

func TestWebSocketServerShutdownUnblocksSilentPeer(t *testing.T) {
	server := NewHTTPServer()
	server.HTTPAddWebSocket("/ws", nil, nil,
		func(hc *HTTPConnection, _ int, _ []byte, _ int, _ any) int {
			hc.WebSocketSend(2, make([]byte, 8<<20), 8<<20)
			return 0
		}, nil, nil)
	if err := server.Listen(0); err != nil {
		t.Fatal(err)
	}
	conn, _ := dialTestWebSocket(t, server)
	sendTestWebSocketTrigger(t, conn)
	time.Sleep(50 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		server.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = conn.Close()
		<-done
		t.Fatal("silent peer held server shutdown past the close deadline")
	}
}

func TestWebSocketPingTimeoutSendsCloseFrame(t *testing.T) {
	server := NewHTTPServer()
	server.HTTPAddWebSocket("/ws", nil, nil, func(*HTTPConnection, int, []byte, int, any) int { return 0 }, nil, nil)
	if err := server.Listen(0); err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	clients := make([]net.Conn, 3)
	readers := make([]*bufio.Reader, 3)
	for i := range clients {
		clients[i], readers[i] = dialTestWebSocket(t, server)
		if err := clients[i].SetReadDeadline(time.Now().Add(12 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range clients {
		if opcode, _, err := readTestWebSocketFrame(readers[i]); err != nil || opcode != 9 {
			t.Fatalf("client %d ping opcode=%d err=%v", i, opcode, err)
		}
	}
	for i := range clients {
		opcode, payload, err := readTestWebSocketFrame(readers[i])
		if err != nil || opcode != 8 || string(payload) != string([]byte{3, 0xE8}) {
			t.Errorf("client %d close opcode=%d payload=%x err=%v", i, opcode, payload, err)
		}
	}
}

func TestWebSocketRejectsOversizedExtendedPayloadLength(t *testing.T) {
	for _, announced := range []uint64{4294967301, 1 << 63} {
		t.Run(strconv.FormatUint(announced, 10), func(t *testing.T) {
			server := NewHTTPServer()
			hc, peer := NewTestHTTPConnection(nil)
			hc.path = &HTTPPath{wsData: func(*HTTPConnection, int, []byte, int, any) int {
				t.Error("oversized frame reached the data callback")
				return 0
			}}
			t.Cleanup(func() {
				_ = peer.Close()
				hc.ConnClose()
			})

			done := make(chan struct{})
			go func() {
				server.handleWebSocketFrames(hc)
				close(done)
			}()

			frame := make([]byte, 10)
			frame[0], frame[1] = 0x82, 0x7f
			binary.BigEndian.PutUint64(frame[2:], announced)
			if _, err := peer.Write(frame); err != nil {
				t.Fatalf("write oversized frame header: %v", err)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				_ = peer.Close()
				<-done
				t.Fatal("frame reader did not reject oversized length")
			}
		})
	}
}

func TestWebSocketRejectsNegativeExtendedPayloadLength(t *testing.T) {
	server := NewHTTPServer()
	hc, peer := NewTestHTTPConnection(nil)
	hc.path = &HTTPPath{}
	t.Cleanup(func() {
		_ = peer.Close()
		hc.ConnClose()
	})

	panicResult := make(chan any, 1)
	go func() {
		defer func() { panicResult <- recover() }()
		server.handleWebSocketFrames(hc)
	}()

	frame := []byte{0x82, 0x7f, 0x80, 0, 0, 0, 0, 0, 0, 0}
	if _, err := peer.Write(frame); err != nil {
		t.Fatalf("write malformed frame: %v", err)
	}

	select {
	case panicValue := <-panicResult:
		if panicValue != nil {
			t.Fatalf("frame reader panicked: %v", panicValue)
		}
	case <-time.After(time.Second):
		t.Fatal("frame reader did not close after malformed length")
	}
}
