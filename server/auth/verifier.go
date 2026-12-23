// Package auth verifies account tokens on the storage node.
//
// The node has no user database of its own: it asks the registry who a token
// belongs to. Doing that per request would be unusable (a photo grid fires
// dozens of thumbnail requests) and would make a library on the user's own Mac
// unreachable whenever the cloud is down. So verifications are cached, and a
// previously-good token keeps working through an outage for a grace period.
//
// The one thing the grace must never cover is a registry that positively
// rejects a credential — that is a real "no", not an inability to ask.
package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/registry"
)

// Lookup resolves a token to an account id. Implementations must return an
// error wrapping registry.ErrUnauthorized when the credential is rejected, and
// any other error when the registry simply couldn't be reached.
type Lookup interface {
	LookupUser(token string) (userID string, err error)
}

// Result describes a successful verification.
type Result struct {
	UserID string
	// FromGrace is true when the registry was unreachable and this answer came
	// from a cached verification, so callers can surface degraded auth.
	FromGrace bool
}

// Verifier caches token verifications.
type Verifier struct {
	lookup   Lookup
	cacheTTL time.Duration
	graceTTL time.Duration

	mu      sync.Mutex
	entries map[string]*entry
	now     func() time.Time // injectable for tests
}

type entry struct {
	userID     string
	verifiedAt time.Time
}

// New builds a Verifier. cacheTTL is how long a verification is reused before
// re-asking; graceTTL is how long a previously-good token keeps working while
// the registry is unreachable.
func New(lookup Lookup, cacheTTL, graceTTL time.Duration) *Verifier {
	return &Verifier{
		lookup:   lookup,
		cacheTTL: cacheTTL,
		graceTTL: graceTTL,
		entries:  map[string]*entry{},
		now:      time.Now,
	}
}

// NewFromRegistry wires a Verifier to a registry client with the defaults the
// node uses: 5 minute cache, 7 day offline grace.
func NewFromRegistry(c *registry.Client) *Verifier {
	return New(registryLookup{c}, 5*time.Minute, 7*24*time.Hour)
}

type registryLookup struct{ c *registry.Client }

func (r registryLookup) LookupUser(token string) (string, error) {
	me, err := r.c.GetMe(token)
	if err != nil {
		return "", err
	}
	return me.ID, nil
}

// key hashes the token so raw credentials aren't held in memory.
func key(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Verify resolves token to an account, consulting the registry only when there
// is no fresh cached answer.
func (v *Verifier) Verify(token string) (Result, error) {
	if token == "" {
		return Result{}, errors.New("no token")
	}
	k := key(token)
	now := v.now()

	v.mu.Lock()
	cached, hasCached := v.entries[k]
	v.mu.Unlock()

	if hasCached && now.Sub(cached.verifiedAt) < v.cacheTTL {
		return Result{UserID: cached.userID}, nil
	}

	userID, err := v.lookup.LookupUser(token)
	if err == nil {
		v.mu.Lock()
		v.entries[k] = &entry{userID: userID, verifiedAt: now}
		v.mu.Unlock()
		return Result{UserID: userID}, nil
	}

	// A definite rejection: drop any cached answer so it can't come back
	// through the grace path once the registry goes quiet.
	if errors.Is(err, registry.ErrUnauthorized) {
		v.mu.Lock()
		delete(v.entries, k)
		v.mu.Unlock()
		return Result{}, fmt.Errorf("token rejected: %w", err)
	}

	// Registry unreachable — fall back to a previous verification if it is
	// still inside the grace window.
	if hasCached && now.Sub(cached.verifiedAt) < v.graceTTL {
		return Result{UserID: cached.userID, FromGrace: true}, nil
	}
	return Result{}, fmt.Errorf("cannot verify token: %w", err)
}
