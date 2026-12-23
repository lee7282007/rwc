package wechat

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Syncing as soon as WeChat writes: rather than a pass every 30 seconds,
// RunWatching looks at the databases' change stamps every second (a stat
// of a few files, nothing read) and syncs once WeChat has stopped writing
// for a moment, so a new message is in rwc about two seconds after it
// arrives. A pass every `every` stays as a safety net.

// watchState decides when to sync, given what the stamps looked like.
type watchState struct {
	settle  time.Duration // quiet time after the last change before syncing
	maxWait time.Duration // sync anyway this long after the first change
	every   time.Duration // and at least this often

	last       string
	pending    bool
	firstSeen  time.Time
	lastSeen   time.Time
	lastSynced time.Time
}

// tick takes the current stamp and says whether to sync now.
func (w *watchState) tick(now time.Time, stamp string) bool {
	if stamp != w.last {
		w.last = stamp
		if !w.pending {
			w.pending, w.firstSeen = true, now
		}
		w.lastSeen = now
	}
	switch {
	case w.pending && (now.Sub(w.lastSeen) >= w.settle || now.Sub(w.firstSeen) >= w.maxWait):
	case now.Sub(w.lastSynced) >= w.every:
	default:
		return false
	}
	w.pending = false
	w.lastSynced = now
	return true
}

// sourceStamp sums up the change stamps of the databases a pass reads.
func (s *Syncer) sourceStamp() string {
	dbs, err := ListDBs(s.acct)
	if err != nil {
		return "error: " + err.Error()
	}
	var b strings.Builder
	for _, ref := range dbs {
		t, n := ref.stamp()
		fmt.Fprintf(&b, "%s %d %d\n", ref.RelPath, t, n)
	}
	return b.String()
}

// RunWatching syncs at once, then whenever the databases change (after
// settle of quiet, or maxWait after the first change), and at least every
// `every`, until ctx is cancelled.
func (s *Syncer) RunWatching(ctx context.Context, look, settle, maxWait, every time.Duration) {
	w := &watchState{settle: settle, maxWait: maxWait, every: every}
	w.last = s.sourceStamp()
	s.safeSync(ctx)
	w.lastSynced = time.Now()
	tick := time.NewTicker(look)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if w.tick(now, s.sourceStamp()) {
				s.safeSync(ctx)
				// What the pass itself saw is synced; a change made while it
				// ran shows as a new stamp on the next look.
			}
		}
	}
}
