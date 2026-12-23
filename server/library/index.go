// Package library indexes the photo library for AI tools: the text and scene
// labels in each photo and video, Chinese place names for GPS positions, and
// which albums the AI made. The index lives in its own database beside the
// node's main one and can be deleted and rebuilt from the photos; photo
// metadata itself is always read from the main database.
package library

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/sqlitesnap"
	_ "modernc.org/sqlite"
)

const indexFile = "library_index.db"

const schema = `
CREATE TABLE IF NOT EXISTS photo_analysis (
  photo_id TEXT PRIMARY KEY,
  status TEXT NOT NULL,
  ocr_text TEXT NOT NULL DEFAULT '',
  labels_json TEXT NOT NULL DEFAULT '[]',
  source TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  analyzed_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS places (
  place_key TEXT PRIMARY KEY,
  status TEXT NOT NULL,
  country TEXT NOT NULL DEFAULT '',
  province TEXT NOT NULL DEFAULT '',
  city TEXT NOT NULL DEFAULT '',
  district TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  poi TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE VIRTUAL TABLE IF NOT EXISTS photo_text_fts USING fts5(
  photo_id UNINDEXED,
  source UNINDEXED,
  text,
  tokenize='trigram'
);
CREATE TABLE IF NOT EXISTS ai_albums (
  album_id TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL
);`

// Index is the AI index database.
type Index struct {
	db *sql.DB
	// snap is a read-only connection to the same file that snapshots copy
	// through, so a VACUUM INTO onto the data drive never holds db, the one
	// connection the workers and MCP photo search wait on. nil if it could
	// not be opened; SnapshotDB is then db, as before.
	snap *sql.DB
}

// OpenIndex opens (creating if needed) the index under stateDir. A file that
// cannot be opened as a database is moved aside to
// library_index.db.corrupt-<time> and a fresh index created.
func OpenIndex(stateDir string) (*Index, error) {
	path := filepath.Join(stateDir, indexFile)
	x, err := openIndex(path)
	if err == nil {
		return x, nil
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return nil, err
	}
	aside := path + ".corrupt-" + time.Now().Format("20060102-150405")
	if rerr := os.Rename(path, aside); rerr != nil {
		return nil, fmt.Errorf("library: %v; moving it aside: %w", err, rerr)
	}
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	log.Printf("library: index unreadable (%v), moved to %s; rebuilding", err, aside)
	return openIndex(path)
}

func openIndex(path string) (*Index, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL;`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	x := &Index{db: db}
	// Opened once the file is in WAL (journal_mode above), so the copy
	// never blocks the index's writes either.
	if snap, err := sqlitesnap.OpenReader(path); err == nil {
		x.snap = snap
	} else {
		log.Printf("library: snapshot connection: %v; snapshots share the index's connection", err)
	}
	return x, nil
}

// Close closes the index and its snapshot connection.
func (x *Index) Close() error {
	if x.snap != nil {
		_ = x.snap.Close()
	}
	return x.db.Close()
}

// DB is the index's one working connection; a snapshot's change detection
// reads it.
func (x *Index) DB() *sql.DB { return x.db }

// SnapshotDB is the read-only connection snapshots copy through
// (sqlitesnap.NewWithReader); db when it could not be opened.
func (x *Index) SnapshotDB() *sql.DB {
	if x.snap != nil {
		return x.snap
	}
	return x.db
}
