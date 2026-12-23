package model

import "time"

// RelayCert is the node's latest look at the TLS certificate phones see on the
// relay (中转) when they back up away from home. The desktop and the phone
// read it from /api/system/status to warn before the certificate lapses.
type RelayCert struct {
	// Level is "ok" (more than 14 days left), "soon" (14 days or fewer),
	// "bad" (expired or otherwise invalid) or "unknown" (not checked yet, or
	// the relay could not be reached — the Mac may just be offline).
	Level string `json:"level"`
	// Host is the host:port checked.
	Host      string     `json:"host"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// NotAfter and DaysLeft describe the relay's own (leaf) certificate,
	// whenever the relay presented one, valid or not.
	NotAfter *time.Time `json:"not_after,omitempty"`
	DaysLeft *int       `json:"days_left,omitempty"`
	// Error is a fixed category, never the TLS library's text: expired,
	// not_yet_valid, hostname_mismatch, untrusted, unreachable or other.
	Error string `json:"error,omitempty"`
}
