package database

import (
	"errors"
	"strings"
	"time"
)

// A pending invitation to a storage node, held against a phone number until
// that number registers.
//
// Without this, sharing only worked in the unnatural order: the owner had to
// wait for family to install the app and register before they could grant them
// anything, and an attempt made too early failed leaving no trace. In practice
// the owner decides to share first and tells people to install afterwards.
type NodeInvite struct {
	NodeID    string    `json:"node_id"`
	Phone     string    `json:"phone"`
	InvitedBy string    `json:"invited_by"`
	CreatedAt time.Time `json:"created_at"`
}

// ErrInvalidPhone is returned for a number with no digits in it. Storing one
// would leave an entry in the owner's list that can never match anybody.
var ErrInvalidPhone = errors.New("phone number has no digits")

func (db *DB) migrateNodeInvites() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS node_invites (
			node_id    TEXT NOT NULL,
			phone      TEXT NOT NULL,
			invited_by TEXT NOT NULL,
			created_at DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (node_id, phone)
		);
		CREATE INDEX IF NOT EXISTS idx_node_invites_phone ON node_invites(phone);
	`)
	return err
}

// NormalizePhone reduces a number to comparable digits.
//
// The owner types the number from memory — with spaces, dashes, or a +86 — and
// the member registers with whatever their handset shows. Both have to reach
// the same key or the invite silently never matches.
func NormalizePhone(phone string) string {
	var digits strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	s := digits.String()
	// Mainland numbers are 11 digits; a country code in front is the same
	// person. Trimming it here means "+86 138…" and "138…" are one invite.
	if len(s) == 13 && strings.HasPrefix(s, "86") {
		s = s[2:]
	}
	return s
}

// InviteNodeMember records that a phone number should get access to a node once
// it registers. Re-inviting the same number is a no-op rather than a duplicate.
func (db *DB) InviteNodeMember(nodeID, phone, invitedBy string) error {
	normalized := NormalizePhone(phone)
	if normalized == "" {
		return ErrInvalidPhone
	}
	_, err := db.conn.Exec(`
		INSERT INTO node_invites (node_id, phone, invited_by) VALUES (?, ?, ?)
		ON CONFLICT(node_id, phone) DO NOTHING`, nodeID, normalized, invitedBy)
	return err
}

// CancelNodeInvite withdraws a pending invitation.
func (db *DB) CancelNodeInvite(nodeID, phone string) error {
	_, err := db.conn.Exec(
		`DELETE FROM node_invites WHERE node_id = ? AND phone = ?`,
		nodeID, NormalizePhone(phone))
	return err
}

// ListNodeInvites returns the invitations still waiting on this node, oldest
// first, so the owner can see who has been asked but hasn't arrived.
func (db *DB) ListNodeInvites(nodeID string) ([]*NodeInvite, error) {
	rows, err := db.conn.Query(`
		SELECT node_id, phone, invited_by, created_at FROM node_invites
		WHERE node_id = ? ORDER BY created_at`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	invites := []*NodeInvite{}
	for rows.Next() {
		inv := &NodeInvite{}
		if err := rows.Scan(&inv.NodeID, &inv.Phone, &inv.InvitedBy, &inv.CreatedAt); err != nil {
			return nil, err
		}
		invites = append(invites, inv)
	}
	return invites, rows.Err()
}

// ClaimNodeInvites turns every invitation held against a phone number into real
// membership for that account, and returns how many were claimed.
//
// Called on each successful login rather than only at account creation: an
// invite can land between someone registering and them next opening the app,
// and running it every time costs one indexed lookup.
func (db *DB) ClaimNodeInvites(userID, phone string) (int, error) {
	normalized := NormalizePhone(phone)
	if normalized == "" || userID == "" {
		return 0, nil
	}

	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(
		`SELECT node_id FROM node_invites WHERE phone = ?`, normalized)
	if err != nil {
		return 0, err
	}
	var nodeIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		nodeIDs = append(nodeIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	for _, nodeID := range nodeIDs {
		// Never demote: an invite must not overwrite an owner's own role.
		if _, err := tx.Exec(`
			INSERT INTO node_members (node_id, user_id, role) VALUES (?, ?, ?)
			ON CONFLICT(node_id, user_id) DO NOTHING`,
			nodeID, userID, RoleMember); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(
		`DELETE FROM node_invites WHERE phone = ?`, normalized); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(nodeIDs), nil
}

// FindUserByNormalizedPhone matches a number however either side typed it.
//
// Phones are stored as they were entered at registration — this registry holds
// both "13900000001" and "+8613800138000" — so an exact lookup misses whenever
// the owner and the member happened to type the same number differently. That
// miss is not harmless: it would file an invitation for somebody who has
// already registered, and they would not get access until their next login.
func (db *DB) FindUserByNormalizedPhone(phone string) (*User, error) {
	if exact, err := db.GetUserByPhone(phone); err == nil && exact != nil {
		return exact, nil
	}
	target := NormalizePhone(phone)
	if target == "" {
		return nil, nil
	}

	rows, err := db.conn.Query(`SELECT id, phone FROM users WHERE phone != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			return nil, err
		}
		if NormalizePhone(stored) == target {
			rows.Close()
			return db.GetUserByID(id)
		}
	}
	return nil, rows.Err()
}
