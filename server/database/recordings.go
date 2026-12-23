package database

import (
	"database/sql"
	"errors"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Meeting recordings are kept out of the photos table: they have titles, a
// readable home on disk, and no business in the photo grid.

func (db *DB) migrateRecordings() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS recordings (
			id             TEXT PRIMARY KEY,
			title          TEXT NOT NULL,
			rel_path       TEXT NOT NULL,
			size           INTEGER NOT NULL,
			duration_ms    INTEGER NOT NULL DEFAULT 0,
			recorded_at    DATETIME NOT NULL,
			tz_offset_min  INTEGER NOT NULL DEFAULT 0,
			checksum       TEXT NOT NULL,
			device_id      TEXT NOT NULL DEFAULT '',
			owner_user_id  TEXT NOT NULL DEFAULT '',
			created_at     DATETIME DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_recordings_checksum ON recordings(device_id, checksum);
		CREATE INDEX IF NOT EXISTS idx_recordings_owner ON recordings(owner_user_id, recorded_at DESC);

		-- A meeting's pieces: audio stretches, and the videos and photos taken
		-- during it (which are rows in photos).
		CREATE TABLE IF NOT EXISTS meeting_items (
			recording_id  TEXT NOT NULL,
			item_id       TEXT NOT NULL,
			kind          TEXT NOT NULL,
			started_at    DATETIME NOT NULL,
			duration_ms   INTEGER NOT NULL DEFAULT 0,
			checksum      TEXT NOT NULL DEFAULT '',
			photo_id      TEXT NOT NULL DEFAULT '',
			offset_ms     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (recording_id, item_id)
		);
		CREATE INDEX IF NOT EXISTS idx_meeting_items_photo ON meeting_items(photo_id);
	`)
	return err
}

const recordingColumns = `id, title, rel_path, size, duration_ms, recorded_at, tz_offset_min,
	checksum, device_id, owner_user_id, created_at`

func scanRecording(row interface{ Scan(...any) error }) (*model.Recording, error) {
	r := &model.Recording{}
	err := row.Scan(&r.ID, &r.Title, &r.RelPath, &r.Size, &r.DurationMs, &r.RecordedAt,
		&r.TzOffsetMin, &r.Checksum, &r.DeviceID, &r.OwnerUserID, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	r.RecordedAt = r.RecordedAt.UTC()
	return r, nil
}

// CreateRecording stores a recording and, for a meeting, its items: both or
// neither.
func (db *DB) CreateRecording(r *model.Recording) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		INSERT INTO recordings (id, title, rel_path, size, duration_ms, recorded_at,
			tz_offset_min, checksum, device_id, owner_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Title, r.RelPath, r.Size, r.DurationMs, r.RecordedAt.UTC(),
		r.TzOffsetMin, r.Checksum, r.DeviceID, r.OwnerUserID); err != nil {
		return err
	}
	for _, it := range r.Items {
		if _, err := tx.Exec(`
			INSERT INTO meeting_items (recording_id, item_id, kind, started_at,
				duration_ms, checksum, photo_id, offset_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, it.ItemID, it.Kind, it.StartedAt.UTC(), it.DurationMs,
			it.Checksum, it.PhotoID, it.OffsetMs); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	db.libraryChanged()
	return nil
}

// GetRecording returns nil, nil for an unknown id.
func (db *DB) GetRecording(id string) (*model.Recording, error) {
	r, err := scanRecording(db.conn.QueryRow(
		`SELECT `+recordingColumns+` FROM recordings WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// RecordingByChecksum finds a recording this device already sent.
func (db *DB) RecordingByChecksum(deviceID, checksum string) (*model.Recording, error) {
	r, err := scanRecording(db.conn.QueryRow(
		`SELECT `+recordingColumns+` FROM recordings WHERE device_id = ? AND checksum = ? LIMIT 1`,
		deviceID, checksum))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// HasRecordingChecksum reports whether a recording with these bytes is stored
// for any device. Query failures are returned, never read as "absent".
func (db *DB) HasRecordingChecksum(checksum string) (bool, error) {
	return db.hasChecksum(`SELECT 1 FROM recordings WHERE checksum = ? LIMIT 1`, checksum)
}

// ListRecordings returns recordings newest first. An empty owner lists every
// account's, as the node owner and the desktop app see them.
func (db *DB) ListRecordings(owner string) ([]*model.Recording, error) {
	query := `SELECT ` + recordingColumns + ` FROM recordings`
	var args []any
	if owner != "" {
		query += ` WHERE owner_user_id = ?`
		args = append(args, owner)
	}
	query += ` ORDER BY recorded_at DESC`
	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.Recording{}
	for rows.Next() {
		r, err := scanRecording(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MeetingItems returns a recording's pieces in the order they play; none for
// a plain recording.
func (db *DB) MeetingItems(recordingID string) ([]model.MeetingItem, error) {
	rows, err := db.conn.Query(`
		SELECT item_id, kind, started_at, duration_ms, checksum, photo_id, offset_ms
		FROM meeting_items WHERE recording_id = ?
		ORDER BY offset_ms, started_at, item_id`, recordingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MeetingItem
	for rows.Next() {
		var it model.MeetingItem
		if err := rows.Scan(&it.ItemID, &it.Kind, &it.StartedAt, &it.DurationMs,
			&it.Checksum, &it.PhotoID, &it.OffsetMs); err != nil {
			return nil, err
		}
		it.StartedAt = it.StartedAt.UTC()
		out = append(out, it)
	}
	return out, rows.Err()
}

// PhotoIDByChecksum finds the library row holding these bytes; "" when there
// is none. The library keeps one copy of any file, whichever device sent it.
func (db *DB) PhotoIDByChecksum(checksum string) (string, error) {
	var id string
	err := db.conn.QueryRow(`SELECT id FROM photos WHERE checksum = ? LIMIT 1`, checksum).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (db *DB) UpdateRecordingTitle(id, title, relPath string) error {
	_, err := db.conn.Exec(`UPDATE recordings SET title = ?, rel_path = ? WHERE id = ?`,
		title, relPath, id)
	return err
}
