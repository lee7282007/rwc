package faces

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/lee7282007/rwc/server/vision"
)

// maxFaceAttempts bounds retries of a photo that keeps failing.
const maxFaceAttempts = 3

// SaveFaces replaces photoID's faces with r's in one tx and marks the photo done for pipeline.
// Every box is Box.Clamp'ed first and width_px = clamped W × r.Width; a face whose Clamp is
// not ok is not stored (its slot in the returned ids is 0, and face_count counts stored faces only).
// space is stamped on faces that have an embedding. Adds the embedded count to meta new_since_cluster.
// Returns the new face ids in r.Faces order.
func (x *Index) SaveFaces(photoID, pipeline, space string, r ImageFaces, at time.Time) ([]int64, error) {
	ids := make([]int64, len(r.Faces))
	err := x.tx(func(tx *sql.Tx) error {
		if _, err := dropPhotoFaces(tx, photoID); err != nil {
			return err
		}
		insert, err := tx.Prepare(`INSERT INTO faces (photo_id, x, y, w, h, landmarks, confidence, quality, roll, yaw, pitch, width_px, norm, space, embedding)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		stored, embedded := 0, 0
		for i, f := range r.Faces {
			box, ok := f.Box.Clamp()
			if !ok {
				continue
			}
			landmarks := []byte("[]")
			if len(f.Landmarks) > 0 {
				if landmarks, err = json.Marshal(f.Landmarks); err != nil {
					return err
				}
			}
			faceSpace, emb := "", []byte(nil)
			if len(f.Embedding) == EmbeddingDim {
				faceSpace, emb = space, vision.EncodeHalf(f.Embedding)
				embedded++
			}
			res, err := insert.Exec(photoID, box.X, box.Y, box.W, box.H, string(landmarks), f.Confidence, f.Quality,
				f.Roll, f.Yaw, f.Pitch, box.W*float64(r.Width), f.Norm, faceSpace, emb)
			if err != nil {
				return err
			}
			if ids[i], err = res.LastInsertId(); err != nil {
				return err
			}
			stored++
		}
		if _, err := tx.Exec(`INSERT INTO face_analysis (photo_id, status, pipeline, face_count, width, height, reason, attempts, analyzed_at)
			VALUES (?, 'done', ?, ?, ?, ?, '', 0, ?)
			ON CONFLICT(photo_id) DO UPDATE SET status='done', pipeline=excluded.pipeline, face_count=excluded.face_count,
			width=excluded.width, height=excluded.height, reason='', attempts=0, analyzed_at=excluded.analyzed_at`,
			photoID, pipeline, stored, r.Width, r.Height, at.Unix()); err != nil {
			return err
		}
		return addMeta(tx, "new_since_cluster", embedded)
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// dropPhotoFaces deletes a photo's face rows and their assignments, and
// says how many face rows went.
func dropPhotoFaces(tx *sql.Tx, photoID string) (int, error) {
	if _, err := tx.Exec(`DELETE FROM face_assign WHERE face_id IN (SELECT face_id FROM faces WHERE photo_id = ?)`, photoID); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`DELETE FROM faces WHERE photo_id = ?`, photoID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// addMeta adds n to a counter in face_meta (absent counts as 0).
func addMeta(tx *sql.Tx, key string, n int) error {
	if n == 0 {
		return nil
	}
	var v string
	if err := tx.QueryRow(`SELECT value FROM face_meta WHERE key = ?`, key).Scan(&v); err != nil && err != sql.ErrNoRows {
		return err
	}
	cur, _ := strconv.Atoi(v)
	_, err := tx.Exec(`INSERT INTO face_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, strconv.Itoa(cur+n))
	return err
}

// SetFrontCamera records whether the photo's original was shot with the front camera.
func (x *Index) SetFrontCamera(photoID string, front bool) error {
	v := 0
	if front {
		v = 1
	}
	return x.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE face_analysis SET front_camera = ? WHERE photo_id = ?`, v, photoID)
		return err
	})
}

// FailFaces upserts status 'failed', attempts+1, analyzed_at=at, reason.
func (x *Index) FailFaces(photoID, reason string, at time.Time) error {
	return x.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO face_analysis (photo_id, status, reason, attempts, analyzed_at) VALUES (?, 'failed', ?, 1, ?)
			ON CONFLICT(photo_id) DO UPDATE SET status='failed', reason=excluded.reason, attempts=attempts+1, analyzed_at=excluded.analyzed_at`,
			photoID, reason, at.Unix())
		return err
	})
}

// settledFaces returns the photos not to read now: detected by this
// pipeline, given up on, or last tried after cutoff (cooling down):
// WHERE (status='done' AND pipeline=?) OR attempts >= maxFaceAttempts OR analyzed_at > cutoff.
func (x *Index) settledFaces(pipeline string, cutoff time.Time) (map[string]bool, error) {
	rows, err := x.db.Query(`SELECT photo_id FROM face_analysis WHERE (status='done' AND pipeline=?) OR attempts >= ? OR analyzed_at > ?`,
		pipeline, maxFaceAttempts, cutoff.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// Redetect makes the worker read these photos again at once: their analyses
// stop counting as done by any pipeline, leave any cool-down and lose their
// charged attempts. Their faces and assignments stay until the new read
// replaces them, so the index never looks empty to a restore. The thumbnail
// worker's orientation repair calls it once their previews are remade.
// Returns how many photos had an analysis.
func (x *Index) Redetect(photoIDs []string) (int, error) {
	if len(photoIDs) == 0 {
		return 0, nil
	}
	n := 0
	err := x.tx(func(tx *sql.Tx) error {
		stmt, err := tx.Prepare(`UPDATE face_analysis SET pipeline = '', attempts = 0, analyzed_at = 0 WHERE photo_id = ?`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, id := range photoIDs {
			res, err := stmt.Exec(id)
			if err != nil {
				return err
			}
			changed, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += int(changed)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ResetFailedFaces lets photos given up on be tried again; the node calls it
// on start, so a bad day never loses a photo's faces for good.
func (x *Index) ResetFailedFaces() error {
	return x.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE face_analysis SET attempts=0 WHERE status='failed'`)
		return err
	})
}

// forgetFaces drops analysis, faces and face_assign rows of photos not in inLibrary
// (read ids, close rows, then one tx of per-id deletes) and adds the face rows dropped to meta removed_since_cluster.
// Called by Worker.RunOnce and, every tick, by Grouper.Run (which needs no drive).
func (x *Index) forgetFaces(inLibrary map[string]bool) (removed int, err error) {
	rows, err := x.db.Query(`SELECT photo_id FROM face_analysis UNION SELECT photo_id FROM faces`)
	if err != nil {
		return 0, err
	}
	var gone []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		if !inLibrary[id] {
			gone = append(gone, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(gone) == 0 {
		return 0, err
	}
	err = x.tx(func(tx *sql.Tx) error {
		analysis, err := tx.Prepare(`DELETE FROM face_analysis WHERE photo_id = ?`)
		if err != nil {
			return err
		}
		defer analysis.Close()
		for _, id := range gone {
			n, err := dropPhotoFaces(tx, id)
			if err != nil {
				return err
			}
			removed += n
			if _, err := analysis.Exec(id); err != nil {
				return err
			}
		}
		return addMeta(tx, "removed_since_cluster", removed)
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// AnalysisState is where a photo's face_analysis row stands against one
// pipeline, the cool-down aside.
type AnalysisState uint8

const (
	AnalysisCurrent AnalysisState = iota + 1 // read by this pipeline: its faces are this pipeline's
	AnalysisToRead                           // the worker reads it (again): read by another pipeline or by none (Redetect), or failed with tries left
	AnalysisGivenUp                          // failed maxFaceAttempts times; tried again only after a node start (ResetFailedFaces)
)

// AnalysisStates maps every photo with a face_analysis row to its state
// against pipeline: settledFaces' rule without the cool-down. facecalib
// reads it to tell whether every face it calibrates on comes from a
// finished read by the current pipeline.
func (x *Index) AnalysisStates(pipeline string) (map[string]AnalysisState, error) {
	rows, err := x.db.Query(`SELECT photo_id, status = 'done' AND pipeline = ?, attempts >= ? FROM face_analysis`,
		pipeline, maxFaceAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]AnalysisState)
	for rows.Next() {
		var id string
		var current, givenUp bool
		if err := rows.Scan(&id, &current, &givenUp); err != nil {
			return nil, err
		}
		switch {
		case current:
			out[id] = AnalysisCurrent
		case givenUp:
			out[id] = AnalysisGivenUp
		default:
			out[id] = AnalysisToRead
		}
	}
	return out, rows.Err()
}

// Counts is detection progress over the given library photos.
type Counts struct {
	Done   int // status 'done' with this pipeline
	Failed int // status 'failed' with attempts >= maxFaceAttempts
	Faces  int // face rows (any space)
}

// Counts counts the photos of inLibrary detected and given up on, and their face rows.
func (x *Index) Counts(pipeline string, inLibrary map[string]bool) (Counts, error) {
	var c Counts
	rows, err := x.db.Query(`SELECT photo_id, status, pipeline, attempts FROM face_analysis`)
	if err != nil {
		return c, err
	}
	for rows.Next() {
		var id, status, p string
		var attempts int
		if err := rows.Scan(&id, &status, &p, &attempts); err != nil {
			rows.Close()
			return c, err
		}
		switch {
		case !inLibrary[id]:
		case status == "done" && p == pipeline:
			c.Done++
		case status == "failed" && attempts >= maxFaceAttempts:
			c.Failed++
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return c, err
	}
	rows, err = x.db.Query(`SELECT photo_id, count(*) FROM faces GROUP BY photo_id`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return c, err
		}
		if inLibrary[id] {
			c.Faces += n
		}
	}
	return c, rows.Err()
}
