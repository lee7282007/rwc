package database

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"
)

// DeviceCredential is a long-lived token issued to a device that has already
// proved its account, used where an account token can't work.
//
// The motivating case is the iOS background uploader: it runs while the app is
// suspended, so it cannot refresh an expiring account token, and a queue that
// outlives one would fail with no way to recover. A device credential doesn't
// expire, is verified against this node's own database (so uploads keep working
// while the registry is unreachable), and is revoked by removing the device.
type DeviceCredential struct {
	DeviceID   string
	UserID     string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

func hashCredential(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (db *DB) migrateDeviceCredentials() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS device_credentials (
			token_hash   TEXT PRIMARY KEY,
			device_id    TEXT NOT NULL,
			user_id      TEXT NOT NULL,
			created_at   DATETIME DEFAULT (datetime('now')),
			last_used_at DATETIME
		);
		CREATE INDEX IF NOT EXISTS idx_device_credentials_device
			ON device_credentials(device_id);
	`)
	return err
}

// IssueDeviceCredential mints a credential for a device, replacing any it
// already had so a re-registration invalidates the previous one. Returns the
// raw token, which is the only time it is available in the clear.
func (db *DB) IssueDeviceCredential(deviceID, userID string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)

	tx, err := db.conn.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(
		`DELETE FROM device_credentials WHERE device_id = ?`, deviceID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`
		INSERT INTO device_credentials (token_hash, device_id, user_id)
		VALUES (?, ?, ?)`, hashCredential(token), deviceID, userID); err != nil {
		return "", err
	}
	// The registry vouched for this account before the node registered its
	// device, so it is a user of this node from now on.
	if _, err := tx.Exec(`INSERT OR IGNORE INTO node_users (user_id) VALUES (?)`, userID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

// LookupDeviceCredential resolves a raw credential. Returns nil when unknown.
func (db *DB) LookupDeviceCredential(token string) (*DeviceCredential, error) {
	if token == "" {
		return nil, nil
	}
	c := &DeviceCredential{}
	err := db.conn.QueryRow(`
		SELECT device_id, user_id, created_at, last_used_at
		FROM device_credentials WHERE token_hash = ?`, hashCredential(token),
	).Scan(&c.DeviceID, &c.UserID, &c.CreatedAt, &c.LastUsedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// TouchDeviceCredential records use, so a stale device can be spotted.
func (db *DB) TouchDeviceCredential(token string) error {
	_, err := db.conn.Exec(
		`UPDATE device_credentials SET last_used_at = datetime('now')
		 WHERE token_hash = ?`, hashCredential(token))
	return err
}

// RevokeDeviceCredentials drops every credential for a device.
func (db *DB) RevokeDeviceCredentials(deviceID string) error {
	_, err := db.conn.Exec(
		`DELETE FROM device_credentials WHERE device_id = ?`, deviceID)
	return err
}
