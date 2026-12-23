package database

import (
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Burst detection on the node.
//
// The phone collapses bursts as it backs up, but everything stored before it
// learned to — and every burst the node was handed in full — sits in the
// library as separate photos. The node works out the same grouping from its
// own 64px thumbnails so the app can show those runs as one tile too.
//
// photo_signatures holds one hash per photo, computed once. burst_members is
// derived from it and rebuilt whole whenever signatures change; it is cheap
// (a linear pass per device) and rebuilding beats keeping it consistent
// through edits.

// PhotoSignature is a photo's stored perceptual hash and sharpness.
type PhotoSignature struct {
	PhotoID   string
	Hash      uint64
	Sharpness float64
}

// SignatureRow is a signature with what grouping needs to know about the
// photo: which device shot it and when.
type SignatureRow struct {
	PhotoSignature
	DeviceID string
	TakenAt  time.Time
}

func (db *DB) migrateBursts() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS photo_signatures (
			photo_id  TEXT PRIMARY KEY,
			hash      INTEGER NOT NULL,
			sharpness REAL NOT NULL
		);
		CREATE TABLE IF NOT EXISTS burst_members (
			photo_id          TEXT PRIMARY KEY,
			representative_id TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_burst_members_rep ON burst_members(representative_id);
	`)
	return err
}

// ListImagesWithoutSignature returns stills that have a thumbnail but no
// signature yet — the backfill's work list. Videos are never bursts.
func (db *DB) ListImagesWithoutSignature() ([]*model.Photo, error) {
	rows, err := db.conn.Query(`
		SELECT ` + photoColumns + ` FROM photos
		WHERE mime_type LIKE 'image/%' AND has_thumb = 1
		  AND id NOT IN (SELECT photo_id FROM photo_signatures)
		ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

// SaveSignatures stores a batch of signatures, replacing any older value.
func (db *DB) SaveSignatures(sigs []PhotoSignature) error {
	if len(sigs) == 0 {
		return nil
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO photo_signatures (photo_id, hash, sharpness) VALUES (?, ?, ?)
		ON CONFLICT(photo_id) DO UPDATE SET hash = excluded.hash, sharpness = excluded.sharpness`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, s := range sigs {
		// SQLite integers are signed 64-bit; the cast round-trips exactly.
		if _, err := stmt.Exec(s.PhotoID, int64(s.Hash), s.Sharpness); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListSignatures returns every signature with the photo's device and capture
// time, in capture order.
func (db *DB) ListSignatures() ([]SignatureRow, error) {
	// taken_at and created_at are read as two columns: the driver only turns
	// a DATETIME column into a time.Time, and a COALESCE of them is untyped.
	rows, err := db.conn.Query(`
		SELECT s.photo_id, s.hash, s.sharpness, p.device_id, p.taken_at, p.created_at
		FROM photo_signatures s JOIN photos p ON p.id = s.photo_id
		ORDER BY COALESCE(p.taken_at, p.created_at)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SignatureRow
	for rows.Next() {
		var r SignatureRow
		var hash int64
		var taken *time.Time
		var created time.Time
		if err := rows.Scan(&r.PhotoID, &hash, &r.Sharpness, &r.DeviceID, &taken, &created); err != nil {
			return nil, err
		}
		r.Hash = uint64(hash)
		r.TakenAt = created
		if taken != nil {
			r.TakenAt = *taken
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReplaceBurstMembers swaps in a whole new grouping: photo id → its
// representative's id (a representative maps to itself).
func (db *DB) ReplaceBurstMembers(members map[string]string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM burst_members`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO burst_members (photo_id, representative_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, rep := range members {
		if _, err := stmt.Exec(id, rep); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BurstReps maps every burst member to its burst's representative (a representative maps to itself).
func (db *DB) BurstReps() (map[string]string, error) {
	rows, err := db.conn.Query(`SELECT photo_id, representative_id FROM burst_members`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, rep string
		if err := rows.Scan(&id, &rep); err != nil {
			return nil, err
		}
		out[id] = rep
	}
	return out, rows.Err()
}

// AttachBursts fills in BurstRepID on every photo in a burst and BurstCount
// on each representative, counted over the whole group rather than the page.
func (db *DB) AttachBursts(photos []*model.Photo) error {
	if len(photos) == 0 {
		return nil
	}
	ids := make([]any, 0, len(photos))
	for _, p := range photos {
		ids = append(ids, p.ID)
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := db.conn.Query(
		`SELECT photo_id, representative_id FROM burst_members WHERE photo_id IN (`+marks+`)`, ids...)
	if err != nil {
		return err
	}
	rep := map[string]string{}
	for rows.Next() {
		var id, r string
		if err := rows.Scan(&id, &r); err != nil {
			rows.Close()
			return err
		}
		rep[id] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(rep) == 0 {
		return err
	}

	reps := make([]any, 0)
	seen := map[string]bool{}
	for _, r := range rep {
		if !seen[r] {
			seen[r] = true
			reps = append(reps, r)
		}
	}
	marks = strings.TrimSuffix(strings.Repeat("?,", len(reps)), ",")
	rows, err = db.conn.Query(
		`SELECT representative_id, COUNT(*) FROM burst_members
		 WHERE representative_id IN (`+marks+`) GROUP BY representative_id`, reps...)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := map[string]int{}
	for rows.Next() {
		var r string
		var n int
		if err := rows.Scan(&r, &n); err != nil {
			return err
		}
		count[r] = n
	}
	for _, p := range photos {
		if r, ok := rep[p.ID]; ok {
			p.BurstRepID = r
			if r == p.ID {
				p.BurstCount = count[r]
			}
		}
	}
	return rows.Err()
}

// forgetBurstMembership drops a deleted photo from burst bookkeeping. Deleting
// a representative dissolves its group: the members would otherwise point at
// a photo that no longer exists and the app would hide them behind nothing.
// The next regroup rebuilds the group around whichever member is sharpest.
func (db *DB) forgetBurstMembership(id string) error {
	if _, err := db.conn.Exec(`DELETE FROM photo_signatures WHERE photo_id = ?`, id); err != nil {
		return err
	}
	_, err := db.conn.Exec(
		`DELETE FROM burst_members WHERE photo_id = ? OR representative_id = ?`, id, id)
	return err
}
