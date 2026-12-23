package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// MeshPeer is one host in an account's private network: the address the
// registry gave it and what its peers need to reach it. Keys are the
// node's public halves; the private keys never leave the node.
type MeshPeer struct {
	NodeID     string    `json:"node_id"`
	UserID     string    `json:"-"`
	Name       string    `json:"name"`
	IP4        string    `json:"ip4"`
	IP6        string    `json:"ip6"`
	WGKey      string    `json:"wg_key"`
	DiscoKey   string    `json:"disco_key"`
	OS         string    `json:"os"`
	Endpoints  []string  `json:"endpoints"`
	SSHHostKey string    `json:"ssh_host_key"`
	SSH        bool      `json:"ssh"`
	Ports      []int     `json:"ports"`
	Role       string    `json:"role"` // primary or secondary, from the account
	UpdatedAt  time.Time `json:"updated_at"`
}

// Mesh address plan. The IPv4 range stays clear of Tailscale's
// 100.64.0.0/10 so both can run side by side while hosts move over.
var (
	MeshPrefix4 = netip.MustParsePrefix("10.77.0.0/16")
	MeshPrefix6 = netip.MustParsePrefix("fd70:6278:6d00::/48")
)

// ErrMeshKeyInUse: another host of the same account already registered
// this WireGuard key. The relay routes by key, so keys must be unique.
var ErrMeshKeyInUse = errors.New("wireguard key already used by another host")

func (db *DB) migrateMesh() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS mesh_peers (
			node_id      TEXT PRIMARY KEY,
			user_id      TEXT NOT NULL,
			name         TEXT NOT NULL,
			ip4          TEXT NOT NULL,
			wg_key       TEXT NOT NULL DEFAULT '',
			disco_key    TEXT NOT NULL DEFAULT '',
			os           TEXT NOT NULL DEFAULT '',
			endpoints    TEXT NOT NULL DEFAULT '[]',
			ssh_host_key TEXT NOT NULL DEFAULT '',
			ssh          INTEGER NOT NULL DEFAULT 0,
			ports        TEXT NOT NULL DEFAULT '[]',
			enabled      INTEGER NOT NULL DEFAULT 1,
			updated_at   DATETIME DEFAULT (datetime('now')),
			UNIQUE(user_id, ip4),
			UNIQUE(user_id, name)
		);
		CREATE INDEX IF NOT EXISTS idx_mesh_peers_user ON mesh_peers(user_id);

		-- The account's 主节点: its main backup, where the databases and the
		-- analysis live. Every other host is a 子节点.
		CREATE TABLE IF NOT EXISTS mesh_accounts (
			user_id         TEXT PRIMARY KEY,
			primary_node_id TEXT NOT NULL DEFAULT ''
		);
	`)
	return err
}

// IP6For maps a mesh IPv4 address onto the IPv6 prefix, so each host's
// two addresses are related and need no second allocation.
func IP6For(ip4 string) string {
	a, err := netip.ParseAddr(ip4)
	if err != nil || !a.Is4() {
		return ""
	}
	b := a.As4()
	v6 := MeshPrefix6.Addr().As16()
	v6[14], v6[15] = b[2], b[3]
	return netip.AddrFrom16(v6).String()
}

// UpsertMeshPeer records a host's keys and reachability, giving it an
// address and a name the first time. A host that was switched off and
// back on keeps both. The stored peer is returned.
func (db *DB) UpsertMeshPeer(p *MeshPeer) (*MeshPeer, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var other string
	err = tx.QueryRow(`SELECT node_id FROM mesh_peers WHERE user_id = ? AND wg_key = ? AND node_id != ?`,
		p.UserID, p.WGKey, p.NodeID).Scan(&other)
	if err == nil {
		return nil, ErrMeshKeyInUse
	} else if err != sql.ErrNoRows {
		return nil, err
	}

	var curUser, ip4, name string
	err = tx.QueryRow(`SELECT user_id, ip4, name FROM mesh_peers WHERE node_id = ?`, p.NodeID).Scan(&curUser, &ip4, &name)
	switch {
	case err == sql.ErrNoRows || (err == nil && curUser != p.UserID):
		// New here, or the node moved to another account: it gets a fresh
		// address and name in that account's network.
		if ip4, err = nextMeshIP(tx, p.UserID); err != nil {
			return nil, err
		}
		if name, err = uniqueMeshName(tx, p.UserID, p.NodeID, p.Name); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}

	endpoints, _ := json.Marshal(nonNilStrings(p.Endpoints))
	ports, _ := json.Marshal(nonNilInts(p.Ports))
	_, err = tx.Exec(`
		INSERT INTO mesh_peers (node_id, user_id, name, ip4, wg_key, disco_key, os, endpoints, ssh_host_key, ssh, ports, enabled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, datetime('now'))
		ON CONFLICT(node_id) DO UPDATE SET
			user_id = excluded.user_id, name = excluded.name, ip4 = excluded.ip4,
			wg_key = excluded.wg_key, disco_key = excluded.disco_key, os = excluded.os,
			endpoints = excluded.endpoints, ssh_host_key = excluded.ssh_host_key,
			ssh = excluded.ssh, ports = excluded.ports, enabled = 1,
			updated_at = datetime('now')`,
		p.NodeID, p.UserID, name, ip4, p.WGKey, p.DiscoKey, p.OS, string(endpoints), p.SSHHostKey, p.SSH, string(ports))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetMeshPeer(p.NodeID)
}

// DisableMeshPeer takes a host out of its network without giving up its
// address or name, so switching it back on changes nothing for the others.
func (db *DB) DisableMeshPeer(nodeID, userID string) error {
	_, err := db.conn.Exec(`UPDATE mesh_peers SET enabled = 0, updated_at = datetime('now') WHERE node_id = ? AND user_id = ?`, nodeID, userID)
	return err
}

const meshPeerCols = `m.node_id, m.user_id, m.name, m.ip4, m.wg_key, m.disco_key, m.os, m.endpoints, m.ssh_host_key, m.ssh, m.ports, m.updated_at`

func scanMeshPeer(row interface{ Scan(...any) error }) (*MeshPeer, error) {
	p := &MeshPeer{}
	var endpoints, ports string
	if err := row.Scan(&p.NodeID, &p.UserID, &p.Name, &p.IP4, &p.WGKey, &p.DiscoKey, &p.OS, &endpoints, &p.SSHHostKey, &p.SSH, &ports, &p.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(endpoints), &p.Endpoints)
	_ = json.Unmarshal([]byte(ports), &p.Ports)
	p.Endpoints = nonNilStrings(p.Endpoints)
	p.Ports = nonNilInts(p.Ports)
	p.IP6 = IP6For(p.IP4)
	return p, nil
}

// GetMeshPeer returns a host's mesh record, enabled or not, or nil.
func (db *DB) GetMeshPeer(nodeID string) (*MeshPeer, error) {
	p, err := scanMeshPeer(db.conn.QueryRow(`SELECT `+meshPeerCols+` FROM mesh_peers m WHERE m.node_id = ?`, nodeID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return p, err
}

// ListMeshPeers returns the hosts switched on in an account's network.
// A host whose node was deleted or now belongs to someone else drops out,
// whatever its mesh record still says.
func (db *DB) ListMeshPeers(userID string) ([]*MeshPeer, error) {
	rows, err := db.conn.Query(`
		SELECT `+meshPeerCols+`
		FROM mesh_peers m JOIN nodes n ON n.node_id = m.node_id AND n.user_id = m.user_id
		WHERE m.user_id = ? AND m.enabled = 1 AND m.wg_key != ''
		ORDER BY m.ip4`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	peers := []*MeshPeer{}
	for rows.Next() {
		p, err := scanMeshPeer(rows)
		if err != nil {
			return nil, err
		}
		peers = append(peers, p)
	}
	return peers, rows.Err()
}

// nextMeshIP hands out the lowest free address in the account's network,
// skipping .0 and .255 in each /24 so no tool mistakes a host for a
// network or broadcast address.
func nextMeshIP(tx *sql.Tx, userID string) (string, error) {
	rows, err := tx.Query(`SELECT ip4 FROM mesh_peers WHERE user_id = ?`, userID)
	if err != nil {
		return "", err
	}
	used := map[string]bool{}
	for rows.Next() {
		var ip string
		if err := rows.Scan(&ip); err != nil {
			rows.Close()
			return "", err
		}
		used[ip] = true
	}
	rows.Close()
	base := MeshPrefix4.Addr().As4()
	for i := 1; i < 1<<16; i++ {
		lo := byte(i & 0xff)
		if lo == 0 || lo == 255 {
			continue
		}
		ip := netip.AddrFrom4([4]byte{base[0], base[1], byte(i >> 8), lo}).String()
		if !used[ip] {
			return ip, nil
		}
	}
	return "", fmt.Errorf("mesh network for %s is full", userID)
}

// MeshName turns a hostname into a DNS label: lowercase letters, digits
// and hyphens, at most 40 characters. Mac hostnames end in ".local";
// that and any other domain part are dropped.
func MeshName(hostname string) string {
	h := strings.ToLower(strings.TrimSpace(hostname))
	if i := strings.IndexByte(h, '.'); i >= 0 {
		h = h[:i]
	}
	var b strings.Builder
	dash := false
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if s == "" {
		s = "host"
	}
	return s
}

func uniqueMeshName(tx *sql.Tx, userID, nodeID, hostname string) (string, error) {
	base := MeshName(hostname)
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name = base + "-" + strconv.Itoa(n)
		}
		var owner string
		err := tx.QueryRow(`SELECT node_id FROM mesh_peers WHERE user_id = ? AND name = ?`, userID, name).Scan(&owner)
		if err == sql.ErrNoRows || (err == nil && owner == nodeID) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilInts(s []int) []int {
	if s == nil {
		return []int{}
	}
	return s
}

// Host roles in an account's network.
const (
	MeshRolePrimary   = "primary"   // 主节点
	MeshRoleSecondary = "secondary" // 子节点
)

// MeshPrimary returns the account's 主节点, or "" if none was chosen.
func (db *DB) MeshPrimary(userID string) (string, error) {
	var id string
	err := db.conn.QueryRow(`SELECT primary_node_id FROM mesh_accounts WHERE user_id = ?`, userID).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// SetMeshPrimary makes nodeID the account's 主节点; the previous one
// becomes a 子节点 like the rest.
func (db *DB) SetMeshPrimary(userID, nodeID string) error {
	_, err := db.conn.Exec(`
		INSERT INTO mesh_accounts (user_id, primary_node_id) VALUES (?, ?)
		ON CONFLICT(user_id) DO UPDATE SET primary_node_id = excluded.primary_node_id`, userID, nodeID)
	return err
}
