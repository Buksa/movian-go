package httpcontrol

import (
	"testing"

	"github.com/czz/movian-go/internal/event"
	httpnet "github.com/czz/movian-go/internal/networking/http"
	propcore "github.com/czz/movian-go/internal/prop"
)

func TestActionRoutesReloadDataToUIWithoutKeypress(t *testing.T) {
	em := event.NewEventManager(propcore.NewPropManager())
	var received, keypress bool
	em.SetUIInjector(func(e *event.Event) {
		received = e.IsAction(event.ACTION_RELOAD_DATA)
		keypress = e.Flags&event.EventKeypress != 0
		e.Release()
	})

	h := NewHTTPControlHandler(em, "", "", "", "", "", "")
	if status := h.Action(nil, "ReloadData", nil, httpnet.HTTPCmd(0)); status != 200 {
		t.Fatalf("Action status = %d, want 200", status)
	}
	if !received {
		t.Fatal("ReloadData was not sent through the UI injector")
	}
	if keypress {
		t.Fatal("ReloadData was incorrectly marked as a keypress")
	}
}
