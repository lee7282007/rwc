package database

import "time"

// TranscriptStat is one transcripts row without its text.
type TranscriptStat struct {
	Kind, MediaID, Status string
	Chars                 int // length(text) in characters
	DurationMs            int64
	UpdatedAt             time.Time // UTC (parseDBTime)
}

// TranscriptStats reads every transcripts row's kind, id, status, length of
// text in characters, duration and update time, for the timeline (which
// stores counts, never text).
func (db *DB) TranscriptStats() ([]TranscriptStat, error) {
	rows, err := db.conn.Query(`SELECT kind, media_id, status, length(coalesce(text,'')),
		coalesce(duration_ms,0), coalesce(CAST(updated_at AS TEXT),'') FROM transcripts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TranscriptStat
	for rows.Next() {
		var s TranscriptStat
		var upd string
		if err := rows.Scan(&s.Kind, &s.MediaID, &s.Status, &s.Chars, &s.DurationMs, &upd); err != nil {
			return nil, err
		}
		s.UpdatedAt = parseDBTime(upd)
		out = append(out, s)
	}
	return out, rows.Err()
}
