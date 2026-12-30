package udp

import (
	"net"
	"testing"
	"time"
)

func startBlockedUDPRead(t *testing.T, conn *UDPConn) <-chan error {
	t.Helper()
	if err := conn.SetReadTimeout(500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, _, err := conn.Read(make([]byte, 1))
		done <- err
	}()
	<-started
	time.Sleep(30 * time.Millisecond)
	return done
}

func TestUDPWriteDoesNotWaitForBlockedRead(t *testing.T) {
	conn, err := NewUDPConn("127.0.0.1", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	receiver, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	readDone := startBlockedUDPRead(t, conn)

	start := time.Now()
	if _, err := conn.Write([]byte{1}, receiver.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("Write waited %v for a blocked Read", elapsed)
	}
	if err := <-readDone; err == nil {
		t.Fatal("Read returned without data or a timeout")
	}
}

func TestUDPCloseDoesNotWaitForBlockedRead(t *testing.T) {
	conn, err := NewUDPConn("127.0.0.1", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	readDone := startBlockedUDPRead(t, conn)

	start := time.Now()
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("Close waited %v for a blocked Read", elapsed)
	}
	if err := <-readDone; err == nil {
		t.Fatal("blocked Read succeeded after Close")
	}
	if _, _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("Read succeeded after Close")
	}
	if _, err := conn.Write([]byte{1}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}); err == nil {
		t.Fatal("Write succeeded after Close")
	}
}
