package wechat

import (
	"testing"
	"time"
)

func TestWatchStateSyncsAfterQuiet(t *testing.T) {
	t0 := time.Unix(1000, 0)
	w := &watchState{settle: 1500 * time.Millisecond, maxWait: 5 * time.Second, every: 30 * time.Second,
		last: "a", lastSynced: t0}
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

	if w.tick(at(1000), "a") {
		t.Fatal("synced with nothing changed")
	}
	if w.tick(at(2000), "b") {
		t.Fatal("synced while WeChat is writing")
	}
	if w.tick(at(3000), "b") {
		t.Fatal("synced before settle")
	}
	if !w.tick(at(4000), "b") {
		t.Fatal("did not sync after settle")
	}
	if w.tick(at(5000), "b") {
		t.Fatal("synced again with nothing new")
	}
}

func TestWatchStateMaxWait(t *testing.T) {
	t0 := time.Unix(1000, 0)
	w := &watchState{settle: 1500 * time.Millisecond, maxWait: 5 * time.Second, every: 30 * time.Second,
		last: "0", lastSynced: t0}
	synced := -1
	for s := 1; s <= 10; s++ { // a change every second, never quiet
		if w.tick(t0.Add(time.Duration(s)*time.Second), string(rune('0'+s))) && synced < 0 {
			synced = s
		}
	}
	if synced != 6 {
		t.Fatalf("first sync at %ds, want 6s (5s after the first change)", synced)
	}
}

func TestWatchStateSafetyNet(t *testing.T) {
	t0 := time.Unix(1000, 0)
	w := &watchState{settle: time.Second, maxWait: 5 * time.Second, every: 30 * time.Second,
		last: "a", lastSynced: t0}
	if w.tick(t0.Add(29*time.Second), "a") {
		t.Fatal("synced before every")
	}
	if !w.tick(t0.Add(30*time.Second), "a") {
		t.Fatal("no sync after every")
	}
}
