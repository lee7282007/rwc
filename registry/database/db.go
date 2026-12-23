package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Node struct {
	NodeID        string     `json:"node_id"`
	InstanceID    string     `json:"instance_id"`
	NodeType      string     `json:"node_type"`
	NodeName      string     `json:"node_name"`
	Platform      string     `json:"platform"`
	NodeAddress   string     `json:"node_address"`
	ServicePort   int        `json:"service_port,omitempty"`
	BackupEnabled bool       `json:"backup_enabled"`
	PairingSecret string     `json:"-"`
	UserID        string     `json:"user_id,omitempty"`
	LastSeen      *time.Time `json:"last_seen,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type User struct {
	ID          string    `json:"id"`
	Email       string    `json:"email,omitempty"`
	Phone       string    `json:"phone,omitempty"`
	Password    string    `json:"-"`
	Nickname    string    `json:"nickname"`
	NetworkUser string    `json:"network_user"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type RefreshToken struct {
	ID        string
	UserID    string
	TokenHash string
	Device    string
	ExpiresAt time.Time
	CreatedAt time.Time
}

type SMSCode struct {
	Phone     string
	Code      string
	ExpiresAt time.Time
	Used      bool
}

type DB struct {
	conn *sql.DB
}

func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	dbPath := filepath.Join(dataDir, "registry.db")
	conn, err := sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}

	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)

	db := &DB{conn: conn}
	if err := db.migrate(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}

	return db, nil
}

func (db *DB) Close() error {
	return db.conn.Close()
}

func (db *DB) migrate() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS nodes (
			node_id        TEXT PRIMARY KEY,
			instance_id    TEXT NOT NULL DEFAULT '',
			node_type      TEXT NOT NULL,
			node_name      TEXT NOT NULL,
			platform       TEXT NOT NULL,
			node_address   TEXT DEFAULT '',
			service_port   INTEGER NOT NULL DEFAULT 0,
			backup_enabled INTEGER NOT NULL DEFAULT 0,
			pairing_secret TEXT DEFAULT '',
			user_id        TEXT DEFAULT '',
			last_seen      DATETIME,
			created_at     DATETIME DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_nodes_instance ON nodes(instance_id);

		CREATE TABLE IF NOT EXISTS users (
			id         TEXT PRIMARY KEY,
			email      TEXT UNIQUE,
			phone      TEXT UNIQUE,
			password   TEXT DEFAULT '',
			nickname   TEXT DEFAULT '',
			network_user    TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT (datetime('now')),
			updated_at DATETIME DEFAULT (datetime('now'))
		);

		CREATE TABLE IF NOT EXISTS refresh_tokens (
			id         TEXT PRIMARY KEY,
			user_id    TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			device     TEXT DEFAULT '',
			expires_at DATETIME NOT NULL,
			created_at DATETIME DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user ON refresh_tokens(user_id);
		CREATE INDEX IF NOT EXISTS idx_refresh_tokens_hash ON refresh_tokens(token_hash);

		CREATE TABLE IF NOT EXISTS sms_codes (
			phone      TEXT NOT NULL,
			code       TEXT NOT NULL,
			expires_at DATETIME NOT NULL,
			used       INTEGER DEFAULT 0,
			ip         TEXT NOT NULL DEFAULT '',
			attempts   INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_sms_codes_phone ON sms_codes(phone);
	`)
	if err != nil {
		return err
	}

	// Add user_id column to nodes if it doesn't exist (migration for existing DBs)
	db.conn.Exec(`ALTER TABLE nodes ADD COLUMN user_id TEXT DEFAULT ''`)
	db.conn.Exec(`ALTER TABLE nodes ADD COLUMN service_port INTEGER NOT NULL DEFAULT 0`)
	db.conn.Exec(`ALTER TABLE nodes ADD COLUMN node_address TEXT DEFAULT ''`)
	db.conn.Exec(`ALTER TABLE nodes ADD COLUMN backup_enabled INTEGER NOT NULL DEFAULT 0`)
	db.conn.Exec(`ALTER TABLE sms_codes ADD COLUMN ip TEXT NOT NULL DEFAULT ''`)
	db.conn.Exec(`ALTER TABLE sms_codes ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0`)
	db.conn.Exec(`ALTER TABLE users ADD COLUMN network_user TEXT NOT NULL DEFAULT ''`)

	// Membership: a node can be shared with more than its owner.
	if err := db.migrateNodeWatch(); err != nil {
		return err
	}
	if err := db.migrateNodeInvites(); err != nil {
		return err
	}
	if err := db.migrateNodeMembers(); err != nil {
		return err
	}
	// 主机互联: each host's address and keys in its account's network.
	if err := db.migrateMesh(); err != nil {
		return err
	}

	return nil
}

func (db *DB) UpsertNode(n *Node) error {
	_, err := db.conn.Exec(`
		INSERT INTO nodes (node_id, instance_id, node_type, node_name, platform, service_port, backup_enabled, pairing_secret, user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET
			instance_id = excluded.instance_id,
			node_type = excluded.node_type,
			node_name = excluded.node_name,
			platform = excluded.platform,
			service_port = CASE WHEN excluded.service_port > 0 THEN excluded.service_port ELSE nodes.service_port END,
			backup_enabled = excluded.backup_enabled,
			pairing_secret = CASE WHEN excluded.pairing_secret != '' THEN excluded.pairing_secret ELSE nodes.pairing_secret END,
			user_id = CASE WHEN excluded.user_id != '' THEN excluded.user_id ELSE nodes.user_id END,
			last_seen = datetime('now')`,
		n.NodeID, n.InstanceID, n.NodeType, n.NodeName, n.Platform, n.ServicePort, n.BackupEnabled, n.PairingSecret, n.UserID,
	)
	if err != nil {
		return err
	}

	// A node's owner must be a member too: node listings are membership-based,
	// so without this a freshly registered node would be invisible to the very
	// account that just registered it.
	if n.UserID != "" {
		return db.AddNodeMember(n.NodeID, n.UserID, RoleOwner)
	}
	return nil
}

func (db *DB) UpdateBackupEnabled(nodeID string, enabled bool) error {
	_, err := db.conn.Exec(
		`UPDATE nodes SET backup_enabled = ?, last_seen = datetime('now') WHERE node_id = ?`,
		enabled,
		nodeID,
	)
	return err
}

func (db *DB) UpdateNodeAddress(nodeID, ip string) error {
	_, err := db.conn.Exec(`UPDATE nodes SET node_address = ?, last_seen = datetime('now') WHERE node_id = ?`, ip, nodeID)
	return err
}

func (db *DB) UpdateLastSeen(nodeID string) error {
	_, err := db.conn.Exec(`UPDATE nodes SET last_seen = datetime('now') WHERE node_id = ?`, nodeID)
	return err
}

func (db *DB) GetNode(nodeID string) (*Node, error) {
	n := &Node{}
	err := db.conn.QueryRow(`
		SELECT node_id, instance_id, node_type, node_name, platform, node_address, service_port, backup_enabled, pairing_secret, user_id, last_seen, created_at
		FROM nodes WHERE node_id = ?`, nodeID,
	).Scan(&n.NodeID, &n.InstanceID, &n.NodeType, &n.NodeName, &n.Platform, &n.NodeAddress, &n.ServicePort, &n.BackupEnabled, &n.PairingSecret, &n.UserID, &n.LastSeen, &n.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return n, err
}

func (db *DB) GetNodesByInstance(instanceID, excludeNodeID string) ([]*Node, error) {
	rows, err := db.conn.Query(`
		SELECT node_id, instance_id, node_type, node_name, platform, node_address, service_port, backup_enabled, last_seen, created_at
		FROM nodes
		WHERE instance_id = ? AND node_id != ?
		ORDER BY created_at ASC`, instanceID, excludeNodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []*Node
	for rows.Next() {
		n := &Node{}
		if err := rows.Scan(&n.NodeID, &n.InstanceID, &n.NodeType, &n.NodeName, &n.Platform, &n.NodeAddress, &n.ServicePort, &n.BackupEnabled, &n.LastSeen, &n.CreatedAt); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

// GetServerByInstance returns the server node for a given instance.
func (db *DB) GetServerByInstance(instanceID string) (*Node, error) {
	n := &Node{}
	err := db.conn.QueryRow(`
		SELECT node_id, instance_id, node_type, node_name, platform, node_address, service_port, backup_enabled, pairing_secret, last_seen, created_at
		FROM nodes WHERE instance_id = ? AND node_type = 'server'`, instanceID,
	).Scan(&n.NodeID, &n.InstanceID, &n.NodeType, &n.NodeName, &n.Platform, &n.NodeAddress, &n.ServicePort, &n.BackupEnabled, &n.PairingSecret, &n.LastSeen, &n.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return n, err
}

// ── User CRUD ──

func (db *DB) CreateUser(u *User) error {
	// Use nil for empty email/phone so SQLite UNIQUE allows multiple NULLs
	var email, phone interface{}
	if u.Email != "" {
		email = u.Email
	}
	if u.Phone != "" {
		phone = u.Phone
	}
	_, err := db.conn.Exec(`
		INSERT INTO users (id, email, phone, password, nickname, network_user)
		VALUES (?, ?, ?, ?, ?, ?)`,
		u.ID, email, phone, u.Password, u.Nickname, u.NetworkUser,
	)
	return err
}

func (db *DB) GetUserByEmail(email string) (*User, error) {
	u := &User{}
	err := db.conn.QueryRow(`
		SELECT id, COALESCE(email,''), COALESCE(phone,''), COALESCE(password,''), COALESCE(nickname,''), network_user, created_at, updated_at
		FROM users WHERE email = ?`, email,
	).Scan(&u.ID, &u.Email, &u.Phone, &u.Password, &u.Nickname, &u.NetworkUser, &u.CreatedAt, &u.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (db *DB) GetUserByPhone(phone string) (*User, error) {
	u := &User{}
	err := db.conn.QueryRow(`
		SELECT id, COALESCE(email,''), COALESCE(phone,''), COALESCE(password,''), COALESCE(nickname,''), network_user, created_at, updated_at
		FROM users WHERE phone = ?`, phone,
	).Scan(&u.ID, &u.Email, &u.Phone, &u.Password, &u.Nickname, &u.NetworkUser, &u.CreatedAt, &u.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (db *DB) GetUserByID(id string) (*User, error) {
	u := &User{}
	err := db.conn.QueryRow(`
		SELECT id, COALESCE(email,''), COALESCE(phone,''), COALESCE(password,''), COALESCE(nickname,''), network_user, created_at, updated_at
		FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Email, &u.Phone, &u.Password, &u.Nickname, &u.NetworkUser, &u.CreatedAt, &u.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

// ── Refresh Token CRUD ──

func (db *DB) CreateRefreshToken(rt *RefreshToken) error {
	_, err := db.conn.Exec(`
		INSERT INTO refresh_tokens (id, user_id, token_hash, device, expires_at)
		VALUES (?, ?, ?, ?, ?)`,
		rt.ID, rt.UserID, rt.TokenHash, rt.Device, rt.ExpiresAt.UTC().Format(time.RFC3339),
	)
	return err
}

func (db *DB) GetRefreshTokenByHash(hash string) (*RefreshToken, error) {
	rt := &RefreshToken{}
	err := db.conn.QueryRow(`
		SELECT id, user_id, token_hash, device, expires_at, created_at
		FROM refresh_tokens WHERE token_hash = ?`, hash,
	).Scan(&rt.ID, &rt.UserID, &rt.TokenHash, &rt.Device, &rt.ExpiresAt, &rt.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return rt, err
}

func (db *DB) DeleteRefreshToken(id string) error {
	_, err := db.conn.Exec(`DELETE FROM refresh_tokens WHERE id = ?`, id)
	return err
}

func (db *DB) DeleteRefreshTokensByUser(userID string) error {
	_, err := db.conn.Exec(`DELETE FROM refresh_tokens WHERE user_id = ?`, userID)
	return err
}

func (db *DB) CleanExpiredRefreshTokens() error {
	_, err := db.conn.Exec(`DELETE FROM refresh_tokens WHERE expires_at < datetime('now')`)
	return err
}

// ── SMS Code CRUD ──

func (db *DB) GetServersByUser(userID string) ([]*Node, error) {
	rows, err := db.conn.Query(`
		SELECT n.node_id, n.node_name, n.platform, n.node_address, n.service_port, n.backup_enabled, n.last_seen
		FROM nodes n
		JOIN node_members m ON m.node_id = n.node_id
		WHERE m.user_id = ? AND n.node_type = 'server'
		ORDER BY
			CASE WHEN node_address != '' AND node_address IS NOT NULL THEN 0 ELSE 1 END,
			last_seen DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []*Node
	for rows.Next() {
		n := &Node{}
		if err := rows.Scan(&n.NodeID, &n.NodeName, &n.Platform, &n.NodeAddress, &n.ServicePort, &n.BackupEnabled, &n.LastSeen); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	if nodes == nil {
		nodes = []*Node{}
	}
	return nodes, rows.Err()
}

func (db *DB) GetAllNodesByUser(userID string) ([]*Node, error) {
	rows, err := db.conn.Query(`
		SELECT n.node_id, n.node_name, n.platform, n.node_address, n.service_port, n.backup_enabled, n.last_seen, n.node_type
		FROM nodes n
		JOIN node_members m ON m.node_id = n.node_id
		WHERE m.user_id = ?
		ORDER BY last_seen DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []*Node
	for rows.Next() {
		n := &Node{}
		if err := rows.Scan(&n.NodeID, &n.NodeName, &n.Platform, &n.NodeAddress, &n.ServicePort, &n.BackupEnabled, &n.LastSeen, &n.NodeType); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	if nodes == nil {
		nodes = []*Node{}
	}
	return nodes, rows.Err()
}

func (db *DB) DeleteNode(nodeID string) error {
	_, err := db.conn.Exec(`DELETE FROM nodes WHERE node_id = ?`, nodeID)
	return err
}

func (db *DB) UpdateNodeName(nodeID, name string) error {
	_, err := db.conn.Exec(`UPDATE nodes SET node_name = ? WHERE node_id = ?`, name, nodeID)
	return err
}

func (db *DB) UpdateUserNickname(userID, nickname string) error {
	_, err := db.conn.Exec(
		`UPDATE users SET nickname = ?, updated_at = datetime('now') WHERE id = ?`,
		nickname, userID)
	return err
}

func (db *DB) GetNodeByID(nodeID string) (*Node, error) {
	n := &Node{}
	err := db.conn.QueryRow(`
		SELECT node_id, node_name, platform, node_address, service_port, backup_enabled, last_seen, node_type, user_id, instance_id
		FROM nodes WHERE node_id = ?`, nodeID).
		Scan(&n.NodeID, &n.NodeName, &n.Platform, &n.NodeAddress, &n.ServicePort, &n.BackupEnabled, &n.LastSeen, &n.NodeType, &n.UserID, &n.InstanceID)
	if err != nil {
		return nil, err
	}
	return n, nil
}

// HashToken returns SHA256 hex of a token string.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
