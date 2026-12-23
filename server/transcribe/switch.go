package transcribe

import (
	"context"
	"sync"
)

// The node's one switch for speech-to-text, the 录音转写 plugin's: the photo
// library's videos and recordings and WeChat's voice messages alike. Off,
// nothing new is queued, what is queued is dropped for the next backfill,
// and the job running is stopped without counting as a failed attempt.
// It is on until something turns it off, so code without the plugin (the
// tests, a server) behaves as before.
var sw = struct {
	sync.Mutex
	on     bool
	ctx    context.Context
	cancel context.CancelFunc
}{on: true}

func init() { sw.ctx, sw.cancel = context.WithCancel(context.Background()) }

// SetEnabled switches speech-to-text on or off.
func SetEnabled(on bool) {
	sw.Lock()
	defer sw.Unlock()
	if on == sw.on {
		return
	}
	sw.on = on
	if on {
		sw.ctx, sw.cancel = context.WithCancel(context.Background())
	} else {
		sw.cancel()
	}
}

// Enabled reports whether speech-to-text is on.
func Enabled() bool {
	sw.Lock()
	defer sw.Unlock()
	return sw.on
}

// switchContext ends when speech-to-text is switched off.
func switchContext() context.Context {
	sw.Lock()
	defer sw.Unlock()
	return sw.ctx
}
