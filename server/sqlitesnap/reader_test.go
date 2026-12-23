package sqlitesnap

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// liveDB is a store as the node opens its WeChat chat store and library
// index: a WAL file on one connection, which every read and write waits on.
func liveDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Application Support", "store.db")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE notes (text TEXT); INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	return db, path
}

// holdSnapshots makes every snapshot stop once it holds its connection,
// before VACUUM INTO, until release is called. The returned channel is
// closed when the first snapshot gets there.
func holdSnapshots(t *testing.T) (inside <-chan struct{}, release func()) {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	first := true
	holdSnapshotConn = func() {
		if first {
			first = false
			close(in)
		}
		<-out
	}
	released := false
	release = func() {
		if !released {
			released = true
			close(out)
		}
	}
	t.Cleanup(func() { release(); holdSnapshotConn = nil })
	return in, release
}

// A snapshot taken through its own read connection leaves the store's one
// connection free: reads and writes answer at once while the copy is being
// written (the 6 s get_day behind a WeChat snapshot onto the data drive).
func TestTheLiveConnectionDoesNotWaitForASnapshot(t *testing.T) {
	db, path := liveDB(t)
	reader, err := OpenReader(path)
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	t.Cleanup(func() { reader.Close() })
	volume := t.TempDir()
	dest := filepath.Join(volume, "index", "store.db")
	s := NewWithReader(db, reader, volume, dest, 10*time.Minute)

	inside, release := holdSnapshots(t)
	done := make(chan error, 1)
	go func() {
		_, err := s.MaybeSnapshot(time.Unix(1_800_000_000, 0))
		done <- err
	}()
	<-inside

	answered := make(chan error, 1)
	go func() {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil {
			answered <- err
			return
		}
		_, err := db.Exec(`INSERT INTO notes VALUES ('b')`)
		answered <- err
	}()
	select {
	case err := <-answered:
		if err != nil {
			t.Fatalf("store read/write during a snapshot: %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		release()
		<-answered
		<-done
		t.Fatal("a store read waited for the snapshot")
	}

	release()
	if err := <-done; err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if n := count(t, dest); n < 1 {
		t.Fatalf("snapshot rows = %d, want the store's rows", n)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

// A write made while a snapshot runs is copied by the next due pass: change
// detection still follows the live connection, not the reader.
func TestAWriteDuringASnapshotIsCopiedNextTime(t *testing.T) {
	db, path := liveDB(t)
	reader, err := OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	volume := t.TempDir()
	dest := filepath.Join(volume, "index", "store.db")
	s := NewWithReader(db, reader, volume, dest, 10*time.Minute)
	start := time.Unix(1_800_000_000, 0)

	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if wrote, _ := s.MaybeSnapshot(start.Add(time.Hour)); wrote {
		t.Fatal("an unchanged store was copied again")
	}
	if _, err := db.Exec(`INSERT INTO notes VALUES ('b')`); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.MaybeSnapshot(start.Add(2 * time.Hour)); err != nil || !wrote {
		t.Fatalf("pass after a write wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}
}

// OpenReader never writes and never creates a database.
func TestOpenReaderIsReadOnly(t *testing.T) {
	db, path := liveDB(t)
	reader, err := OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.Exec(`INSERT INTO notes VALUES ('x')`); err == nil {
		t.Fatal("a write through the reader succeeded")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("store rows = %d, %v; want 1", n, err)
	}

	missing := filepath.Join(t.TempDir(), "none.db")
	if r, err := OpenReader(missing); err == nil {
		r.Close()
		t.Fatal("OpenReader opened a missing database")
	} else if !strings.Contains(err.Error(), "sqlitesnap") {
		t.Fatalf("error %q does not name sqlitesnap", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("OpenReader created %s (err %v)", missing, err)
	}
}
