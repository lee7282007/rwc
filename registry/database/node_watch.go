package database

import (
	"database/sql"
	"time"
)

// WatchedNode is what the offline watcher needs to know about a storage node.
type WatchedNode struct {
	NodeID   string
	NodeName string
	LastSeen *time.Time
}

// NodeWatchState is the watcher's memory of a node, kept in the database so a
// registry restart neither repeats an alert nor forgets one it owes.
type NodeWatchState struct {
	Online bool
	// When the node went offline (its last heartbeat), or came back online.
	Since time.Time
	// An offline alert is owed but hasn't been delivered yet.
	AlertPending bool
	// An offline alert was delivered, so a recovery is worth announcing.
	Alerted bool
}

func (db *DB) migrateNodeWatch() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS node_watch (
			node_id       TEXT PRIMARY KEY,
			online        INTEGER NOT NULL,
			since         DATETIME NOT NULL,
			alert_pending INTEGER NOT NULL DEFAULT 0,
			alerted       INTEGER NOT NULL DEFAULT 0
		)`)
	return err
}

// ListServerNodesForWatch returns every storage node with its last heartbeat.
func (db *DB) ListServerNodesForWatch() ([]WatchedNode, error) {
	rows, err := db.conn.Query(
		`SELECT node_id, node_name, last_seen FROM nodes WHERE node_type = 'server'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []WatchedNode
	for rows.Next() {
		var n WatchedNode
		var seen sql.NullTime
		if err := rows.Scan(&n.NodeID, &n.NodeName, &seen); err != nil {
			return nil, err
		}
		if seen.Valid {
			t := seen.Time.UTC()
			n.LastSeen = &t
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

// GetNodeWatchState returns the stored state, and false if the watcher has
// never looked at this node.
func (db *DB) GetNodeWatchState(nodeID string) (NodeWatchState, bool, error) {
	var st NodeWatchState
	err := db.conn.QueryRow(
		`SELECT online, since, alert_pending, alerted FROM node_watch WHERE node_id = ?`, nodeID,
	).Scan(&st.Online, &st.Since, &st.AlertPending, &st.Alerted)
	if err == sql.ErrNoRows {
		return NodeWatchState{}, false, nil
	}
	st.Since = st.Since.UTC()
	return st, err == nil, err
}

func (db *DB) SetNodeWatchState(nodeID string, st NodeWatchState) error {
	_, err := db.conn.Exec(`
		INSERT INTO node_watch (node_id, online, since, alert_pending, alerted)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET
			online = excluded.online, since = excluded.since,
			alert_pending = excluded.alert_pending, alerted = excluded.alerted`,
		nodeID, st.Online, st.Since.UTC(), st.AlertPending, st.Alerted)
	return err
}

// NodeOwnerPhones returns the phone numbers of a node's owners — the people to
// tell when it goes down.
func (db *DB) NodeOwnerPhones(nodeID string) ([]string, error) {
	rows, err := db.conn.Query(`
		SELECT u.phone FROM node_members m JOIN users u ON u.id = m.user_id
		WHERE m.node_id = ? AND m.role = 'owner' AND COALESCE(u.phone, '') != ''`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var phones []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		phones = append(phones, p)
	}
	return phones, rows.Err()
}

// SetLastSeenForTest stamps a heartbeat at a chosen time.
func (db *DB) SetLastSeenForTest(nodeID string, at time.Time) error {
	_, err := db.conn.Exec(`UPDATE nodes SET last_seen = ? WHERE node_id = ?`,
		at.UTC().Format("2006-01-02 15:04:05"), nodeID)
	return err
}
