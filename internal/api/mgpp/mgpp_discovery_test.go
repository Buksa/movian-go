package mgpp

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/htsmsg"
	netcore "github.com/czz/movian-go/internal/networking/core"
	"github.com/czz/movian-go/internal/networking/udp"
	"github.com/czz/movian-go/internal/prop"
)

func TestStartDiscoveryPersistsDeviceID(t *testing.T) {
	store := htsmsg.NewStore(t.TempDir())
	defer store.Flush()
	pm := prop.NewPropManager()
	client := NewMGPPClient(pm, nil, nil, store, nil, nil)
	want := client.instanceID

	client.StartDiscovery()
	if got := store.GetStr("stpp", "id"); got != want {
		t.Fatalf("stored device ID = %q, want %q", got, want)
	}

	other := NewMGPPClient(pm, nil, nil, store, nil, nil)
	other.StartDiscovery()
	if other.instanceID != want {
		t.Fatalf("reloaded device ID = %q, want %q", other.instanceID, want)
	}
}

func TestStartDiscoveryReplacesInvalidStoredDeviceID(t *testing.T) {
	for name, storedID := range map[string]string{
		"invalid hex": "not-hex",
		"short":       strings.Repeat("ab", 15),
		"long":        strings.Repeat("ab", 17),
	} {
		t.Run(name, func(t *testing.T) {
			store := htsmsg.NewStore(t.TempDir())
			defer store.Flush()
			_ = store.Set("stpp", "id", htsmsg.HmfStr, storedID)
			client := NewMGPPClient(prop.NewPropManager(), nil, nil, store, nil, nil)
			t.Cleanup(client.DiscoverFini)
			generatedID := client.instanceID

			client.StartDiscovery()
			if client.instanceID != generatedID {
				t.Fatalf("instance ID = %q, want generated ID %q", client.instanceID, generatedID)
			}
			if got := store.GetStr("stpp", "id"); got != generatedID {
				t.Fatalf("stored device ID = %q, want generated ID %q", got, generatedID)
			}
			if decoded, err := hex.DecodeString(generatedID); err != nil || len(decoded) != 16 {
				t.Fatalf("generated device ID is invalid: %q (%v)", generatedID, err)
			}
		})
	}
}

func TestStartDiscoveryPreservesConfiguredSystemName(t *testing.T) {
	pm := prop.NewPropManager()
	app := pm.CreateMulti(pm.GetGlobal(), "app")
	systemname := app.CreateString("systemname", "Configured Player")
	client := NewMGPPClient(pm, nil, nil, nil, nil, nil)
	t.Cleanup(client.DiscoverFini)

	client.StartDiscovery()
	if got := systemname.GetString(); got != "Configured Player" {
		t.Fatalf("system name after discovery startup = %q, want configured name", got)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if packet := client.buildMessage(); packet != nil &&
			string(bytes.TrimRight(packet[24:56], "\x00")) == "Configured Player" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("discovery did not announce the configured system name")
}

func TestMGPPDiscoveryPacketValidation(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.instanceID = "00112233445566778899aabbccddeeff"
	packet := make([]byte, 88)
	copy(packet, "STPP")
	copy(packet[4:20], "fedcba9876543210")
	packet[20] = MGPPVersion

	for _, bad := range [][]byte{
		{}, make([]byte, 87), append([]byte("NOPE"), packet[4:]...),
	} {
		if !client.mgppVerifyPacket(bad) {
			t.Fatalf("accepted malformed packet of length %d", len(bad))
		}
	}
	wrongVersion := append([]byte(nil), packet...)
	wrongVersion[20]++
	if !client.mgppVerifyPacket(wrongVersion) {
		t.Fatal("accepted unsupported packet version")
	}
	self := append([]byte(nil), packet...)
	id, _ := hex.DecodeString(client.instanceID)
	copy(self[4:20], id)
	if !client.mgppVerifyPacket(self) {
		t.Fatal("accepted a packet with this device ID")
	}
	if client.mgppVerifyPacket(packet) {
		t.Fatal("rejected a valid packet")
	}
	if client.mgppVerifyPacket(append(append([]byte(nil), packet...), 1, 2)) {
		t.Fatal("rejected a valid packet with trailing bytes")
	}
}

func TestMGPPUDPInputIgnoresAfterDiscoveryFini(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.DiscoverFini()

	packet := make([]byte, 88)
	copy(packet, "STPP")
	copy(packet[4:20], []byte("remote-device-id"))
	packet[20] = MGPPVersion
	packet[21] = 2
	remote := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 9), Port: 42000}

	client.mgppUDPInput(packet, remote)
	if len(client.controllees) != 0 {
		t.Fatalf("finished discovery tracked %d controllees", len(client.controllees))
	}
}

func TestMGPPDiscoveryTracksRepeatedAndWithdrawnControllee(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	packet := make([]byte, 88)
	copy(packet, "STPP")
	copy(packet[4:20], []byte("remote-device-id"))
	packet[20] = MGPPVersion
	packet[21] = 2
	binary.BigEndian.PutUint16(packet[22:24], 43210)
	copy(packet[24:56], "remote player")
	remote := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 9), Port: 42000}

	client.mgppUDPInput(packet, remote)
	client.mgppUDPInput(packet, remote)
	if len(client.controllees) != 1 {
		t.Fatalf("repeated announcement created %d controllees, want 1", len(client.controllees))
	}
	if got := client.controllees[0].addr.Port; got != 43210 {
		t.Fatalf("announced port = %d, want 43210", got)
	}
	packet[21] = 0
	client.mgppUDPInput(packet, remote)
	if len(client.controllees) != 0 {
		t.Fatalf("withdrawal left %d controllees", len(client.controllees))
	}
}

func TestMGPPDiscoveryKeepsControlleeAfterStaleTimeout(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	packet := make([]byte, 88)
	copy(packet, "STPP")
	copy(packet[4:20], []byte("remote-device-id"))
	packet[20] = MGPPVersion
	packet[21] = 2
	remote := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 9), Port: 42000}

	client.mgppUDPInput(packet, remote)
	if len(client.controllees) != 1 {
		t.Fatalf("tracked %d controllees, want 1", len(client.controllees))
	}
	sc := client.controllees[0]

	client.mu.Lock()
	if !sc.timeout.Reset(0) {
		client.mu.Unlock()
		t.Fatal("controllee timeout had already fired")
	}
	sc.timeout = time.NewTimer(time.Hour)
	client.mu.Unlock()
	t.Cleanup(func() {
		client.mu.Lock()
		if sc.timeout != nil {
			sc.timeout.Stop()
		}
		client.mu.Unlock()
	})

	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
		client.mu.Lock()
		tracked := len(client.controllees) == 1 && client.controllees[0] == sc
		client.mu.Unlock()
		if !tracked {
			t.Fatal("stale timeout removed the refreshed controllee")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMGPPDiscoveryAcceptsSpoofedAnnouncementLikeC(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	packet := make([]byte, 88)
	copy(packet, "STPP")
	copy(packet[4:20], []byte("spoofed-device-id"))
	packet[20] = MGPPVersion
	packet[21] = 2
	remote := &net.UDPAddr{IP: net.IPv4(203, 0, 113, 77), Port: 42000}
	client.mgppUDPInput(packet, remote)
	if len(client.controllees) != 1 {
		t.Fatalf("spoofed announcement created %d controllees, want 1 like C", len(client.controllees))
	}
	client.DiscoverFini()
}

func TestMGPPDiscoveryConcurrentControlFlagsAndPackets(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.systemName = "test"
	packet := make([]byte, 88)
	copy(packet, "STPP")
	copy(packet[4:20], []byte("remote-device-id"))
	packet[20] = MGPPVersion
	packet[21] = 2
	remote := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 9), Port: 42000}

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := range 100 {
				if i%2 == 0 {
					client.SetControllee(j%2 == 0)
					client.buildMessage()
				} else {
					client.mgppVerifyPacket(packet)
					client.mgppUDPInput(packet, remote)
				}
			}
		}(i)
	}
	wg.Wait()
	client.DiscoverFini()
}

func TestMGPPPeriodicDoesNotRearmStoppedInterface(t *testing.T) {
	stopped := make(chan struct{})
	close(stopped)
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	si := &mgppInterface{stopped: stopped}
	client.mgppPeriodic(si)
	if si.timer != nil {
		si.timer.Stop()
		t.Fatal("periodic announcement re-armed a stopped interface")
	}
}

func TestMGPPDisablingControlleeClearsAnnouncedRole(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.systemName = "test"
	client.SetControllee(false)
	packet := client.buildMessage()
	if got := packet[21] & 0x2; got != 0 {
		t.Fatalf("controllee role bit = %02x, want 0", got)
	}
}
func TestMGPPEnablingControlleeRestartsPeriodicAnnouncement(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.systemName = "test"
	client.multicastAddr = "127.0.0.1:9"
	client.controllee = false
	conn, err := udp.NewUDPConn("127.0.0.1", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	si := &mgppInterface{conn: conn, stopped: make(chan struct{})}
	client.interfaces = []*mgppInterface{si}
	t.Cleanup(client.DiscoverFini)

	expired := time.NewTimer(0)
	<-expired.C
	si.timer = expired
	client.mgppPeriodic(si)

	client.SetControllee(true)
	if si.timer == nil {
		t.Fatal("enabling remote control did not arm a new periodic announcement")
	}
	firstTimer := si.timer
	client.SetControllee(false)
	client.SetControllee(true)
	if si.timer != firstTimer {
		t.Fatal("enabling remote control replaced an active periodic timer")
	}
}

func TestMulticastMembershipJoinsEachAddressOnceAndTracksChanges(t *testing.T) {
	joined := make(map[string]struct{})
	addresses := []net.IP{net.ParseIP("192.0.2.10"), net.ParseIP("192.0.2.11")}
	active := make(map[string]bool)
	var joinCalls, leaveCalls []string
	loggedErrors := 0
	failNext := true
	update := func(ips []net.IP) {
		updateMulticastAddresses(joined, ips,
			func(ip net.IP) error {
				key := ip.String()
				joinCalls = append(joinCalls, key)
				if key == "192.0.2.12" && failNext {
					failNext = false
					return errors.New("join failed")
				}
				if active[key] {
					return errors.New("already joined")
				}
				active[key] = true
				return nil
			},
			func(ip net.IP) error {
				key := ip.String()
				leaveCalls = append(leaveCalls, key)
				delete(active, key)
				return nil
			},
			func(net.IP, error) { loggedErrors++ })
	}
	update(addresses)
	if len(joinCalls) != 2 {
		t.Fatalf("join calls = %v, want each address once", joinCalls)
	}
	update(addresses)
	if len(joinCalls) != 2 {
		t.Fatalf("repeat snapshot joined an address twice: %v", joinCalls)
	}
	changed := []net.IP{net.ParseIP("192.0.2.11"), net.ParseIP("192.0.2.12")}
	update(changed)
	update(changed)
	if len(joinCalls) != 4 || joinCalls[2] != "192.0.2.12" || joinCalls[3] != "192.0.2.12" {
		t.Fatalf("join calls after interface change/retry = %v", joinCalls)
	}
	_, hasJoined := joined["192.0.2.12"]
	if loggedErrors != 1 || !hasJoined {
		t.Fatalf("retried membership state: joined=%v logged=%d", joined, loggedErrors)
	}
	if len(leaveCalls) != 1 || leaveCalls[0] != "192.0.2.10" {
		t.Fatalf("leave calls after interface change = %v", leaveCalls)
	}
	if !active["192.0.2.11"] || !active["192.0.2.12"] {
		t.Fatalf("active memberships after address change = %v", active)
	}
}

func TestMulticastJoinFailureDoesNotBlockOtherAddressesAndCanRetry(t *testing.T) {
	joined := make(map[string]struct{})
	addresses := []net.IP{net.ParseIP("192.0.2.20"), net.ParseIP("192.0.2.21")}
	failFirst := true
	var calls []string
	update := func(ips []net.IP) {
		updateMulticastAddresses(joined, ips,
			func(ip net.IP) error {
				calls = append(calls, ip.String())
				if ip.String() == "192.0.2.20" && failFirst {
					failFirst = false
					return errors.New("temporary join failure")
				}
				return nil
			},
			func(net.IP) error { return nil },
			func(net.IP, error) {})
	}

	update(addresses)
	if _, ok := joined["192.0.2.21"]; !ok {
		t.Fatal("first join failure prevented the second address from joining")
	}
	update(addresses)
	if len(calls) != 3 || calls[2] != "192.0.2.20" {
		t.Fatalf("failed address was not retried on the next network change: %v", calls)
	}
	if _, ok := joined["192.0.2.20"]; !ok {
		t.Fatalf("returned address is not joined: %v", joined)
	}
}

func TestNetifUpdateDoesNotDeadlock(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.multicastAddr = "239.255.255.250:0"
	client.systemName = "test"
	interfaces := []netcore.NetIF{{
		Name: "test0", Flags: net.FlagUp | net.FlagRunning, IPv4Addr: [4]byte{127, 0, 0, 1},
	}}
	client.getNetInterfaces = func() ([]netcore.NetIF, error) {
		return interfaces, nil
	}
	t.Cleanup(client.DiscoverFini)

	runUpdate := func() {
		t.Helper()
		done := make(chan struct{})
		go func() {
			client.netifUpdate()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("netifUpdate did not return")
		}
	}

	runUpdate()
	if len(client.interfaces) != 1 {
		t.Fatalf("initial interfaces = %d, want one", len(client.interfaces))
	}
	removed := client.interfaces[0]
	if _, ok := client.multicastJoined["127.0.0.1"]; !ok {
		t.Fatalf("netifUpdate did not join multicast on routed interface: %v", client.multicastJoined)
	}

	interfaces = nil
	runUpdate()
	select {
	case <-removed.stopped:
	default:
		t.Fatal("netifUpdate did not stop the removed interface")
	}
	if len(client.interfaces) != 0 || len(client.multicastJoined) != 0 {
		t.Fatalf("removed interface remains: interfaces=%d memberships=%v", len(client.interfaces), client.multicastJoined)
	}
}

func TestNetifUpdateFiltersInactiveInterfacesAfterMulticastBindFailure(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.multicastAddr = "invalid"
	client.getNetInterfaces = func() ([]netcore.NetIF, error) {
		return []netcore.NetIF{
			{Name: "loopback", Flags: net.FlagUp | net.FlagLoopback, IPv4Addr: [4]byte{127, 0, 0, 1}},
			{Name: "down", IPv4Addr: [4]byte{127, 0, 0, 2}},
			{Name: "not-running", Flags: net.FlagUp, IPv4Addr: [4]byte{127, 0, 0, 3}},
			{Name: "up", Flags: net.FlagUp | net.FlagRunning, IPv4Addr: [4]byte{127, 0, 0, 1}},
		}, nil
	}
	t.Cleanup(client.DiscoverFini)

	client.netifUpdate()
	if client.multicastConn != nil {
		t.Fatal("multicast bind succeeded for an invalid address")
	}
	if len(client.interfaces) != 1 {
		t.Fatalf("created %d interface sockets, want 1", len(client.interfaces))
	}
	if got := client.interfaces[0].ifname; got != "up" {
		t.Fatalf("socket created for interface %q, want only the up non-loopback interface", got)
	}
}

func TestNetifUpdateStopsAfterDiscoveryFiniDuringInterfaceLookup(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.multicastAddr = "invalid"
	entered := make(chan struct{})
	release := make(chan struct{})
	client.getNetInterfaces = func() ([]netcore.NetIF, error) {
		close(entered)
		<-release
		return []netcore.NetIF{{Name: "up", Flags: net.FlagUp | net.FlagRunning, IPv4Addr: [4]byte{127, 0, 0, 1}}}, nil
	}

	done := make(chan struct{})
	go func() {
		client.netifUpdate()
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("interface lookup did not start")
	}
	client.DiscoverFini()
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("interface update did not return after discovery shutdown")
	}
	if len(client.interfaces) != 0 {
		t.Fatalf("finished discovery created %d interface sockets", len(client.interfaces))
	}
}

func TestMGPPAnnouncedPortIsEncoded(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.SetHTTPServerPort(43210)
	client.systemName = "test"
	packet := client.buildMessage()
	if got := binary.BigEndian.Uint16(packet[22:24]); got != 43210 {
		t.Fatalf("announced port = %d, want 43210", got)
	}
}

func TestMGPPDeviceIDHexRoundTrip(t *testing.T) {
	client := NewMGPPClient(nil, nil, nil, nil, nil, nil)
	client.instanceID = hex.EncodeToString([]byte("0123456789abcdef"))
	client.systemName = "test"
	if got := client.buildMessage()[4:20]; string(got) != "0123456789abcdef" {
		t.Fatalf("encoded device ID = %x", got)
	}
}
