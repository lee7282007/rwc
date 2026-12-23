package wechat

import (
	"errors"
	"log"
	"time"
)

// KeyState says whether the stored database keys still decrypt WeChat's
// databases. After WeChat is reinstalled or the account logs in again, every
// database gets a new key and the desktop app asks the owner to refresh them.
type KeyState string

const (
	// KeysOK: the latest pass decrypted every database it tried.
	KeysOK KeyState = "ok"
	// KeysMissing: some database has no stored key (ErrNoKey).
	KeysMissing KeyState = "missing"
	// KeysBad: some stored key failed the page-1 HMAC check (ErrBadKey).
	KeysBad KeyState = "bad"
)

// KeysStatus is the key state, when it was entered, and how many source
// databases failed for want of a working key in the latest pass.
type KeysStatus struct {
	State      KeyState
	Since      time.Time
	DBsFailing int
}

// keyFailure classifies a per-database sync error: KeysBad, KeysMissing, or
// "" when the error is not about the key.
func keyFailure(err error) KeyState {
	switch {
	case errors.Is(err, ErrBadKey):
		return KeysBad
	case errors.Is(err, ErrNoKey):
		return KeysMissing
	}
	return ""
}

// Keys returns the key state; known is false until a pass has said anything
// about the keys.
func (s *Syncer) Keys() (ks KeysStatus, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys, s.keys.State != ""
}

// keyPass tallies one pass's per-database outcomes.
type keyPass struct {
	bad, missing, other int
}

func (p *keyPass) record(err error) {
	switch keyFailure(err) {
	case KeysBad:
		p.bad++
	case KeysMissing:
		p.missing++
	default:
		p.other++
	}
}

// updateKeys folds a finished pass into the key state. Failed databases keep
// their old sync state and are retried every pass, so a pass with no key
// failures and no other failures means every source database decrypts. A pass
// whose only failures are not about keys leaves the state as it was. Each
// change of state is logged once.
func (s *Syncer) updateKeys(p keyPass, now time.Time) {
	var next KeyState
	failing := p.bad + p.missing
	switch {
	case p.bad > 0:
		next = KeysBad
	case p.missing > 0:
		next = KeysMissing
	case p.other == 0:
		next = KeysOK
	default:
		return
	}

	s.mu.Lock()
	prev := s.keys.State
	if next != prev {
		s.keys.Since = now
	}
	s.keys.State = next
	s.keys.DBsFailing = failing
	s.mu.Unlock()

	if next == prev {
		return
	}
	switch next {
	case KeysOK:
		if prev != "" {
			log.Printf("wechat: keys ok; chat sync resumed")
		}
	default:
		noun := "databases"
		if failing == 1 {
			noun = "database"
		}
		log.Printf("wechat: keys %s (%d %s); waiting for a key refresh", next, failing, noun)
	}
}
