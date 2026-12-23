package faces

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// IndexFile is the face index's file name, in the state dir and, as a
// snapshot, in <data>/ai-index.
const IndexFile = "faces_index.db"

const schema = `
CREATE TABLE IF NOT EXISTS face_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS face_analysis (
	photo_id     TEXT PRIMARY KEY,
	status       TEXT NOT NULL,               -- 'done' | 'failed'
	pipeline     TEXT NOT NULL DEFAULT '',    -- EngineInfo.Pipeline() that wrote the row
	face_count   INTEGER NOT NULL DEFAULT 0,
	width        INTEGER NOT NULL DEFAULT 0,  -- pixel size of the preview read
	height       INTEGER NOT NULL DEFAULT 0,
	front_camera INTEGER,                     -- 1 front lens, 0 other lens, NULL unknown
	reason       TEXT NOT NULL DEFAULT '',
	attempts     INTEGER NOT NULL DEFAULT 0,
	analyzed_at  INTEGER NOT NULL DEFAULT 0   -- unix seconds
);
CREATE TABLE IF NOT EXISTS faces (
	face_id    INTEGER PRIMARY KEY AUTOINCREMENT, -- never reused, so a stale id in the UI never names another face
	photo_id   TEXT NOT NULL,
	x          REAL NOT NULL,                 -- normalized [0,1], top-left origin, oriented preview frame
	y          REAL NOT NULL,
	w          REAL NOT NULL,
	h          REAL NOT NULL,
	landmarks  TEXT NOT NULL DEFAULT '[]',    -- JSON [[x,y] x5] normalized: eye, eye, nose, mouth corner, mouth corner; the first eye and corner are the image-left ones once the face is upright
	confidence REAL NOT NULL DEFAULT 0,
	quality    REAL NOT NULL DEFAULT -1,      -- Vision capture quality 0..1; -1 unknown
	roll       REAL NOT NULL DEFAULT 0,       -- degrees
	yaw        REAL NOT NULL DEFAULT 0,
	pitch      REAL NOT NULL DEFAULT 0,
	width_px   REAL NOT NULL DEFAULT 0,       -- w * face_analysis.width
	norm       REAL NOT NULL DEFAULT 0,       -- raw embedding norm before normalization; 0 without one
	space      TEXT NOT NULL DEFAULT '',      -- embedding model id ('auraface-v1'); '' without an embedding
	embedding  BLOB                           -- 512 x IEEE half little-endian (1024 B), L2-normalized; NULL without one
);
CREATE INDEX IF NOT EXISTS idx_faces_photo ON faces(photo_id);
CREATE TABLE IF NOT EXISTS face_assign (
	face_id       INTEGER PRIMARY KEY,
	cluster_id    INTEGER,                    -- NULL = in no cluster
	ident         TEXT NOT NULL DEFAULT '',   -- 'p-<uuid>' | 'g-<n>' | ''
	how           TEXT NOT NULL DEFAULT '',   -- 'core'|'attach'|'inc'|'pin'|'pending'|'none'
	score         REAL NOT NULL DEFAULT 0,
	pending_since INTEGER NOT NULL DEFAULT 0  -- unix seconds; 0 unless how='pending'
);
CREATE INDEX IF NOT EXISTS idx_face_assign_ident ON face_assign(ident);
CREATE TABLE IF NOT EXISTS face_groups (
	cluster_id INTEGER PRIMARY KEY,           -- smallest core face id in the cluster
	group_id   INTEGER NOT NULL UNIQUE,
	person_id  TEXT NOT NULL DEFAULT '',      -- canonical person uuid, '' = unnamed group
	core       INTEGER NOT NULL DEFAULT 0,
	support    INTEGER NOT NULL DEFAULT 0,
	cover_face INTEGER NOT NULL DEFAULT 0,
	exemplars  TEXT NOT NULL DEFAULT '[]'     -- JSON []int64 face ids, best first
);
CREATE TABLE IF NOT EXISTS group_redirects (
	old_group INTEGER PRIMARY KEY,
	new_group INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS avatar_faces (
	contact_id  INTEGER PRIMARY KEY,          -- phone_contacts.id
	fingerprint TEXT NOT NULL,
	pipeline    TEXT NOT NULL,
	status      TEXT NOT NULL,                -- 'face' | 'noface' | 'failed'
	embedding   BLOB,                         -- as faces.embedding, status 'face' only
	analyzed_at INTEGER NOT NULL DEFAULT 0
);
`

// indexTables are the face index's tables in DDL order: everything Wipe
// empties and RestoreFrom copies.
var indexTables = []string{"face_meta", "face_analysis", "faces", "face_assign", "face_groups", "group_redirects", "avatar_faces"}

// Index is faces_index.db: derived data that can be rebuilt from the photos. One connection.
type Index struct {
	db    *sql.DB
	gen   atomic.Int64 // bumped after every committed write
	wiped atomic.Bool  // set by Wipe: no restore fills this index again in this process
}

// OpenIndex opens (creating if needed) the face index under stateDir. A file
// that cannot be opened as a database is moved aside to
// faces_index.db.corrupt-<time> and a fresh index created.
func OpenIndex(stateDir string) (*Index, error) {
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
		return nil, fmt.Errorf("faces: %v; moving it aside: %w", err, rerr)
	}
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	log.Printf("faces: index unreadable (%v), moved to %s; rebuilding", err, aside)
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
	return &Index{db: db}, nil
}

func (x *Index) Close() error { return x.db.Close() }

// DB is the index's connection, for the snapshot.
func (x *Index) DB() *sql.DB { return x.db }

// Gen moves after every committed write.
func (x *Index) Gen() int64 { return x.gen.Load() }

// Meta is a face_meta value; "" when absent.
func (x *Index) Meta(key string) (string, error) {
	var v string
	err := x.db.QueryRow(`SELECT value FROM face_meta WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

// SetMeta sets a face_meta value.
func (x *Index) SetMeta(key, value string) error {
	if _, err := x.db.Exec(`INSERT INTO face_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// tx runs fn in one transaction and moves Gen when it commits.
func (x *Index) tx(fn func(*sql.Tx) error) error {
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// Wipe deletes every row of every table in one tx, then runs VACUUM and PRAGMA wal_checkpoint(TRUNCATE).
// Before it waits for the connection it closes the index to RestoreFrom for
// the rest of the process: DeleteIndex sets wiped_at only after this commit,
// and a restore served the connection in between would otherwise find an
// empty index with no wiped_at and fill it again.
func (x *Index) Wipe() error {
	x.wiped.Store(true)
	if err := x.tx(func(tx *sql.Tx) error {
		for _, t := range indexTables {
			if _, err := tx.Exec(`DELETE FROM ` + t); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := x.db.Exec(`VACUUM`); err != nil {
		return err
	}
	_, err := x.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Restorable reports whether the index may be restored from a drive copy:
// face_analysis has no rows and face_meta has no wiped_at (nor has Wipe run
// in this process, ahead of its wiped_at).
func (x *Index) Restorable() (bool, error) {
	if x.wiped.Load() {
		return false, nil
	}
	var n int
	if err := x.db.QueryRow(`SELECT count(*) FROM face_analysis`).Scan(&n); err != nil {
		return false, err
	}
	wiped, err := x.Meta("wiped_at")
	if err != nil {
		return false, err
	}
	return n == 0 && wiped == "", nil
}

// RestoreFrom replaces the index's contents with snapshot's, in place on the
// open connection, when the index is still Restorable and the snapshot holds
// an analysed photo. The snapshot is first copied to tmpDir, so the drive
// copy is only read; that copy is always removed. A snapshot that is not a
// face index is an error, and the index is left as it was.
func (x *Index) RestoreFrom(snapshot, tmpDir string) (restored bool, err error) {
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return false, err
	}
	tmp := filepath.Join(tmpDir, ".faces_index.restore")
	defer func() {
		for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
			_ = os.Remove(tmp + suffix)
		}
	}()
	if err := copyRestoreFile(snapshot, tmp); err != nil {
		return false, fmt.Errorf("faces: restore: %w", err)
	}
	ctx := context.Background()
	conn, err := x.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	// ATTACH and DETACH run outside the tx: SQLite refuses them inside one.
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS snap`, tmp); err != nil {
		return false, fmt.Errorf("faces: restore: %w", err)
	}
	restored, err = x.restoreAttached(ctx, conn)
	if _, derr := conn.ExecContext(ctx, `DETACH DATABASE snap`); derr != nil && err == nil {
		err = derr
	}
	if err != nil {
		return false, fmt.Errorf("faces: restore: %w", err)
	}
	if restored {
		x.gen.Add(1)
	}
	return restored, nil
}

// restoreAttached copies every table of the attached snap into main, in one
// tx, when snap holds an analysed photo and main is still Restorable. Both
// files come from the same DDL, so SELECT * lines up; a future column change
// must update this. The wiped check runs on the connection, so a Wipe either
// waits for this restore and empties it, or set wiped before it got here.
func (x *Index) restoreAttached(ctx context.Context, conn *sql.Conn) (bool, error) {
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM snap.face_analysis`).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var rows, wiped int
	if err := tx.QueryRow(`SELECT count(*) FROM main.face_analysis`).Scan(&rows); err != nil {
		return false, err
	}
	if err := tx.QueryRow(`SELECT count(*) FROM main.face_meta WHERE key = 'wiped_at' AND value <> ''`).Scan(&wiped); err != nil {
		return false, err
	}
	if rows != 0 || wiped != 0 || x.wiped.Load() {
		return false, nil
	}
	for _, t := range indexTables {
		if _, err := tx.Exec(`DELETE FROM main.` + t); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO main.` + t + ` SELECT * FROM snap.` + t); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// copyRestoreFile copies the drive's snapshot to dst (mode 0600).
func copyRestoreFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// OpenIndexReadOnly opens an existing faces_index.db for reading only: DSN as
// database.OpenReadOnly (mode=ro, busy_timeout 5000), one connection, Ping.
// No DDL, no pragma writes, no corrupt-aside; a missing file is an error.
// Only read methods are valid on it (ClusterInput, Boxes, Assignments, Groups,
// Redirects, IdentFaces, GroupingCounts, Meta, Counts); writes fail.
// For developer tools such as cmd/facecalib; the node never calls it.
func OpenIndexReadOnly(path string) (*Index, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("faces: open index read-only: %w", err)
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("faces: open index read-only: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("faces: open index read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("faces: open index read-only: %w", err)
	}
	return &Index{db: db}, nil
}
