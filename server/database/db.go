package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/model"

	_ "modernc.org/sqlite"
)

type DB struct {
	conn *sql.DB
	// path is the database file.
	path string
	// onLibraryChange runs after each library write (SetOnLibraryChange); nil when unset.
	onLibraryChange atomic.Pointer[func()]
}

func Open(dataDir string) (*DB, error) {
	dbPath := filepath.Join(dataDir, "rwc.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	// modernc.org/sqlite only recognizes "_pragma=<name>(<value>)" in the DSN
	// (the mattn/go-sqlite3-style "_journal_mode"/"_busy_timeout" params it
	// replaced are silently ignored); busy_timeout is pushed first regardless
	// of query order, see modernc.org/sqlite's applyQueryParams.
	conn, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}

	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)

	db := &DB{conn: conn, path: dbPath}
	if err := db.migrate(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}

	return db, nil
}

func (db *DB) Close() error {
	return db.conn.Close()
}

// SQL is the database's connection, for snapshots and the phone-data store.
func (db *DB) SQL() *sql.DB { return db.conn }

// SetOnLibraryChange sets fn to run after each successful CreatePhoto,
// DeletePhoto, UpdateLocation, UpdateTakenAt, CreateRecording and
// SaveTranscript, on the caller's goroutine; nil clears. The 时间线 refreshes
// its photo side from it (the upload paths live in server/api).
func (db *DB) SetOnLibraryChange(fn func()) {
	if fn == nil {
		db.onLibraryChange.Store(nil)
		return
	}
	db.onLibraryChange.Store(&fn)
}

// libraryChanged runs the SetOnLibraryChange hook, if one is set.
func (db *DB) libraryChanged() {
	if fn := db.onLibraryChange.Load(); fn != nil {
		(*fn)()
	}
}

func (db *DB) migrate() error {
	// Create base tables (idempotent)
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS photos (
			id         TEXT PRIMARY KEY,
			filename   TEXT NOT NULL,
			mime_type  TEXT NOT NULL,
			size       INTEGER NOT NULL,
			width      INTEGER DEFAULT 0,
			height     INTEGER DEFAULT 0,
				taken_at   DATETIME,
				created_at DATETIME DEFAULT (datetime('now')),
				checksum   TEXT NOT NULL,
				has_thumb  INTEGER DEFAULT 0,
				client_asset_id TEXT DEFAULT ''
		);

		CREATE INDEX IF NOT EXISTS idx_photos_taken_at ON photos(taken_at DESC);

		CREATE TABLE IF NOT EXISTS devices (
			id         TEXT PRIMARY KEY,
			name       TEXT,
			platform   TEXT,
			node_address TEXT DEFAULT '',
			last_sync  DATETIME,
			created_at DATETIME DEFAULT (datetime('now'))
		);

		CREATE TABLE IF NOT EXISTS sync_records (
			device_id  TEXT NOT NULL,
			photo_id   TEXT NOT NULL,
			synced_at  DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (device_id, photo_id)
		);
	`)
	if err != nil {
		return err
	}

	// Versioned migrations
	var version int
	err = db.conn.QueryRow("PRAGMA user_version").Scan(&version)
	if err != nil {
		return err
	}

	if version < 1 {
		if err := db.migrateV1(); err != nil {
			return fmt.Errorf("migrate v1: %w", err)
		}
	}
	if version < 2 {
		if err := db.migrateV2(); err != nil {
			return fmt.Errorf("migrate v2: %w", err)
		}
	}
	if version < 3 {
		if err := db.migrateV3(); err != nil {
			return fmt.Errorf("migrate v3: %w", err)
		}
	}
	if version < 4 {
		if err := db.migrateV4(); err != nil {
			return fmt.Errorf("migrate v4: %w", err)
		}
	}
	if version < 5 {
		if err := db.migrateV5(); err != nil {
			return fmt.Errorf("migrate v5: %w", err)
		}
	}
	if version < 6 {
		if err := db.migrateV6(); err != nil {
			return fmt.Errorf("migrate v6: %w", err)
		}
	}
	if version < 7 {
		if err := db.migrateV7(); err != nil {
			return fmt.Errorf("migrate v7: %w", err)
		}
	}
	if version < 8 {
		if err := db.migrateV8(); err != nil {
			return fmt.Errorf("migrate v8: %w", err)
		}
	}
	// Idempotent (CREATE TABLE IF NOT EXISTS), so it needs no version gate.
	if err := db.migrateDeviceCredentials(); err != nil {
		return fmt.Errorf("migrate device credentials: %w", err)
	}
	if err := db.migrateSharedAlbumMembers(""); err != nil {
		return fmt.Errorf("migrate shared album members: %w", err)
	}
	if err := db.migrateOrgSharing(); err != nil {
		return err
	}
	if err := db.migrateNodeUsers(); err != nil {
		return fmt.Errorf("migrate org sharing: %w", err)
	}
	if err := db.migrateBursts(); err != nil {
		return fmt.Errorf("migrate bursts: %w", err)
	}
	if err := db.migrateRecordings(); err != nil {
		return fmt.Errorf("migrate recordings: %w", err)
	}
	if err := db.migrateMemos(); err != nil {
		return err
	}
	if err := db.migrateApps(); err != nil {
		return err
	}
	if err := db.migrateTranscripts(); err != nil {
		return fmt.Errorf("migrate transcripts: %w", err)
	}
	if err := db.migrateDocuments(); err != nil {
		return fmt.Errorf("migrate documents: %w", err)
	}
	if err := db.migrateMaterials(); err != nil {
		return fmt.Errorf("migrate materials: %w", err)
	}
	if err := db.migrateWiki(); err != nil {
		return fmt.Errorf("migrate wiki: %w", err)
	}
	if err := db.migrateNodeMeta(); err != nil {
		return fmt.Errorf("migrate node meta: %w", err)
	}
	if err := db.migrateAgents(); err != nil {
		return fmt.Errorf("migrate agents: %w", err)
	}

	return nil
}

// migrateV8 adds photo ownership, the groundwork for per-account libraries.
// Adding the column changes no behaviour on its own: nothing filters on it yet.
// Existing rows are left NULL here and claimed by AssignMissingOwners, which
// knows which account this node belongs to.
func (db *DB) migrateV8() error {
	if err := db.addPhotoColumnIfMissing("owner_user_id", "TEXT"); err != nil {
		return err
	}
	if _, err := db.conn.Exec(`
		CREATE INDEX IF NOT EXISTS idx_photos_owner
		ON photos(owner_user_id, COALESCE(taken_at, created_at) DESC)`); err != nil {
		return err
	}
	_, err := db.conn.Exec(`PRAGMA user_version = 8`)
	return err
}

// addPhotoColumnIfMissing adds a column to photos when it isn't already there,
// so a re-run (or a partially applied migration) is harmless.
func (db *DB) addPhotoColumnIfMissing(name, sqlType string) error {
	rows, err := db.conn.Query(`PRAGMA table_info(photos)`)
	if err != nil {
		return err
	}
	present := false
	for rows.Next() {
		var cid int
		var col, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &col, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if col == name {
			present = true
		}
	}
	rows.Close()
	if present {
		return nil
	}
	_, err = db.conn.Exec(`ALTER TABLE photos ADD COLUMN ` + name + ` ` + sqlType)
	return err
}

// AssignMissingOwners claims every unowned photo for userID and reports how many
// it claimed. Everything already in a node's library predates multi-account, so
// it belongs to the account the node is bound to. Idempotent: safe to run on
// every startup.
func (db *DB) AssignMissingOwners(userID string) (int, error) {
	if userID == "" {
		return 0, nil
	}
	res, err := db.conn.Exec(`
		UPDATE photos SET owner_user_id = ?
		WHERE owner_user_id IS NULL OR owner_user_id = ''`, userID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// CountPhotosWithoutOwner reports how many photos still have no owner — used to
// verify the ownership backfill landed before anything starts relying on it.
func (db *DB) CountPhotosWithoutOwner() (int, error) {
	var n int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM photos
		WHERE owner_user_id IS NULL OR owner_user_id = ''`).Scan(&n)
	return n, err
}

// migrateV7 adds the GPS columns. The coordinates were always preserved inside
// the stored originals; this indexes them so the library can filter and map by
// place without re-reading every file.
func (db *DB) migrateV7() error {
	existing := map[string]bool{}
	rows, err := db.conn.Query(`PRAGMA table_info(photos)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		existing[name] = true
	}
	rows.Close()

	for _, col := range []string{"latitude", "longitude"} {
		if existing[col] {
			continue
		}
		if _, err := db.conn.Exec(`ALTER TABLE photos ADD COLUMN ` + col + ` REAL`); err != nil {
			return err
		}
	}

	// Partial index: only a minority of photos carry a fix, and map/filter
	// queries only ever ask for the ones that do.
	if _, err := db.conn.Exec(`
		CREATE INDEX IF NOT EXISTS idx_photos_location
		ON photos(latitude, longitude) WHERE latitude IS NOT NULL`); err != nil {
		return err
	}

	_, err = db.conn.Exec(`PRAGMA user_version = 7`)
	return err
}

func (db *DB) migrateV1() error {
	// Add device_id column to photos
	// Check if column already exists (in case of partial migration)
	rows, err := db.conn.Query("PRAGMA table_info(photos)")
	if err != nil {
		return err
	}
	hasDeviceID := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "device_id" {
			hasDeviceID = true
		}
	}
	rows.Close()

	if !hasDeviceID {
		_, err := db.conn.Exec(`ALTER TABLE photos ADD COLUMN device_id TEXT DEFAULT ''`)
		if err != nil {
			return err
		}
	}

	// Drop old unique checksum index, create device+checksum unique index
	db.conn.Exec(`DROP INDEX IF EXISTS idx_photos_checksum`)
	_, err = db.conn.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_photos_device_checksum ON photos(device_id, checksum)`)
	if err != nil {
		return err
	}

	// Create shared_albums table
	_, err = db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS shared_albums (
			id             TEXT PRIMARY KEY,
			name           TEXT NOT NULL,
			cover_photo_id TEXT DEFAULT '',
			created_by     TEXT NOT NULL,
			created_at     DATETIME DEFAULT (datetime('now')),
			updated_at     DATETIME DEFAULT (datetime('now'))
		);

		CREATE TABLE IF NOT EXISTS shared_album_photos (
			album_id   TEXT NOT NULL,
			photo_id   TEXT NOT NULL,
			added_by   TEXT NOT NULL,
			added_at   DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (album_id, photo_id),
			FOREIGN KEY (album_id) REFERENCES shared_albums(id) ON DELETE CASCADE,
			FOREIGN KEY (photo_id) REFERENCES photos(id) ON DELETE CASCADE
		);
	`)
	if err != nil {
		return err
	}

	_, err = db.conn.Exec(`PRAGMA user_version = 1`)
	return err
}

// Photo operations

// utcArg is how a photo time goes to SQLite: in UTC, always. The driver
// writes a time.Time as its String() and the columns are compared as text,
// so only one zone keeps text order equal to time order (and an unnamed
// fixed zone, as an EXIF offset gives, is written in a form the driver
// cannot read back). A nil time is NULL.
func utcArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func (db *DB) CreatePhoto(p *model.Photo) error {
	_, err := db.conn.Exec(`
		INSERT INTO photos (id, filename, mime_type, size, width, height, taken_at, checksum, device_id, client_asset_id, latitude, longitude, owner_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Filename, p.MimeType, p.Size, p.Width, p.Height, utcArg(p.TakenAt), p.Checksum, p.DeviceID, p.ClientAssetID, p.Latitude, p.Longitude, p.OwnerUserID,
	)
	if err == nil {
		db.libraryChanged()
	}
	return err
}

func (db *DB) SaveLocalAlbumMemberships(deviceID, photoID, clientAssetID string, albums []model.LocalAlbum) error {
	if deviceID == "" || photoID == "" || len(albums) == 0 {
		return nil
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if clientAssetID != "" {
		if _, err := tx.Exec(
			`DELETE FROM local_album_photos WHERE device_id = ? AND client_asset_id = ?`,
			deviceID,
			clientAssetID,
		); err != nil {
			return err
		}
	}

	for _, album := range albums {
		if album.LocalID == "" {
			continue
		}
		name := strings.TrimSpace(album.Name)
		if name == "" {
			name = "未命名相册"
		}
		if _, err := tx.Exec(`
			INSERT INTO local_albums (device_id, local_id, name, updated_at)
			VALUES (?, ?, ?, datetime('now'))
			ON CONFLICT(device_id, local_id) DO UPDATE SET
				name = excluded.name,
				updated_at = datetime('now')`,
			deviceID,
			album.LocalID,
			name,
		); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO local_album_photos (device_id, local_album_id, photo_id, client_asset_id)
			VALUES (?, ?, ?, ?)`,
			deviceID,
			album.LocalID,
			photoID,
			clientAssetID,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (db *DB) ListLocalAlbumsForPhoto(photoID string) ([]model.LocalAlbum, error) {
	rows, err := db.conn.Query(`
		SELECT a.device_id, a.local_id, a.name, a.created_at, a.updated_at
		FROM local_album_photos ap
		JOIN local_albums a ON a.device_id = ap.device_id AND a.local_id = ap.local_album_id
		WHERE ap.photo_id = ?
		ORDER BY a.name COLLATE NOCASE ASC`,
		photoID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var albums []model.LocalAlbum
	for rows.Next() {
		var album model.LocalAlbum
		if err := rows.Scan(&album.DeviceID, &album.LocalID, &album.Name, &album.CreatedAt, &album.UpdatedAt); err != nil {
			return nil, err
		}
		albums = append(albums, album)
	}
	return albums, rows.Err()
}

func (db *DB) GetPhoto(id string) (*model.Photo, error) {
	p := &model.Photo{}
	err := db.conn.QueryRow(`
		SELECT id, filename, mime_type, size, width, height, taken_at, created_at, checksum, has_thumb, device_id, client_asset_id, latitude, longitude, COALESCE(owner_user_id, '')
		FROM photos WHERE id = ?`, id,
	).Scan(&p.ID, &p.Filename, &p.MimeType, &p.Size, &p.Width, &p.Height, &p.TakenAt, &p.CreatedAt, &p.Checksum, &p.HasThumb, &p.DeviceID, &p.ClientAssetID, &p.Latitude, &p.Longitude, &p.OwnerUserID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return p, err
}

// Photo columns, listed once so every query selects the same shape and
// scanPhotos can read any of them.
const photoColumns = `id, filename, mime_type, size, width, height, taken_at, created_at, checksum, has_thumb, device_id, client_asset_id, latitude, longitude, COALESCE(owner_user_id, '')`

// ownerClause limits a photo query to one account.
//
// An empty owner means unrestricted, which is what the node's owner and the
// bundled desktop app get: the admin may see users' photos, and can read the
// files off the disk regardless. A member is scoped to their own photos.
//
// Legacy rows with no owner fall outside every scoped query. They belong to the
// node's owner, who is unscoped and sees them anyway.
func ownerClause(owner string) (string, []any) {
	if owner == "" {
		return "", nil
	}
	return " AND COALESCE(owner_user_id, '') = ?", []any{owner}
}

// ListPhotos is one page of the timeline, newest first: the page after
// before, or the first page when before is nil.
func (db *DB) ListPhotos(owner string, before *PageCursor, limit int) ([]*model.Photo, error) {
	after, args := timelineAfter(before)
	scope, scopeArgs := ownerClause(owner)
	args = append(args, scopeArgs...)
	args = append(args, limit)

	rows, err := db.conn.Query(`
		SELECT `+photoColumns+`
		FROM photos
		WHERE 1=1`+after+notLiveClause+scope+
		timelineOrder+`
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanPhotos(rows)
}

// ListPhotosWithShared is one page of an account's timeline with the photos
// shared with it mixed in: its own, and those in albums it can see (the
// 「显示共享给我的照片」 switch). An empty owner is the whole node already.
func (db *DB) ListPhotosWithShared(owner string, before *PageCursor, limit int) ([]*model.Photo, error) {
	if owner == "" {
		return db.ListPhotos(owner, before, limit)
	}
	after, args := timelineAfter(before)
	shared, sharedArgs := sharedWithClause(owner, "id")
	args = append(args, owner)
	args = append(args, sharedArgs...)
	args = append(args, limit)

	rows, err := db.conn.Query(`
		SELECT `+photoColumns+`
		FROM photos
		WHERE 1=1`+after+notLiveClause+`
		AND (COALESCE(owner_user_id, '') = ?`+shared+`)`+
		timelineOrder+`
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

// CountPhotosWithShared counts what ListPhotosWithShared pages through.
func (db *DB) CountPhotosWithShared(owner string) (int, error) {
	if owner == "" {
		return db.CountPhotos(owner, "")
	}
	shared, sharedArgs := sharedWithClause(owner, "id")
	args := append([]any{owner}, sharedArgs...)
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM photos WHERE 1=1`+notLiveClause+`
		AND (COALESCE(owner_user_id, '') = ?`+shared+`)`, args...).Scan(&n)
	return n, err
}

// ListPhotosAfterID pages through every photo by id, Live Photo motion
// clips left out as in ListPhotos: at most limit photos whose id sorts after
// after ("" starts at the beginning). Maintenance passes page this way, not
// by capture time: taken_at is compared as text, and rows stored in
// different zones (New York time before the fixtakenzone backfill, UTC
// since) sort out of order, so a time cursor repeats pages and stops early.
func (db *DB) ListPhotosAfterID(after string, limit int) ([]*model.Photo, error) {
	rows, err := db.conn.Query(`
		SELECT `+photoColumns+`
		FROM photos
		WHERE id > ?`+notLiveClause+`
		ORDER BY id
		LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

func (db *DB) ListPhotosByDevice(owner, deviceID string, before *PageCursor, limit int) ([]*model.Photo, error) {
	after, afterArgs := timelineAfter(before)
	args := append([]any{deviceID}, afterArgs...)
	scope, scopeArgs := ownerClause(owner)
	args = append(args, scopeArgs...)
	args = append(args, limit)

	rows, err := db.conn.Query(`
		SELECT `+photoColumns+`
		FROM photos
		WHERE (device_id = ? OR device_id = '')`+after+notLiveClause+scope+
		timelineOrder+`
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanPhotos(rows)
}

// CountPhotos returns how many photos the library holds, within the caller's
// scope. An empty deviceID counts every device; otherwise it counts that device
// only, matching ListPhotosForDevice so a filtered view shows a truthful total.
func (db *DB) CountPhotos(owner, deviceID string) (int, error) {
	where := "WHERE 1=1"
	args := []any{}
	if deviceID != "" {
		where = "WHERE device_id = ?"
		args = append(args, deviceID)
	}
	scope, scopeArgs := ownerClause(owner)
	args = append(args, scopeArgs...)

	var n int
	err := db.conn.QueryRow(
		"SELECT COUNT(*) FROM photos "+where+notLiveClause+scope, args...).Scan(&n)
	return n, err
}

// ListPlaces clusters geotagged photos onto a grid of the given cell size in
// degrees, so the map can show a handful of pins instead of twenty thousand.
// A larger cellSize means coarser clusters; callers scale it with zoom.
func (db *DB) ListPlaces(owner string, cellSize float64) ([]*model.Place, error) {
	if cellSize <= 0 {
		cellSize = 0.05 // ~5 km
	}
	// The cover-photo subquery needs the same scope as the cluster it labels,
	// or a pin could be illustrated with someone else's photo.
	scope, scopeArgs := ownerClause(owner)
	coverScope := strings.ReplaceAll(scope, "owner_user_id", "p2.owner_user_id")
	outerScope := strings.ReplaceAll(scope, "owner_user_id", "p.owner_user_id")

	args := []any{cellSize, cellSize, cellSize, cellSize}
	args = append(args, scopeArgs...) // cover subquery
	args = append(args, scopeArgs...) // outer WHERE
	args = append(args, cellSize, cellSize)

	rows, err := db.conn.Query(`
		SELECT
			AVG(latitude), AVG(longitude), COUNT(*),
			MIN(latitude), MAX(latitude), MIN(longitude), MAX(longitude),
			(SELECT p2.id FROM photos p2
			 WHERE p2.latitude IS NOT NULL
			   AND CAST(p2.latitude / ? AS INTEGER) = CAST(p.latitude / ? AS INTEGER)
			   AND CAST(p2.longitude / ? AS INTEGER) = CAST(p.longitude / ? AS INTEGER)`+coverScope+`
			 ORDER BY COALESCE(p2.taken_at, p2.created_at) DESC LIMIT 1)
		FROM photos p
		WHERE p.latitude IS NOT NULL AND p.longitude IS NOT NULL`+outerScope+`
		GROUP BY CAST(p.latitude / ? AS INTEGER), CAST(p.longitude / ? AS INTEGER)
		ORDER BY COUNT(*) DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	places := []*model.Place{}
	for rows.Next() {
		pl := &model.Place{}
		var cover *string
		if err := rows.Scan(&pl.Latitude, &pl.Longitude, &pl.Count,
			&pl.MinLatitude, &pl.MaxLatitude, &pl.MinLongitude, &pl.MaxLongitude,
			&cover); err != nil {
			return nil, err
		}
		if cover != nil {
			pl.CoverPhotoID = *cover
		}
		places = append(places, pl)
	}
	return places, rows.Err()
}

// ListPhotosInBounds returns geotagged photos inside a bounding box, newest
// first — what a click on a map pin shows.
func (db *DB) ListPhotosInBounds(owner string, minLat, maxLat, minLon, maxLon float64, limit int) ([]*model.Photo, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	scope, scopeArgs := ownerClause(owner)
	args := []any{minLat, maxLat, minLon, maxLon}
	args = append(args, scopeArgs...)
	args = append(args, limit)

	rows, err := db.conn.Query(`
		SELECT `+photoColumns+`
		FROM photos
		WHERE latitude BETWEEN ? AND ? AND longitude BETWEEN ? AND ?`+notLiveClause+scope+`
		ORDER BY COALESCE(taken_at, created_at) DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

// UpdateLocation sets (or clears, with nil) a photo's GPS fix.
func (db *DB) UpdateLocation(id string, lat, lon *float64) error {
	_, err := db.conn.Exec(
		"UPDATE photos SET latitude = ?, longitude = ? WHERE id = ?", lat, lon, id)
	if err == nil {
		db.libraryChanged()
	}
	return err
}

// CountPhotosWithLocation reports how many photos carry an indexed GPS fix.
func (db *DB) CountPhotosWithLocation() (int, error) {
	var n int
	err := db.conn.QueryRow(
		"SELECT COUNT(*) FROM photos WHERE latitude IS NOT NULL").Scan(&n)
	return n, err
}

// UpdateTakenAt rewrites a photo's capture time, stored in UTC. Used to
// repair imported photos whose date came from a copy-rewritten file mtime.
func (db *DB) UpdateTakenAt(id string, takenAt time.Time) error {
	_, err := db.conn.Exec("UPDATE photos SET taken_at = ? WHERE id = ?", utcArg(&takenAt), id)
	if err == nil {
		db.libraryChanged()
	}
	return err
}

// ListPhotosForDevice lists photos belonging to exactly deviceID. Unlike
// ListPhotosByDevice (the mobile "my photos" view, which also folds in legacy
// rows with an empty device_id), this is the strict filter behind an explicit
// device picker — selecting "电脑导入" must not also surface legacy photos.
func (db *DB) ListPhotosForDevice(owner, deviceID string, before *PageCursor, limit int) ([]*model.Photo, error) {
	after, afterArgs := timelineAfter(before)
	args := append([]any{deviceID}, afterArgs...)
	scope, scopeArgs := ownerClause(owner)
	args = append(args, scopeArgs...)
	args = append(args, limit)

	rows, err := db.conn.Query(`
		SELECT `+photoColumns+`
		FROM photos
		WHERE device_id = ?`+after+notLiveClause+scope+
		timelineOrder+`
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanPhotos(rows)
}

func scanPhotos(rows *sql.Rows) ([]*model.Photo, error) {
	var photos []*model.Photo
	for rows.Next() {
		p := &model.Photo{}
		if err := rows.Scan(&p.ID, &p.Filename, &p.MimeType, &p.Size, &p.Width, &p.Height, &p.TakenAt, &p.CreatedAt, &p.Checksum, &p.HasThumb, &p.DeviceID, &p.ClientAssetID, &p.Latitude, &p.Longitude, &p.OwnerUserID); err != nil {
			return nil, err
		}
		photos = append(photos, p)
	}
	return photos, rows.Err()
}

func (db *DB) ListAllPhotos() ([]*model.Photo, error) {
	rows, err := db.conn.Query(`
		SELECT id, filename, mime_type, size, width, height, taken_at, created_at, checksum, has_thumb, device_id, client_asset_id, latitude, longitude, COALESCE(owner_user_id, '')
		FROM photos ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

// VisibleIDs narrows a set of photo ids to those the given account may see.
//
// An empty owner sees everything, so the whole set comes back untouched — the
// common case, and it costs no query at all.
func (db *DB) VisibleIDs(owner string, ids []string) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	if owner == "" {
		for _, id := range ids {
			out[id] = true
		}
		return out, nil
	}
	if len(ids) == 0 {
		return out, nil
	}

	shared, sharedArgs := sharedWithClause(owner, "id")
	args := make([]any, 0, len(ids)+2)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, owner)
	args = append(args, sharedArgs...)
	rows, err := db.conn.Query(
		"SELECT id FROM photos WHERE id IN (?"+strings.Repeat(",?", len(ids)-1)+
			") AND (COALESCE(owner_user_id, '') = ?"+shared+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ListBackedUpAssetIDs reports which phone assets this account has stored here.
// The phone uses it to decide what is safe to delete locally, so leaking
// another account's ids could mark a photo backed up that never was.
func (db *DB) ListBackedUpAssetIDs(owner string) ([]string, error) {
	scope, args := ownerClause(owner)
	rows, err := db.conn.Query(`
		SELECT DISTINCT client_asset_id
		FROM photos
		WHERE client_asset_id IS NOT NULL AND client_asset_id != ''`+scope+`
		ORDER BY client_asset_id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (db *DB) DeletePhoto(id string) error {
	if _, err := db.conn.Exec("DELETE FROM photos WHERE id = ?", id); err != nil {
		return err
	}
	if err := db.DeleteTranscript(model.TranscriptVideo, id); err != nil {
		return err
	}
	if err := db.forgetBurstMembership(id); err != nil {
		return err
	}
	db.libraryChanged()
	return nil
}

// CheckDuplicates returns which of these files an account already has here.
// Per account, because a phone takes "duplicate" to mean backed up and may
// delete its copy: the same picture in another user's library, which this
// one cannot see, is no backup of theirs. An empty owner (a node bound to no
// account) asks about the whole library.
func (db *DB) CheckDuplicates(owner string, checksums []string) ([]string, error) {
	existing := make([]string, 0)
	for _, cs := range checksums {
		ok, err := db.HasPhotoChecksum(owner, cs)
		if err != nil {
			return nil, err
		}
		if ok {
			existing = append(existing, cs)
		}
	}
	return existing, nil
}

// HasPhotoChecksum reports whether a photo or video with these bytes is in
// an account's library, from any device; "" looks in everyone's.
func (db *DB) HasPhotoChecksum(owner, checksum string) (bool, error) {
	if owner == "" {
		return db.hasChecksum(`SELECT 1 FROM photos WHERE checksum = ? LIMIT 1`, checksum)
	}
	return db.hasChecksum(`SELECT 1 FROM photos WHERE checksum = ?
		AND COALESCE(owner_user_id, '') = ? LIMIT 1`, checksum, owner)
}

func (db *DB) hasChecksum(query string, args ...any) (bool, error) {
	var one int
	err := db.conn.QueryRow(query, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (db *DB) SetThumbReady(id string) error {
	_, err := db.conn.Exec("UPDATE photos SET has_thumb = 1 WHERE id = ?", id)
	return err
}

// ListPhotosWithoutThumb returns photos still missing a thumbnail, used to
// backfill items uploaded before thumbnail support existed (e.g. videos).
func (db *DB) ListPhotosWithoutThumb() ([]*model.Photo, error) {
	rows, err := db.conn.Query(`
		SELECT id, filename, mime_type, size, width, height, taken_at, created_at, checksum, has_thumb, device_id, client_asset_id, latitude, longitude, COALESCE(owner_user_id, '')
		FROM photos WHERE has_thumb = 0 ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

func (db *DB) PhotoCount() (int, error) {
	var count int
	err := db.conn.QueryRow("SELECT COUNT(*) FROM photos WHERE mime_type LIKE 'image/%'").Scan(&count)
	return count, err
}

func (db *DB) VideoCount() (int, error) {
	var count int
	err := db.conn.QueryRow("SELECT COUNT(*) FROM photos WHERE mime_type LIKE 'video/%'").Scan(&count)
	return count, err
}

// Device operations

func (db *DB) CreateDevice(d *model.Device) error {
	_, err := db.conn.Exec(`
		INSERT INTO devices (id, name, platform, node_address) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, platform = excluded.platform, node_address = excluded.node_address`,
		d.ID, d.Name, d.Platform, d.NodeAddress,
	)
	return err
}

func (db *DB) GetDevice(id string) (*model.Device, error) {
	d := &model.Device{}
	err := db.conn.QueryRow("SELECT id, name, platform, node_address, last_sync, created_at FROM devices WHERE id = ?", id).
		Scan(&d.ID, &d.Name, &d.Platform, &d.NodeAddress, &d.LastSync, &d.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return d, err
}

func (db *DB) UpdateDeviceLastSync(id string) error {
	_, err := db.conn.Exec("UPDATE devices SET last_sync = datetime('now') WHERE id = ?", id)
	return err
}

func (db *DB) ListDevices() ([]*model.Device, error) {
	rows, err := db.conn.Query("SELECT id, name, platform, node_address, last_sync, created_at FROM devices")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var devices []*model.Device
	for rows.Next() {
		d := &model.Device{}
		if err := rows.Scan(&d.ID, &d.Name, &d.Platform, &d.NodeAddress, &d.LastSync, &d.CreatedAt); err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

// Album operations

func (db *DB) CreateAlbum(a *model.SharedAlbum) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
		INSERT INTO shared_albums (id, name, created_by, owner_user_id)
		VALUES (?, ?, ?, ?)`, a.ID, a.Name, a.CreatedBy, a.OwnerUserID); err != nil {
		return err
	}
	// Seed the creator's membership in the same transaction: an album with no
	// member row is invisible to everyone, its creator included.
	if a.OwnerUserID != "" {
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO shared_album_members (album_id, user_id, role)
			VALUES (?, ?, 'owner')`, a.ID, a.OwnerUserID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListAlbums returns the albums an account may see. An empty user is the node's
// owner, who sees every album on their own node.
func (db *DB) ListAlbums(userID string) ([]*model.SharedAlbum, error) {
	scope, args := albumsForUser(userID)
	rows, err := db.conn.Query(`
		SELECT a.id, a.name, a.cover_photo_id, a.created_by, COALESCE(d.name, ''), a.created_at, a.updated_at,
		       COALESCE(a.owner_user_id, ''), a.audience,
		       (SELECT COUNT(*) FROM shared_album_photos WHERE album_id = a.id)
		FROM shared_albums a
		LEFT JOIN devices d ON d.id = a.created_by`+scope+`
		ORDER BY a.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var albums []*model.SharedAlbum
	for rows.Next() {
		a := &model.SharedAlbum{}
		if err := rows.Scan(&a.ID, &a.Name, &a.CoverPhotoID, &a.CreatedBy, &a.CreatedByName, &a.CreatedAt, &a.UpdatedAt, &a.OwnerUserID, &a.Audience, &a.PhotoCount); err != nil {
			return nil, err
		}
		albums = append(albums, a)
	}
	return albums, rows.Err()
}

func (db *DB) GetAlbum(id string) (*model.SharedAlbum, error) {
	a := &model.SharedAlbum{}
	err := db.conn.QueryRow(`
		SELECT a.id, a.name, a.cover_photo_id, a.created_by, COALESCE(d.name, ''), a.created_at, a.updated_at,
		       COALESCE(a.owner_user_id, ''), a.audience,
		       (SELECT COUNT(*) FROM shared_album_photos WHERE album_id = a.id)
		FROM shared_albums a
		LEFT JOIN devices d ON d.id = a.created_by
		WHERE a.id = ?`, id).
		Scan(&a.ID, &a.Name, &a.CoverPhotoID, &a.CreatedBy, &a.CreatedByName, &a.CreatedAt, &a.UpdatedAt, &a.OwnerUserID, &a.Audience, &a.PhotoCount)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return a, err
}

func (db *DB) UpdateAlbum(id, name string) error {
	_, err := db.conn.Exec(`UPDATE shared_albums SET name = ?, updated_at = datetime('now') WHERE id = ?`, name, id)
	return err
}

func (db *DB) DeleteAlbum(id string) error {
	_, err := db.conn.Exec("DELETE FROM shared_albums WHERE id = ?", id)
	return err
}

func (db *DB) AddPhotosToAlbum(albumID string, photoIDs []string, addedBy string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO shared_album_photos (album_id, photo_id, added_by) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, pid := range photoIDs {
		if _, err := stmt.Exec(albumID, pid, addedBy); err != nil {
			return err
		}
	}

	// Update album cover if not set
	_, err = tx.Exec(`
		UPDATE shared_albums SET
			cover_photo_id = CASE WHEN cover_photo_id = '' THEN ? ELSE cover_photo_id END,
			updated_at = datetime('now')
		WHERE id = ?`, photoIDs[0], albumID)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func (db *DB) RemovePhotoFromAlbum(albumID, photoID string) error {
	_, err := db.conn.Exec("DELETE FROM shared_album_photos WHERE album_id = ? AND photo_id = ?", albumID, photoID)
	if err != nil {
		return err
	}
	// Update updated_at
	_, err = db.conn.Exec("UPDATE shared_albums SET updated_at = datetime('now') WHERE id = ?", albumID)
	return err
}

// ListAlbumPhotos is one page of an album, most recently added first: the
// page after before, or the first page when before is nil.
func (db *DB) ListAlbumPhotos(albumID string, before *PageCursor, limit int) ([]*model.AlbumPhotoEntry, error) {
	q := `SELECT p.id, p.filename, p.mime_type, p.size, p.width, p.height, p.taken_at, p.created_at,
	             p.checksum, p.has_thumb, p.device_id, p.client_asset_id, COALESCE(p.owner_user_id, ''),
	             ap.added_by, COALESCE(d.name, ''), ap.added_at
	      FROM shared_album_photos ap
	      JOIN photos p ON p.id = ap.photo_id
	      LEFT JOIN devices d ON d.id = ap.added_by
	      WHERE ap.album_id = ?`
	args := []any{albumID}

	switch {
	case before == nil:
	case before.BeforeID == "":
		// An old client. added_at is SQLite's datetime('now'): UTC text
		// without a zone, so the bound goes in UTC. As a time.Time the
		// driver writes it with a " +0000 UTC" suffix, which sorts after the
		// bare text of the same second: the cursor's own second stays in
		// the next page. A batch added in one go shares that second, and a
		// page can end inside it.
		q += ` AND ap.added_at < ?`
		args = append(args, utcArg(&before.Before))
	default:
		// The cursor in added_at's own form compares equal to the row it
		// came from; the photo id orders the rows of one second.
		at := sqliteDatetime(before.Before)
		q += ` AND (ap.added_at < ? OR (ap.added_at = ? AND ap.photo_id < ?))`
		args = append(args, at, at, before.BeforeID)
	}
	q += ` ORDER BY ap.added_at DESC, ap.photo_id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := db.conn.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*model.AlbumPhotoEntry
	for rows.Next() {
		e := &model.AlbumPhotoEntry{}
		if err := rows.Scan(&e.ID, &e.Filename, &e.MimeType, &e.Size, &e.Width, &e.Height,
			&e.TakenAt, &e.CreatedAt, &e.Checksum, &e.HasThumb, &e.DeviceID,
			&e.ClientAssetID, &e.OwnerUserID, &e.AddedBy, &e.AddedByName, &e.AddedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (db *DB) migrateV2() error {
	// Add node_address column to devices
	rows, err := db.conn.Query("PRAGMA table_info(devices)")
	if err != nil {
		return err
	}
	hasNodeAddress := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "node_address" {
			hasNodeAddress = true
		}
	}
	rows.Close()

	if !hasNodeAddress {
		_, err := db.conn.Exec(`ALTER TABLE devices ADD COLUMN node_address TEXT DEFAULT ''`)
		if err != nil {
			return err
		}
	}

	_, err = db.conn.Exec(`PRAGMA user_version = 2`)
	return err
}

func (db *DB) migrateV6() error {
	rows, err := db.conn.Query("PRAGMA table_info(devices)")
	if err != nil {
		return err
	}
	hasNodeAddress := false
	hasLegacyIP := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "node_address" {
			hasNodeAddress = true
		}
		if name == "tailscale_ip" {
			hasLegacyIP = true
		}
	}
	rows.Close()

	if !hasNodeAddress {
		if _, err := db.conn.Exec(`ALTER TABLE devices ADD COLUMN node_address TEXT DEFAULT ''`); err != nil {
			return err
		}
	}
	if hasLegacyIP {
		if _, err := db.conn.Exec(`UPDATE devices SET node_address = tailscale_ip WHERE node_address = '' AND tailscale_ip != ''`); err != nil {
			return err
		}
	}

	_, err = db.conn.Exec(`PRAGMA user_version = 6`)
	return err
}

func (db *DB) DeleteDevice(id string) error {
	_, err := db.conn.Exec("DELETE FROM devices WHERE id = ?", id)
	return err
}

func (db *DB) UpdateDeviceNodeAddress(id, ip string) error {
	_, err := db.conn.Exec("UPDATE devices SET node_address = ? WHERE id = ?", ip, id)
	return err
}

// GetDeviceNames returns a map of device ID to device name for the given IDs.
func (db *DB) GetDeviceNames(ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := db.conn.Query(
		"SELECT id, name FROM devices WHERE id IN ("+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	m := make(map[string]string)
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		m[id] = name
	}
	return m, rows.Err()
}

func (db *DB) migrateV3() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS plugins (
			id           TEXT PRIMARY KEY,
			name         TEXT NOT NULL,
			version      TEXT NOT NULL DEFAULT '',
			description  TEXT NOT NULL DEFAULT '',
			author       TEXT NOT NULL DEFAULT '',
			entry        TEXT NOT NULL,
			permissions  TEXT NOT NULL DEFAULT '[]',
			data_flow    TEXT NOT NULL DEFAULT 'local',
			image        TEXT NOT NULL DEFAULT '',
			port         INTEGER NOT NULL DEFAULT 0,
			status       TEXT NOT NULL DEFAULT 'enabled',
			installed_at DATETIME NOT NULL DEFAULT (datetime('now'))
		);
		CREATE TABLE IF NOT EXISTS plugin_tasks (
			id           TEXT PRIMARY KEY,
			plugin_id    TEXT NOT NULL,
			user_id      TEXT NOT NULL DEFAULT '',
			type         TEXT NOT NULL,
			params       TEXT NOT NULL DEFAULT '{}',
			status       TEXT NOT NULL DEFAULT 'queued',
			progress     INTEGER NOT NULL DEFAULT 0,
			result_url   TEXT NOT NULL DEFAULT '',
			error        TEXT NOT NULL DEFAULT '',
			callback_url TEXT NOT NULL DEFAULT '',
			created_at   DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at   DATETIME NOT NULL DEFAULT (datetime('now')),
			FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE
		);
	`)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(`PRAGMA user_version = 3`)
	return err
}

func (db *DB) migrateV4() error {
	rows, err := db.conn.Query("PRAGMA table_info(photos)")
	if err != nil {
		return err
	}
	hasClientAssetID := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "client_asset_id" {
			hasClientAssetID = true
		}
	}
	rows.Close()

	if !hasClientAssetID {
		if _, err := db.conn.Exec(`ALTER TABLE photos ADD COLUMN client_asset_id TEXT DEFAULT ''`); err != nil {
			return err
		}
	}

	_, err = db.conn.Exec(`PRAGMA user_version = 4`)
	return err
}

func (db *DB) migrateV5() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS local_albums (
			device_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			name       TEXT NOT NULL,
			created_at DATETIME DEFAULT (datetime('now')),
			updated_at DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (device_id, local_id)
		);

		CREATE TABLE IF NOT EXISTS local_album_photos (
			device_id       TEXT NOT NULL,
			local_album_id  TEXT NOT NULL,
			photo_id        TEXT NOT NULL,
			client_asset_id TEXT DEFAULT '',
			added_at        DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (device_id, local_album_id, photo_id),
			FOREIGN KEY (photo_id) REFERENCES photos(id) ON DELETE CASCADE,
			FOREIGN KEY (device_id, local_album_id)
				REFERENCES local_albums(device_id, local_id) ON DELETE CASCADE
		);

		CREATE INDEX IF NOT EXISTS idx_local_album_photos_asset
			ON local_album_photos(device_id, client_asset_id);
		CREATE INDEX IF NOT EXISTS idx_local_album_photos_photo
			ON local_album_photos(photo_id);
		PRAGMA user_version = 5;
	`)
	return err
}

// --- Plugin operations ---

func (db *DB) InsertPlugin(p *model.Plugin) error {
	perms, _ := json.Marshal(p.Permissions)
	_, err := db.conn.Exec(`
		INSERT INTO plugins (id, name, version, description, author, entry, permissions, data_flow, image, port, status, installed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Version, p.Description, p.Author, p.Entry,
		string(perms), p.DataFlow, p.Image, p.Port, p.Status, p.InstalledAt,
	)
	return err
}

func (db *DB) GetPlugin(id string) (*model.Plugin, error) {
	row := db.conn.QueryRow(`SELECT id, name, version, description, author, entry, permissions, data_flow, image, port, status, installed_at FROM plugins WHERE id = ?`, id)
	return scanPlugin(row)
}

func (db *DB) ListPlugins() ([]*model.Plugin, error) {
	rows, err := db.conn.Query(`SELECT id, name, version, description, author, entry, permissions, data_flow, image, port, status, installed_at FROM plugins ORDER BY installed_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Plugin
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (db *DB) UpdatePluginStatus(id, status string) error {
	_, err := db.conn.Exec(`UPDATE plugins SET status = ? WHERE id = ?`, status, id)
	return err
}

func (db *DB) DeletePlugin(id string) error {
	_, err := db.conn.Exec(`DELETE FROM plugins WHERE id = ?`, id)
	return err
}

type pluginScanner interface {
	Scan(dest ...any) error
}

func scanPlugin(s pluginScanner) (*model.Plugin, error) {
	var p model.Plugin
	var permsJSON string
	err := s.Scan(&p.ID, &p.Name, &p.Version, &p.Description, &p.Author, &p.Entry,
		&permsJSON, &p.DataFlow, &p.Image, &p.Port, &p.Status, &p.InstalledAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(permsJSON), &p.Permissions); err != nil {
		return nil, fmt.Errorf("unmarshal permissions: %w", err)
	}
	return &p, nil
}

// --- Task operations ---

func (db *DB) InsertTask(t *model.Task) error {
	_, err := db.conn.Exec(`
		INSERT INTO plugin_tasks (id, plugin_id, user_id, type, params, status, progress, callback_url, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.PluginID, t.UserID, t.Type, t.Params, t.Status, t.Progress, t.CallbackURL, t.CreatedAt, t.UpdatedAt,
	)
	return err
}

func (db *DB) GetTask(id string) (*model.Task, error) {
	t := &model.Task{}
	err := db.conn.QueryRow(`
		SELECT id, plugin_id, user_id, type, params, status, progress, result_url, error, callback_url, created_at, updated_at
		FROM plugin_tasks WHERE id = ?`, id,
	).Scan(&t.ID, &t.PluginID, &t.UserID, &t.Type, &t.Params, &t.Status, &t.Progress, &t.ResultURL, &t.Error, &t.CallbackURL, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return t, err
}

func (db *DB) UpdateTask(id, status string, progress int, resultURL, errMsg string) error {
	_, err := db.conn.Exec(`
		UPDATE plugin_tasks SET status = ?, progress = ?, result_url = ?, error = ?, updated_at = datetime('now')
		WHERE id = ?`, status, progress, resultURL, errMsg, id)
	return err
}
