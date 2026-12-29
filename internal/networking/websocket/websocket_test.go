package websocket

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWebSocketParsersRejectOversizedLength(t *testing.T) {
	const maxFramePayload = 10 * 1024 * 1024
	for _, length := range []uint64{1 << 63, maxFramePayload + 1} {
		frame := make([]byte, 10)
		frame[0] = 0x82
		frame[1] = 0x7f
		binary.BigEndian.PutUint64(frame[2:], length)

		buf := bytes.NewBuffer(append([]byte(nil), frame...))
		if got := WebSocketParse(buf, nil, nil, nil); got != 1 {
			t.Errorf("WebSocketParse(%d) result = %d, want fatal error 1", length, got)
		}
		if _, err := ParseWebSocketFrame(frame); err == nil {
			t.Errorf("ParseWebSocketFrame(%d) accepted oversized payload length", length)
		}
	}
}

func TestWebSocketParseProcessesAllCompleteFrames(t *testing.T) {
	var buf bytes.Buffer
	buf.Write(WebSocketTextFrame("one"))
	buf.Write(WebSocketTextFrame("two"))
	got := make([]string, 0, 2)
	cb := func(_ any, opcode int, data []byte, n int) {
		if opcode != WSOpcodeText {
			t.Errorf("opcode = %d, want text", opcode)
		}
		got = append(got, string(data[:n]))
	}
	if result := WebSocketParse(&buf, cb, nil, nil); result != 2 {
		t.Fatalf("parse result = %d, want parsed 2", result)
	}
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("messages = %q, want [one two]", got)
	}
	if buf.Len() != 0 {
		t.Fatalf("remaining bytes = %d, want 0", buf.Len())
	}
}

func TestWebSocketReaderPreservesBufferedFrames(t *testing.T) {
	data := append(WebSocketTextFrame("one"), WebSocketTextFrame("two")...)
	reader := NewWebSocketReader(bytes.NewReader(data))
	for _, want := range []string{"one", "two"} {
		frame, err := reader.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if got := string(frame.Payload); got != want {
			t.Fatalf("payload = %q, want %q", got, want)
		}
	}
}

func TestWebSocketReaderReadsLargeFramesAcrossReads(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 10*1024)
	reader := NewWebSocketReader(bytes.NewReader(WebSocketBinaryFrame(payload)))
	frame, err := reader.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !bytes.Equal(frame.Payload, payload) {
		t.Fatalf("payload length = %d, want %d", len(frame.Payload), len(payload))
	}
}

func TestWebSocketWriterMasksControlFramesWhenConfigured(t *testing.T) {
	for _, write := range []func(*WebSocketWriter) error{
		func(w *WebSocketWriter) error { return w.WritePing([]byte("ping")) },
		func(w *WebSocketWriter) error { return w.WritePong([]byte("pong")) },
		func(w *WebSocketWriter) error { return w.WriteClose(1000, "done") },
	} {
		var out bytes.Buffer
		if err := write(NewWebSocketWriter(&out, true)); err != nil {
			t.Fatal(err)
		}
		if out.Len() < 6 || out.Bytes()[1]&0x80 == 0 {
			t.Fatalf("control frame is not masked: %x", out.Bytes())
		}
	}
}

func TestWebSocketParsersRejectInvalidControlFrames(t *testing.T) {
	for _, frame := range [][]byte{
		{0x89, 126, 0, 126}, // ping payload exceeds 125 bytes
		{0x09, 0},           // fragmented ping
	} {
		buf := bytes.NewBuffer(append([]byte(nil), frame...))
		if got := WebSocketParse(buf, nil, nil, nil); got != 1 {
			t.Errorf("WebSocketParse(%x) = %d, want fatal error 1", frame, got)
		}
		if _, err := ParseWebSocketFrame(frame); err == nil {
			t.Errorf("ParseWebSocketFrame(%x) accepted invalid control frame", frame)
		}
	}
}

func TestWebSocketParseBoundsFragmentedMessage(t *testing.T) {
	buf := bytes.NewBuffer([]byte{0x80, 0x01, 0x00})
	state := &WebSocketState{Opcode: WSOpcodeText, Packet: []byte{1}, PacketSize: 10 * 1024 * 1024}
	if result := WebSocketParse(buf, nil, nil, state); result != 1 {
		t.Fatalf("parse result = %d, want fatal error 1", result)
	}
}
