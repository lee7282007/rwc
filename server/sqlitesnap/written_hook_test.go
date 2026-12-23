package sqlitesnap

import (
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// recordWrites points the written hook at a list until the test ends. Each
// call also notes whether dest was already the finished copy (in place, no
// temporary left beside it) when the hook ran.
func recordWrites(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	SetWrittenHook(func(dest string) {
		mu.Lock()
		defer mu.Unlock()
		if _, err := os.Stat(dest); err != nil {
			t.Errorf("hook ran before %s was in place: %v", dest, err)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "."+filepath.Base(dest)+".tmp")); !os.IsNotExist(err) {
			t.Errorf("hook ran while the temporary beside %s was still there (err %v)", dest, err)
		}
		got = append(got, dest)
	})
	t.Cleanup(func() { SetWrittenHook(nil) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

// Every kind of Snapshotter tells the hook once per copy it puts in place,
// with the copy's path, and never for a pass that wrote nothing or failed.
func TestWrittenHookRunsOnceForEachCopyPutInPlace(t *testing.T) {
	kinds := map[string]func(t *testing.T, p *dbPair, volume, dest string) *Snapshotter{
		"New": func(t *testing.T, p *dbPair, volume, dest string) *Snapshotter {
			return New(p.db, volume, dest, time.Hour)
		},
		"NewStaged": func(t *testing.T, p *dbPair, volume, dest string) *Snapshotter {
			return NewStaged(p.db, volume, dest, t.TempDir(), time.Hour)
		},
		"NewWithReader": func(t *testing.T, p *dbPair, volume, dest string) *Snapshotter {
			reader, err := OpenReader(p.path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reader.Close() })
			return NewWithReader(p.db, reader, volume, dest, time.Hour)
		},
	}
	for name, newSnap := range kinds {
		t.Run(name, func(t *testing.T) {
			writes := recordWrites(t)
			p := testdbPair(t)
			volume := t.TempDir()
			dest := filepath.Join(volume, "ai-index", "copy.db")
			s := newSnap(t, p, volume, dest)
			now := time.Unix(1_800_000_000, 0)

			if wrote, err := s.MaybeSnapshot(now); err != nil || !wrote {
				t.Fatalf("first pass = %v, %v", wrote, err)
			}
			if got := writes(); len(got) != 1 || got[0] != dest {
				t.Fatalf("hook calls after one copy = %q, want [%s]", got, dest)
			}
			// Unchanged: nothing written, nothing told.
			if wrote, err := s.MaybeSnapshot(now.Add(2 * time.Hour)); err != nil || wrote {
				t.Fatalf("unchanged pass = %v, %v", wrote, err)
			}
			if got := writes(); len(got) != 1 {
				t.Fatalf("hook calls after an unchanged pass = %q", got)
			}
			if _, err := p.db.Exec(`INSERT INTO notes VALUES ('b')`); err != nil {
				t.Fatal(err)
			}
			if wrote, err := s.MaybeSnapshot(now.Add(3 * time.Hour)); err != nil || !wrote {
				t.Fatalf("pass after a change = %v, %v", wrote, err)
			}
			if got := writes(); len(got) != 2 || got[1] != dest {
				t.Fatalf("hook calls after two copies = %q", got)
			}
		})
	}
}

func TestWrittenHookIsNotToldOfAFailedCopy(t *testing.T) {
	writes := recordWrites(t)
	volume := t.TempDir()
	blocker := filepath.Join(volume, "databases")
	if err := os.WriteFile(blocker, []byte("not a folder"), 0644); err != nil {
		t.Fatal(err)
	}
	s := New(testDB(t), volume, filepath.Join(blocker, "rwc.db"), time.Hour)
	if _, err := s.MaybeSnapshot(time.Unix(1_800_000_000, 0)); err == nil {
		t.Fatal("a snapshot under a regular file succeeded")
	}
	if got := writes(); len(got) != 0 {
		t.Fatalf("hook told of a failed copy: %q", got)
	}
}

// dbPair is a test database and the file it lives in.
type dbPair struct {
	db   *sql.DB
	path string
}

func testdbPair(t *testing.T) *dbPair {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE notes (text TEXT); INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	return &dbPair{db: db, path: path}
}
