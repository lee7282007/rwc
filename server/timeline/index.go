// Package timeline is the node's cross-source timeline: a rebuildable index
// (timeline_index.db in the state dir) of days, photo moments, trips, WeChat
// conversation segments, transcripts and recordings, cut in the owner's home
// zone. It holds structure, counts and stable ids only: never message text,
// picture text, transcript text or photo content, and no names (they are
// read when a tool asks).
package timeline

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// IndexFile is the index's file name, in the state dir and, as a snapshot,
// in <data>/ai-index.
const IndexFile = "timeline_index.db"

// SchemaVersion is the table layout below. Open drops the data tables of an
// index written under another one (contract D4).
const SchemaVersion = "1"

const RulesVersion = "1" // bump when a cutting rule (segments, moments, trips, kinds) changes: forces FullReset("rules")

// Meta keys (contract §5.1).
const (
	MetaSchema          = "schema_version"
	MetaRules           = "rules_version"
	MetaHomeZone        = "home_zone"
	MetaHomeCell        = "home_cell"
	MetaHomeCountry     = "home_country"
	MetaSelf            = "self_wxid"
	MetaState           = "state"
	MetaWechatDoneFrom  = "wechat_done_from"
	MetaBuiltAt         = "built_at"
	MetaRefreshedAt     = "refreshed_at"
	MetaReconciledAt    = "reconciled_at"
	MetaWechatMediaRows = "wechat_media_rows"
	MetaWechatReparse   = "wechat_reparse"
	MetaRebuildReason   = "rebuild_reason"
)

// Values of meta state.
const (
	StateBuilding = "building"
	StateReady    = "ready"
)

// Values of meta rebuild_reason (contract D6).
const (
	ReasonNew      = "new"
	ReasonSchema   = "schema"
	ReasonRules    = "rules"
	ReasonZone     = "zone"
	ReasonSelf     = "self"
	ReasonBackfill = "backfill"
	ReasonCorrupt  = "corrupt"
)

const schema = `
CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
-- keys (timeline.Meta* constants): schema_version; rules_version; home_zone (IANA name at build);
--   home_cell ("31.2,121.5"); home_country; self_wxid ('' = unknown); state (building | ready);
--   wechat_done_from (YYYY-MM, oldest month committed by the build in progress; '' before the first);
--   built_at, refreshed_at, reconciled_at (unix seconds as text); wechat_media_rows ("<message_media rows>:<chat_media rows>");
--   wechat_reparse ("media_hint_backfill_v9=done" as last seen); rebuild_reason (new|schema|rules|zone|self|backfill|corrupt)

CREATE TABLE IF NOT EXISTS sources (
  source    TEXT PRIMARY KEY,           -- photo | wechat | transcript | recording | calendar | people
  state     TEXT NOT NULL,              -- ok | off | empty | error
  first_day TEXT NOT NULL DEFAULT '',
  last_day  TEXT NOT NULL DEFAULT '',
  synced_at INTEGER NOT NULL DEFAULT 0,
  note      TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS days (
  day              TEXT PRIMARY KEY,
  photo_items      INTEGER NOT NULL DEFAULT 0,
  photo_shots      INTEGER NOT NULL DEFAULT 0,
  videos           INTEGER NOT NULL DEFAULT 0,
  moments          INTEGER NOT NULL DEFAULT 0,
  gps_items        INTEGER NOT NULL DEFAULT 0,
  away             INTEGER,
  away_km          REAL,
  trip_id          TEXT,
  wx_total         INTEGER NOT NULL DEFAULT 0,
  wx_mine          INTEGER,
  wx_private       INTEGER NOT NULL DEFAULT 0,
  wx_private_mine  INTEGER,
  wx_group         INTEGER NOT NULL DEFAULT 0,
  wx_group_mine    INTEGER,
  wx_private_chats INTEGER NOT NULL DEFAULT 0,
  wx_group_chats   INTEGER NOT NULL DEFAULT 0,
  transcripts      INTEGER NOT NULL DEFAULT 0,
  recordings       INTEGER NOT NULL DEFAULT 0,
  events           INTEGER NOT NULL DEFAULT 0,
  events_at        INTEGER NOT NULL DEFAULT 0,
  photo_fp         TEXT NOT NULL DEFAULT '',
  updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_days_trip ON days(trip_id);

CREATE TABLE IF NOT EXISTS day_people (
  day       TEXT NOT NULL,
  person_id TEXT NOT NULL,
  photos    INTEGER NOT NULL,
  PRIMARY KEY (day, person_id)
);
CREATE INDEX IF NOT EXISTS idx_day_people_person ON day_people(person_id, day);

CREATE TABLE IF NOT EXISTS day_spots (
  day       TEXT NOT NULL,
  place_key TEXT NOT NULL,
  photos    INTEGER NOT NULL,
  PRIMARY KEY (day, place_key)
);
CREATE INDEX IF NOT EXISTS idx_day_spots_key ON day_spots(place_key, day);

CREATE TABLE IF NOT EXISTS moments (
  moment_id TEXT PRIMARY KEY,
  day       TEXT NOT NULL,
  end_day   TEXT NOT NULL,
  start_at  INTEGER NOT NULL,
  end_at    INTEGER NOT NULL,
  items     INTEGER NOT NULL,
  shots     INTEGER NOT NULL,
  videos    INTEGER NOT NULL,
  cover_id  TEXT NOT NULL,
  place_key TEXT NOT NULL DEFAULT '',
  shared    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_moments_day ON moments(day, start_at);
CREATE INDEX IF NOT EXISTS idx_moments_end ON moments(end_day);
CREATE TABLE IF NOT EXISTS moment_photos (
  moment_id TEXT NOT NULL,
  photo_id  TEXT NOT NULL,
  at        INTEGER NOT NULL,
  place_key TEXT NOT NULL DEFAULT '',
  people    TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (moment_id, photo_id)
);
CREATE TABLE IF NOT EXISTS moment_people (
  moment_id TEXT NOT NULL,
  person_id TEXT NOT NULL,
  photos    INTEGER NOT NULL,
  PRIMARY KEY (moment_id, person_id)
);

CREATE TABLE IF NOT EXISTS trips (
  trip_id      TEXT PRIMARY KEY,
  start_day    TEXT NOT NULL,
  end_day      TEXT NOT NULL,
  days         INTEGER NOT NULL,
  bridged_days INTEGER NOT NULL,
  max_km       REAL NOT NULL,
  photos       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_trips_start ON trips(start_day);

CREATE TABLE IF NOT EXISTS chat_days (
  chat_id      TEXT NOT NULL,
  day          TEXT NOT NULL,
  kind         TEXT NOT NULL,
  total        INTEGER NOT NULL,
  mine         INTEGER,
  first_at     INTEGER NOT NULL,
  last_at      INTEGER NOT NULL,
  segments     INTEGER NOT NULL,
  big_segments INTEGER NOT NULL,
  PRIMARY KEY (chat_id, day)
);
CREATE INDEX IF NOT EXISTS idx_chat_days_day ON chat_days(day);

CREATE TABLE IF NOT EXISTS segments (
  chat_id        TEXT NOT NULL,
  start_local_id INTEGER NOT NULL,
  end_local_id   INTEGER NOT NULL,
  day            TEXT NOT NULL,
  end_day        TEXT NOT NULL,
  start_at       INTEGER NOT NULL,
  end_at         INTEGER NOT NULL,
  kind           TEXT NOT NULL,
  total          INTEGER NOT NULL,
  mine           INTEGER,
  first_mine     INTEGER,
  kinds          TEXT NOT NULL DEFAULT '{}',
  PRIMARY KEY (chat_id, start_local_id)
);
CREATE INDEX IF NOT EXISTS idx_segments_day ON segments(day, start_at);
CREATE INDEX IF NOT EXISTS idx_segments_end ON segments(end_day);

CREATE TABLE IF NOT EXISTS chat_marks (
  chat_id       TEXT PRIMARY KEY,
  messages      INTEGER NOT NULL,
  last_local_id INTEGER NOT NULL,
  last_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS photo_wechat (
  photo_id TEXT NOT NULL,
  chat_id  TEXT NOT NULL,
  local_id INTEGER NOT NULL,
  sent_at  INTEGER NOT NULL,
  PRIMARY KEY (photo_id, chat_id, local_id)
);
CREATE INDEX IF NOT EXISTS idx_photo_wechat_chat ON photo_wechat(chat_id, sent_at);

CREATE TABLE IF NOT EXISTS photo_chat_media (
  photo_id TEXT NOT NULL,
  chat_id  TEXT NOT NULL,
  PRIMARY KEY (photo_id, chat_id)
);
CREATE INDEX IF NOT EXISTS idx_photo_chat_media_chat ON photo_chat_media(chat_id);

CREATE TABLE IF NOT EXISTS transcript_items (
  kind        TEXT NOT NULL,
  media_id    TEXT NOT NULL,
  day         TEXT NOT NULL,
  at          INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  status      TEXT NOT NULL,
  chars       INTEGER NOT NULL,
  PRIMARY KEY (kind, media_id)
);
CREATE INDEX IF NOT EXISTS idx_transcript_items_day ON transcript_items(day, at);

CREATE TABLE IF NOT EXISTS undated_media (
  month   TEXT NOT NULL,
  chat_id TEXT NOT NULL,
  images  INTEGER NOT NULL,
  PRIMARY KEY (month, chat_id)
);
`

// dataTables is every table but meta, in contract §5.1 order: what Open's
// schema reset drops and recreates, and what FullReset empties.
var dataTables = []string{
	"days", "day_people", "day_spots", "moments", "moment_photos", "moment_people", "trips",
	"chat_days", "segments", "chat_marks", "photo_wechat", "photo_chat_media", "transcript_items",
	"undated_media", "sources",
}

// Index is timeline_index.db: a writer handle (one connection) and a
// reader handle (query_only, up to 4 connections) on the same WAL file.
type Index struct {
	w, r      *sql.DB
	gen       atomic.Int64
	errMsg    atomic.Pointer[string]
	recovered bool // Open moved an unreadable file aside
}

// Open opens <stateDir>/timeline_index.db, creating it if needed (contract
// D2, D4). A file that cannot be opened as this index is moved aside to
// timeline_index.db.corrupt-<time> (with its -wal and -shm) and a fresh one
// created; Recovered then says so. A readable index written under another
// SchemaVersion has its data tables dropped and recreated and its meta
// state row deleted; the rest of meta, schema_version included, stays.
func Open(stateDir string) (*Index, error) {
	path := filepath.Join(stateDir, IndexFile)
	x, err := openIndex(path)
	if err == nil {
		return x, nil
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return nil, err
	}
	aside := path + ".corrupt-" + time.Now().Format("20060102-150405")
	if rerr := os.Rename(path, aside); rerr != nil {
		return nil, fmt.Errorf("timeline: %v; moving it aside: %w", err, rerr)
	}
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	log.Printf("timeline: index unreadable (%v), moved to %s; rebuilding", err, aside)
	x, err = openIndex(path)
	if err != nil {
		return nil, err
	}
	x.recovered = true
	return x, nil
}

func openIndex(path string) (*Index, error) {
	// modernc.org/sqlite runs each "_pragma=<name>(<value>)" of the DSN on
	// every new connection (busy_timeout first).
	w, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, fmt.Errorf("timeline: open index: %w", err)
	}
	w.SetMaxOpenConns(1)
	if err := prepareIndex(w); err != nil {
		w.Close()
		return nil, fmt.Errorf("timeline: open index: %w", err)
	}
	dsn, err := readerDSN(path)
	if err != nil {
		w.Close()
		return nil, fmt.Errorf("timeline: open index: %w", err)
	}
	r, err := sql.Open("sqlite", dsn)
	if err != nil {
		w.Close()
		return nil, fmt.Errorf("timeline: open index reader: %w", err)
	}
	r.SetMaxOpenConns(4)
	if err := r.Ping(); err != nil {
		r.Close()
		w.Close()
		return nil, fmt.Errorf("timeline: open index reader: %w", err)
	}
	return &Index{w: w, r: r}, nil
}

// readerDSN is the reader's file: URI. The path is escaped through url.URL
// (the state dir is "Application Support"; a Windows path gets a leading
// "/"), as wechat's openPlainImmutable builds one; never "file:"+path.
func readerDSN(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return "file:" + (&url.URL{Path: slashed}).EscapedPath() + "?_pragma=busy_timeout(5000)&_pragma=query_only(1)", nil
}

// prepareIndex creates the tables. An index of another schema version first
// loses its data tables and its state row, in the same transaction, before
// the DDL runs: an old table's columns must never meet the new indexes.
func prepareIndex(w *sql.DB) error {
	old, err := storedSchema(w)
	if err != nil {
		return err
	}
	reset := old != "" && old != SchemaVersion
	tx, err := w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if reset {
		for _, table := range dataTables {
			if _, err := tx.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM meta WHERE key = ?`, MetaState); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if reset {
		log.Printf("timeline: index schema %q, want %q: data tables dropped", old, SchemaVersion)
	}
	return nil
}

// storedSchema is meta schema_version, "" when unset or before meta exists.
func storedSchema(w *sql.DB) (string, error) {
	var n int
	if err := w.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'meta'`).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", nil
	}
	var v string
	err := w.QueryRow(`SELECT value FROM meta WHERE key = ?`, MetaSchema).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// DB is the writer; the snapshotter copies through it.
func (x *Index) DB() *sql.DB { return x.w }

// ReadDB is the reader; every Service query uses it.
func (x *Index) ReadDB() *sql.DB { return x.r }

// Close closes the reader, then the writer.
func (x *Index) Close() error {
	rerr := x.r.Close()
	werr := x.w.Close()
	return errors.Join(rerr, werr)
}

// Recovered says Open moved an unreadable file aside: the Runner rebuilds
// with ReasonCorrupt.
func (x *Index) Recovered() bool { return x.recovered }

// Meta is one meta value through the reader; "" when unset.
func (x *Index) Meta(key string) (string, error) {
	var v string
	err := x.r.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// MetaAll is every meta row through the reader.
func (x *Index) MetaAll() (map[string]string, error) {
	rows, err := x.r.Query(`SELECT key, value FROM meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

// SetMeta writes one meta value through the writer; Gen moves.
func (x *Index) SetMeta(key, value string) error {
	return x.tx(func(tx *sql.Tx) error { return setMetaTx(tx, key, value) })
}

// Gen moves after every committed write.
func (x *Index) Gen() int64 { return x.gen.Load() }

// SetError records the last build error; "" clears it.
func (x *Index) SetError(msg string) {
	if msg == "" {
		x.errMsg.Store(nil)
		return
	}
	x.errMsg.Store(&msg)
}

// Err is the last build error, "" when none.
func (x *Index) Err() string {
	if p := x.errMsg.Load(); p != nil {
		return *p
	}
	return ""
}

// tx runs fn in a writer transaction and commits it; Gen moves after a
// commit. An error from fn rolls back.
func (x *Index) tx(fn func(*sql.Tx) error) error {
	tx, err := x.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // a no-op after Commit
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

func setMetaTx(tx *sql.Tx, key, value string) error {
	_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
