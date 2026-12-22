package plugins

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/czz/movian-go/internal/gconf"
	propcore "github.com/czz/movian-go/internal/prop"
	settingscore "github.com/czz/movian-go/internal/settings"
	"github.com/czz/movian-go/internal/trace"
)

func TestStartRegistersDevPluginForReload(t *testing.T) {
	pluginDir := t.TempDir()
	manifest := `{"type":"views","id":"reload_test","title":"Reload test"}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	propManager := propcore.NewPropManager()
	pm := NewPluginManager(nil, nil, nil)
	pm.SetPropManager(propManager)
	pm.SetSettingsManager(settingscore.NewSettingsManager(propManager))
	pm.SetGconf(&gconf.T{})
	pm.SetTraceSystem(trace.NewTraceSystem(propManager))

	if err := Start(context.Background(), pm, []string{pluginDir}); err != nil {
		t.Fatal(err)
	}
	if len(pm.devPlugins) != 1 || pm.devPlugins[0] != pluginDir {
		t.Fatalf("Start devPlugins = %v, want [%s]", pm.devPlugins, pluginDir)
	}
	if err := pm.LoadPlugin(pluginDir, "dev", PluginLoadForce|PluginLoadDebug); err != nil {
		t.Fatalf("initial dev plugin load: %v", err)
	}

	pl := pm.FindPlugin("reload_test@dev")
	if pl == nil || !pl.Loaded {
		t.Fatal("initial load did not leave the dev plugin loaded")
	}
	unloads := 0
	pl.Unload = func(*Plugin) { unloads++ }

	if err := ReloadDevPlugin(context.Background(), pm); err != nil {
		t.Fatalf("reload dev plugin: %v", err)
	}
	if unloads != 1 || !pl.Loaded {
		t.Fatalf("reload unload count = %d, loaded = %t; want one forced reload", unloads, pl.Loaded)
	}
}
