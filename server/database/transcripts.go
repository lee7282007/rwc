package database

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Speech-to-text results for videos and recordings. Keyed by (kind, media_id)
// rather than by file path, so a renamed recording or a moved data dir never
// orphans a transcript.

// dbTimeLayout is how time bounds are passed to SQLite. Stored values mix
// datetime('now') ("2006-01-02 15:04:05") and the driver's time.Time form,
// which can carry a non-UTC offset (e.g. "2026-09-28 02:00:00 -0400 EDT").
// Text comparison against a bound in this layout is then off by however many
// hours the offset is, not exact — ListTranscriptEntries widens its bounds
// and re-filters precisely once the timestamps are parsed back into time.Time.
const dbTimeLayout = "2006-01-02 15:04:05"

// timeWindowSlack widens a From/To SQL text bound before the precise filter
// in Go runs, so a row stored with a timezone offset as large as this isn't
// excluded by the text comparison before it ever reaches Go.
const timeWindowSlack = 14 * time.Hour

func (db *DB) migrateTranscripts() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS transcripts (
			kind        TEXT NOT NULL,
			media_id    TEXT NOT NULL,
			status      TEXT NOT NULL,
			text        TEXT NOT NULL DEFAULT '',
			segments    TEXT NOT NULL DEFAULT '[]',
			model       TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			error       TEXT NOT NULL DEFAULT '',
			attempts    INTEGER NOT NULL DEFAULT 0,
			created_at  DATETIME DEFAULT (datetime('now')),
			updated_at  DATETIME DEFAULT (datetime('now')),
			PRIMARY KEY (kind, media_id)
		)`)
	return err
}

// SaveTranscript stores a finished result (done, no_audio or no_speech),
// replacing any earlier failure.
func (db *DB) SaveTranscript(t *model.Transcript) error {
	segs := []byte("[]")
	if len(t.Segments) > 0 {
		var err error
		if segs, err = json.Marshal(t.Segments); err != nil {
			return err
		}
	}
	_, err := db.conn.Exec(`
		INSERT INTO transcripts (kind, media_id, status, text, segments, model, duration_ms, error, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', datetime('now'))
		ON CONFLICT(kind, media_id) DO UPDATE SET
			status = excluded.status, text = excluded.text, segments = excluded.segments,
			model = excluded.model, duration_ms = excluded.duration_ms, error = '',
			updated_at = excluded.updated_at`,
		t.Kind, t.MediaID, t.Status, t.Text, string(segs), t.Model, t.DurationMs)
	if err == nil {
		db.libraryChanged()
	}
	return err
}

// RecordTranscriptFailure notes one failed attempt. The backfill retries an
// item until it has failed maxAttempts times.
func (db *DB) RecordTranscriptFailure(kind, mediaID, msg string) error {
	_, err := db.conn.Exec(`
		INSERT INTO transcripts (kind, media_id, status, error, attempts, updated_at)
		VALUES (?, ?, ?, ?, 1, datetime('now'))
		ON CONFLICT(kind, media_id) DO UPDATE SET
			status = excluded.status, error = excluded.error,
			attempts = transcripts.attempts + 1, updated_at = excluded.updated_at`,
		kind, mediaID, model.TranscriptFailed, msg)
	return err
}

// GetTranscript returns nil, nil when the item has never been processed.
func (db *DB) GetTranscript(kind, mediaID string) (*model.Transcript, error) {
	t := &model.Transcript{}
	var segs, upd string
	err := db.conn.QueryRow(`
		SELECT kind, media_id, status, text, segments, model, duration_ms, error, attempts, CAST(updated_at AS TEXT)
		FROM transcripts WHERE kind = ? AND media_id = ?`, kind, mediaID,
	).Scan(&t.Kind, &t.MediaID, &t.Status, &t.Text, &segs, &t.Model, &t.DurationMs, &t.Error, &t.Attempts, &upd)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(segs), &t.Segments)
	t.UpdatedAt = parseDBTime(upd)
	return t, nil
}

func (db *DB) DeleteTranscript(kind, mediaID string) error {
	_, err := db.conn.Exec(`DELETE FROM transcripts WHERE kind = ? AND media_id = ?`, kind, mediaID)
	return err
}

// ListTranscribePending is what the startup backfill queues, newest first:
// videos shot or backed up since `since` (Live Photo motion clips excluded) and
// every recording, that have no result yet or failed fewer than maxAttempts
// times.
func (db *DB) ListTranscribePending(since time.Time, maxAttempts int) ([]model.TranscribeJob, error) {
	cut := since.UTC().Format(dbTimeLayout)
	rows, err := db.conn.Query(`
		SELECT m.kind, m.id FROM (
			SELECT 'video' AS kind, id, CAST(COALESCE(taken_at, created_at) AS TEXT) AS at
			FROM photos
			WHERE mime_type LIKE 'video/%'`+notLiveClause+`
			  AND (CAST(taken_at AS TEXT) >= ? OR CAST(created_at AS TEXT) >= ?)
			UNION ALL
			SELECT 'recording', id, CAST(recorded_at AS TEXT) FROM recordings
		) m
		LEFT JOIN transcripts t ON t.kind = m.kind AND t.media_id = m.id
		WHERE t.media_id IS NULL OR (t.status = ? AND t.attempts < ?)
		ORDER BY m.at DESC`, cut, cut, model.TranscriptFailed, maxAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TranscribeJob
	for rows.Next() {
		var j model.TranscribeJob
		if err := rows.Scan(&j.Kind, &j.ID); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// TranscriptFilter narrows ListTranscriptEntries. Zero values mean "any".
type TranscriptFilter struct {
	From, To time.Time // media time window, To exclusive
	Kind     string
	Keyword  string // literal substring of the transcript text
	Limit    int
}

// ListTranscriptEntries lists transcripts with their media, newest media
// first. With From/To set, the SQL bounds are only a coarse pre-filter (widened
// by timeWindowSlack to tolerate a non-UTC stored offset — see dbTimeLayout);
// the exact window is then applied in Go against the parsed MediaTime, and the
// limit is applied after that instead of in SQL.
func (db *DB) ListTranscriptEntries(f TranscriptFilter) ([]model.TranscriptEntry, error) {
	hasWindow := !f.From.IsZero() || !f.To.IsZero()
	where := []string{"1=1"}
	var args []any
	if !f.From.IsZero() {
		where = append(where, "at >= ?")
		args = append(args, f.From.UTC().Add(-timeWindowSlack).Format(dbTimeLayout))
	}
	if !f.To.IsZero() {
		where = append(where, "at < ?")
		args = append(args, f.To.UTC().Add(timeWindowSlack).Format(dbTimeLayout))
	}
	if f.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.Keyword != "" {
		where = append(where, `text LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(f.Keyword)+"%")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}

	query := `
		SELECT kind, media_id, status, text, segments, model, duration_ms, error, attempts, upd, at, name FROM (
			SELECT t.kind, t.media_id, t.status, t.text, t.segments, t.model, t.duration_ms, t.error, t.attempts,
			       CAST(t.updated_at AS TEXT) AS upd, CAST(COALESCE(p.taken_at, p.created_at) AS TEXT) AS at,
			       p.filename AS name
			FROM transcripts t JOIN photos p ON t.kind = 'video' AND p.id = t.media_id
			UNION ALL
			SELECT t.kind, t.media_id, t.status, t.text, t.segments, t.model, t.duration_ms, t.error, t.attempts,
			       CAST(t.updated_at AS TEXT), CAST(r.recorded_at AS TEXT), r.title
			FROM transcripts t JOIN recordings r ON t.kind = 'recording' AND r.id = t.media_id
		)
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY at DESC`
	if !hasWindow {
		query += `
		LIMIT ?`
		args = append(args, limit)
	}

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TranscriptEntry
	for rows.Next() {
		var e model.TranscriptEntry
		var segs, upd, at string
		if err := rows.Scan(&e.Kind, &e.MediaID, &e.Status, &e.Text, &segs, &e.Model, &e.DurationMs,
			&e.Error, &e.Attempts, &upd, &at, &e.Name); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(segs), &e.Segments)
		e.UpdatedAt = parseDBTime(upd)
		e.MediaTime = parseDBTime(at)
		if hasWindow {
			if (!f.From.IsZero() && e.MediaTime.Before(f.From)) || (!f.To.IsZero() && !e.MediaTime.Before(f.To)) {
				continue // outside the exact window; the SQL bound above was only coarse
			}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if hasWindow {
		sort.Slice(out, func(i, j int) bool { return out[i].MediaTime.After(out[j].MediaTime) })
		if len(out) > limit {
			out = out[:limit]
		}
	}
	return out, nil
}

// parseDBTime reads a DATETIME column that was selected as text.
func parseDBTime(s string) time.Time {
	// A time.Time built straight from time.Now() (as several callers and test
	// fixtures do) keeps a monotonic reading, which the driver's default
	// formatting appends as " m=±value" — not part of any layout below and
	// otherwise unparseable, which used to only blur the displayed time but
	// now, with ListTranscriptEntries filtering precisely on the parsed
	// value, would wrongly drop the row from a From/To window.
	if i := strings.Index(s, " m="); i >= 0 {
		s = s[:i]
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999 -0700 MST",
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// escapeLike makes s match literally in a LIKE ... ESCAPE '\' pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
