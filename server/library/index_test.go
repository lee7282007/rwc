package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testIndex(t *testing.T) *Index {
	t.Helper()
	x, err := OpenIndex(t.TempDir())
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

func TestOpenIndexCreatesTheSchema(t *testing.T) {
	x := testIndex(t)
	for _, table := range []string{"photo_analysis", "places", "photo_text_fts", "ai_albums"} {
		var n int
		if err := x.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("table %s missing (%d, %v)", table, n, err)
		}
	}
}

// openIndex sets WAL and busy_timeout with an explicit PRAGMA Exec after
// open, not through DSN params that the vendored modernc.org/sqlite driver
// would silently ignore (the mistake fixed elsewhere for the main database
// and the WeChat store, item 6) — so this must already hold.
func TestOpenIndexAppliesWALAndBusyTimeout(t *testing.T) {
	x := testIndex(t)

	var mode string
	if err := x.DB().QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want %q", mode, "wal")
	}

	var timeout int
	if err := x.DB().QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", timeout)
	}
}

// A file that is not a database is moved aside and a fresh index created:
// everything in it can be rebuilt from the photos.
func TestOpenIndexMovesACorruptFileAside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "library_index.db"), []byte(strings.Repeat("not a database ", 400)), 0600); err != nil {
		t.Fatal(err)
	}
	x, err := OpenIndex(dir)
	if err != nil {
		t.Fatalf("OpenIndex over a corrupt file: %v", err)
	}
	defer x.Close()
	aside, _ := filepath.Glob(filepath.Join(dir, "library_index.db.corrupt-*"))
	if len(aside) != 1 {
		t.Fatalf("corrupt file not moved aside: %v", aside)
	}
}
