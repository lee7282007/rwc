package library

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/vision"
)

// maxAttempts bounds retries of a photo or place that keeps failing.
const maxAttempts = 3

// Analysis is what was read from one photo or video.
type Analysis struct {
	Text   string
	Labels []vision.Label
	Source string // "original" (photos) or "preview" (videos)
}

// SaveAnalysis records what was read from a photo and indexes its text and
// labels for search.
func (x *Index) SaveAnalysis(photoID string, a Analysis) error {
	if a.Labels == nil {
		a.Labels = []vision.Label{}
	}
	labelsJSON, err := json.Marshal(a.Labels)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(a.Labels))
	for _, l := range a.Labels {
		ids = append(ids, l.ID)
	}
	return x.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO photo_analysis (photo_id, status, ocr_text, labels_json, source, reason, analyzed_at)
			VALUES (?, 'done', ?, ?, ?, '', ?)
			ON CONFLICT(photo_id) DO UPDATE SET status='done', ocr_text=excluded.ocr_text, labels_json=excluded.labels_json,
			source=excluded.source, reason='', analyzed_at=excluded.analyzed_at`,
			photoID, a.Text, string(labelsJSON), a.Source, time.Now().Unix()); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM photo_text_fts WHERE photo_id=?`, photoID); err != nil {
			return err
		}
		for _, row := range [][2]string{{"ocr", a.Text}, {"label", strings.Join(ids, " ")}} {
			if row[1] == "" {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO photo_text_fts (photo_id, source, text) VALUES (?,?,?)`, photoID, row[0], row[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// FailAnalysis counts a failed attempt at reading a photo, made at the given
// time (the next attempt waits for the cool-down from then).
func (x *Index) FailAnalysis(photoID, reason string, at time.Time) error {
	_, err := x.db.Exec(`INSERT INTO photo_analysis (photo_id, status, reason, attempts, analyzed_at) VALUES (?, 'failed', ?, 1, ?)
		ON CONFLICT(photo_id) DO UPDATE SET status='failed', reason=excluded.reason, attempts=attempts+1, analyzed_at=excluded.analyzed_at`,
		photoID, reason, at.Unix())
	return err
}

// Analysis returns what was read from a photo, if it was read.
func (x *Index) Analysis(photoID string) (Analysis, bool, error) {
	var a Analysis
	var labelsJSON string
	err := x.db.QueryRow(`SELECT ocr_text, labels_json, source FROM photo_analysis WHERE photo_id=? AND status='done'`, photoID).
		Scan(&a.Text, &labelsJSON, &a.Source)
	if err == sql.ErrNoRows {
		return Analysis{}, false, nil
	}
	if err != nil {
		return Analysis{}, false, err
	}
	if err := json.Unmarshal([]byte(labelsJSON), &a.Labels); err != nil {
		return Analysis{}, false, err
	}
	return a, true, nil
}

// settledAnalysis returns the photos not to try now: read, given up on, or
// last failed after cutoff (still cooling down before the next attempt).
func (x *Index) settledAnalysis(cutoff time.Time) (map[string]bool, error) {
	rows, err := x.db.Query(`SELECT photo_id FROM photo_analysis WHERE status='done' OR attempts >= ? OR analyzed_at > ?`,
		maxAttempts, cutoff.Unix())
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

// ResetFailedAnalysis lets photos given up on be tried again; the node calls
// it on start, so a bad day never loses a photo's recognition for good.
func (x *Index) ResetFailedAnalysis() error {
	_, err := x.db.Exec(`UPDATE photo_analysis SET attempts=0 WHERE status='failed'`)
	return err
}

// AnalysisCounts counts the photos read and those given up on.
func (x *Index) AnalysisCounts() (done, failed int, err error) {
	err = x.db.QueryRow(`SELECT COALESCE(sum(status='done'), 0), COALESCE(sum(status<>'done' AND attempts >= ?), 0)
		FROM photo_analysis`, maxAttempts).Scan(&done, &failed)
	return done, failed, err
}

// forgetAnalysis drops the analysis of photos no longer in the library.
func (x *Index) forgetAnalysis(inLibrary map[string]bool) error {
	rows, err := x.db.Query(`SELECT photo_id FROM photo_analysis`)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !inLibrary[id] {
			gone = append(gone, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(gone) == 0 {
		return nil
	}
	return x.tx(func(tx *sql.Tx) error {
		for _, id := range gone {
			if _, err := tx.Exec(`DELETE FROM photo_analysis WHERE photo_id=?`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM photo_text_fts WHERE photo_id=?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// SearchText returns the photos whose recognized text or labels match
// keyword. Three runes or more use the trigram index; shorter ones scan with
// LIKE, keyword escaped so a literal % or _ is not treated as a wildcard.
func (x *Index) SearchText(keyword string) (map[string]bool, error) {
	q, arg := `SELECT DISTINCT photo_id FROM photo_text_fts WHERE text LIKE ? ESCAPE '\'`, "%"+escapeLike(keyword)+"%"
	if utf8.RuneCountInString(keyword) >= 3 {
		q, arg = `SELECT DISTINCT photo_id FROM photo_text_fts WHERE photo_text_fts MATCH ?`, `"`+strings.ReplaceAll(keyword, `"`, `""`)+`"`
	}
	rows, err := x.db.Query(q, arg)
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

// escapeLike makes s match literally in a LIKE ... ESCAPE '\' pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// SavePlace records a position's names (all empty for open sea).
func (x *Index) SavePlace(p Place) error {
	_, err := x.db.Exec(`INSERT INTO places (place_key, status, country, province, city, district, name, poi, reason, updated_at)
		VALUES (?, 'done', ?, ?, ?, ?, ?, ?, '', ?)
		ON CONFLICT(place_key) DO UPDATE SET status='done', country=excluded.country, province=excluded.province,
		city=excluded.city, district=excluded.district, name=excluded.name, poi=excluded.poi, reason='', updated_at=excluded.updated_at`,
		p.Key, p.Country, p.Province, p.City, p.District, p.Name, p.POI, time.Now().Unix())
	return err
}

// FailPlace counts a failed lookup of a position.
func (x *Index) FailPlace(key, reason string) error {
	_, err := x.db.Exec(`INSERT INTO places (place_key, status, reason, attempts, updated_at) VALUES (?, 'failed', ?, 1, ?)
		ON CONFLICT(place_key) DO UPDATE SET status='failed', reason=excluded.reason, attempts=attempts+1, updated_at=excluded.updated_at`,
		key, reason, time.Now().Unix())
	return err
}

// ResetFailedPlaces lets failed positions be tried again; the node calls it
// on start.
func (x *Index) ResetFailedPlaces() error {
	_, err := x.db.Exec(`UPDATE places SET attempts=0 WHERE status='failed'`)
	return err
}

// Places returns every named position by key.
func (x *Index) Places() (map[string]Place, error) {
	rows, err := x.db.Query(`SELECT place_key, country, province, city, district, name, poi FROM places WHERE status='done'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Place{}
	for rows.Next() {
		var p Place
		if err := rows.Scan(&p.Key, &p.Country, &p.Province, &p.City, &p.District, &p.Name, &p.POI); err != nil {
			return nil, err
		}
		out[p.Key] = p
	}
	return out, rows.Err()
}

// settledPlaces returns the positions named, or given up on this run.
func (x *Index) settledPlaces() (map[string]bool, error) {
	rows, err := x.db.Query(`SELECT place_key FROM places WHERE status='done' OR attempts >= ?`, maxAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out[key] = true
	}
	return out, rows.Err()
}

// PlaceCounts counts the positions named and those given up on.
func (x *Index) PlaceCounts() (done, failed int, err error) {
	err = x.db.QueryRow(`SELECT COALESCE(sum(status='done'), 0), COALESCE(sum(status<>'done' AND attempts >= ?), 0)
		FROM places`, maxAttempts).Scan(&done, &failed)
	return done, failed, err
}

// aiAlbums returns the ids of the albums the AI made.
func (x *Index) aiAlbums() (map[string]bool, error) {
	rows, err := x.db.Query(`SELECT album_id FROM ai_albums`)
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

// markAIAlbum records an album the AI made.
func (x *Index) markAIAlbum(albumID string) error {
	_, err := x.db.Exec(`INSERT OR IGNORE INTO ai_albums (album_id, created_at) VALUES (?, ?)`, albumID, time.Now().Unix())
	return err
}

func (x *Index) tx(fn func(*sql.Tx) error) error {
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}
