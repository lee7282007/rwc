package wechat

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// maxTranscribeAttempts bounds how often a recording that keeps failing is
// retried.
const maxTranscribeAttempts = 3

// prepareASR creates the table for what was heard in voice messages and
// videos; the text is indexed in media_text_fts beside image text.
func (s *Store) prepareASR() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS media_transcripts (
  sha256 TEXT PRIMARY KEY,
  status TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  segments_json TEXT NOT NULL DEFAULT '[]',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
)`)
	return err
}

// finishedTranscript is the SQL condition for a transcript that needs no
// more work: heard, found silent, or given up on.
const finishedTranscript = `(t.status IN ('done','no_speech','no_audio') OR t.attempts >= 3)`

// TranscriptItem is a voice message or video file waiting to be transcribed.
type TranscriptItem struct {
	SHA256  string
	RelPath string
	Kind    string // "voice" or "video"
}

// transcribable is the SQL condition for files worth listening to: voice
// audio, and video files (not their covers or thumbnails).
const transcribable = `(a.kind='voice' OR (a.kind='video' AND a.mime LIKE 'video/%'))`

// PendingTranscripts returns up to limit files still to be transcribed,
// those of the newest messages first.
func (s *Store) PendingTranscripts(limit int) ([]TranscriptItem, error) {
	rows, err := s.db.Query(`SELECT a.sha256, a.rel_path, a.kind
		FROM message_media mm
		JOIN media_assets a ON a.sha256=mm.sha256
		JOIN messages m ON m.chat_id=mm.chat_id AND m.local_id=mm.local_id
		WHERE `+transcribable+`
		AND NOT EXISTS (SELECT 1 FROM media_transcripts t WHERE t.sha256=a.sha256 AND `+finishedTranscript+`)
		GROUP BY a.sha256 ORDER BY max(m.sent_at) DESC, a.sha256 LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TranscriptItem
	for rows.Next() {
		var it TranscriptItem
		if err := rows.Scan(&it.SHA256, &it.RelPath, &it.Kind); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SaveTranscript records what was heard in a file and indexes the text.
func (s *Store) SaveTranscript(sha, status string, segs []model.TranscriptSegment, durationMs int64) error {
	if segs == nil {
		segs = []model.TranscriptSegment{}
	}
	segsJSON, err := json.Marshal(segs)
	if err != nil {
		return err
	}
	lines := make([]string, len(segs))
	for i, seg := range segs {
		lines[i] = seg.Text
	}
	text := strings.Join(lines, "\n")
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO media_transcripts (sha256, status, text, segments_json, duration_ms, reason, updated_at) VALUES (?,?,?,?,?,'',?)
			ON CONFLICT(sha256) DO UPDATE SET status=excluded.status, text=excluded.text, segments_json=excluded.segments_json,
			duration_ms=excluded.duration_ms, reason='', updated_at=excluded.updated_at`,
			sha, status, text, string(segsJSON), durationMs, time.Now().Unix()); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM media_text_fts WHERE sha256=? AND source='transcript'`, sha); err != nil {
			return err
		}
		if text == "" {
			return nil
		}
		_, err := tx.Exec(`INSERT INTO media_text_fts (sha256, source, text) VALUES (?, 'transcript', ?)`, sha, text)
		return err
	})
}

// FailTranscript counts a failed attempt at transcribing a file.
func (s *Store) FailTranscript(sha, reason string) error {
	_, err := s.db.Exec(`INSERT INTO media_transcripts (sha256, status, reason, attempts, updated_at) VALUES (?, 'failed', ?, 1, ?)
		ON CONFLICT(sha256) DO UPDATE SET status='failed', reason=excluded.reason, attempts=attempts+1, updated_at=excluded.updated_at`,
		sha, reason, time.Now().Unix())
	return err
}

// MediaTranscript is what was heard in a voice message or video.
type MediaTranscript struct {
	Status     string // model.TranscriptDone, TranscriptNoSpeech or TranscriptNoAudio
	Text       string
	Segments   []model.TranscriptSegment
	DurationMs int64
}

// Transcript returns a file's finished transcript, if it has one.
func (s *Store) Transcript(sha string) (MediaTranscript, bool, error) {
	var tr MediaTranscript
	var segsJSON string
	err := s.db.QueryRow(`SELECT status, text, segments_json, duration_ms FROM media_transcripts
		WHERE sha256=? AND status IN ('done','no_speech','no_audio')`, sha).Scan(&tr.Status, &tr.Text, &segsJSON, &tr.DurationMs)
	if err == sql.ErrNoRows {
		return MediaTranscript{}, false, nil
	}
	if err != nil {
		return MediaTranscript{}, false, err
	}
	if err := json.Unmarshal([]byte(segsJSON), &tr.Segments); err != nil {
		return MediaTranscript{}, false, err
	}
	return tr, true, nil
}

// TranscriptSummary counts the files worth transcribing, and how many are
// finished or given up on.
type TranscriptSummary struct {
	Done   int `json:"done"`
	Failed int `json:"failed"`
	Total  int `json:"total"`
}

func (s *Store) TranscriptSummary() (TranscriptSummary, error) {
	var sum TranscriptSummary
	err := s.db.QueryRow(`SELECT count(*),
		coalesce(sum(t.status IN ('done','no_speech','no_audio')), 0),
		coalesce(sum(t.status NOT IN ('done','no_speech','no_audio') AND t.attempts >= ?), 0)
		FROM (SELECT DISTINCT a.sha256 FROM message_media mm JOIN media_assets a ON a.sha256=mm.sha256 WHERE `+transcribable+`) f
		LEFT JOIN media_transcripts t ON t.sha256=f.sha256`, maxTranscribeAttempts).Scan(&sum.Total, &sum.Done, &sum.Failed)
	return sum, err
}
