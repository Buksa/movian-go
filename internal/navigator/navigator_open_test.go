package navigator

import (
	"strings"
	"testing"

	"github.com/czz/movian-go/internal/event"
	propcore "github.com/czz/movian-go/internal/prop"
	"github.com/czz/movian-go/internal/trace"
)

func TestOpenLogsOpeningURL(t *testing.T) {
	pm := propcore.NewPropManager()
	ts := trace.NewTraceSystem(pm)
	var opening []string
	ts.SetPlatformLogger(func(level int, prefix, message string) {
		if level == trace.TRACE_INFO && strings.HasPrefix(prefix, "navigator") {
			opening = append(opening, message)
		}
	})
	ts.Start(t.TempDir(), "navigator-test")
	defer ts.Fini()

	ns := NewNavigatorSystem(pm, nil)
	ns.SetTraceSystem(ts)
	ns.StartNavigator(event.NewEventManager(pm))
	defer ns.Fini()

	ns.Open("trace-test:", "")

	count := 0
	for _, message := range opening {
		if message == "Opening trace-test:" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("Opening trace-test: logged %d times, want once (all navigator lines: %v)", count, opening)
	}
}
