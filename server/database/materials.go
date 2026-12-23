package database

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// The rows of the 素材区 (docs/superpowers/specs/2026-12-23-materials-library-design.md).
// They are kept apart from photos, so nothing that reads the photo library
// (timeline, faces, albums, phone sync) ever sees a material.

// ErrMaterialNotFound: no such material, or it is someone else's, or it is no
// longer where the caller thought.
var ErrMaterialNotFound = errors.New("material not found")

// MaterialFilter picks materials for a list. Owner "" is everyone's.
type MaterialFilter struct {
	Owner     string
	Folder    string // "" = every folder
	Kind      string
	Query     string // every word must be in the name or the folder
	Recursive bool   // Folder's subfolders too
	Deleted   bool   // the trash instead
	Limit     int
	Offset    int
}

func (db *DB) migrateMaterials() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS materials (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_user_id TEXT NOT NULL DEFAULT '',
			folder        TEXT NOT NULL DEFAULT '',
			name          TEXT NOT NULL,
			ext           TEXT NOT NULL DEFAULT '',
			kind          TEXT NOT NULL,
			size          INTEGER NOT NULL DEFAULT 0,
			mtime_ms      INTEGER NOT NULL DEFAULT 0,
			sha256        TEXT NOT NULL DEFAULT '',
			width         INTEGER NOT NULL DEFAULT 0,
			height        INTEGER NOT NULL DEFAULT 0,
			duration_ms   INTEGER NOT NULL DEFAULT 0,
			codec         TEXT NOT NULL DEFAULT '',
			thumb_status  TEXT NOT NULL DEFAULT 'pending',
			rel_path      TEXT NOT NULL,
			created_at    DATETIME NOT NULL,
			updated_at    DATETIME NOT NULL,
			deleted_at    DATETIME
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_materials_path ON materials(rel_path) WHERE deleted_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_materials_place ON materials(owner_user_id, folder, name);
		CREATE INDEX IF NOT EXISTS idx_materials_thumb ON materials(thumb_status, id) WHERE deleted_at IS NULL;
	`)
	return err
}

// InsertMaterials adds ms in one transaction and reports how many were new: a
// path that is already listed is skipped (its ID stays 0).
func (db *DB) InsertMaterials(ms []*model.Material) (int, error) {
	if len(ms) == 0 {
		return 0, nil
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT OR IGNORE INTO materials
		(owner_user_id, folder, name, ext, kind, size, mtime_ms, thumb_status, rel_path, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	now, n := time.Now().UTC(), 0
	for _, m := range ms {
		res, err := st.Exec(m.OwnerUserID, m.Folder, m.Name, m.Ext, m.Kind, m.Size, m.MtimeMS, m.RelPath, now, now)
		if err != nil {
			return 0, err
		}
		if c, _ := res.RowsAffected(); c == 1 {
			m.ID, _ = res.LastInsertId()
			m.ThumbStatus, m.CreatedAt, m.UpdatedAt = model.ThumbPending, now, now
			n++
		}
	}
	return n, tx.Commit()
}

const materialColumns = `id, owner_user_id, folder, name, ext, kind, size, mtime_ms, sha256, width, height,
	duration_ms, codec, thumb_status, rel_path, created_at, updated_at, deleted_at`

func (db *DB) queryMaterials(where string, args ...any) ([]*model.Material, error) {
	rows, err := db.conn.Query(`SELECT `+materialColumns+` FROM materials WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.Material{}
	for rows.Next() {
		var m model.Material
		var del sql.NullTime
		if err := rows.Scan(&m.ID, &m.OwnerUserID, &m.Folder, &m.Name, &m.Ext, &m.Kind, &m.Size, &m.MtimeMS, &m.SHA256,
			&m.Width, &m.Height, &m.DurationMS, &m.Codec, &m.ThumbStatus, &m.RelPath, &m.CreatedAt, &m.UpdatedAt, &del); err != nil {
			return nil, err
		}
		if del.Valid {
			m.DeletedAt = &del.Time
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// GetMaterial is one material, deleted or not; owner "" is anyone's.
func (db *DB) GetMaterial(owner string, id int64) (*model.Material, error) {
	ms, err := db.queryMaterials(`id = ? AND (? = '' OR owner_user_id = ?)`, id, owner, owner)
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, ErrMaterialNotFound
	}
	return ms[0], nil
}

// ListMaterials lists by folder and name; the trash, last deleted first.
func (db *DB) ListMaterials(f MaterialFilter) ([]*model.Material, error) {
	q, args := `deleted_at IS NULL`, []any{}
	order := `folder, name, id`
	if f.Deleted {
		q, order = `deleted_at IS NOT NULL`, `deleted_at DESC, id DESC`
	}
	add := func(cond string, a ...any) {
		q += ` AND ` + cond
		args = append(args, a...)
	}
	if f.Owner != "" {
		add(`owner_user_id = ?`, f.Owner)
	}
	if f.Folder != "" && f.Recursive {
		add(`(folder = ? OR folder LIKE ? ESCAPE '\')`, f.Folder, likeEscape(f.Folder)+"/%")
	} else if f.Folder != "" {
		add(`folder = ?`, f.Folder)
	}
	if f.Kind != "" {
		add(`kind = ?`, f.Kind)
	}
	for _, w := range strings.Fields(f.Query) {
		like := "%" + likeEscape(w) + "%"
		add(`(name LIKE ? ESCAPE '\' OR folder LIKE ? ESCAPE '\')`, like, like)
	}
	q += ` ORDER BY ` + order
	if f.Limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	return db.queryMaterials(q, args...)
}

// LiveMaterials is every material not deleted; owner "" is everyone's.
func (db *DB) LiveMaterials(owner string) ([]*model.Material, error) {
	return db.queryMaterials(`deleted_at IS NULL AND (? = '' OR owner_user_id = ?) ORDER BY id`, owner, owner)
}

// MaterialFolders counts the materials right in each folder.
func (db *DB) MaterialFolders(owner string) ([]model.MaterialFolder, error) {
	rows, err := db.conn.Query(`SELECT folder, COUNT(*) FROM materials
		WHERE deleted_at IS NULL AND (? = '' OR owner_user_id = ?) GROUP BY folder ORDER BY folder`, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.MaterialFolder{}
	for rows.Next() {
		var f model.MaterialFolder
		if err := rows.Scan(&f.Folder, &f.Count); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// oneMaterial runs an update that must hit exactly one row.
func (db *DB) oneMaterial(q string, args ...any) error {
	res, err := db.conn.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrMaterialNotFound
	}
	return nil
}

func materialExt(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return ""
	}
	return strings.ToLower(name[i+1:])
}

const moveMaterialSQL = `UPDATE materials SET folder = ?, name = ?, ext = ?, rel_path = ?, updated_at = ?
	WHERE id = ? AND rel_path = ? AND deleted_at IS NULL`

// MoveMaterial records a material's new place. ErrMaterialNotFound when it is
// not at oldRel any more.
func (db *DB) MoveMaterial(id int64, oldRel, folder, name, rel string) error {
	return db.oneMaterial(moveMaterialSQL, folder, name, materialExt(name), rel, time.Now().UTC(), id, oldRel)
}

// MaterialMove is one row of MoveMaterials.
type MaterialMove struct {
	ID                        int64
	OldRel, Folder, Name, Rel string
}

// MoveMaterials records the new places of a renamed folder's materials: all
// of them or, on any error, none.
func (db *DB) MoveMaterials(moves []MaterialMove) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	for _, m := range moves {
		res, err := tx.Exec(moveMaterialSQL, m.Folder, m.Name, materialExt(m.Name), m.Rel, now, m.ID, m.OldRel)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrMaterialNotFound
		}
	}
	return tx.Commit()
}

// SetMaterialFile records that the file's content changed: what was read out
// of the old one is dropped and made again.
func (db *DB) SetMaterialFile(id, size, mtimeMS int64) error {
	return db.oneMaterial(`UPDATE materials SET size = ?, mtime_ms = ?, sha256 = '', width = 0, height = 0,
		duration_ms = 0, codec = '', thumb_status = 'pending', updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`, size, mtimeMS, time.Now().UTC(), id)
}

// SetMaterialSHA keeps the checksum of the file of that size and time; when
// the file has changed since, nothing is written.
func (db *DB) SetMaterialSHA(id int64, sha string, size, mtimeMS int64) error {
	_, err := db.conn.Exec(`UPDATE materials SET sha256 = ? WHERE id = ? AND size = ? AND mtime_ms = ?`, sha, id, size, mtimeMS)
	return err
}

// SetMaterialMedia keeps what was read out of m's file (its size, length and
// codec) and the state of its cover; when the file has changed since, nothing
// is written.
func (db *DB) SetMaterialMedia(m *model.Material) error {
	_, err := db.conn.Exec(`UPDATE materials SET width = ?, height = ?, duration_ms = ?, codec = ?, thumb_status = ?
		WHERE id = ? AND size = ? AND mtime_ms = ?`, m.Width, m.Height, m.DurationMS, m.Codec, m.ThumbStatus, m.ID, m.Size, m.MtimeMS)
	return err
}

// MarkMaterialDeleted takes the material at oldRel out of the lists. trashRel
// is where its file is now, "" when the file is gone.
func (db *DB) MarkMaterialDeleted(id int64, oldRel, trashRel string) error {
	if trashRel == "" {
		trashRel = oldRel
	}
	return db.oneMaterial(`UPDATE materials SET deleted_at = ?, rel_path = ? WHERE id = ? AND rel_path = ? AND deleted_at IS NULL`,
		time.Now().UTC(), trashRel, id, oldRel)
}

// UndeleteMaterial lists a material again, at its new place.
func (db *DB) UndeleteMaterial(id int64, folder, name, rel string) error {
	return db.oneMaterial(`UPDATE materials SET deleted_at = NULL, folder = ?, name = ?, ext = ?, rel_path = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NOT NULL`, folder, name, materialExt(name), rel, time.Now().UTC(), id)
}

// DeletedMaterialsBefore is what was deleted before t.
func (db *DB) DeletedMaterialsBefore(t time.Time) ([]*model.Material, error) {
	return db.queryMaterials(`deleted_at IS NOT NULL AND deleted_at < ? ORDER BY id`, t.UTC())
}

// PurgeMaterial forgets a deleted material.
func (db *DB) PurgeMaterial(id int64) error {
	return db.oneMaterial(`DELETE FROM materials WHERE id = ? AND deleted_at IS NOT NULL`, id)
}

// MaterialsNeedingThumb is what still has no cover, newest first, below the
// id before (0 = from the newest).
func (db *DB) MaterialsNeedingThumb(before int64, limit int) ([]*model.Material, error) {
	return db.queryMaterials(`deleted_at IS NULL AND thumb_status = 'pending' AND (? = 0 OR id < ?) ORDER BY id DESC LIMIT ?`,
		before, before, limit)
}

// MaterialsNeedingSHA is what still has no checksum, above the id after.
func (db *DB) MaterialsNeedingSHA(after int64, limit int) ([]*model.Material, error) {
	return db.queryMaterials(`deleted_at IS NULL AND sha256 = '' AND id > ? ORDER BY id LIMIT ?`, after, limit)
}

// ClaimMaterials gives owner the materials listed before the node had an
// account.
func (db *DB) ClaimMaterials(owner string) error {
	if owner == "" {
		return nil
	}
	_, err := db.conn.Exec(`UPDATE materials SET owner_user_id = ? WHERE owner_user_id = ''`, owner)
	return err
}
