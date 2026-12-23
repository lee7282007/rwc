package database

import (
	"strings"
	"time"
)

// Who uses this node, as the registry's roster has it: their names, and what
// goes when someone is removed.
//
// node_users decides who a 全员相册 reaches and whose credentials count;
// node_user_names is only what to call them, and outlives a removal so the
// photos someone left behind still say whose they are.

// NodeUser is one account of this node.
type NodeUser struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
}

func (db *DB) migrateNodeUsers() error {
	// Two accounts can back up the same bytes, even from one phone signed in
	// to each in turn, so uniqueness is per account. Checksum first: it is
	// also what the duplicate lookup searches by.
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS node_user_names (
			user_id TEXT PRIMARY KEY,
			name    TEXT NOT NULL
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_photos_checksum_owner_device
			ON photos(checksum, COALESCE(owner_user_id, ''), device_id);
		DROP INDEX IF EXISTS idx_photos_device_checksum;`)
	return err
}

// IsNodeUser reports whether an account is a user of this node.
func (db *DB) IsNodeUser(userID string) (bool, error) {
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM node_users WHERE user_id = ?`, userID).Scan(&n)
	return n > 0, err
}

// ListNodeUsers returns this node's users, oldest first. Name is empty for
// one whose name the registry has not given yet.
func (db *DB) ListNodeUsers() ([]NodeUser, error) {
	rows, err := db.conn.Query(`
		SELECT u.user_id, COALESCE(n.name, '') FROM node_users u
		LEFT JOIN node_user_names n ON n.user_id = u.user_id
		ORDER BY u.added_at, u.user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeUser{}
	for rows.Next() {
		var u NodeUser
		if err := rows.Scan(&u.UserID, &u.Name); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// NodeUserNames maps account ids to names, people already removed included.
func (db *DB) NodeUserNames() (map[string]string, error) {
	rows, err := db.conn.Query(`SELECT user_id, name FROM node_user_names`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// SyncNodeUsers makes this node's users those of the registry's roster, read
// at asOf. Someone no longer on it loses everything that lets them in: their
// devices' credentials, their places on albums and in groups. Their photos,
// and the albums they own, stay. Returns the accounts removed.
//
// A roster without the node's owner is not this node's roster and changes
// nothing. An account that joined after asOf is left alone: its device was
// vouched for by the registry more recently than the roster was read.
func (db *DB) SyncNodeUsers(owner string, roster []NodeUser, asOf time.Time) ([]string, error) {
	keep := map[string]bool{}
	for _, u := range roster {
		keep[u.UserID] = true
	}
	if owner == "" || !keep[owner] {
		return nil, nil
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, u := range roster {
		if u.UserID == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO node_users (user_id) VALUES (?)`, u.UserID); err != nil {
			return nil, err
		}
		if name := strings.TrimSpace(u.Name); name != "" {
			if _, err := tx.Exec(`
				INSERT INTO node_user_names (user_id, name) VALUES (?, ?)
				ON CONFLICT(user_id) DO UPDATE SET name = excluded.name`, u.UserID, name); err != nil {
				return nil, err
			}
		}
	}
	rows, err := tx.Query(`SELECT user_id FROM node_users WHERE added_at < ?`, sqliteDatetime(asOf))
	if err != nil {
		return nil, err
	}
	var gone []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range gone {
		for _, q := range []string{
			`DELETE FROM device_credentials WHERE user_id = ?`,
			`DELETE FROM shared_album_members WHERE user_id = ? AND role != 'owner'`,
			`DELETE FROM user_group_members WHERE user_id = ?`,
			`DELETE FROM node_users WHERE user_id = ?`,
		} {
			if _, err := tx.Exec(q, id); err != nil {
				return nil, err
			}
		}
	}
	return gone, tx.Commit()
}

// DeviceBelongsTo reports whether a device is signed in as this account.
func (db *DB) DeviceBelongsTo(deviceID, userID string) (bool, error) {
	var n int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM device_credentials WHERE device_id = ? AND user_id = ?`,
		deviceID, userID).Scan(&n)
	return n > 0, err
}

// OwnsPhotos narrows photo ids to those that are this account's own. "" (a
// node bound to no account) owns whatever exists.
func (db *DB) OwnsPhotos(owner string, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		var n int
		if err := db.conn.QueryRow(`
			SELECT COUNT(*) FROM photos WHERE id = ?
			AND (? = '' OR COALESCE(owner_user_id, '') = ?)`, id, owner, owner).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out[id] = true
		}
	}
	return out, nil
}
