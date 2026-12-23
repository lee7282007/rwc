package wechat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
)

// withWrongKeys makes decrypt refuse the given databases the way a stale key
// does (the page-1 HMAC check fails).
func (fx *syncFixture) withWrongKeys(rels ...string) {
	wrong := map[string]bool{}
	for _, r := range rels {
		wrong[r] = true
	}
	fx.syncer.decryptFn = func(srcAbs, key, outPath string) error {
		for r := range wrong {
			if strings.HasSuffix(srcAbs, r) {
				return fmt.Errorf("verify: %w", ErrBadKey)
			}
		}
		return copyFile(fx.plainSrc, outPath)
	}
}

// captureLog collects what the package logs for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	return &buf
}

func TestKeysUnknownBeforeFirstPass(t *testing.T) {
	fx := newSyncFixture(t)
	if _, known := fx.syncer.Keys(); known {
		t.Fatal("key state known before any sync pass")
	}
}

func TestKeysOKAfterCleanPass(t *testing.T) {
	fx := newSyncFixture(t)
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ks, known := fx.syncer.Keys()
	if !known || ks.State != KeysOK || ks.DBsFailing != 0 || ks.Since.IsZero() {
		t.Fatalf("keys = %+v (known %v), want ok with nothing failing", ks, known)
	}
}

func TestKeysMissingFromErrNoKey(t *testing.T) {
	fx := newSyncFixture(t)
	fx.badKeys["message/message_0.db"] = true
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ks, _ := fx.syncer.Keys()
	if ks.State != KeysMissing || ks.DBsFailing != 1 {
		t.Fatalf("keys = %+v, want missing with 1 failing", ks)
	}
}

func TestKeysBadFromHMACFailure(t *testing.T) {
	fx := newSyncFixture(t)
	fx.withWrongKeys("contact/contact.db", "session/session.db", "message/message_0.db")
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ks, _ := fx.syncer.Keys()
	if ks.State != KeysBad || ks.DBsFailing != 3 {
		t.Fatalf("keys = %+v, want bad with 3 failing", ks)
	}
}

// A stale key outweighs a missing one: both need the same refresh, and bad
// says the keys were there once.
func TestKeysBadOutranksMissing(t *testing.T) {
	fx := newSyncFixture(t)
	fx.badKeys["contact/contact.db"] = true
	fx.withWrongKeys("message/message_0.db")
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ks, _ := fx.syncer.Keys()
	if ks.State != KeysBad || ks.DBsFailing != 2 {
		t.Fatalf("keys = %+v, want bad with 2 failing", ks)
	}
}

// Failed databases keep retrying; once a pass decrypts them all, the state
// goes back to ok.
func TestKeysRecoverAfterRefresh(t *testing.T) {
	fx := newSyncFixture(t)
	fx.withWrongKeys("message/message_0.db")
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ks, _ := fx.syncer.Keys(); ks.State != KeysBad {
		t.Fatalf("keys = %+v, want bad", ks)
	}
	fx.withWrongKeys() // the refresh stored fresh keys
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ks, _ := fx.syncer.Keys()
	if ks.State != KeysOK || ks.DBsFailing != 0 {
		t.Fatalf("keys = %+v, want ok after the refresh", ks)
	}
}

// since marks when the state was entered; it does not move while the state
// holds, even if the number of failing databases changes.
func TestKeysSinceStaysWhileStateHolds(t *testing.T) {
	fx := newSyncFixture(t)
	fx.withWrongKeys("message/message_0.db")
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	first, _ := fx.syncer.Keys()
	fx.syncer.mu.Lock()
	fx.syncer.keys.Since = first.Since.Add(-3600e9)
	fx.syncer.mu.Unlock()
	fx.touchSource(t, "contact/contact.db")
	fx.withWrongKeys("message/message_0.db", "contact/contact.db")
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ks, _ := fx.syncer.Keys()
	if ks.State != KeysBad || ks.DBsFailing != 2 || !ks.Since.Equal(first.Since.Add(-3600e9)) {
		t.Fatalf("keys = %+v, want bad, 2 failing, since unchanged", ks)
	}
}

// Errors that are not about keys (a copy failure, a read error) say nothing
// about the keys: the state stays as it was.
func TestKeysUnchangedByOtherErrors(t *testing.T) {
	fx := newSyncFixture(t)
	fx.withWrongKeys("message/message_0.db")
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	fx.syncer.decryptFn = func(srcAbs, key, outPath string) error {
		if strings.HasSuffix(srcAbs, "message/message_0.db") {
			return errors.New("copy: input/output error")
		}
		return copyFile(fx.plainSrc, outPath)
	}
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ks, _ := fx.syncer.Keys(); ks.State != KeysBad {
		t.Fatalf("keys = %+v, want still bad", ks)
	}
}

// The node logs a state change once, not on every 3-minute retry, and never
// logs on the first ok.
func TestKeysLogOncePerChange(t *testing.T) {
	buf := captureLog(t)
	fx := newSyncFixture(t)
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "keys") {
		t.Fatalf("first ok logged: %q", buf.String())
	}
	for _, rel := range []string{"contact/contact.db", "session/session.db", "message/message_0.db"} {
		fx.touchSource(t, rel)
	}
	fx.withWrongKeys("contact/contact.db", "session/session.db", "message/message_0.db")
	for i := 0; i < 3; i++ {
		if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	want := "wechat: keys bad (3 databases); waiting for a key refresh"
	if n := strings.Count(buf.String(), want); n != 1 {
		t.Fatalf("logged %q %d times, want once; log:\n%s", want, n, buf.String())
	}
	fx.withWrongKeys()
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "wechat: keys ok"); n != 1 {
		t.Fatalf("recovery logged %d times, want once; log:\n%s", n, buf.String())
	}
}

func TestKeysLogMissingSingular(t *testing.T) {
	buf := captureLog(t)
	fx := newSyncFixture(t)
	fx.badKeys["message/message_0.db"] = true
	if _, err := fx.syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := "wechat: keys missing (1 database); waiting for a key refresh"; !strings.Contains(buf.String(), want) {
		t.Fatalf("log = %q, want %q", buf.String(), want)
	}
}
