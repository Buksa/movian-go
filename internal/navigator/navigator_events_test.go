package navigator

import (
	"testing"

	"github.com/czz/movian-go/internal/event"
)

func TestReloadDataReloadsDevPluginsBeforePage(t *testing.T) {
	called := false
	nav := &Navigator{current: &NavPage{}}
	ns := &NavigatorSystem{
		reloadDevPlugins: func() {
			called = true
			if !nav.mutex.TryLock() {
				t.Fatal("development plugin reload ran while navigator was locked")
			}
			nav.mutex.Unlock()
		},
	}
	ns.processNavEvent(nav, &event.Event{
		Type:    event.EVENT_ACTION_VECTOR,
		Actions: []event.ActionType{event.ACTION_RELOAD_DATA},
	})

	if !called {
		t.Fatal("reload-data did not reload development plugins")
	}
}

func TestReloadDataDoesNotReloadDevPluginsWithoutCurrentPage(t *testing.T) {
	called := false
	ns := &NavigatorSystem{
		reloadDevPlugins: func() { called = true },
	}
	ns.processNavEvent(&Navigator{}, &event.Event{
		Type:    event.EVENT_ACTION_VECTOR,
		Actions: []event.ActionType{event.ACTION_RELOAD_DATA},
	})

	if called {
		t.Fatal("reload-data reloaded development plugins without a current page")
	}
}
