package wechat

import (
	"database/sql"
	"errors"
	"sort"
)

// What the timeline (server/timeline) reads from wechat.db. Each read is one
// statement; rows are read whole and closed before the next statement (the
// store has one connection).

// MediaRef is one message_media row.
type MediaRef struct {
	ChatID  string
	LocalID int64
	SHA256  string
}

// MessageMediaLinks reads every message_media row (one scan, ~98k rows).
// Rows with a NULL column are skipped.
func (s *Store) MessageMediaLinks() ([]MediaRef, error) {
	rows, err := s.db.Query(`SELECT chat_id, local_id, sha256 FROM message_media
		WHERE chat_id IS NOT NULL AND local_id IS NOT NULL AND sha256 IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaRef
	for rows.Next() {
		var r MediaRef
		if err := rows.Scan(&r.ChatID, &r.LocalID, &r.SHA256); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ChatImage is one chat_media row whose asset is an image (media_assets.kind
// = 'image'); Month is the earliest valid "YYYY-MM" (^\d{4}-(0[1-9]|1[0-2])$)
// among every media_sources row with its sha256, any scan_status; "" when
// none is valid.
type ChatImage struct {
	ChatID, SHA256, Month string
}

// chatImageMonthSQL is the SQL expression for a chat-level asset's month
// (contract §7.6), over a chat_media row aliased c. Exact. ChatMediaImages
// selects it; Task 9's chatLevelMedia selects it too, so get_chat_media and
// the timeline date such an image alike. YYYY-MM sorts as text in time
// order, so min() of the valid months is the earliest.
const chatImageMonthSQL = `coalesce((SELECT min(s.month) FROM media_sources s
	WHERE s.sha256 = c.sha256 AND s.month GLOB '[0-9][0-9][0-9][0-9]-[01][0-9]'
	AND substr(s.month, 6, 2) BETWEEN '01' AND '12'), '')`

// ChatMediaImages: SELECT c.chat_id, c.sha256, <chatImageMonthSQL> FROM
// chat_media c JOIN media_assets a ON a.sha256 = c.sha256 WHERE a.kind = 'image'
// (rows without a chat id are skipped).
func (s *Store) ChatMediaImages() ([]ChatImage, error) {
	rows, err := s.db.Query(`SELECT c.chat_id, c.sha256, ` + chatImageMonthSQL + `
		FROM chat_media c JOIN media_assets a ON a.sha256 = c.sha256
		WHERE a.kind = 'image' AND c.chat_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatImage
	for rows.Next() {
		var c ChatImage
		if err := rows.Scan(&c.ChatID, &c.SHA256, &c.Month); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MediaRowCounts counts message_media and chat_media rows.
func (s *Store) MediaRowCounts() (messageMedia, chatMedia int, err error) {
	err = s.db.QueryRow(`SELECT (SELECT count(*) FROM message_media), (SELECT count(*) FROM chat_media)`).
		Scan(&messageMedia, &chatMedia)
	return messageMedia, chatMedia, err
}

// MessageSentAt is one message's sent_at (primary key lookup); ok is false
// when there is no such message or it has no time.
func (s *Store) MessageSentAt(chatID string, localID int64) (sentAt int64, ok bool, err error) {
	var at sql.NullInt64
	err = s.db.QueryRow(`SELECT sent_at FROM messages WHERE chat_id = ? AND local_id = ?`, chatID, localID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return at.Int64, at.Valid, nil
}

// Change names a span of one chat whose messages changed: the earliest and
// latest sent_at of its rows that were inserted or whose sender or kind (or,
// for the timeline, library-photo status) changed. Task 3 declares it (the
// photo refresh returns them); Task 4's InsertMessages hook sends them.
type Change struct {
	ChatID       string
	MinAt, MaxAt int64
}

// SetOnChanged sets fn to run after every InsertMessages commit that
// inserted a row or changed a row's sender or kind, on the caller's
// goroutine, with one Change per chat sorted by ChatID. nil clears.
func (s *Store) SetOnChanged(fn func([]Change)) {
	if fn == nil {
		s.onChanged.Store(nil)
		return
	}
	s.onChanged.Store(&fn)
}

// noteChange widens chatID's Change in spans to cover at.
func noteChange(spans map[string]*Change, chatID string, at int64) {
	if c := spans[chatID]; c != nil {
		c.MinAt, c.MaxAt = min(c.MinAt, at), max(c.MaxAt, at)
		return
	}
	spans[chatID] = &Change{ChatID: chatID, MinAt: at, MaxAt: at}
}

// sortedChanges is spans by ChatID.
func sortedChanges(spans map[string]*Change) []Change {
	out := make([]Change, 0, len(spans))
	for _, c := range spans {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChatID < out[j].ChatID })
	return out
}

// MessageRow is the part of a message the timeline reads.
type MessageRow struct {
	ChatID  string
	LocalID int64
	Sender  string // coalesce(sender,'')
	SentAt  int64  // unix seconds
	Kind    string // coalesce(kind,'')
}

// messageRowColumns are a MessageRow's columns, in its field order.
const messageRowColumns = `chat_id, local_id, coalesce(sender,''), sent_at, coalesce(kind,'')`

// MessageRowsBetween reads every message with from <= sent_at < to, ordered
// by chat_id, sent_at, local_id (one table scan; sent_at has no index).
func (s *Store) MessageRowsBetween(from, to int64) ([]MessageRow, error) {
	return s.messageRows(`SELECT `+messageRowColumns+` FROM messages
		WHERE sent_at >= ? AND sent_at < ? AND chat_id IS NOT NULL AND local_id IS NOT NULL
		ORDER BY chat_id, sent_at, local_id`, from, to)
}

// ChatMessageRows reads one chat's messages with from <= sent_at <= to
// through the primary-key prefix (WHERE chat_id = ?), ordered by sent_at, local_id.
func (s *Store) ChatMessageRows(chatID string, from, to int64) ([]MessageRow, error) {
	return s.messageRows(`SELECT `+messageRowColumns+` FROM messages
		WHERE chat_id = ? AND sent_at BETWEEN ? AND ? AND local_id IS NOT NULL
		ORDER BY sent_at, local_id`, chatID, from, to)
}

// messageRows runs a SELECT of messageRowColumns.
func (s *Store) messageRows(query string, args ...any) ([]MessageRow, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MessageRow
	for rows.Next() {
		var r MessageRow
		if err := rows.Scan(&r.ChatID, &r.LocalID, &r.Sender, &r.SentAt, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MessageBounds is the earliest and latest sent_at; ok false without messages.
func (s *Store) MessageBounds() (first, last int64, ok bool, err error) {
	var lo, hi sql.NullInt64
	if err := s.db.QueryRow(`SELECT min(sent_at), max(sent_at) FROM messages`).Scan(&lo, &hi); err != nil {
		return 0, 0, false, err
	}
	return lo.Int64, hi.Int64, lo.Valid && hi.Valid, nil
}

// ChatTally is one chat's message count, highest local_id and latest sent_at.
type ChatTally struct {
	Messages    int
	LastLocalID int64
	LastAt      int64
}

// ChatTallies is one GROUP BY chat_id over messages.
func (s *Store) ChatTallies() (map[string]ChatTally, error) {
	rows, err := s.db.Query(`SELECT chat_id, count(*), coalesce(max(local_id),0), coalesce(max(sent_at),0)
		FROM messages WHERE chat_id IS NOT NULL GROUP BY chat_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ChatTally{}
	for rows.Next() {
		var chatID string
		var t ChatTally
		if err := rows.Scan(&chatID, &t.Messages, &t.LastLocalID, &t.LastAt); err != nil {
			return nil, err
		}
		out[chatID] = t
	}
	return out, rows.Err()
}

// ChatTallyOf is one chat's tally through the primary-key prefix (zero without messages).
func (s *Store) ChatTallyOf(chatID string) (ChatTally, error) {
	var t ChatTally
	err := s.db.QueryRow(`SELECT count(*), coalesce(max(local_id),0), coalesce(max(sent_at),0)
		FROM messages WHERE chat_id = ?`, chatID).Scan(&t.Messages, &t.LastLocalID, &t.LastAt)
	return t, err
}

// BackfillState is the history re-read marker as "<key>=<value>" from
// media_schema_meta (key mediaHintBackfillKey), e.g.
// "media_hint_backfill_v9=done"; "" when none is recorded.
func (s *Store) BackfillState() (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM media_schema_meta WHERE key = ?`, mediaHintBackfillKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return mediaHintBackfillKey + "=" + value, nil
}
