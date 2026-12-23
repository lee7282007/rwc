package database

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Open's DSN used mattn/go-sqlite3-style params ("?_journal_mode=WAL&_busy_timeout=5000").
// The vendored modernc.org/sqlite driver only recognizes "_pragma=<name>(<value>)",
// so both were silently ignored: the main database ran in the default
// journal_mode=delete with no busy timeout, which let an outside reader make a
// write fail immediately with "database is locked" instead of waiting.
func TestOpenAppliesWALAndBusyTimeout(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	var mode string
	if err := db.conn.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Errorf("journal_mode = %q, want %q", mode, "wal")
	}

	var timeout int
	if err := db.conn.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", timeout)
	}
}

// Reproduces the 2026-09-27 startup failure: a second connection holding an
// open read cursor used to make a write on the main connection fail instantly
// with SQLITE_BUSY ("database is locked") instead of waiting for the lock.
// With WAL actually applied, the two don't conflict at all; busy_timeout is
// the backstop for cases WAL alone doesn't cover.
func TestWriteSucceedsWhileAnotherConnectionHoldsReadTransaction(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	// Seed two rows so the reader's statement isn't immediately exhausted
	// (an exhausted statement releases its lock) after fetching the first.
	for _, id := range []string{"seed-1", "seed-2"} {
		at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		p := &model.Photo{
			ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: id + "-sum", DeviceID: "d1", TakenAt: &at,
		}
		if err := db.CreatePhoto(p); err != nil {
			t.Fatalf("seed CreatePhoto(%s) error = %v", id, err)
		}
	}

	dbPath := filepath.Join(dir, "rwc.db")
	reader, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open reader connection: %v", err)
	}
	defer reader.Close()
	reader.SetMaxOpenConns(1)

	if _, err := reader.Exec("BEGIN"); err != nil {
		t.Fatalf("BEGIN on reader: %v", err)
	}
	defer reader.Exec("ROLLBACK")

	rows, err := reader.Query("SELECT id FROM photos")
	if err != nil {
		t.Fatalf("reader SELECT: %v", err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("reader SELECT returned no rows")
	}
	// Leave the second row unfetched and the statement open: that's what
	// keeps the reader's lock held while the write below runs.

	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	done := make(chan error, 1)
	go func() {
		done <- db.CreatePhoto(&model.Photo{
			ID: "new", Filename: "new.jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: "new-sum", DeviceID: "d1", TakenAt: &at,
		})
	}()

	select {
	case writeErr := <-done:
		if writeErr != nil {
			t.Fatalf("write failed while a reader held an open transaction: %v", writeErr)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("write did not complete within the busy_timeout window")
	}
}
