package navigator

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/czz/movian-go/internal/event"
	propcore "github.com/czz/movian-go/internal/prop"
	"github.com/czz/movian-go/internal/trace"
)

func newReloadTestNavigator(t *testing.T) (*NavigatorSystem, *Navigator, <-chan string, <-chan string) {
	t.Helper()
	pm := propcore.NewPropManager()
	ts := trace.NewTraceSystem(pm)
	ts.SetLevel(trace.TRACE_DEBUG)
	reloads := make(chan string, 8)
	panicLogs := make(chan string, 8)
	ts.SetPlatformLogger(func(_ int, prefix, message string) {
		switch {
		case strings.HasPrefix(message, "Reloading "):
			reloads <- strings.TrimPrefix(message, "Reloading ")
		case strings.Contains(message, "panic in development-plugin reload:"):
			panicLogs <- message
		}
	})
	ts.Start(t.TempDir(), "navigator-reload-test")
	ns := NewNavigatorSystem(pm, nil)
	ns.SetTraceSystem(ts)
	ns.StartNavigator(event.NewEventManager(pm))
	t.Cleanup(func() {
		ns.Fini()
		ts.Fini()
	})
	return ns, ns.DefaultNavigator(), reloads, panicLogs
}

func reloadDataEvent() *event.Event {
	return &event.Event{
		Type:    event.EVENT_ACTION_VECTOR,
		Actions: []event.ActionType{event.ACTION_RELOAD_DATA},
	}
}

func TestReloadDataReturnsWhileDevPluginReloadsAndReloadsPageAfterward(t *testing.T) {
	ns, nav, pageReloads, _ := newReloadTestNavigator(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releasePlugin := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releasePlugin()
		ns.reloadWG.Wait()
	})
	ns.SetDevPluginReloader(func() {
		close(entered)
		<-release
	})

	returned := make(chan struct{})
	go func() {
		ns.processNavEvent(nav, reloadDataEvent())
		close(returned)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("plugin reload did not start")
	}
	select {
	case <-returned:
	case <-time.After(time.Second):
		releasePlugin()
		<-returned
		t.Fatal("reload-data handler waited for the plugin reload")
	}
	select {
	case got := <-pageReloads:
		t.Fatalf("page reloaded before plugin reload completed: %s", got)
	default:
	}

	releasePlugin()
	select {
	case <-pageReloads:
	case <-time.After(time.Second):
		t.Fatal("page did not reload after plugin reload completed")
	}
}

func TestReloadDataDoesNotReloadPageNavigatedAwayDuringPluginReload(t *testing.T) {
	ns, nav, pageReloads, _ := newReloadTestNavigator(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releasePlugin := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releasePlugin()
		ns.reloadWG.Wait()
	})
	ns.SetDevPluginReloader(func() {
		close(entered)
		<-release
	})

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("plugin reload did not start")
	}
	ns.OpenFull("page:reload-test-new-page", "", nil, nil, "", "")
	releasePlugin()
	ns.reloadWG.Wait()
	select {
	case got := <-pageReloads:
		t.Fatalf("reloaded stale page after navigation: %s", got)
	default:
	}
}

func TestReloadDataSerializesQuickRequestsAndPreservesFinalReload(t *testing.T) {
	ns, nav, pageReloads, _ := newReloadTestNavigator(t)
	entered := make(chan int, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releaseAll()
		ns.reloadWG.Wait()
	})
	var calls atomic.Int32
	ns.SetDevPluginReloader(func() {
		entered <- int(calls.Add(1))
		<-release
	})

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case n := <-entered:
		if n != 1 {
			t.Fatalf("first plugin reload numbered %d, want 1", n)
		}
	case <-time.After(time.Second):
		t.Fatal("first plugin reload did not start")
	}

	returned := make(chan struct{})
	go func() {
		ns.processNavEvent(nav, reloadDataEvent())
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("second reload-data handler waited for the first plugin reload")
	}
	select {
	case n := <-entered:
		releaseAll()
		t.Fatalf("overlapping plugin reload %d started before first completed", n)
	case <-time.After(50 * time.Millisecond):
	}

	releaseAll()
	select {
	case n := <-entered:
		if n != 2 {
			t.Fatalf("second plugin reload numbered %d, want 2", n)
		}
	case <-time.After(time.Second):
		t.Fatal("second request was lost")
	}
	for range 2 {
		select {
		case <-pageReloads:
		case <-time.After(time.Second):
			t.Fatal("a completed plugin reload did not reload the page")
		}
	}
}

func TestReloadDataSerializesDevPluginReloadsAcrossNavigators(t *testing.T) {
	ns, first, pageReloads, _ := newReloadTestNavigator(t)
	second := ns.Spawn(ns.propMgr)
	entered := make(chan int, 2)
	release := make(chan struct{})
	var once sync.Once
	releaseAll := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releaseAll()
		ns.reloadWG.Wait()
	})
	var calls atomic.Int32
	ns.SetDevPluginReloader(func() {
		entered <- int(calls.Add(1))
		<-release
	})

	ns.processNavEvent(first, reloadDataEvent())
	select {
	case n := <-entered:
		if n != 1 {
			t.Fatalf("first plugin reload numbered %d, want 1", n)
		}
	case <-time.After(time.Second):
		t.Fatal("first plugin reload did not start")
	}
	ns.processNavEvent(second, reloadDataEvent())
	select {
	case n := <-entered:
		releaseAll()
		t.Fatalf("overlapping cross-navigator plugin reload %d started", n)
	case <-time.After(50 * time.Millisecond):
	}

	releaseAll()
	select {
	case n := <-entered:
		if n != 2 {
			t.Fatalf("second plugin reload numbered %d, want 2", n)
		}
	case <-time.After(time.Second):
		t.Fatal("second navigator reload request was lost")
	}
	ns.reloadWG.Wait()
	for range 2 {
		select {
		case <-pageReloads:
		case <-time.After(time.Second):
			t.Fatal("one navigator page did not reload after its plugin reload")
		}
	}
}

func TestFiniReturnsWhileDevPluginReloadIsBlockedAndLateWorkerSkipsPage(t *testing.T) {
	ns, nav, pageReloads, _ := newReloadTestNavigator(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releasePlugin := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releasePlugin()
		ns.reloadWG.Wait()
	})
	ns.SetDevPluginReloader(func() {
		close(entered)
		<-release
	})

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("plugin reload did not start")
	}

	finiDone := make(chan struct{})
	go func() {
		ns.Fini()
		close(finiDone)
	}()
	select {
	case <-finiDone:
	case <-time.After(time.Second):
		releasePlugin()
		<-finiDone
		t.Fatal("navigator shutdown waited for the blocked plugin reload")
	}
	releasePlugin()
	workerDone := make(chan struct{})
	go func() {
		ns.reloadWG.Wait()
		close(workerDone)
	}()
	select {
	case <-workerDone:
	case <-time.After(time.Second):
		t.Fatal("reload worker did not finish after plugin release")
	}
	select {
	case got := <-pageReloads:
		t.Fatalf("late worker reloaded page after navigator shutdown: %s", got)
	default:
	}
}

func TestReloadDataWithoutDevPluginReloadsPageImmediately(t *testing.T) {
	ns, nav, pageReloads, _ := newReloadTestNavigator(t)
	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case <-pageReloads:
	default:
		t.Fatal("page reload was deferred without a development-plugin reloader")
	}
}

func TestReloadDataRecoversFromDevPluginPanic(t *testing.T) {
	ns, nav, pageReloads, panicLogs := newReloadTestNavigator(t)
	var calls atomic.Int32
	reloaded := make(chan struct{}, 1)
	ns.SetDevPluginReloader(func() {
		if calls.Add(1) == 1 {
			panic("test: plugin reload panic")
		}
		reloaded <- struct{}{}
	})

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case message := <-panicLogs:
		if !strings.Contains(message, "test: plugin reload panic") {
			t.Fatalf("panic log did not include panic value: %q", message)
		}
	case <-time.After(time.Second):
		t.Fatal("plugin reload panic was not logged")
	}
	ns.reloadWG.Wait()

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case <-reloaded:
	case <-time.After(time.Second):
		t.Fatal("subsequent plugin reload did not run after panic")
	}
	select {
	case <-pageReloads:
	case <-time.After(time.Second):
		t.Fatal("page did not reload after the subsequent plugin reload")
	}
}

func TestFiniStopsReloadBeforeNavigatorTeardown(t *testing.T) {
	ns, nav, pageReloads, _ := newReloadTestNavigator(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releasePlugin := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releasePlugin()
		ns.reloadWG.Wait()
	})
	ns.SetDevPluginReloader(func() {
		close(entered)
		<-release
	})

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("plugin reload did not start")
	}

	ns.navMutex.Lock()
	keepLock := true
	defer func() {
		if keepLock {
			ns.navMutex.Unlock()
		}
	}()
	finiDone := make(chan struct{})
	go func() {
		ns.Fini()
		close(finiDone)
	}()
	for !ns.reloadStopped.Load() {
		runtime.Gosched()
	}

	releasePlugin()
	ns.reloadWG.Wait()
	select {
	case got := <-pageReloads:
		t.Fatalf("page reloaded after shutdown started: %s", got)
	default:
	}

	ns.navMutex.Unlock()
	keepLock = false
	select {
	case <-finiDone:
	case <-time.After(time.Second):
		t.Fatal("navigator Fini did not finish after releasing navMutex")
	}
}

func TestReloadDataQueuedAtFiniLoadsNothing(t *testing.T) {
	ns, nav, _, _ := newReloadTestNavigator(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	ns.SetDevPluginReloader(func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
	})

	ns.processNavEvent(nav, reloadDataEvent())
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first plugin reload did not start")
	}
	ns.processNavEvent(nav, reloadDataEvent())

	ns.Fini()
	close(release)
	ns.reloadWG.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("queued plugin load ran after Fini: got %d plugin loads, want 1", got)
	}
}

func TestReloadDataDoesNotReloadDevPluginsWithoutCurrentPage(t *testing.T) {
	called := false
	ns := &NavigatorSystem{
		reloadDevPlugins: func() { called = true },
	}
	ns.processNavEvent(&Navigator{}, reloadDataEvent())
	if called {
		t.Fatal("reload-data reloaded development plugins without a current page")
	}
}
