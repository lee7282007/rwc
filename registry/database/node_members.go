package database

import (
	"database/sql"
	"time"
)

// Roles a member can hold on a node. Roles are per node, not global: the same
// person may own their own Mac and be a plain member on a relative's NAS.
const (
	RoleOwner  = "owner"
	RoleMember = "member"
)

// NodeMember is an account's membership of a storage node.
type NodeMember struct {
	NodeID    string    `json:"node_id"`
	UserID    string    `json:"user_id"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func (db *DB) migrateNodeMembers() error {
	if _, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS node_members (
			node_id    TEXT NOT NULL,
			user_id    TEXT NOT NULL,
			role       TEXT NOT NULL DEFAULT 'member',
			created_at DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (node_id, user_id)
		);
		CREATE INDEX IF NOT EXISTS idx_node_members_user ON node_members(user_id);
	`); err != nil {
		return err
	}

	// Every node already has an owner in nodes.user_id. Seed memberships from it
	// so the switch to membership-based lookup doesn't make existing nodes
	// vanish from their owner's list.
	_, err := db.conn.Exec(`
		INSERT OR IGNORE INTO node_members (node_id, user_id, role)
		SELECT node_id, user_id, 'owner' FROM nodes
		WHERE user_id IS NOT NULL AND user_id != ''`)
	return err
}

// AddNodeMember grants userID access to a node. Re-adding updates the role.
func (db *DB) AddNodeMember(nodeID, userID, role string) error {
	if role != RoleOwner {
		role = RoleMember
	}
	_, err := db.conn.Exec(`
		INSERT INTO node_members (node_id, user_id, role) VALUES (?, ?, ?)
		ON CONFLICT(node_id, user_id) DO UPDATE SET role = excluded.role`,
		nodeID, userID, role)
	return err
}

// RemoveNodeMember revokes access. The owner cannot be removed — that would
// leave the node unmanageable.
func (db *DB) RemoveNodeMember(nodeID, userID string) error {
	_, err := db.conn.Exec(`
		DELETE FROM node_members
		WHERE node_id = ? AND user_id = ? AND role != 'owner'`, nodeID, userID)
	return err
}

// ListNodeMembers returns everyone with access to a node, owner first.
func (db *DB) ListNodeMembers(nodeID string) ([]*NodeMember, error) {
	rows, err := db.conn.Query(`
		SELECT node_id, user_id, role, created_at FROM node_members
		WHERE node_id = ?
		ORDER BY CASE role WHEN 'owner' THEN 0 ELSE 1 END, created_at`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := []*NodeMember{}
	for rows.Next() {
		m := &NodeMember{}
		if err := rows.Scan(&m.NodeID, &m.UserID, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// NodeRole reports a user's role on a node, or "" when they have no access.
func (db *DB) NodeRole(nodeID, userID string) (string, error) {
	var role string
	err := db.conn.QueryRow(
		`SELECT role FROM node_members WHERE node_id = ? AND user_id = ?`,
		nodeID, userID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return role, err
}
