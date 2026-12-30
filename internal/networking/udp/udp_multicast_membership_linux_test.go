//go:build linux

package udp

import (
	"errors"
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

func TestListenMulticastSocketAllowsSameGroupPort(t *testing.T) {
	group := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250)}
	first, err := listenMulticastSocket(group)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	group.Port = first.LocalAddr().(*net.UDPAddr).Port

	second, err := listenMulticastSocket(group)
	if err != nil {
		t.Fatalf("second listener on multicast group port: %v", err)
	}
	second.Close()
}

func TestListenMulticastUDPJoinsTheLocalAddress(t *testing.T) {
	group := net.IPv4(239, 255, 255, 251)
	conn, err := ListenMulticastUDP(&net.UDPAddr{IP: group}, net.IPv4(127, 0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := joinMulticast(conn, group, net.IPv4(127, 0, 0, 1), nil); !errors.Is(err, unix.EADDRINUSE) {
		t.Fatalf("duplicate join error = %v, want EADDRINUSE", err)
	}
}

func TestMulticastMembershipUsesLocalAddress(t *testing.T) {
	group := net.IPv4(239, 255, 255, 250)
	conn, err := NewMulticastSocket(&net.UDPAddr{IP: group})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	raw, err := conn.conn.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var multicastAll int
	if err := raw.Control(func(fd uintptr) {
		multicastAll, err = unix.GetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_MULTICAST_ALL)
	}); err != nil {
		t.Fatal(err)
	}
	if err != nil || multicastAll != 0 {
		t.Fatalf("IP_MULTICAST_ALL = %d, error %v; want disabled", multicastAll, err)
	}
	local := net.IPv4(127, 0, 0, 1)

	if err := conn.JoinMulticast(group, local); err != nil {
		t.Fatalf("join on loopback address: %v", err)
	}
	if err := conn.JoinMulticast(group, local); !errors.Is(err, unix.EADDRINUSE) {
		t.Fatalf("duplicate join error = %v, want EADDRINUSE", err)
	}
	if err := conn.JoinMulticast(group, net.IPv4(192, 0, 2, 1)); !errors.Is(err, unix.ENODEV) {
		t.Fatalf("join on an address not assigned to an interface = %v, want ENODEV", err)
	}
	if err := conn.LeaveMulticast(group, local); err != nil {
		t.Fatalf("leave on loopback address: %v", err)
	}
	if err := conn.LeaveMulticast(group, local); !errors.Is(err, unix.EADDRNOTAVAIL) {
		t.Fatalf("duplicate leave error = %v, want EADDRNOTAVAIL", err)
	}
}
