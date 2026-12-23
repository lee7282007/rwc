package transcribe

import (
	"context"
	"strings"
	"testing"

	asr "github.com/lee7282007/rwc/server/transcribe"
)

func TestTheSwitchIsThePlugins(t *testing.T) {
	t.Cleanup(func() { asr.SetEnabled(true) })
	p := New(nil, []string{"whisper-cli"})
	if asr.Enabled() {
		t.Fatal("on before the plugin started")
	}
	if err := p.Start(context.Background(), nil); err != nil || !asr.Enabled() {
		t.Fatalf("start: %v, on %v", err, asr.Enabled())
	}
	if h := p.Health(); h.Status != "degraded" || !strings.Contains(h.Detail, "whisper-cli") {
		t.Fatalf("health without whisper: %+v", h)
	}
	if err := p.Stop(context.Background()); err != nil || asr.Enabled() {
		t.Fatalf("stop: %v, on %v", err, asr.Enabled())
	}
}
