package database

import "time"

// Stage 4 of multi-account: a shared album is the one way a photo crosses an
// account boundary.
//
// Photos are private to whoever uploaded them. An album carries a member list,
// and being on it makes that album's photos reachable — the photos themselves,
// not the account behind them, and only through the album. The main timeline
// stays scoped to what you uploaded, the way Photos keeps a shared album apart
// from your own library.

// AlbumMember is one account's place on a shared album.
type AlbumMember struct {
	UserID  string    `json:"user_id"`
	Name    string    `json:"name,omitempty"`
	Role    string    `json:"role"` // RoleOwner, RoleContributor or RoleViewer
	AddedAt time.Time `json:"added_at"`
}

// migrateSharedAlbumMembers adds album ownership and the member list.
//
// Idempotent, like the device-credential migration: it guards on the column and
// creates tables with IF NOT EXISTS, so it needs no version gate and a partial
// application is harmless.
func (db *DB) migrateSharedAlbumMembers(nodeOwner string) error {
	if err := db.addAlbumColumnIfMissing("owner_user_id", "TEXT"); err != nil {
		return err
	}
	if _, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS shared_album_members (
			album_id TEXT NOT NULL,
			user_id  TEXT NOT NULL,
			role     TEXT NOT NULL DEFAULT 'member',
			added_at DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (album_id, user_id),
			FOREIGN KEY (album_id) REFERENCES shared_albums(id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_shared_album_members_user
			ON shared_album_members(user_id);`); err != nil {
		return err
	}

	// Albums that predate accounts belong to the node's owner.
	if nodeOwner != "" {
		if _, err := db.conn.Exec(`
			UPDATE shared_albums SET owner_user_id = ?
			WHERE owner_user_id IS NULL OR owner_user_id = ''`, nodeOwner); err != nil {
			return err
		}
	}
	// An album with no member row would be invisible to everyone, including
	// whoever made it.
	_, err := db.conn.Exec(`
		INSERT OR IGNORE INTO shared_album_members (album_id, user_id, role)
		SELECT id, owner_user_id, 'owner' FROM shared_albums
		WHERE owner_user_id IS NOT NULL AND owner_user_id != ''`)
	return err
}

func (db *DB) addAlbumColumnIfMissing(name, sqlType string) error {
	rows, err := db.conn.Query(`PRAGMA table_info(shared_albums)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if colName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.conn.Exec(`ALTER TABLE shared_albums ADD COLUMN ` + name + ` ` + sqlType)
	return err
}

// AlbumVisibleTo reports whether an account may see an album. An empty user is
// the node's owner, who sees every album on their own node.
func (db *DB) AlbumVisibleTo(albumID, userID string) (bool, error) {
	if userID == "" {
		return true, nil
	}
	sub, args := visibleAlbumsSQL(userID)
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM (`+sub+`) WHERE album_id = ?`,
		append(args, albumID)...).Scan(&n)
	return n > 0, err
}

// AddAlbumMember shares an album with an account as a contributor. Re-adding
// is harmless and never changes the role it already has.
func (db *DB) AddAlbumMember(albumID, userID string) error {
	if userID == "" {
		return nil
	}
	_, err := db.conn.Exec(`
		INSERT OR IGNORE INTO shared_album_members (album_id, user_id, role)
		VALUES (?, ?, 'contributor')`, albumID, userID)
	return err
}

// RemoveAlbumMember revokes access. The owner's own row is left alone: an album
// nobody can administer is worse than one still shared.
func (db *DB) RemoveAlbumMember(albumID, userID string) error {
	_, err := db.conn.Exec(`
		DELETE FROM shared_album_members
		WHERE album_id = ? AND user_id = ? AND role != 'owner'`, albumID, userID)
	return err
}

func (db *DB) ListAlbumMembers(albumID string) ([]*AlbumMember, error) {
	rows, err := db.conn.Query(`
		SELECT user_id, role, added_at FROM shared_album_members
		WHERE album_id = ? ORDER BY role = 'owner' DESC, added_at ASC`, albumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := []*AlbumMember{}
	for rows.Next() {
		m := &AlbumMember{}
		if err := rows.Scan(&m.UserID, &m.Role, &m.AddedAt); err != nil {
			return nil, err
		}
		if m.Role == roleLegacy {
			m.Role = RoleContributor
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// sharedWithClause matches photos reachable through an album the account is a
// member of. Empty for an unscoped caller, who can already see everything.
func sharedWithClause(userID, photoIDColumn string) (string, []any) {
	if userID == "" {
		return "", nil
	}
	sub, args := visibleAlbumsSQL(userID)
	return ` OR ` + photoIDColumn + ` IN (
		SELECT photo_id FROM shared_album_photos
		WHERE album_id IN (` + sub + `))`, args
}

// albumsForUser limits an album query to what an account may see.
func albumsForUser(userID string) (string, []any) {
	if userID == "" {
		return "", nil
	}
	sub, args := visibleAlbumsSQL(userID)
	return ` WHERE a.id IN (` + sub + `)`, args
}

// ClaimUnownedAlbums gives albums made before multi-account existed to the
// account this node is bound to, and seeds the member row they need to stay
// visible. Runs on every start, so it must no-op once settled.
func (db *DB) ClaimUnownedAlbums(nodeOwner string) error {
	if err := db.migrateSharedAlbumMembers(nodeOwner); err != nil {
		return err
	}
	return db.AddNodeUser(nodeOwner)
}
