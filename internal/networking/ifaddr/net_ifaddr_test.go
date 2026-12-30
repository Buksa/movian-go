package ifaddr

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNetworkMonitorRealGetInterfacesNotifiesForFallbackLossAndReturn(t *testing.T) {
	original := log.Writer()
	var output bytes.Buffer
	log.SetOutput(&output)
	defer log.SetOutput(original)

	manager := NewNetIfAddrManager(nil)
	manager.goos = func() string { return "android" }
	manager.netInterfaces = func() ([]net.Interface, error) {
		return nil, errors.New("netlink denied")
	}
	available := false
	manager.routeLocalAddr = func(string) (net.Addr, error) {
		if !available {
			return nil, errors.New("no route")
		}
		return &net.UDPAddr{IP: net.ParseIP("192.0.2.31")}, nil
	}
	manager.networkMonitorRunning = true
	notifications := make(chan struct{}, 3)
	_, err := manager.RegisterNetworkChangeCallback(context.Background(), func() {
		notifications <- struct{}{}
	})
	if err != nil {
		t.Fatal(err)
	}

	manager.checkInterfaces(context.Background(), true)
	assertMonitorNotification(t, notifications, "initial no-address snapshot")
	if len(manager.monitorInterfaces) != 0 {
		t.Fatalf("no-address snapshot = %#v, want empty", manager.monitorInterfaces)
	}
	if !strings.Contains(output.String(), "netlink denied") {
		t.Fatalf("no-address fallback log does not preserve enumeration cause: %q", output.String())
	}
	manager.checkInterfaces(context.Background(), false)
	if got := strings.Count(output.String(), "network interface monitor:"); got != 1 {
		t.Fatalf("repeated no-address state logged %d times, want once; output %q", got, output.String())
	}

	available = true
	manager.checkInterfaces(context.Background(), false)
	assertMonitorNotification(t, notifications, "routed address return")
	if got := manager.monitorInterfaces["192.0.2.31"]; len(got.addresses) != 1 {
		t.Fatalf("returned routed interface = %#v", got)
	}

	available = false
	manager.checkInterfaces(context.Background(), false)
	assertMonitorNotification(t, notifications, "routed address loss")
	if len(manager.monitorInterfaces) != 0 {
		t.Fatalf("lost-address snapshot = %#v, want empty", manager.monitorInterfaces)
	}
	if got := strings.Count(output.String(), "network interface monitor:"); got != 2 {
		t.Fatalf("monitor error was logged %d times across two outages, want once per outage; output %q", got, output.String())
	}
}

func assertMonitorNotification(t *testing.T, notifications <-chan struct{}, change string) {
	t.Helper()
	select {
	case <-notifications:
	case <-time.After(time.Second):
		t.Fatalf("%s did not notify subscribers", change)
	}
}

func TestNetworkMonitorNotifiesForRoutedInterfaces(t *testing.T) {
	manager := NewNetIfAddrManager(nil)
	fallback := []*NetInterface{{
		Name: "192.0.2.10", Addresses: []string{"192.0.2.10/32"}, Flags: "up|running|multicast",
	}}
	manager.getInterfaces = func(context.Context) ([]*NetInterface, error) {
		return fallback, nil
	}
	notifications := make(chan struct{}, 1)
	if _, err := manager.RegisterNetworkChangeCallback(context.Background(), func() {
		notifications <- struct{}{}
	}); err != nil {
		t.Fatal(err)
	}

	manager.networkMonitorRunning = true
	manager.checkInterfaces(context.Background(), false)
	select {
	case <-notifications:
	default:
		t.Fatal("fallback interface did not trigger the subscriber")
	}
	fallback[0].Name = "192.0.2.11"
	fallback[0].Addresses = []string{"192.0.2.11/32"}
	manager.checkInterfaces(context.Background(), false)
	select {
	case <-notifications:
	default:
		t.Fatal("changed fallback address did not trigger the subscriber")
	}
}

func TestNetworkMonitorLogsMonitorErrorsOnce(t *testing.T) {
	original := log.Writer()
	var output bytes.Buffer
	log.SetOutput(&output)
	defer log.SetOutput(original)

	manager := NewNetIfAddrManager(nil)
	manager.logMonitorError(errors.New("net.Interfaces denied"))
	manager.logMonitorError(errors.New("net.Interfaces denied"))
	if got := strings.Count(output.String(), "network interface monitor:"); got != 1 {
		t.Fatalf("monitor error log count = %d, want 1; output %q", got, output.String())
	}
}

func TestDesktopMonitorPollDetectsAddressChangeWithoutTrigger(t *testing.T) {
	var (
		interfacesMu sync.Mutex
		interfaces   = []*NetInterface{{Name: "eth0", Addresses: []string{"192.0.2.1/24"}, Flags: "up|running"}}
	)
	manager := NewNetIfAddrManager(nil)
	manager.goos = func() string { return "linux" }
	manager.monitorPollInterval = 5 * time.Millisecond
	manager.monitorRegistered = true
	manager.getInterfaces = func(context.Context) ([]*NetInterface, error) {
		interfacesMu.Lock()
		defer interfacesMu.Unlock()
		return append([]*NetInterface(nil), interfaces...), nil
	}
	notifications := make(chan struct{}, 4)
	if _, err := manager.RegisterNetworkChangeCallback(context.Background(), func() {
		notifications <- struct{}{}
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.StartNetworkMonitor(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer manager.StopNetworkMonitor(context.Background())
	assertMonitorNotification(t, notifications, "desktop initial snapshot")

	interfacesMu.Lock()
	interfaces = []*NetInterface{{Name: "eth0", Addresses: []string{"192.0.2.2/24"}, Flags: "up|running"}}
	interfacesMu.Unlock()
	assertMonitorNotification(t, notifications, "desktop address change without an event trigger")
	if got := manager.monitorInterfaces["eth0"].addresses[0]; got != "192.0.2.2/24" {
		t.Fatalf("monitor snapshot address = %s, want 192.0.2.2/24", got)
	}
}

func TestAndroidMonitorDoesNotPoll(t *testing.T) {
	var (
		interfacesMu sync.Mutex
		interfaces   = []*NetInterface{{Name: "wlan0", Addresses: []string{"192.0.2.1/24"}, Flags: "up|running"}}
	)
	manager := NewNetIfAddrManager(nil)
	manager.goos = func() string { return "android" }
	manager.monitorPollInterval = 5 * time.Millisecond
	manager.monitorRegistered = true
	manager.getInterfaces = func(context.Context) ([]*NetInterface, error) {
		interfacesMu.Lock()
		defer interfacesMu.Unlock()
		return append([]*NetInterface(nil), interfaces...), nil
	}
	notifications := make(chan struct{}, 4)
	if _, err := manager.RegisterNetworkChangeCallback(context.Background(), func() {
		notifications <- struct{}{}
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.StartNetworkMonitor(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer manager.StopNetworkMonitor(context.Background())
	assertMonitorNotification(t, notifications, "Android initial snapshot")

	interfacesMu.Lock()
	interfaces = []*NetInterface{{Name: "wlan0", Addresses: []string{"192.0.2.2/24"}, Flags: "up|running"}}
	interfacesMu.Unlock()
	select {
	case <-notifications:
		t.Fatal("Android monitor polled instead of waiting for a network-change event")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestNetworkMonitorChecksImmediatelyAndOnlyOnChange(t *testing.T) {
	interfaces := []*NetInterface{{Name: "test0", Addresses: []string{"192.0.2.1/24"}, Flags: "up|running"}}
	var interfacesMu sync.Mutex
	manager := NewNetIfAddrManager(nil)
	manager.getInterfaces = func(context.Context) ([]*NetInterface, error) {
		interfacesMu.Lock()
		defer interfacesMu.Unlock()
		return interfaces, nil
	}
	var mu sync.Mutex
	calls := 0
	notifications := make(chan struct{}, 4)
	_, err := manager.RegisterNetworkChangeCallback(context.Background(), func() {
		mu.Lock()
		calls++
		mu.Unlock()
		notifications <- struct{}{}
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.StartNetworkMonitor(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notifications:
	case <-time.After(time.Second):
		t.Fatal("startup did not trigger an initial callback")
	}
	manager.asyncioNetworkChange()
	select {
	case <-notifications:
		t.Fatal("unchanged asyncio notification triggered a callback")
	case <-time.After(25 * time.Millisecond):
	}

	interfacesMu.Lock()
	interfaces = []*NetInterface{{Name: "test0", Addresses: []string{"192.0.2.2/24"}, Flags: "up|running"}}
	interfacesMu.Unlock()
	manager.asyncioNetworkChange()
	select {
	case <-notifications:
	case <-time.After(time.Second):
		t.Fatal("changed asyncio notification did not trigger a callback")
	}
	mu.Lock()
	if calls != 2 {
		t.Fatalf("changed interfaces callback count = %d, want 2", calls)
	}
	mu.Unlock()

	interfacesMu.Lock()
	interfaces = []*NetInterface{{Name: "test0", Addresses: []string{"192.0.2.2/24"}, Flags: "up"}}
	interfacesMu.Unlock()
	manager.asyncioNetworkChange()
	select {
	case <-notifications:
	case <-time.After(time.Second):
		t.Fatal("interface running-state change did not trigger a callback")
	}
	mu.Lock()
	if calls != 3 {
		t.Fatalf("running-state callback count = %d, want 3", calls)
	}
	mu.Unlock()

	interfacesMu.Lock()
	interfaces = []*NetInterface{{Name: "test0", Addresses: []string{"192.0.2.2/24"}, Flags: "running"}}
	interfacesMu.Unlock()
	manager.asyncioNetworkChange()
	select {
	case <-notifications:
	case <-time.After(time.Second):
		t.Fatal("interface up-state change did not trigger a callback")
	}
	mu.Lock()
	if calls != 4 {
		t.Fatalf("up-state callback count = %d, want 4", calls)
	}
	mu.Unlock()
	if err := manager.StopNetworkMonitor(context.Background()); err != nil {
		t.Fatal(err)
	}
	manager.asyncioNetworkChange()
	select {
	case <-notifications:
		t.Fatal("asyncio notification after stop triggered a callback")
	case <-time.After(25 * time.Millisecond):
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 4 {
		t.Fatalf("callback after stop increased count to %d, want 4", calls)
	}
}
