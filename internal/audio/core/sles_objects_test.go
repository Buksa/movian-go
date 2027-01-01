package core

import (
	"slices"
	"testing"
)

type testSles = slesObjects[string, string, string, string, string]

func fullSles() testSles {
	return testSles{engine: "engine", mixer: "mixer", eif: "eif",
		player: "player", pif: "pif", vif: "vif", bif: "bif"}
}

// A track switch drops the player and creates a new one from the engine
// interface, which must therefore survive.
func TestSlesDropPlayerKeepsEngineInterface(t *testing.T) {
	s, destroyed := fullSles(), []string{}
	destroy := func(o string) { destroyed = append(destroyed, o) }
	s.dropPlayer(destroy)
	s.dropPlayer(destroy)

	if want := (testSles{engine: "engine", mixer: "mixer", eif: "eif"}); s != want {
		t.Fatalf("after dropping the player: %+v", s)
	}
	if !slices.Equal(destroyed, []string{"player"}) {
		t.Fatalf("destroyed %v", destroyed)
	}
}

func TestSlesCloseLeavesNothing(t *testing.T) {
	s, destroyed := fullSles(), []string{}
	s.close(func(o string) { destroyed = append(destroyed, o) })

	if s != (testSles{}) || !slices.Equal(destroyed, []string{"player", "mixer", "engine"}) {
		t.Fatalf("left %+v, destroyed %v", s, destroyed)
	}
}
