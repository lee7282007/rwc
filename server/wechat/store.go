package wechat

import (
	"database/sql"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/sqlitesnap"
	_ "modernc.org/sqlite"
)

// Store is the node-side database of decrypted WeChat data. It holds plaintext
// contacts, chats, and messages plus a trigram full-text index, and never
// writes back to WeChat.
type Store struct {
	db *sql.DB
	// snap is a read-only connection to the same file that snapshots copy
	// through, so the 742 MB VACUUM INTO onto the data drive never holds db,
	// the one connection every read and write waits on. nil if it could not
	// be opened; snapshots then use db, as before.
	snap      *sql.DB
	onChanged atomic.Pointer[func([]Change)] // SetOnChanged's hook (store_timeline.go)
}

type MediaAsset struct {
	SHA256  string
	RelPath string
	MIME    string
	Kind    string
	Size    int64
}

type StoredMediaHint struct {
	ChatID  string
	LocalID int64
	MediaHint
}

type MediaLink struct {
	SHA256      string
	RelPath     string
	Kind        string
	MatchMethod string
	Size        int64
	Variant     string // original, hd, thumb or cover
}

type MediaSource struct {
	SourcePath string
	SHA256     string
	Size       int64
	Kind       string
	ContentMD5 string
	Month      string
	ChatHash   string
	Variant    string
	FileKey    string
	// PendingDecode marks an image queued for re-reading under a new decoder;
	// its SHA256 is still the earlier read's output.
	PendingDecode bool
}

// ProbeStats is an aggregate-only account of source probing and exact media
// matching. It deliberately contains no source paths or chat content.
type ProbeStats struct {
	Sources           map[string]int `json:"sources"`
	Linked            map[string]int `json:"linked"`
	Conflicts         int            `json:"conflicts"`
	Unmatched         int            `json:"unmatched"`
	GroupMessages     int            `json:"group_messages"`
	RecognizedSenders int            `json:"recognized_senders"`
}

// OpenStore opens (creating if needed) wechat.db under stateDir and applies the
// schema.
func OpenStore(stateDir string) (*Store, error) {
	path := filepath.Join(stateDir, "wechat.db")
	// modernc.org/sqlite only recognizes "_pragma=<name>(<value>)" in the DSN;
	// this used to carry mattn/go-sqlite3-style "_journal_mode"/"_busy_timeout"
	// params instead, which it silently ignored, causing media writes to fail
	// during snapshots.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.prepareOCR(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.prepareViewIndexes(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.prepareASR(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.prepareSelf(); err != nil {
		db.Close()
		return nil, err
	}
	// Opened once the file is in WAL (journal_mode above), so the copy
	// never blocks the store's writes either.
	if snap, err := sqlitesnap.OpenReader(path); err == nil {
		s.snap = snap
	} else {
		log.Printf("wechat: snapshot connection: %v; snapshots share the store's connection", err)
	}
	return s, nil
}

// Close closes the store and its snapshot connection.
func (s *Store) Close() error {
	if s.snap != nil {
		_ = s.snap.Close()
	}
	return s.db.Close()
}

// snapshotSource is the connection snapshots copy through.
func (s *Store) snapshotSource() *sql.DB {
	if s.snap != nil {
		return s.snap
	}
	return s.db
}

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS contacts (
  wxid     TEXT PRIMARY KEY,
  remark   TEXT,
  nick     TEXT,
  is_group INTEGER
);
CREATE TABLE IF NOT EXISTS chats (
  chat_id         TEXT PRIMARY KEY,
  display_name    TEXT,
  last_message_at INTEGER
);
CREATE TABLE IF NOT EXISTS messages (
  chat_id  TEXT,
  local_id INTEGER,
  sender   TEXT,
  sent_at  INTEGER,
  kind     TEXT,
  text     TEXT,
  raw_type INTEGER,
	server_id TEXT,
  PRIMARY KEY (chat_id, local_id)
);
CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
  text,
  content='messages',
  content_rowid='rowid',
  tokenize='trigram'
);
CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, text) VALUES (new.rowid, new.text);
END;
CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE OF text ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
  INSERT INTO messages_fts(rowid, text) VALUES (new.rowid, new.text);
END;
CREATE TABLE IF NOT EXISTS sync_state (
  rel_path TEXT PRIMARY KEY,
  mtime    INTEGER,
  size     INTEGER
);
CREATE TABLE IF NOT EXISTS media_hints (
  chat_id TEXT,
  local_id INTEGER,
  kind TEXT,
  file_name TEXT,
  stable_id TEXT,
  size INTEGER,
	md5 TEXT,
	file_key TEXT,
	server_id TEXT,
	file_ext TEXT,
	duration_ms INTEGER,
	month TEXT,
  PRIMARY KEY (chat_id, local_id)
);
CREATE TABLE IF NOT EXISTS media_assets (
  sha256 TEXT PRIMARY KEY,
  rel_path TEXT NOT NULL,
  mime TEXT NOT NULL,
  kind TEXT NOT NULL,
  size INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS media_sources (
  source_path TEXT PRIMARY KEY,
  sha256 TEXT,
  mtime INTEGER,
  size INTEGER,
	  scan_status TEXT,
	content_md5 TEXT,
	month TEXT,
	chat_hash TEXT,
	variant TEXT,
	file_key TEXT
);
CREATE TABLE IF NOT EXISTS message_media (
  chat_id TEXT,
  local_id INTEGER,
  sha256 TEXT,
  match_method TEXT NOT NULL,
  UNIQUE (chat_id, local_id, sha256)
);
CREATE TABLE IF NOT EXISTS chat_media (
  chat_id TEXT,
  sha256 TEXT,
  match_method TEXT NOT NULL,
  UNIQUE (chat_id, sha256)
);
CREATE TABLE IF NOT EXISTS unlinked_media (
  source_path TEXT PRIMARY KEY,
  sha256 TEXT,
  reason TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS voice_exports (
  server_id TEXT PRIMARY KEY,
  sha256 TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS media_schema_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
` + chatSourcesSchema)
	if err != nil {
		return err
	}
	for _, col := range []struct{ table, name, definition string }{
		{"messages", "server_id", "server_id TEXT"},
		{"media_hints", "md5", "md5 TEXT"}, {"media_hints", "file_key", "file_key TEXT"},
		{"media_hints", "server_id", "server_id TEXT"}, {"media_hints", "file_ext", "file_ext TEXT"},
		{"media_hints", "duration_ms", "duration_ms INTEGER"}, {"media_hints", "month", "month TEXT"},
		{"media_sources", "content_md5", "content_md5 TEXT"}, {"media_sources", "month", "month TEXT"},
		{"media_sources", "chat_hash", "chat_hash TEXT"}, {"media_sources", "variant", "variant TEXT"},
		{"media_sources", "file_key", "file_key TEXT"},
		{"sync_state", "voice_hint_mark", "voice_hint_mark TEXT"},
		{"sync_state", "voice_unmatched", "voice_unmatched INTEGER"},
	} {
		if err := s.ensureColumn(col.table, col.name, col.definition); err != nil {
			return err
		}
	}
	// After the server_id column exists on every store.
	if _, err := s.db.Exec(messagesByServerID); err != nil {
		return err
	}

	// Existing nodes may have already marked every decrypted message database
	// unchanged before media_hints existed, or recorded hints an earlier parser
	// got wrong. Clear that checkpoint once per mediaHintBackfillKey so the next
	// sync re-reads history and records the current mapping metadata.
	backfillKey := mediaHintBackfillKey
	var value string
	err = s.db.QueryRow(`SELECT value FROM media_schema_meta WHERE key = ?`, backfillKey).Scan(&value)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM sync_state`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO media_schema_meta (key, value) VALUES (?, ?)`, backfillKey, "pending")
		return err
	})
}

func (s *Store) ensureColumn(table, name, definition string) error {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var column, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &column, &typ, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if column == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + definition)
	return err
}

// mediaHintBackfillKey names the current history re-read. v9 re-reads so
// video hints record their length in milliseconds (playlength is seconds).
const mediaHintBackfillKey = "media_hint_backfill_v9"

func (s *Store) mediaHintBackfillPending() (bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM media_schema_meta WHERE key = ?`, mediaHintBackfillKey).Scan(&value)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return value == "pending", nil
}

func (s *Store) markMediaHintsBackfilled() error {
	_, err := s.db.Exec(`UPDATE media_schema_meta SET value = 'done' WHERE key = ?`, mediaHintBackfillKey)
	return err
}

// UpsertContacts inserts or updates contacts by wxid.
func (s *Store) UpsertContacts(cs []Contact) error {
	return s.tx(func(tx *sql.Tx) error {
		stmt, err := tx.Prepare(`INSERT INTO contacts (wxid, remark, nick, is_group) VALUES (?,?,?,?)
			ON CONFLICT(wxid) DO UPDATE SET remark=excluded.remark, nick=excluded.nick, is_group=excluded.is_group`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, c := range cs {
			if _, err := stmt.Exec(c.WxID, c.Remark, c.Nick, boolToInt(c.IsGroup)); err != nil {
				return err
			}
		}
		return nil
	})
}

// UpsertChats inserts or updates chats by chat_id.
func (s *Store) UpsertChats(cs []Chat) error {
	return s.tx(func(tx *sql.Tx) error {
		stmt, err := tx.Prepare(`INSERT INTO chats (chat_id, display_name, last_message_at) VALUES (?,?,?)
			ON CONFLICT(chat_id) DO UPDATE SET display_name=excluded.display_name, last_message_at=excluded.last_message_at`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, c := range cs {
			if _, err := stmt.Exec(c.ID, c.DisplayName, c.LastAt.Unix()); err != nil {
				return err
			}
		}
		return nil
	})
}

// InsertMessages appends messages, each at its LocalID, and returns how
// many rows were newly inserted. A message already stored (same chat_id and
// server_id, or same chat_id and local_id with no other server_id) has its
// sender, kind, text, raw_type and server_id rewritten where a value differs
// (D8), and keeps its sent_at; a row whose local_id is taken by a message
// with another server_id is skipped (insertOne). After the commit it calls
// the SetOnChanged hook, if one is set, with one Change per chat whose rows
// were inserted or had their sender or kind changed.
func (s *Store) InsertMessages(msgs []Message) (int, error) {
	res, err := s.insertMessages(msgs, nil)
	return res.Inserted, err
}

// updateMessage rewrites a stored message where a value differs (contract
// D8). Sender and kind, which the timeline counts, go first: when one of
// them differs, changed is true and at is the row's stored sent_at (where
// the timeline cut it). Otherwise text, raw_type and server_id go alone, so
// an unchanged row fires neither the hook nor the full-text trigger.
func updateMessage(updateWho, updateText, storedAt *sql.Stmt, m Message) (at int64, changed bool, err error) {
	res, err := updateWho.Exec(m.Sender, m.Kind, m.Text, m.RawType, m.ServerID, m.ChatID, m.LocalID, m.Sender, m.Kind)
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		_, err := updateText.Exec(m.Text, m.RawType, m.ServerID, m.ChatID, m.LocalID, m.Text, m.RawType, m.ServerID)
		return 0, false, err
	}
	var sent sql.NullInt64
	if err := storedAt.QueryRow(m.ChatID, m.LocalID).Scan(&sent); err != nil {
		return 0, false, err
	}
	return sent.Int64, sent.Valid, nil
}

func upsertMediaHintTx(tx *sql.Tx, chatID string, localID int64, hint MediaHint) error {
	_, err := tx.Exec(`INSERT INTO media_hints (chat_id, local_id, kind, file_name, stable_id, size, md5, file_key, server_id, file_ext, duration_ms, month) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(chat_id, local_id) DO UPDATE SET kind=excluded.kind, file_name=excluded.file_name, stable_id=excluded.stable_id, size=excluded.size, md5=excluded.md5, file_key=excluded.file_key, server_id=excluded.server_id, file_ext=excluded.file_ext, duration_ms=excluded.duration_ms, month=excluded.month`,
		chatID, localID, hint.Kind, hint.FileName, hint.StableID, hint.Size, hint.MD5, hint.FileKey, hint.ServerID, hint.FileExt, hint.DurationMS, hint.Month)
	return err
}

func (s *Store) UpsertMediaHint(chatID string, localID int64, hint MediaHint) error {
	return s.tx(func(tx *sql.Tx) error { return upsertMediaHintTx(tx, chatID, localID, hint) })
}

func (s *Store) UpsertMediaAsset(asset MediaAsset) error {
	_, err := s.db.Exec(`INSERT INTO media_assets (sha256, rel_path, mime, kind, size) VALUES (?,?,?,?,?)
		ON CONFLICT(sha256) DO UPDATE SET rel_path=excluded.rel_path, mime=excluded.mime, kind=excluded.kind, size=excluded.size`,
		asset.SHA256, asset.RelPath, asset.MIME, asset.Kind, asset.Size)
	return err
}

func (s *Store) MediaAssets() ([]MediaAsset, error) {
	rows, err := s.db.Query(`SELECT sha256, rel_path, mime, kind, size FROM media_assets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaAsset
	for rows.Next() {
		var asset MediaAsset
		if err := rows.Scan(&asset.SHA256, &asset.RelPath, &asset.MIME, &asset.Kind, &asset.Size); err != nil {
			return nil, err
		}
		out = append(out, asset)
	}
	return out, rows.Err()
}

func (s *Store) MediaAsset(sha256 string) (MediaAsset, bool, error) {
	var asset MediaAsset
	err := s.db.QueryRow(`SELECT sha256, rel_path, mime, kind, size FROM media_assets WHERE sha256=?`, sha256).Scan(&asset.SHA256, &asset.RelPath, &asset.MIME, &asset.Kind, &asset.Size)
	if err == sql.ErrNoRows {
		return MediaAsset{}, false, nil
	}
	return asset, err == nil, err
}

func (s *Store) MediaSourceUnchanged(path string, mtime, size int64) bool {
	var storedMTime, storedSize int64
	var status, contentMD5 string
	err := s.db.QueryRow(`SELECT mtime, size, scan_status, content_md5 FROM media_sources WHERE source_path=?`, path).Scan(&storedMTime, &storedSize, &status, &contentMD5)
	return err == nil && storedMTime == mtime && storedSize == size && status == "imported" && contentMD5 != ""
}

func (s *Store) SetMediaSource(path, sha256 string, mtime, size int64, status string) error {
	return s.SetMediaSourceMetadata(path, sha256, mtime, size, status, MediaSource{})
}

func (s *Store) SetMediaSourceMetadata(path, sha256 string, mtime, size int64, status string, source MediaSource) error {
	_, err := s.db.Exec(`INSERT INTO media_sources (source_path, sha256, mtime, size, scan_status, content_md5, month, chat_hash, variant, file_key) VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(source_path) DO UPDATE SET sha256=excluded.sha256, mtime=excluded.mtime, size=excluded.size, scan_status=excluded.scan_status, content_md5=excluded.content_md5, month=excluded.month, chat_hash=excluded.chat_hash, variant=excluded.variant, file_key=excluded.file_key`, path, sha256, mtime, size, status, source.ContentMD5, source.Month, source.ChatHash, source.Variant, source.FileKey)
	return err
}

func (s *Store) MediaSources() ([]MediaSource, error) {
	return s.mediaSources(`'imported'`)
}

// LinkableMediaSources returns the sources a message may link to: imported
// ones, and images the walk has yet to re-read under a new decoder
// (pending_decode), whose backup copy from the earlier read is still at hand.
func (s *Store) LinkableMediaSources() ([]MediaSource, error) {
	return s.mediaSources(`'imported','pending_decode'`)
}

// mediaSources returns the sources, with their asset's kind, whose scan
// status is one of statuses (a list of SQL string literals).
func (s *Store) mediaSources(statuses string) ([]MediaSource, error) {
	rows, err := s.db.Query(`SELECT s.source_path, s.sha256, s.size, a.kind, s.content_md5, s.month, s.chat_hash, s.variant, s.file_key, s.scan_status='pending_decode' FROM media_sources s JOIN media_assets a ON a.sha256=s.sha256 WHERE s.scan_status IN (` + statuses + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaSource
	for rows.Next() {
		var source MediaSource
		if err := rows.Scan(&source.SourcePath, &source.SHA256, &source.Size, &source.Kind, &source.ContentMD5, &source.Month, &source.ChatHash, &source.Variant, &source.FileKey, &source.PendingDecode); err != nil {
			return nil, err
		}
		out = append(out, source)
	}
	return out, rows.Err()
}

// UpdateSourcePathMetadata rewrites the metadata a source's path implies:
// month, chat folder, version and file key.
func (s *Store) UpdateSourcePathMetadata(path string, meta MediaSource) error {
	_, err := s.db.Exec(`UPDATE media_sources SET month=?, chat_hash=?, variant=?, file_key=? WHERE source_path=?`,
		meta.Month, meta.ChatHash, meta.Variant, meta.FileKey, path)
	return err
}

func (s *Store) MarkCacheSourcesSkipped() error {
	_, err := s.db.Exec(`UPDATE media_sources SET scan_status='skipped_cache' WHERE source_path LIKE '%/cache/%' AND scan_status='imported'`)
	return err
}

// MarkImageDATSourcesForDecode schedules opaque image sources for one safe
// re-import after an in-memory image decoder has been verified. The original
// .dat asset stays in the managed backup; the source is later repointed to a
// readable derivative.
func (s *Store) MarkImageDATSourcesForDecode() error {
	_, err := s.db.Exec(`UPDATE media_sources
		SET scan_status='pending_decode'
		WHERE scan_status='imported'
		  AND lower(source_path) LIKE '%.dat'
		  AND sha256 IN (
			SELECT sha256 FROM media_assets
			WHERE kind='image' AND mime='application/octet-stream'
		  )`)
	return err
}

// SetUnlinkedMedia records why a source is linked to no message. Every link
// records each ambiguous message's candidates again, so a record that is
// already there as it is stays untouched.
func (s *Store) SetUnlinkedMedia(sourcePath, sha256, reason string) error {
	_, err := s.db.Exec(`INSERT INTO unlinked_media (source_path, sha256, reason) VALUES (?,?,?)
		ON CONFLICT(source_path) DO UPDATE SET sha256=excluded.sha256, reason=excluded.reason
		WHERE unlinked_media.sha256 IS NOT excluded.sha256 OR unlinked_media.reason IS NOT excluded.reason`, sourcePath, sha256, reason)
	return err
}

func (s *Store) ClearUnlinkedMedia(sourcePath string) error {
	_, err := s.db.Exec(`DELETE FROM unlinked_media WHERE source_path=?`, sourcePath)
	return err
}

func (s *Store) UnlinkedCount() (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT count(*) FROM unlinked_media`).Scan(&count)
	return count, err
}

func (s *Store) ProbeStats() (ProbeStats, error) {
	stats := ProbeStats{Sources: map[string]int{}, Linked: map[string]int{}}
	rows, err := s.db.Query(`SELECT a.kind, count(*) FROM media_sources s JOIN media_assets a ON a.sha256=s.sha256 WHERE s.scan_status='imported' GROUP BY a.kind`)
	if err != nil {
		return stats, err
	}
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			rows.Close()
			return stats, err
		}
		stats.Sources[kind] = count
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	rows, err = s.db.Query(`SELECT a.kind, count(DISTINCT m.chat_id || ':' || m.local_id) FROM message_media m JOIN media_assets a ON a.sha256=m.sha256 GROUP BY a.kind`)
	if err != nil {
		return stats, err
	}
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			rows.Close()
			return stats, err
		}
		stats.Linked[kind] = count
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM unlinked_media WHERE reason='ambiguous'`).Scan(&stats.Conflicts); err != nil {
		return stats, err
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM unlinked_media WHERE reason!='ambiguous'`).Scan(&stats.Unmatched); err != nil {
		return stats, err
	}
	if err := s.db.QueryRow(`SELECT count(*), count(NULLIF(m.sender, '')) FROM messages m JOIN contacts c ON c.wxid=m.chat_id WHERE c.is_group=1`).Scan(&stats.GroupMessages, &stats.RecognizedSenders); err != nil {
		return stats, err
	}
	return stats, nil
}

func (s *Store) MediaHints() ([]StoredMediaHint, error) {
	rows, err := s.db.Query(`SELECT chat_id, local_id, kind, file_name, stable_id, size, md5, file_key, server_id, file_ext, duration_ms, month FROM media_hints`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredMediaHint
	for rows.Next() {
		var h StoredMediaHint
		if err := rows.Scan(&h.ChatID, &h.LocalID, &h.Kind, &h.FileName, &h.StableID, &h.Size, &h.MD5, &h.FileKey, &h.ServerID, &h.FileExt, &h.DurationMS, &h.Month); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// VoiceHintsByServerID returns only voice messages with a stable server ID.
// That ID is the sole permitted key for associating rows from media_N.db;
// timestamps and local IDs are intentionally never used as a fallback.
func (s *Store) VoiceHintsByServerID() (map[string][]StoredMediaHint, error) {
	rows, err := s.db.Query(`SELECT chat_id, local_id, server_id, duration_ms, month
		FROM media_hints WHERE kind='voice' AND trim(server_id) != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]StoredMediaHint{}
	for rows.Next() {
		var hint StoredMediaHint
		if err := rows.Scan(&hint.ChatID, &hint.LocalID, &hint.ServerID, &hint.DurationMS, &hint.Month); err != nil {
			return nil, err
		}
		hint.Kind = "voice"
		hint.ServerID = strings.TrimSpace(hint.ServerID)
		out[hint.ServerID] = append(out[hint.ServerID], hint)
	}
	return out, rows.Err()
}

// RecordVoiceExport persists the exact database key that produced a managed
// SILK asset. It enables newly synced message metadata to be linked without
// decrypting a media shard again.
func (s *Store) RecordVoiceExport(serverID, sha256 string) error {
	_, err := s.db.Exec(`INSERT INTO voice_exports(server_id, sha256) VALUES(?,?)
		ON CONFLICT(server_id) DO UPDATE SET sha256=excluded.sha256`, strings.TrimSpace(serverID), sha256)
	return err
}

// voiceExportRow is one exported voice: its managed asset and the server ID
// whose audio it is.
type voiceExportRow struct {
	ServerID string
	Asset    MediaAsset
}

// recordVoiceExports stores a batch of exported voices, each asset and the
// server ID that produced it, in one transaction.
func (s *Store) recordVoiceExports(rows []voiceExportRow) error {
	if len(rows) == 0 {
		return nil
	}
	return s.tx(func(tx *sql.Tx) error {
		asset, err := tx.Prepare(`INSERT INTO media_assets (sha256, rel_path, mime, kind, size) VALUES (?,?,?,?,?)
			ON CONFLICT(sha256) DO UPDATE SET rel_path=excluded.rel_path, mime=excluded.mime, kind=excluded.kind, size=excluded.size`)
		if err != nil {
			return err
		}
		defer asset.Close()
		export, err := tx.Prepare(`INSERT INTO voice_exports(server_id, sha256) VALUES(?,?)
			ON CONFLICT(server_id) DO UPDATE SET sha256=excluded.sha256`)
		if err != nil {
			return err
		}
		defer export.Close()
		for _, row := range rows {
			a := row.Asset
			if _, err := asset.Exec(a.SHA256, a.RelPath, a.MIME, a.Kind, a.Size); err != nil {
				return err
			}
			if _, err := export.Exec(strings.TrimSpace(row.ServerID), a.SHA256); err != nil {
				return err
			}
		}
		return nil
	})
}

// voiceExportsByServerID returns, per server ID, the SHA-256 of the voice it
// was exported as.
func (s *Store) voiceExportsByServerID() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT server_id, sha256 FROM voice_exports`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var serverID, sha string
		if err := rows.Scan(&serverID, &sha); err != nil {
			return nil, err
		}
		out[serverID] = sha
	}
	return out, rows.Err()
}

// voiceAssets returns, by SHA-256, every voice asset and every asset a voice
// was exported as.
func (s *Store) voiceAssets() (map[string]MediaAsset, error) {
	rows, err := s.db.Query(`SELECT sha256, rel_path, mime, kind, size FROM media_assets
		WHERE kind='voice' OR sha256 IN (SELECT sha256 FROM voice_exports)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]MediaAsset{}
	for rows.Next() {
		var a MediaAsset
		if err := rows.Scan(&a.SHA256, &a.RelPath, &a.MIME, &a.Kind, &a.Size); err != nil {
			return nil, err
		}
		out[a.SHA256] = a
	}
	return out, rows.Err()
}

// LinkStoredVoiceExports links known voice assets to every exact server-ID
// hint. It intentionally has no timestamp or filename fallback.
func (s *Store) LinkStoredVoiceExports() (int, error) {
	result, err := s.db.Exec(`INSERT OR IGNORE INTO message_media(chat_id, local_id, sha256, match_method)
		SELECT h.chat_id, h.local_id, v.sha256, 'db_key'
		FROM media_hints h JOIN voice_exports v ON trim(h.server_id)=v.server_id
		WHERE h.kind='voice' AND trim(h.server_id) != ''`)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

// voiceShardCheckpoint is what the last export of one media shard recorded.
type voiceShardCheckpoint struct {
	MTime, Size int64
	// HintMark is the voice-hint watermark the export matched against; ""
	// when an older node recorded mtime and size only.
	HintMark string
	// Unmatched counts the shard's voice rows that had no voice message yet.
	Unmatched int
}

// voiceShardCheckpoint returns a media shard's checkpoint, and whether one
// exists. It lives in the shard's sync_state row.
func (s *Store) voiceShardCheckpoint(relPath string) (voiceShardCheckpoint, bool, error) {
	var c voiceShardCheckpoint
	var mark sql.NullString
	var unmatched sql.NullInt64
	err := s.db.QueryRow(`SELECT mtime, size, voice_hint_mark, voice_unmatched FROM sync_state WHERE rel_path=?`, relPath).
		Scan(&c.MTime, &c.Size, &mark, &unmatched)
	if err == sql.ErrNoRows {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if mark.Valid && unmatched.Valid {
		c.HintMark, c.Unmatched = mark.String, int(unmatched.Int64)
	}
	return c, true, nil
}

func (s *Store) setVoiceShardCheckpoint(relPath string, c voiceShardCheckpoint) error {
	_, err := s.db.Exec(`INSERT INTO sync_state (rel_path, mtime, size, voice_hint_mark, voice_unmatched) VALUES (?,?,?,?,?)
		ON CONFLICT(rel_path) DO UPDATE SET mtime=excluded.mtime, size=excluded.size,
		voice_hint_mark=excluded.voice_hint_mark, voice_unmatched=excluded.voice_unmatched`,
		relPath, c.MTime, c.Size, c.HintMark, c.Unmatched)
	return err
}

// voiceHintMark is a watermark of the voice messages a media shard can match
// against: how many voice hints with a server ID exist, and the newest one's
// rowid. Hints are never deleted, so it changes whenever a voice message
// arrives.
func (s *Store) voiceHintMark() (string, error) {
	var n, newest int64
	err := s.db.QueryRow(`SELECT count(*), coalesce(max(rowid), 0) FROM media_hints
		WHERE kind='voice' AND trim(server_id) != ''`).Scan(&n, &newest)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", n, newest), nil
}

func (s *Store) LinkMessageMedia(chatID string, localID int64, sha256, method string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO message_media (chat_id, local_id, sha256, match_method) VALUES (?,?,?,?)`, chatID, localID, sha256, method)
	return err
}

// ChatMedia is an image known to belong to a chat but to no message in it.
type ChatMedia struct {
	ChatID string
	SHA256 string
}

// MessageLinkedSHAs returns the content hashes of every file linked to a message.
func (s *Store) MessageLinkedSHAs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT DISTINCT sha256 FROM message_media`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			return nil, err
		}
		out[sha] = true
	}
	return out, rows.Err()
}

// ReplaceChatMedia makes the chat-level image set exactly entries, in one
// transaction, so images a message has since claimed drop out. Every link
// calls it, so it writes only the rows that change: a link that changes
// nothing writes nothing.
func (s *Store) ReplaceChatMedia(entries []ChatMedia) error {
	return s.tx(func(tx *sql.Tx) error {
		have, stale, err := keptChatMedia(tx, entries)
		if err != nil {
			return err
		}
		for _, rowid := range stale {
			if _, err := tx.Exec(`DELETE FROM chat_media WHERE rowid=?`, rowid); err != nil {
				return err
			}
		}
		stmt, err := tx.Prepare(`INSERT OR IGNORE INTO chat_media (chat_id, sha256, match_method) VALUES (?,?,'chat_hash')`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, e := range entries {
			if have[e] {
				continue
			}
			have[e] = true
			if _, err := stmt.Exec(e.ChatID, e.SHA256); err != nil {
				return err
			}
		}
		return nil
	})
}

// keptChatMedia sorts the chat-level rows into those entries still holds, as
// written by ReplaceChatMedia (have), and the rowids of the rest (stale).
func keptChatMedia(tx *sql.Tx, entries []ChatMedia) (map[ChatMedia]bool, []int64, error) {
	want := make(map[ChatMedia]bool, len(entries))
	for _, e := range entries {
		want[e] = true
	}
	rows, err := tx.Query(`SELECT rowid, chat_id, sha256, match_method FROM chat_media`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	have := map[ChatMedia]bool{}
	var stale []int64
	for rows.Next() {
		var rowid int64
		var chatID, sha, method sql.NullString
		if err := rows.Scan(&rowid, &chatID, &sha, &method); err != nil {
			return nil, nil, err
		}
		e := ChatMedia{ChatID: chatID.String, SHA256: sha.String}
		if chatID.Valid && sha.Valid && method.String == "chat_hash" && want[e] {
			have[e] = true
		} else {
			stale = append(stale, rowid)
		}
	}
	return have, stale, rows.Err()
}

func (s *Store) MessageMedia(chatID string, localID int64) ([]MediaLink, error) {
	rows, err := s.db.Query(`SELECT a.sha256, a.rel_path, a.kind, m.match_method, a.size, `+variantOf("a.sha256")+` FROM message_media m JOIN media_assets a ON a.sha256=m.sha256 WHERE m.chat_id=? AND m.local_id=?`, chatID, localID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaLink
	for rows.Next() {
		var link MediaLink
		if err := rows.Scan(&link.SHA256, &link.RelPath, &link.Kind, &link.MatchMethod, &link.Size, &link.Variant); err != nil {
			return nil, err
		}
		out = append(out, link)
	}
	return out, rows.Err()
}

// LastLocalID returns the highest local_id stored for chatID, or 0 if none.
func (s *Store) LastLocalID(chatID string) (int64, error) {
	var id sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(local_id) FROM messages WHERE chat_id=?`, chatID).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id.Int64, nil
}

// SearchOptions narrows SearchWith and SearchMediaTextWith.
type SearchOptions struct {
	Keyword     string
	Chat        string    // chat_id (also one without a chats row), or a part of a chat's display name; "" = every chat
	Senders     []string  // only messages from these senders; nil = any (the first maxSearchSenders are used)
	From, To    time.Time // inclusive; zero = open
	Limit       int       // <= 0 means 50
	OldestFirst bool      // sent_at, local_id ascending (default: descending)
}

// maxSearchSenders caps SearchOptions.Senders: one person's WeChat ids are a
// handful, and no query carries IN (?,…) over a long list.
const maxSearchSenders = 20

// Search finds messages whose text matches keyword, newest first: SearchWith
// with these options only.
func (s *Store) Search(keyword, chat string, from, to time.Time, limit int) ([]Message, error) {
	return s.SearchWith(SearchOptions{Keyword: keyword, Chat: chat, From: from, To: to, Limit: limit})
}

// SearchWith finds messages whose text matches o.Keyword. Queries of three
// runes or more use the trigram index; shorter ones fall back to a LIKE scan.
// o.Chat and o.Senders (searchScope) and the time range narrow the results.
// Newest first, or oldest first with OldestFirst.
func (s *Store) SearchWith(o SearchOptions) ([]Message, error) {
	limit := o.Limit
	if limit <= 0 {
		limit = 50
	}
	fromU, toU := rangeBounds(o.From, o.To)

	var (
		where []string
		args  []any
	)
	if utf8.RuneCountInString(o.Keyword) >= 3 {
		where = append(where, `m.rowid IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?)`)
		args = append(args, ftsQuote(o.Keyword))
	} else {
		where = append(where, `m.text LIKE ?`)
		args = append(args, "%"+o.Keyword+"%")
	}
	where = append(where, `m.sent_at BETWEEN ? AND ?`)
	args = append(args, fromU, toU)
	scope, scopeArgs := searchScope(o)
	where = append(where, scope...)
	args = append(args, scopeArgs...)
	args = append(args, limit)

	q := `SELECT m.chat_id, m.local_id, m.sender, m.sent_at, m.kind, m.text, m.raw_type, m.server_id
		FROM messages m WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY ` + searchOrder(o.OldestFirst) + ` LIMIT ?`
	return s.queryMessages(q, args...)
}

// searchOrder is the ORDER BY of SearchWith and SearchMediaTextWith.
func searchOrder(oldestFirst bool) string {
	if oldestFirst {
		return `m.sent_at ASC, m.local_id ASC`
	}
	return `m.sent_at DESC, m.local_id DESC`
}

// searchScope is the chat and sender part of the WHERE of SearchWith and
// SearchMediaTextWith (messages aliased m). A chat matches by its exact
// chat_id, so one without a chats row is found too, or by a part of its
// display name; a part of a chat_id matches nothing. Senders keeps only
// their messages (the first maxSearchSenders of them).
func searchScope(o SearchOptions) (where []string, args []any) {
	if o.Chat != "" {
		where = append(where, `(m.chat_id = ? OR m.chat_id IN (SELECT chat_id FROM chats WHERE display_name LIKE ?))`)
		args = append(args, o.Chat, "%"+o.Chat+"%")
	}
	senders := o.Senders
	if len(senders) > maxSearchSenders {
		senders = senders[:maxSearchSenders]
	}
	if len(senders) > 0 {
		where = append(where, `m.sender IN (?`+strings.Repeat(`,?`, len(senders)-1)+`)`)
		for _, id := range senders {
			args = append(args, id)
		}
	}
	return where, args
}

// Messages returns messages for chatID within [from, to] and with local_id
// greater than afterLocalID, oldest first.
func (s *Store) Messages(chatID string, from, to time.Time, limit int, afterLocalID int64) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	fromU, toU := rangeBounds(from, to)
	q := `SELECT chat_id, local_id, sender, sent_at, kind, text, raw_type, server_id
		FROM messages WHERE chat_id=? AND sent_at BETWEEN ? AND ? AND local_id > ?
		ORDER BY local_id LIMIT ?`
	return s.queryMessages(q, chatID, fromU, toU, afterLocalID, limit)
}

// ListChats returns chats whose id or display name matches query (all chats
// when query is empty), newest first.
func (s *Store) ListChats(query string, limit int) ([]Chat, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if query == "" {
		rows, err = s.db.Query(`SELECT chat_id, display_name, last_message_at FROM chats ORDER BY last_message_at DESC LIMIT ?`, limit)
	} else {
		like := "%" + query + "%"
		rows, err = s.db.Query(`SELECT chat_id, display_name, last_message_at FROM chats WHERE chat_id LIKE ? OR display_name LIKE ? ORDER BY last_message_at DESC LIMIT ?`, like, like, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Chat
	for rows.Next() {
		var c Chat
		var ts int64
		if err := rows.Scan(&c.ID, &c.DisplayName, &ts); err != nil {
			return nil, err
		}
		c.LastAt = time.Unix(ts, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// FindContact returns contacts whose wxid, remark, or nick matches name.
func (s *Store) FindContact(name string) ([]Contact, error) {
	like := "%" + name + "%"
	rows, err := s.db.Query(`SELECT wxid, remark, nick, is_group FROM contacts WHERE wxid LIKE ? OR remark LIKE ? OR nick LIKE ?`, like, like, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Contact
	for rows.Next() {
		var c Contact
		var g int
		if err := rows.Scan(&c.WxID, &c.Remark, &c.Nick, &g); err != nil {
			return nil, err
		}
		c.IsGroup = g != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetDBState returns the last recorded mtime and size of a source database, and
// whether a record exists.
func (s *Store) GetDBState(relPath string) (mtime, size int64, ok bool) {
	err := s.db.QueryRow(`SELECT mtime, size FROM sync_state WHERE rel_path=?`, relPath).Scan(&mtime, &size)
	if err != nil {
		return 0, 0, false
	}
	return mtime, size, true
}

// SetDBState records the mtime and size of a source database.
func (s *Store) SetDBState(relPath string, mtime, size int64) error {
	_, err := s.db.Exec(`INSERT INTO sync_state (rel_path, mtime, size) VALUES (?,?,?)
		ON CONFLICT(rel_path) DO UPDATE SET mtime=excluded.mtime, size=excluded.size`, relPath, mtime, size)
	return err
}

func (s *Store) queryMessages(q string, args ...any) ([]Message, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}

	var out []Message
	for rows.Next() {
		var m Message
		var ts int64
		if err := rows.Scan(&m.ChatID, &m.LocalID, &m.Sender, &ts, &m.Kind, &m.Text, &m.RawType, &m.ServerID); err != nil {
			return nil, err
		}
		m.SentAt = time.Unix(ts, 0)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Media, err = s.MessageMedia(out[i].ChatID, out[i].LocalID)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) tx(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ftsQuote wraps a query as an FTS5 phrase so punctuation and spaces are
// treated literally against the trigram index.
func ftsQuote(kw string) string {
	return `"` + strings.ReplaceAll(kw, `"`, `""`) + `"`
}

// rangeBounds converts an optional time range to inclusive Unix-second bounds.
func rangeBounds(from, to time.Time) (int64, int64) {
	var lo int64
	hi := int64(1<<63 - 1)
	if !from.IsZero() {
		lo = from.Unix()
	}
	if !to.IsZero() {
		hi = to.Unix()
	}
	return lo, hi
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
