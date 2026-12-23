package database

import (
	"database/sql"
	"errors"
)

// node_meta holds small named values of the node's own upkeep, such as how
// far a one-off repair pass has come.
func (db *DB) migrateNodeMeta() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS node_meta (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL DEFAULT ''
		);
	`)
	return err
}

// Meta is a node_meta value; "" when it was never set.
func (db *DB) Meta(key string) (string, error) {
	var v string
	err := db.conn.QueryRow(`SELECT value FROM node_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta sets a node_meta value.
func (db *DB) SetMeta(key, value string) error {
	_, err := db.conn.Exec(`INSERT INTO node_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
