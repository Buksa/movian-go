package ssdp

import (
	"errors"
	"net"
	"testing"

	"github.com/czz/movian-go/internal/networking/core"
	propcore "github.com/czz/movian-go/internal/prop"
	"github.com/czz/movian-go/internal/trace"
)

func TestEnumerateInterfacesReturnsActiveIPv4Interfaces(t *testing.T) {
	got := enumerateInterfaces(func() ([]core.NetIF, error) {
		return []core.NetIF{
			{Name: "eth0", Flags: net.FlagUp | net.FlagRunning, IPv4Addr: [4]byte{192, 0, 2, 8}},
			{Name: "down0", Flags: net.FlagRunning, IPv4Addr: [4]byte{192, 0, 2, 9}},
			{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPv4Addr: [4]byte{127, 0, 0, 1}},
		}, nil
	})
	if len(got) != 1 || got[0].name != "eth0" || !got[0].ipv4.Equal(net.IPv4(192, 0, 2, 8)) {
		t.Fatalf("enumerated interfaces = %#v, want active eth0", got)
	}
	if got := enumerateInterfaces(func() ([]core.NetIF, error) {
		return nil, errors.New("enumeration failed")
	}); len(got) != 0 {
		t.Fatalf("enumerated interfaces after error = %#v, want empty", got)
	}
}

func TestNetIfUpdateStopsRemovedInterface(t *testing.T) {
	si := &ssdpInterface{ifname: "gone"}
	srv := &Server{
		interfaces: []*ssdpInterface{si},
		ts:         trace.NewTraceSystem(propcore.NewPropManager()),
	}
	srv.netIfUpdate(nil)
	if !si.stopped || len(srv.interfaces) != 0 {
		t.Fatalf("removed interface: stopped=%v left=%d", si.stopped, len(srv.interfaces))
	}
}

func TestStopMarksInterfaceStopped(t *testing.T) {
	si := &ssdpInterface{}
	si.stop()
	if !si.stopped {
		t.Fatal("stop did not mark interface stopped")
	}
}

func TestStoppedInterfaceDoesNotRestartTimers(t *testing.T) {
	srv := &Server{}
	si := &ssdpInterface{srv: srv, stopped: true}

	si.sendAlive()
	si.sendSearch()

	if si.aliveTimer != nil || si.searchTimer != nil {
		t.Fatalf("stopped interface restarted timers: alive=%v search=%v", si.aliveTimer, si.searchTimer)
	}
}
