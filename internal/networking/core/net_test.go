package core

import (
	"errors"
	"net"
	"testing"
)

func TestNetGetInterfacesAndroidFallbackReturnsEmptyOnNetworkLoss(t *testing.T) {
	cause := errors.New("netlink denied")
	got, err := netGetInterfaces(nil, cause, "android", func(string) (net.Addr, error) {
		return nil, errors.New("no route")
	})
	if err != nil || len(got) != 0 {
		t.Fatalf("NetGetInterfaces fallback = %#v, %v; want empty list and no error", got, err)
	}
}

func TestNetGetInterfacesAndroidFallbackFindsRoutedAddress(t *testing.T) {
	cause := errors.New("netlink denied")
	got, err := netGetInterfaces(nil, cause, "android", func(string) (net.Addr, error) {
		return &net.UDPAddr{IP: net.ParseIP("192.0.2.17")}, nil
	})
	if err != nil || len(got) != 1 || got[0].Name != "192.0.2.17" {
		t.Fatalf("NetGetInterfaces fallback = %#v, %v; want routed .17 interface", got, err)
	}
}

func TestNetGetInterfacesFallbackUsesDistinctRoutedIPv4Addresses(t *testing.T) {
	calls := 0
	got, err := netGetInterfacesFallback(nil, func(dst string) (net.Addr, error) {
		calls++
		if dst == "239.255.255.250:3702" {
			return &net.UDPAddr{IP: net.ParseIP("192.0.2.18")}, nil
		}
		return &net.UDPAddr{IP: net.ParseIP("192.0.2.17")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("source-address probes = %d, want all 3 probe destinations", calls)
	}
	if len(got) != 2 || got[0].IPv4Addr != [4]byte{192, 0, 2, 17} ||
		got[1].IPv4Addr != [4]byte{192, 0, 2, 18} {
		t.Fatalf("fallback interfaces = %#v, want distinct .17 and .18 addresses", got)
	}
	if got[0].Name != "192.0.2.17" || got[0].Flags&(net.FlagUp|net.FlagRunning|net.FlagMulticast) != net.FlagUp|net.FlagRunning|net.FlagMulticast {
		t.Fatalf("fallback interface = %#v, want a synthetic active multicast interface", got[0])
	}
	if got[0].IPv4Mask != [4]byte{255, 255, 255, 255} {
		t.Fatalf("fallback mask = %v, want /32", got[0].IPv4Mask)
	}
}

func TestFallbackMaskDoesNotMatchOtherNumericAddresses(t *testing.T) {
	interfaces, err := netGetInterfacesFallback(nil, func(string) (net.Addr, error) {
		return &net.UDPAddr{IP: net.ParseIP("192.0.2.17")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	other := &NetAddr{Family: 4, Addr: [16]byte{8, 8, 8, 8}}
	if NetIsAddrInNetif(&interfaces[0], other) {
		t.Fatal("fallback interface matched an unrelated numeric address")
	}
}
func TestNetGetInterfacesFallbackReturnsEmptyWhenNoAddressIsRouted(t *testing.T) {
	cause := errors.New("netlinkrib: permission denied")
	got, err := netGetInterfacesFallback(cause, func(string) (net.Addr, error) {
		return nil, errors.New("no route")
	})
	if len(got) != 0 || !errors.Is(err, cause) {
		t.Fatalf("fallback = %#v, %v; want empty interfaces and original error", got, err)
	}
}
