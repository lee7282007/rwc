package wechat

import (
	"database/sql"
	"strings"
)

// ChatSource maps one chat's rows in the WeChat source onto our stored rows.
// Our stored local_id is our own row identity and never changes; a source
// row is stored at its source local_id + Offset.
//
// WeChat numbers each chat's messages itself (local_id), and a reinstall
// numbers them from 1 again. Each time a chat's source is found renumbered
// it starts a new generation (Gen+1) whose Offset puts every source row
// after everything already stored, so a new message can never land on an
// old one.
//
// The anchor is the newest source row read, by its source local_id and the
// server_id and sent_at it had then: while the source still holds that
// message at that id, the numbering is the one we know.
type ChatSource struct {
	ChatID              string
	Gen                 int64
	Offset              int64
	LastSourceLocalID   int64 // source rows up to here have been read
	AnchorSourceLocalID int64 // 0: no anchor (nothing read yet)
	AnchorServerID      string
	AnchorSentAt        int64
}

// chatSourcesSchema holds one ChatSource per chat. The column is named
// local_id_offset because OFFSET is an SQL keyword.
const chatSourcesSchema = `CREATE TABLE IF NOT EXISTS chat_sources (
  chat_id                TEXT PRIMARY KEY,
  gen                    INTEGER NOT NULL,
  local_id_offset        INTEGER NOT NULL,
  last_source_local_id   INTEGER NOT NULL,
  anchor_source_local_id INTEGER NOT NULL,
  anchor_server_id       TEXT NOT NULL,
  anchor_sent_at         INTEGER NOT NULL
);`

// messagesByServerID finds a chat's message by its server_id: the
// server_id dedupe and the renumber checks.
const messagesByServerID = `CREATE INDEX IF NOT EXISTS messages_chat_server ON messages(chat_id, server_id)`

// realServerID reports whether id is a server id that names one message.
// WeChat stores 0 for a message without one (a local system message, or one
// not yet acknowledged), which CAST AS TEXT reads as "0".
func realServerID(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && id != "0"
}

// sameMessage reports whether a source row (gotServerID, gotSentAt) is the
// message we recorded as (wantServerID, wantSentAt): by server id when we
// recorded a real one, else by sent_at.
func sameMessage(gotServerID string, gotSentAt int64, wantServerID string, wantSentAt int64) bool {
	if realServerID(wantServerID) {
		return strings.TrimSpace(gotServerID) == strings.TrimSpace(wantServerID)
	}
	return gotSentAt == wantSentAt
}

// ChatSource returns chatID's mapping. A chat stored before chat_sources
// existed (or never stored) starts at generation 0 and offset 0, as read so
// far up to its highest stored local_id, which is also its anchor.
func (s *Store) ChatSource(chatID string) (ChatSource, error) {
	src, _, err := s.chatSource(chatID)
	return src, err
}

// chatSource is ChatSource, and whether the mapping is recorded in
// chat_sources.
func (s *Store) chatSource(chatID string) (ChatSource, bool, error) {
	src := ChatSource{ChatID: chatID}
	err := s.db.QueryRow(`SELECT gen, local_id_offset, last_source_local_id, anchor_source_local_id, anchor_server_id, anchor_sent_at
		FROM chat_sources WHERE chat_id=?`, chatID).
		Scan(&src.Gen, &src.Offset, &src.LastSourceLocalID, &src.AnchorSourceLocalID, &src.AnchorServerID, &src.AnchorSentAt)
	if err == nil {
		return src, true, nil
	}
	if err != sql.ErrNoRows {
		return src, false, err
	}
	var serverID sql.NullString
	var sentAt sql.NullInt64
	err = s.db.QueryRow(`SELECT local_id, server_id, sent_at FROM messages WHERE chat_id=? ORDER BY local_id DESC LIMIT 1`, chatID).
		Scan(&src.AnchorSourceLocalID, &serverID, &sentAt)
	if err == sql.ErrNoRows {
		return src, false, nil
	}
	if err != nil {
		return src, false, err
	}
	src.LastSourceLocalID = src.AnchorSourceLocalID
	src.AnchorServerID, src.AnchorSentAt = serverID.String, sentAt.Int64
	return src, false, nil
}

// storedMessage returns the server_id and sent_at of our row (chatID,
// localID), and whether there is one.
func (s *Store) storedMessage(chatID string, localID int64) (serverID string, sentAt int64, ok bool, err error) {
	var sid sql.NullString
	var at sql.NullInt64
	err = s.db.QueryRow(`SELECT server_id, sent_at FROM messages WHERE chat_id=? AND local_id=?`, chatID, localID).Scan(&sid, &at)
	if err == sql.ErrNoRows {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	return sid.String, at.Int64, true, nil
}

// newGeneration is src's next generation: its offset puts every source row
// after every local_id stored for the chat (messages, media hints and media
// links alike), and nothing of it has been read yet.
func (s *Store) newGeneration(src ChatSource) (ChatSource, error) {
	var top int64
	err := s.db.QueryRow(`SELECT max(
		coalesce((SELECT max(local_id) FROM messages WHERE chat_id=?1), 0),
		coalesce((SELECT max(local_id) FROM media_hints WHERE chat_id=?1), 0),
		coalesce((SELECT max(local_id) FROM message_media WHERE chat_id=?1), 0))`, src.ChatID).Scan(&top)
	if err != nil {
		return src, err
	}
	return ChatSource{ChatID: src.ChatID, Gen: src.Gen + 1, Offset: top + 1}, nil
}

// chatMessageCount is how many messages are stored for chatID.
func (s *Store) chatMessageCount(chatID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM messages WHERE chat_id=?`, chatID).Scan(&n)
	return n, err
}

// advanced is src after reading msgs, the source rows in ascending local_id
// order (source local ids, before the offset): read up to the newest, which
// becomes the anchor.
func (src ChatSource) advanced(msgs []Message) ChatSource {
	if len(msgs) == 0 {
		return src
	}
	newest := msgs[len(msgs)-1]
	if newest.LocalID > src.LastSourceLocalID {
		src.LastSourceLocalID = newest.LocalID
	}
	if newest.LocalID >= src.AnchorSourceLocalID {
		src.AnchorSourceLocalID = newest.LocalID
		src.AnchorServerID = newest.ServerID
		src.AnchorSentAt = newest.SentAt.Unix()
	}
	return src
}

// stored is msgs at their stored local ids (source local_id + Offset).
func (src ChatSource) stored(msgs []Message) []Message {
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		m.LocalID += src.Offset
		out[i] = m
	}
	return out
}

func upsertChatSourceTx(tx *sql.Tx, src ChatSource) error {
	_, err := tx.Exec(`INSERT INTO chat_sources (chat_id, gen, local_id_offset, last_source_local_id, anchor_source_local_id, anchor_server_id, anchor_sent_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(chat_id) DO UPDATE SET gen=excluded.gen, local_id_offset=excluded.local_id_offset,
		last_source_local_id=excluded.last_source_local_id, anchor_source_local_id=excluded.anchor_source_local_id,
		anchor_server_id=excluded.anchor_server_id, anchor_sent_at=excluded.anchor_sent_at`,
		src.ChatID, src.Gen, src.Offset, src.LastSourceLocalID, src.AnchorSourceLocalID, src.AnchorServerID, src.AnchorSentAt)
	return err
}

// sourceRow is one source row's identity.
type sourceRow struct {
	LocalID  int64
	ServerID string
	SentAt   int64
}

// sourceProbe is what a source shard holds at a chat's anchor and just
// below it.
type sourceProbe struct {
	Anchor      sourceRow
	AnchorFound bool
	Below       sourceRow // the nearest row below the anchor
	BelowFound  bool
}

// renumbered reports whether the source numbers src's chat differently
// from the mapping we hold, given what the source holds around the anchor
// (p) and our stored rows (stored).
//
// The anchor still there as the same message: not renumbered. Otherwise the
// nearest source row below the anchor decides: if our row at its stored id
// is the same message, the numbering is ours, and only the anchor message
// is gone (deleted in WeChat), or, if another message now has its id
// (WeChat reused it), renumbered, so that message gets a stored id of its
// own. Nothing below the anchor and the anchor gone: every source row is
// newer (a new shard continues the numbering, or the table is empty);
// nothing below but another message at the anchor's id: renumbered.
//
// Wrongly finding a renumber costs a re-read of the chat that the server_id
// dedupe absorbs; it never touches an old row.
func renumbered(src ChatSource, p sourceProbe, stored func(localID int64) (string, int64, bool, error)) (bool, error) {
	if src.AnchorSourceLocalID == 0 {
		return false, nil
	}
	if p.AnchorFound && sameMessage(p.Anchor.ServerID, p.Anchor.SentAt, src.AnchorServerID, src.AnchorSentAt) {
		return false, nil
	}
	if !p.BelowFound {
		return p.AnchorFound, nil
	}
	serverID, sentAt, ok, err := stored(p.Below.LocalID + src.Offset)
	if err != nil {
		return false, err
	}
	if !ok || !sameMessage(p.Below.ServerID, p.Below.SentAt, serverID, sentAt) {
		return true, nil
	}
	return p.AnchorFound, nil
}

// insertResult is what one insertMessages call did.
type insertResult struct {
	Inserted   int // new rows
	Deduped    int // rows already stored under another local_id (same message)
	Mismatches int // rows skipped: our row at their local_id is another message
}

// insertStmts are insertMessages' prepared statements.
type insertStmts struct {
	insert, updateWho, updateText, storedAt, storedServerID, byServerID, sameContent *sql.Stmt
}

func prepareInsertStmts(tx *sql.Tx) (*insertStmts, error) {
	st := &insertStmts{}
	for _, p := range []struct {
		stmt **sql.Stmt
		q    string
	}{
		{&st.insert, `INSERT OR IGNORE INTO messages (chat_id, local_id, sender, sent_at, kind, text, raw_type, server_id) VALUES (?,?,?,?,?,?,?,?)`},
		{&st.updateWho, `UPDATE messages SET sender=?, kind=?, text=?, raw_type=?, server_id=? WHERE chat_id=? AND local_id=? AND (sender IS NOT ? OR kind IS NOT ?)`},
		{&st.updateText, `UPDATE messages SET text=?, raw_type=?, server_id=? WHERE chat_id=? AND local_id=? AND (text IS NOT ? OR raw_type IS NOT ? OR server_id IS NOT ?)`},
		{&st.storedAt, `SELECT sent_at FROM messages WHERE chat_id=? AND local_id=?`},
		{&st.storedServerID, `SELECT server_id FROM messages WHERE chat_id=? AND local_id=?`},
		{&st.byServerID, `SELECT local_id FROM messages WHERE chat_id=? AND server_id=? ORDER BY local_id LIMIT 1`},
		// A message without a server id, stored by an earlier generation
		// (local_id below the offset) with the same time, type, sender and
		// text, is the same message migrated into the new install.
		{&st.sameContent, `SELECT local_id FROM messages
			WHERE chat_id=? AND (server_id IN ('', '0') OR server_id IS NULL) AND local_id < ?
			AND sent_at=? AND raw_type IS ? AND sender IS ? AND text IS ? LIMIT 1`},
	} {
		stmt, err := tx.Prepare(p.q)
		if err != nil {
			st.Close()
			return nil, err
		}
		*p.stmt = stmt
	}
	return st, nil
}

func (st *insertStmts) Close() {
	for _, stmt := range []*sql.Stmt{st.insert, st.updateWho, st.updateText, st.storedAt, st.storedServerID, st.byServerID, st.sameContent} {
		if stmt != nil {
			stmt.Close()
		}
	}
}

// insertOne stores m, which carries its stored local_id. src is the chat's
// mapping when m comes from a sync pass, nil otherwise.
//
//   - A stored row of the chat with m's real server_id under another
//     local_id is the same message: it gets the D8 field updates, and m's
//     media hint only if it has none; nothing is inserted.
//   - In a generation after the first, a message without a server id that
//     an earlier generation stored with the same content is skipped.
//   - Otherwise m is inserted. If our row at m's local_id has a real server
//     id other than m's, it is another message: it is left alone and m is
//     counted as a mismatch. Else it gets the D8 updates.
func (st *insertStmts) insertOne(tx *sql.Tx, m Message, src *ChatSource, spans map[string]*Change, res *insertResult) error {
	if realServerID(m.ServerID) {
		var found int64
		err := st.byServerID.QueryRow(m.ChatID, m.ServerID).Scan(&found)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil && found != m.LocalID {
			matched := m
			matched.LocalID = found
			at, changed, err := updateMessage(st.updateWho, st.updateText, st.storedAt, matched)
			if err != nil {
				return err
			}
			if changed {
				noteChange(spans, m.ChatID, at)
			}
			if m.MediaHint != nil {
				if err := insertMediaHintIfMissingTx(tx, m.ChatID, found, *m.MediaHint); err != nil {
					return err
				}
			}
			res.Deduped++
			return nil
		}
	} else if src != nil && src.Gen > 0 {
		var found int64
		err := st.sameContent.QueryRow(m.ChatID, src.Offset, m.SentAt.Unix(), m.RawType, m.Sender, m.Text).Scan(&found)
		if err == nil {
			res.Deduped++
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
	}

	r, err := st.insert.Exec(m.ChatID, m.LocalID, m.Sender, m.SentAt.Unix(), m.Kind, m.Text, m.RawType, m.ServerID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		res.Inserted++
		noteChange(spans, m.ChatID, m.SentAt.Unix())
	} else {
		var storedID sql.NullString
		if err := st.storedServerID.QueryRow(m.ChatID, m.LocalID).Scan(&storedID); err != nil {
			return err
		}
		if realServerID(storedID.String) && strings.TrimSpace(storedID.String) != strings.TrimSpace(m.ServerID) {
			res.Mismatches++
			return nil
		}
		at, changed, err := updateMessage(st.updateWho, st.updateText, st.storedAt, m)
		if err != nil {
			return err
		}
		if changed {
			noteChange(spans, m.ChatID, at)
		}
	}
	if m.MediaHint != nil {
		return upsertMediaHintTx(tx, m.ChatID, m.LocalID, *m.MediaHint)
	}
	return nil
}

func insertMediaHintIfMissingTx(tx *sql.Tx, chatID string, localID int64, hint MediaHint) error {
	_, err := tx.Exec(`INSERT INTO media_hints (chat_id, local_id, kind, file_name, stable_id, size, md5, file_key, server_id, file_ext, duration_ms, month) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(chat_id, local_id) DO NOTHING`,
		chatID, localID, hint.Kind, hint.FileName, hint.StableID, hint.Size, hint.MD5, hint.FileKey, hint.ServerID, hint.FileExt, hint.DurationMS, hint.Month)
	return err
}

// insertMessages stores msgs (at their stored local ids; see insertOne)
// in one transaction, and records src, when given, in that same
// transaction. After the commit it calls the SetOnChanged hook, if one is
// set, with one Change per chat whose rows were inserted or had their
// sender or kind changed.
func (s *Store) insertMessages(msgs []Message, src *ChatSource) (insertResult, error) {
	var res insertResult
	spans := map[string]*Change{}
	err := s.tx(func(tx *sql.Tx) error {
		st, err := prepareInsertStmts(tx)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, m := range msgs {
			if err := st.insertOne(tx, m, src, spans, &res); err != nil {
				return err
			}
		}
		if src != nil {
			return upsertChatSourceTx(tx, *src)
		}
		return nil
	})
	if err != nil {
		return insertResult{}, err
	}
	if len(spans) > 0 {
		if fn := s.onChanged.Load(); fn != nil {
			(*fn)(sortedChanges(spans))
		}
	}
	return res, nil
}
