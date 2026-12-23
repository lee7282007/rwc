// Package sqlitesnap keeps a consistent copy of a SQLite database on another
// volume. The node's stores live on the Mac's internal disk; copies on the
// media volume make that volume alone a complete backup.
package sqlitesnap

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrVolumeUnavailable means the volume the copy goes to is not mounted, so
// nothing may be written there.
var ErrVolumeUnavailable = errors.New("sqlitesnap: volume unavailable")

var failureHook atomic.Pointer[func()]

// SetFailureHook makes fn run after each failed snapshot attempt (not a
// backoff-skipped tick, not a missing volume); nil clears it. fn must not
// block: it runs with the Snapshotter's lock held. main points it at
// storagehealth.CheckSoon, so a drive that turned read-only or full is
// looked at again at once (移动硬盘状态提醒).
func SetFailureHook(fn func()) {
	if fn == nil {
		failureHook.Store(nil)
		return
	}
	failureHook.Store(&fn)
}

var writtenHook atomic.Pointer[func(dest string)]

// SetWrittenHook makes fn run with dest's path each time a snapshot has been
// put in place there (after the rename), whichever way it was written; nil
// clears it. fn must not block: it may run with a Snapshotter's lock held.
// main points it at the mirror's copy queue, so the secondary backup copies
// just that file instead of walking every tree.
func SetWrittenHook(fn func(dest string)) {
	if fn == nil {
		writtenHook.Store(nil)
		return
	}
	writtenHook.Store(&fn)
}

// written tells the written hook that dest is in place.
func written(dest string) {
	if hook := writtenHook.Load(); hook != nil {
		(*hook)(dest)
	}
}

// Snapshot writes a consistent copy of db to dest: VACUUM INTO a hidden
// temporary file beside it, then rename it over dest, so dest is always a
// whole snapshot, old or new. A copy put in place is told to the written
// hook.
func Snapshot(db *sql.DB, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(dest)+".tmp")
	_ = os.Remove(tmp) // VACUUM INTO refuses an existing file
	if err := vacuumInto(db, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sqlitesnap: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sqlitesnap: %w", err)
	}
	written(dest)
	return nil
}

// SnapshotStaged writes a consistent copy of db to dest in two steps: VACUUM
// INTO a hidden file in stageDir, then, with no database call open, copy it to
// a hidden temporary beside dest and rename that over dest. The staged file is
// always removed. A copy put in place is told to the written hook.
func SnapshotStaged(db *sql.DB, stageDir, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(stageDir, 0700); err != nil {
		return err
	}
	staged := filepath.Join(stageDir, "."+filepath.Base(dest)+".stage")
	_ = os.Remove(staged) // VACUUM INTO refuses an existing file
	defer os.Remove(staged)
	if err := vacuumInto(db, staged); err != nil {
		return fmt.Errorf("sqlitesnap: %w", err)
	}
	tmp := filepath.Join(dir, "."+filepath.Base(dest)+".tmp")
	if err := copyFile(staged, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sqlitesnap: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sqlitesnap: %w", err)
	}
	written(dest)
	return nil
}

// holdSnapshotConn, when set (tests only), runs once a snapshot holds its
// connection and before VACUUM INTO starts, so a test can look at the
// database while a copy is in progress.
var holdSnapshotConn func()

// vacuumInto writes a copy of db to path with VACUUM INTO, on a connection
// it holds for the whole copy.
func vacuumInto(db *sql.DB, path string) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if hold := holdSnapshotConn; hold != nil {
		hold()
	}
	_, err = conn.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}

// OpenReader opens the existing database file at path read-only (mode=ro)
// on one connection that stays open, with the stores' 5 s busy_timeout, for
// a Snapshotter to copy from (NewWithReader). A WAL database is read in WAL:
// the copy sees the last commit before it started and holds no lock the
// store's own connection waits on. A missing file is an error and is never
// created; every write through it fails. The caller closes it, after the
// Snapshotter has stopped.
func OpenReader(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("sqlitesnap: open reader: %w", err)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // a Windows drive path
	}
	// Escaped through url.URL: the state dir is "Application Support".
	dsn := "file:" + (&url.URL{Path: slashed}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sqlitesnap: open reader: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlitesnap: open reader: %w", err)
	}
	return db, nil
}

// copyFile copies src to dst (created or truncated, mode 0600) and fsyncs it.
// Package-local; storage and wechat have their own unexported copyFile.
func copyFile(src, dst string) error {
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
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// changeCount is SQLite's running count of rows the connection changed. The
// node's stores use a single connection, so any write moves it. It is always
// read on the store's own connection, never a Snapshotter's reader.
func changeCount(db *sql.DB) (int64, error) {
	var n int64
	err := db.QueryRow(`SELECT total_changes()`).Scan(&n)
	return n, err
}

// initialSnapshotBackoff is how long a Snapshotter waits before retrying
// after its first consecutive failure; it doubles on each further failure,
// capped at the Snapshotter's interval.
const initialSnapshotBackoff = 5 * time.Minute

// soonGap: a burst of edits makes one copy. Soon copies only once this much
// time has passed since the last copy.
const soonGap = 30 * time.Second

// Snapshotter keeps dest a copy of db. It writes on its first pass, then at
// most once per interval (or, after Soon, once soonGap has passed) and only
// after db has changed, and never while volume (a directory that must
// already exist, e.g. the data dir on an external drive) is missing. After
// a failed attempt (any error other than ErrVolumeUnavailable) it backs off
// exponentially before trying again, so a persistent failure (a full or
// read-only destination volume) does not retry a full VACUUM INTO and copy
// on every tick; a success resets the backoff. ErrVolumeUnavailable itself
// is cheap (a single stat) and is never backed off beyond the normal tick.
type Snapshotter struct {
	db       *sql.DB
	src      *sql.DB // what the copy is read through (NewWithReader); nil = db
	volume   string
	dest     string
	stage    string // "" = VACUUM INTO straight beside dest (New); else a local dir (NewStaged)
	interval time.Duration
	kick     chan struct{} // Soon wakes Run through it; capacity 1

	mu        sync.Mutex
	taken     bool
	lastAt    time.Time
	lastSeen  int64
	soon      bool          // Soon was called and no copy or unchanged pass has answered it yet
	backoff   time.Duration // current failure backoff; zero when not backing off
	nextRetry time.Time     // when a failed attempt may be retried; zero when not backing off
}

func New(db *sql.DB, volume, dest string, interval time.Duration) *Snapshotter {
	return &Snapshotter{db: db, volume: volume, dest: dest, interval: interval, kick: make(chan struct{}, 1)}
}

// NewWithReader is New for a database whose one connection (db) other work
// waits on and whose copy goes to a slow volume: the copy is read through
// reader, a separate read-only connection to the same file (OpenReader), so
// db stays free for reads and writes for the whole VACUUM INTO. db still
// tells whether anything changed. The caller owns reader and closes it.
func NewWithReader(db, reader *sql.DB, volume, dest string, interval time.Duration) *Snapshotter {
	return &Snapshotter{db: db, src: reader, volume: volume, dest: dest, interval: interval, kick: make(chan struct{}, 1)}
}

// NewStaged is New for a database whose connection other work waits on: the
// copy is first written to stageDir (a directory on a local disk), so the
// database is busy only for that local write.
func NewStaged(db *sql.DB, volume, dest, stageDir string, interval time.Duration) *Snapshotter {
	return &Snapshotter{db: db, volume: volume, dest: dest, stage: stageDir, interval: interval, kick: make(chan struct{}, 1)}
}

// Soon asks for a copy without waiting for the interval. Run wakes at once
// and copies if the database changed since the last copy and soonGap has
// passed since it; otherwise a later tick does, once the gap is over. The
// volume check and failure backoff still apply. Soon never copies itself,
// so nothing is written before Run starts. A call made during a pass waits
// for the whole pass, a copy to the volume included, so that pass cannot
// answer the request. Safe on nil.
func (s *Snapshotter) Soon() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.soon = true
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default: // a wake-up is already pending
	}
}

// MaybeSnapshot writes a snapshot when one is due and reports whether it did.
func (s *Snapshotter) MaybeSnapshot(now time.Time) (bool, error) {
	if info, err := os.Stat(s.volume); err != nil || !info.IsDir() {
		return false, ErrVolumeUnavailable
	}
	// Count under mu: a Soon that got mu before this pass followed a commit
	// the count includes, and a later one waits for the pass, so the pass
	// never clears a request for an edit it did not count.
	s.mu.Lock()
	defer s.mu.Unlock()
	changes, err := changeCount(s.db)
	if err != nil {
		return false, err
	}
	if s.taken && changes == s.lastSeen {
		s.soon = false
		return false, nil
	}
	if s.taken && now.Sub(s.lastAt) < s.interval && !(s.soon && now.Sub(s.lastAt) >= soonGap) {
		return false, nil
	}
	if !s.nextRetry.IsZero() && now.Before(s.nextRetry) {
		return false, nil
	}
	src := s.db
	if s.src != nil {
		src = s.src
	}
	if s.stage != "" {
		err = SnapshotStaged(src, s.stage, s.dest)
	} else {
		err = Snapshot(src, s.dest)
	}
	if err != nil {
		if s.backoff == 0 {
			s.backoff = initialSnapshotBackoff
		} else {
			s.backoff *= 2
		}
		if s.backoff > s.interval {
			s.backoff = s.interval
		}
		s.nextRetry = now.Add(s.backoff)
		if hook := failureHook.Load(); hook != nil {
			(*hook)()
		}
		return false, err
	}
	s.taken, s.lastAt, s.lastSeen, s.soon = true, now, changes, false
	s.backoff, s.nextRetry = 0, time.Time{}
	return true, nil
}

// LastAt is when this run last wrote a snapshot; zero before the first.
func (s *Snapshotter) LastAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAt
}

// NextRetry is when a failed attempt may next be retried; zero when the
// Snapshotter is not currently backing off a failure.
func (s *Snapshotter) NextRetry() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextRetry
}

// Run checks every tick, and at once after Soon, until ctx is cancelled. A
// missing volume is expected (the drive is unplugged) and not logged; other
// failures are, once per failure (not on every tick a backoff skips),
// together with when the next retry will happen.
func (s *Snapshotter) Run(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if _, err := s.MaybeSnapshot(time.Now()); err != nil && !errors.Is(err, ErrVolumeUnavailable) {
			log.Printf("snapshot of %s failed: %v; retrying at %s", filepath.Base(s.dest), err, s.NextRetry().Format(time.RFC3339))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}
