package config

import "testing"

// A plugin's switch is its default until touched, and is saved under
// "plugins".
func TestPluginSwitchesRoundTrip(t *testing.T) {
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	cfg := &Config{Port: DefaultPort}
	if !cfg.PluginEnabled("timeline", true) || cfg.PluginEnabled("rustdesk", false) {
		t.Fatal("an untouched switch is not its default")
	}
	cfg.SetPluginEnabled("timeline", false)
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	saved, err := Peek()
	if err != nil {
		t.Fatal(err)
	}
	if saved.PluginEnabled("timeline", true) {
		t.Fatal("the saved switch reads back on")
	}
	if !saved.PluginEnabled("rustdesk", true) {
		t.Fatal("an untouched switch changed")
	}
}
