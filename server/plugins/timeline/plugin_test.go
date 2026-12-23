package timeline

import (
	"context"
	"testing"

	"github.com/lee7282007/rwc/server/pluginhost"
)

func TestTheHooksAreItsLife(t *testing.T) {
	var started, stopped bool
	p := New(pluginhost.Hooks{
		Start:  func(context.Context) error { started = true; return nil },
		Stop:   func(context.Context) error { stopped = true; return nil },
		Health: func() pluginhost.Health { return pluginhost.Health{Status: "degraded"} },
	})
	if p.ID() != ID || p.Manifest().Name == "" {
		t.Fatalf("%s: %+v", p.ID(), p.Manifest())
	}
	if err := p.Start(context.Background(), nil); err != nil || !started {
		t.Fatalf("start: %v", err)
	}
	if p.Health().Status != "degraded" {
		t.Fatal("health is not the hook's")
	}
	if err := p.Stop(context.Background()); err != nil || !stopped {
		t.Fatalf("stop: %v", err)
	}
}
