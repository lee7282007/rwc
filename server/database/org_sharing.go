package database

import (
	"database/sql"
	"strings"

	"github.com/google/uuid"
)

// Stage 6 of multi-account: one node is one organization, its owner the
// 管理员 and every other account a 用户. Sharing grows three ways past the
// per-album member list of stage 4:
//
//   - an album's audience can be "all": every user of the node sees it,
//     including people who join later, without anyone adding them. The
//     全员相册 is such an album, made once the node has a second user.
//   - albums can be granted to a group (部门、项目组). Only the tables and the
//     visibility rules exist for now; groups get an interface when the
//     product is used in a company.
//   - a place on an album has a role: owner (rename, delete, reshare),
//     contributor (add photos) or viewer (look). Stage 4's "member" rows are
//     contributors, which is what a member could do then.

// Album audiences.
const (
	AudienceMembers = "members" // the member list (and groups) decide
	AudienceAll     = "all"     // every user of this node
)

// Album roles, weakest first.
const (
	RoleViewer      = "viewer"
	RoleContributor = "contributor"
	RoleOwner       = "owner"
	roleLegacy      = "member" // stage 4 rows: a contributor
)

// AllUsersAlbumName is what the organization-wide album is called.
const AllUsersAlbumName = "全员相册"

func roleRank(role string) int {
	switch role {
	case RoleOwner:
		return 3
	case RoleContributor, roleLegacy:
		return 2
	case RoleViewer:
		return 1
	}
	return 0
}

// ValidGrantRole reports whether a role can be given to someone by sharing.
// Ownership is not handed out that way.
func ValidGrantRole(role string) bool {
	return role == RoleViewer || role == RoleContributor
}

func (db *DB) migrateOrgSharing() error {
	if err := db.addAlbumColumnIfMissing("audience", "TEXT NOT NULL DEFAULT 'members'"); err != nil {
		return err
	}
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS node_users (
			user_id  TEXT PRIMARY KEY,
			added_at DATETIME DEFAULT (datetime('now'))
		);
		INSERT OR IGNORE INTO node_users (user_id)
			SELECT DISTINCT user_id FROM device_credentials WHERE user_id != '';

		CREATE TABLE IF NOT EXISTS user_groups (
			id         TEXT PRIMARY KEY,
			name       TEXT NOT NULL,
			created_at DATETIME DEFAULT (datetime('now'))
		);
		CREATE TABLE IF NOT EXISTS user_group_members (
			group_id TEXT NOT NULL,
			user_id  TEXT NOT NULL,
			PRIMARY KEY (group_id, user_id),
			FOREIGN KEY (group_id) REFERENCES user_groups(id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_user_group_members_user
			ON user_group_members(user_id);
		CREATE TABLE IF NOT EXISTS shared_album_groups (
			album_id TEXT NOT NULL,
			group_id TEXT NOT NULL,
			role     TEXT NOT NULL DEFAULT 'contributor',
			PRIMARY KEY (album_id, group_id),
			FOREIGN KEY (album_id) REFERENCES shared_albums(id) ON DELETE CASCADE,
			FOREIGN KEY (group_id) REFERENCES user_groups(id) ON DELETE CASCADE
		);`)
	return err
}

// AddNodeUser records an account as a user of this node: the owner, or anyone
// whose device the node has registered (which the registry vouched for).
// Albums shared with everyone reach exactly these accounts.
func (db *DB) AddNodeUser(userID string) error {
	if userID == "" {
		return nil
	}
	_, err := db.conn.Exec(`INSERT OR IGNORE INTO node_users (user_id) VALUES (?)`, userID)
	return err
}

// NodeUserCount is how many accounts use this node, its owner included.
func (db *DB) NodeUserCount() (int, error) {
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM node_users`).Scan(&n)
	return n, err
}

// visibleAlbumsSQL is a subquery of the album ids an account may see: its
// own places on albums, its groups' grants, and every album shared with all
// users when it is one of them. Callers handle the unscoped "" themselves.
func visibleAlbumsSQL(userID string) (string, []any) {
	return `SELECT album_id FROM shared_album_members WHERE user_id = ?
		UNION SELECT sag.album_id FROM shared_album_groups sag
			JOIN user_group_members ugm ON ugm.group_id = sag.group_id
			WHERE ugm.user_id = ?
		UNION SELECT id FROM shared_albums
			WHERE audience = 'all'
			AND EXISTS (SELECT 1 FROM node_users WHERE user_id = ?)`,
		[]any{userID, userID, userID}
}

// AlbumRole is an account's strongest role on an album, "" for none. An
// empty user is unscoped (the node's owner or the desktop app) and owns
// every album on the node.
func (db *DB) AlbumRole(albumID, userID string) (string, error) {
	if userID == "" {
		return RoleOwner, nil
	}
	rows, err := db.conn.Query(`
		SELECT role FROM shared_album_members WHERE album_id = ? AND user_id = ?
		UNION ALL SELECT sag.role FROM shared_album_groups sag
			JOIN user_group_members ugm ON ugm.group_id = sag.group_id
			WHERE sag.album_id = ? AND ugm.user_id = ?
		UNION ALL SELECT 'contributor' FROM shared_albums
			WHERE id = ? AND audience = 'all'
			AND EXISTS (SELECT 1 FROM node_users WHERE user_id = ?)`,
		albumID, userID, albumID, userID, albumID, userID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	best := ""
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return "", err
		}
		if roleRank(role) > roleRank(best) {
			best = role
		}
	}
	if best == roleLegacy {
		best = RoleContributor
	}
	return best, rows.Err()
}

// SetAlbumAudience switches an album between its member list and everyone.
func (db *DB) SetAlbumAudience(albumID, audience string) error {
	_, err := db.conn.Exec(`
		UPDATE shared_albums SET audience = ?, updated_at = datetime('now')
		WHERE id = ?`, audience, albumID)
	return err
}

// SetAlbumMemberRole gives an account a place on an album, or changes the one
// it has. The owner's row is never touched: an album nobody can administer is
// worse than one still shared.
func (db *DB) SetAlbumMemberRole(albumID, userID, role string) error {
	if userID == "" {
		return nil
	}
	_, err := db.conn.Exec(`
		INSERT INTO shared_album_members (album_id, user_id, role) VALUES (?, ?, ?)
		ON CONFLICT(album_id, user_id) DO UPDATE SET role = excluded.role
		WHERE shared_album_members.role != 'owner'`, albumID, userID, role)
	return err
}

// EnsureAllUsersAlbum makes the 全员相册 once the node has a second user, owned
// by the node's owner and shared with all users. Returns its id, or "" while
// the node has a single user. Any existing album shared with all counts, so a
// renamed one is not made again.
func (db *DB) EnsureAllUsersAlbum(nodeOwner string) (string, error) {
	if nodeOwner == "" {
		return "", nil
	}
	if err := db.AddNodeUser(nodeOwner); err != nil {
		return "", err
	}
	var id string
	err := db.conn.QueryRow(`
		SELECT id FROM shared_albums WHERE audience = 'all'
		ORDER BY created_at LIMIT 1`).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != sql.ErrNoRows {
		return "", err
	}
	n, err := db.NodeUserCount()
	if err != nil || n < 2 {
		return "", err
	}

	tx, err := db.conn.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id = uuid.New().String()
	if _, err := tx.Exec(`
		INSERT INTO shared_albums (id, name, created_by, owner_user_id, audience)
		VALUES (?, ?, '', ?, 'all')`, id, AllUsersAlbumName, nodeOwner); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO shared_album_members (album_id, user_id, role)
		VALUES (?, ?, 'owner')`, id, nodeOwner); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// CreateGroup adds a group of users (a 部门 or 项目组).
func (db *DB) CreateGroup(name string, userIDs []string) (string, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id := uuid.New().String()
	if _, err := tx.Exec(`INSERT INTO user_groups (id, name) VALUES (?, ?)`, id, strings.TrimSpace(name)); err != nil {
		return "", err
	}
	for _, uid := range userIDs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO user_group_members (group_id, user_id) VALUES (?, ?)`, id, uid); err != nil {
			return "", err
		}
	}
	return id, tx.Commit()
}

// GrantAlbumToGroup shares an album with every member of a group.
func (db *DB) GrantAlbumToGroup(albumID, groupID, role string) error {
	_, err := db.conn.Exec(`
		INSERT INTO shared_album_groups (album_id, group_id, role) VALUES (?, ?, ?)
		ON CONFLICT(album_id, group_id) DO UPDATE SET role = excluded.role`,
		albumID, groupID, role)
	return err
}
