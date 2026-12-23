package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/registry"
)

// fakeLookup stands in for the registry.
type fakeLookup struct {
	userID string
	err    error
	calls  int
}

func (f *fakeLookup) LookupUser(token string) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.userID, nil
}

func newTestVerifier(l Lookup, now func() time.Time) *Verifier {
	v := New(l, 5*time.Minute, 7*24*time.Hour)
	v.now = now
	return v
}

func TestVerifyCachesSoTheGridDoesNotHammerTheRegistry(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, func() time.Time { return clock })

	for i := 0; i < 50; i++ {
		got, err := v.Verify("tok")
		if err != nil {
			t.Fatalf("Verify() error = %v", err)
		}
		if got.UserID != "user-1" {
			t.Fatalf("UserID = %q, want user-1", got.UserID)
		}
	}
	// A photo grid fires dozens of thumbnail requests; one registry round trip
	// each would be unusable over the relay.
	if f.calls != 1 {
		t.Errorf("registry calls = %d, want 1 (rest served from cache)", f.calls)
	}
}

func TestVerifyRefreshesAfterCacheTTL(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, func() time.Time { return clock })

	if _, err := v.Verify("tok"); err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	clock = clock.Add(6 * time.Minute)
	if _, err := v.Verify("tok"); err != nil {
		t.Fatalf("Verify() after TTL error = %v", err)
	}
	if f.calls != 2 {
		t.Errorf("registry calls = %d, want 2", f.calls)
	}
}

// The availability requirement: the cloud being down must not lock the user out
// of a library sitting on their own Mac.
func TestVerifyFallsBackToCacheWhenRegistryUnreachable(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, func() time.Time { return clock })

	if _, err := v.Verify("tok"); err != nil {
		t.Fatalf("initial Verify() error = %v", err)
	}

	f.err = errors.New("registry unreachable: dial tcp: no route to host")
	clock = clock.Add(2 * time.Hour) // past cache TTL, inside grace

	got, err := v.Verify("tok")
	if err != nil {
		t.Fatalf("Verify() during outage error = %v, want success from grace", err)
	}
	if got.UserID != "user-1" {
		t.Errorf("UserID = %q, want user-1", got.UserID)
	}
	if !got.FromGrace {
		t.Error("FromGrace = false, want true so the caller can surface degraded auth")
	}
}

func TestVerifyDeniesAfterGraceExpires(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, func() time.Time { return clock })

	if _, err := v.Verify("tok"); err != nil {
		t.Fatalf("initial Verify() error = %v", err)
	}
	f.err = errors.New("registry unreachable")
	clock = clock.Add(8 * 24 * time.Hour) // past the 7-day grace

	if _, err := v.Verify("tok"); err == nil {
		t.Error("Verify() succeeded past the grace window, want failure")
	}
}

// The security-critical distinction: a registry that says "no" must never be
// softened by the offline grace, even for a token it previously accepted.
func TestVerifyNeverGracesAnExplicitRejection(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, func() time.Time { return clock })

	if _, err := v.Verify("tok"); err != nil {
		t.Fatalf("initial Verify() error = %v", err)
	}

	// Account revoked / token invalidated.
	f.err = registry.ErrUnauthorized
	clock = clock.Add(6 * time.Minute) // cache expired, well inside grace

	if _, err := v.Verify("tok"); err == nil {
		t.Fatal("Verify() accepted a token the registry rejected")
	}

	// And the rejection must evict the cache, so a later outage can't resurrect
	// the revoked token through the grace path.
	f.err = errors.New("registry unreachable")
	if _, err := v.Verify("tok"); err == nil {
		t.Error("revoked token came back through the grace path after eviction")
	}
}

func TestVerifyRejectsUnknownTokenWhenRegistryUnreachable(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{err: errors.New("registry unreachable")}
	v := newTestVerifier(f, func() time.Time { return clock })

	if _, err := v.Verify("never-seen"); err == nil {
		t.Error("Verify() accepted an unseen token during an outage")
	}
}

func TestVerifyRejectsEmptyToken(t *testing.T) {
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, time.Now)

	if _, err := v.Verify(""); err == nil {
		t.Error("Verify(\"\") succeeded, want failure")
	}
	if f.calls != 0 {
		t.Errorf("registry calls = %d, want 0 — don't ask about an empty token", f.calls)
	}
}

// Distinct tokens must not share a cache entry.
func TestVerifyKeepsTokensSeparate(t *testing.T) {
	clock := time.Now()
	f := &fakeLookup{userID: "user-1"}
	v := newTestVerifier(f, func() time.Time { return clock })

	if _, err := v.Verify("tok-a"); err != nil {
		t.Fatalf("Verify(a) error = %v", err)
	}
	f.userID = "user-2"
	got, err := v.Verify("tok-b")
	if err != nil {
		t.Fatalf("Verify(b) error = %v", err)
	}
	if got.UserID != "user-2" {
		t.Errorf("UserID = %q, want user-2 — cache keyed too loosely", got.UserID)
	}
	if f.calls != 2 {
		t.Errorf("registry calls = %d, want 2", f.calls)
	}
}
