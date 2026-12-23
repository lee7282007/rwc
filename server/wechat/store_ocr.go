package wechat

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// maxOCRAttempts bounds how often an image that keeps failing is retried.
const maxOCRAttempts = 3

// prepareOCR creates the tables for text read from images: the result per
// image, and a trigram index over the text and labels for search.
func (s *Store) prepareOCR() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS media_analysis (
  sha256 TEXT PRIMARY KEY,
  status TEXT NOT NULL,
  ocr_text TEXT NOT NULL DEFAULT '',
  labels_json TEXT NOT NULL DEFAULT '[]',
  reason TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  analyzed_at INTEGER NOT NULL DEFAULT 0
);
CREATE VIRTUAL TABLE IF NOT EXISTS media_text_fts USING fts5(
  sha256 UNINDEXED,
  source UNINDEXED,
  text,
  tokenize='trigram'
);`)
	return err
}

// OCRItem is an image waiting to be read.
type OCRItem struct {
	SHA256  string
	RelPath string
	At      time.Time // its message's time; the month's start for chat-level images
}

// ocrCandidates lists every picture worth reading: each image message's
// clearest viewable version, each video message's cover (else its
// thumbnail), and the viewable chat-level images, newest first. Encrypted
// copies and video files are never candidates.
func (s *Store) ocrCandidates() ([]OCRItem, error) {
	rows, err := s.db.Query(`SELECT mm.chat_id, mm.local_id, a.sha256, a.rel_path, m.sent_at, ` + variantOf("a.sha256") + `
		FROM message_media mm
		JOIN media_assets a ON a.sha256=mm.sha256
		JOIN messages m ON m.chat_id=mm.chat_id AND m.local_id=mm.local_id
		WHERE a.kind IN ('image','video') AND a.mime LIKE 'image/%' AND a.rel_path NOT LIKE '%.dat'`)
	if err != nil {
		return nil, err
	}
	type pick struct {
		item    OCRItem
		variant string
	}
	best := map[string]pick{} // chat \x00 local_id -> clearest version
	for rows.Next() {
		var chatID, variant string
		var localID, ts int64
		var it OCRItem
		if err := rows.Scan(&chatID, &localID, &it.SHA256, &it.RelPath, &ts, &variant); err != nil {
			rows.Close()
			return nil, err
		}
		it.At = time.Unix(ts, 0)
		key := chatID + "\x00" + strconv.FormatInt(localID, 10)
		if prior, found := best[key]; !found || variantRank(variant) > variantRank(prior.variant) {
			best[key] = pick{it, variant}
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []OCRItem
	for _, p := range best {
		if !seen[p.item.SHA256] {
			seen[p.item.SHA256] = true
			out = append(out, p.item)
		}
	}
	rows, err = s.db.Query(`SELECT a.sha256, a.rel_path,
		coalesce((SELECT s.month FROM media_sources s WHERE s.sha256=c.sha256 AND s.scan_status='imported' LIMIT 1),'')
		FROM chat_media c JOIN media_assets a ON a.sha256=c.sha256
		WHERE a.kind='image' AND a.mime LIKE 'image/%' AND a.rel_path NOT LIKE '%.dat'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it OCRItem
		var month string
		if err := rows.Scan(&it.SHA256, &it.RelPath, &month); err != nil {
			return nil, err
		}
		if seen[it.SHA256] {
			continue
		}
		seen[it.SHA256] = true
		it.At, _ = time.ParseInLocation("2006-01", month, time.Local)
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		return out[i].SHA256 < out[j].SHA256
	})
	return out, nil
}

// settledOCR returns the images read, or given up on after maxOCRAttempts.
func (s *Store) settledOCR() (done, failed map[string]bool, err error) {
	rows, err := s.db.Query(`SELECT sha256, status, attempts FROM media_analysis`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	done, failed = map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var sha, status string
		var attempts int
		if err := rows.Scan(&sha, &status, &attempts); err != nil {
			return nil, nil, err
		}
		switch {
		case status == "done":
			done[sha] = true
		case attempts >= maxOCRAttempts:
			failed[sha] = true
		}
	}
	return done, failed, rows.Err()
}

// PendingOCR returns up to limit images still to be read, newest first.
func (s *Store) PendingOCR(limit int) ([]OCRItem, error) {
	all, err := s.ocrCandidates()
	if err != nil {
		return nil, err
	}
	done, failed, err := s.settledOCR()
	if err != nil {
		return nil, err
	}
	var out []OCRItem
	for _, it := range all {
		if done[it.SHA256] || failed[it.SHA256] {
			continue
		}
		out = append(out, it)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// OCRSummary counts the images worth reading, and how many were read or
// given up on.
type OCRSummary struct {
	Done   int `json:"done"`
	Failed int `json:"failed"`
	Total  int `json:"total"`
}

func (s *Store) OCRSummary() (OCRSummary, error) {
	all, err := s.ocrCandidates()
	if err != nil {
		return OCRSummary{}, err
	}
	done, failed, err := s.settledOCR()
	if err != nil {
		return OCRSummary{}, err
	}
	sum := OCRSummary{Total: len(all)}
	for _, it := range all {
		switch {
		case done[it.SHA256]:
			sum.Done++
		case failed[it.SHA256]:
			sum.Failed++
		}
	}
	return sum, nil
}

// SaveOCR records the text and labels read from an image and indexes them.
func (s *Store) SaveOCR(sha, text string, labels []Label) error {
	if labels == nil {
		labels = []Label{}
	}
	labelsJSON, err := json.Marshal(labels)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(labels))
	for _, l := range labels {
		ids = append(ids, l.ID)
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO media_analysis (sha256, status, ocr_text, labels_json, reason, analyzed_at) VALUES (?, 'done', ?, ?, '', ?)
			ON CONFLICT(sha256) DO UPDATE SET status='done', ocr_text=excluded.ocr_text, labels_json=excluded.labels_json, reason='', analyzed_at=excluded.analyzed_at`,
			sha, text, string(labelsJSON), time.Now().Unix()); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM media_text_fts WHERE sha256=? AND source IN ('ocr','label')`, sha); err != nil {
			return err
		}
		for _, row := range [][2]string{{"ocr", text}, {"label", strings.Join(ids, " ")}} {
			if row[1] == "" {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO media_text_fts (sha256, source, text) VALUES (?,?,?)`, sha, row[0], row[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// FailOCR counts a failed attempt at reading an image.
func (s *Store) FailOCR(sha, reason string) error {
	_, err := s.db.Exec(`INSERT INTO media_analysis (sha256, status, reason, attempts, analyzed_at) VALUES (?, 'failed', ?, 1, ?)
		ON CONFLICT(sha256) DO UPDATE SET status='failed', reason=excluded.reason, attempts=attempts+1, analyzed_at=excluded.analyzed_at`,
		sha, reason, time.Now().Unix())
	return err
}

// ImageText returns the text and labels read from an image, if it was read.
func (s *Store) ImageText(sha string) (text string, labels []Label, ok bool, err error) {
	var labelsJSON string
	err = s.db.QueryRow(`SELECT ocr_text, labels_json FROM media_analysis WHERE sha256=? AND status='done'`, sha).Scan(&text, &labelsJSON)
	if err == sql.ErrNoRows {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	if err := json.Unmarshal([]byte(labelsJSON), &labels); err != nil {
		return "", nil, false, err
	}
	return text, labels, true, nil
}

// SearchMediaText finds messages whose media matches keyword, newest
// first: SearchMediaTextWith with these options only.
func (s *Store) SearchMediaText(keyword, chat string, from, to time.Time, limit int) ([]Message, error) {
	return s.SearchMediaTextWith(SearchOptions{Keyword: keyword, Chat: chat, From: from, To: to, Limit: limit})
}

// SearchMediaTextWith finds messages whose media matches o.Keyword: the
// text read from an image or video cover, its labels, or what was said in
// a voice message or video. Newest first, or oldest first with
// o.OldestFirst; three runes or more use the trigram index.
func (s *Store) SearchMediaTextWith(o SearchOptions) ([]Message, error) {
	limit := o.Limit
	if limit <= 0 {
		limit = 50
	}
	fromU, toU := rangeBounds(o.From, o.To)
	match, arg := `mm.sha256 IN (SELECT sha256 FROM media_text_fts WHERE text LIKE ?)`, "%"+o.Keyword+"%"
	if utf8.RuneCountInString(o.Keyword) >= 3 {
		match, arg = `mm.sha256 IN (SELECT sha256 FROM media_text_fts WHERE media_text_fts MATCH ?)`, ftsQuote(o.Keyword)
	}
	where := []string{match, `m.sent_at BETWEEN ? AND ?`}
	args := []any{arg, fromU, toU}
	scope, scopeArgs := searchScope(o)
	where = append(where, scope...)
	args = append(args, scopeArgs...)
	args = append(args, limit)
	q := `SELECT DISTINCT m.chat_id, m.local_id, m.sender, m.sent_at, m.kind, m.text, m.raw_type, m.server_id
		FROM message_media mm
		JOIN messages m ON m.chat_id=mm.chat_id AND m.local_id=mm.local_id
		WHERE ` + strings.Join(where, " AND ") + ` ORDER BY ` + searchOrder(o.OldestFirst) + ` LIMIT ?`
	return s.queryMessages(q, args...)
}
