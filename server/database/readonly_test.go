package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A developer tool reads the node's database through OpenReadOnly: reads
// work, a write is refused, and the file is left exactly as it was.
func TestOpenReadOnlyReadsButNeverWrites(t *testing.T) {
	dir := t.TempDir()
	rw, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	addLibraryPhoto(t, rw, "b9e1c3a4-0412-4d6f-8a2b-7c5e9f1d3a60", "image/heic", "4F2B9C1E-0412", time.Date(2026, 8, 3, 9, 15, 0, 0, time.UTC))
	addLibraryPhoto(t, rw, "b9e1c3a4-0413-4d6f-8a2b-7c5e9f1d3a61", "image/heic", "4F2B9C1E-0413", time.Date(2026, 8, 3, 9, 15, 1, 0, time.UTC))
	if err := rw.ReplaceBurstMembers(map[string]string{
		"b9e1c3a4-0412-4d6f-8a2b-7c5e9f1d3a60": "b9e1c3a4-0412-4d6f-8a2b-7c5e9f1d3a60",
		"b9e1c3a4-0413-4d6f-8a2b-7c5e9f1d3a61": "b9e1c3a4-0412-4d6f-8a2b-7c5e9f1d3a60",
	}); err != nil {
		t.Fatal(err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rwc.db")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	db, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	photos, err := db.LibraryPhotos()
	if err != nil || len(photos) != 2 || photos[0].ID != "b9e1c3a4-0413-4d6f-8a2b-7c5e9f1d3a61" {
		t.Fatalf("LibraryPhotos = %d photos, %v; want both, newest first", len(photos), err)
	}
	reps, err := db.BurstReps()
	if err != nil || reps["b9e1c3a4-0413-4d6f-8a2b-7c5e9f1d3a61"] != "b9e1c3a4-0412-4d6f-8a2b-7c5e9f1d3a60" {
		t.Fatalf("BurstReps = %v, %v", reps, err)
	}
	if _, err := db.SQL().Exec(`CREATE TABLE x (a)`); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("a write through OpenReadOnly = %v; want a readonly error", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("rwc.db changed: size %d → %d, mtime %v → %v", before.Size(), after.Size(), before.ModTime(), after.ModTime())
	}
}

func TestOpenReadOnlyRefusesAMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rwc.db")
	if db, err := OpenReadOnly(path); err == nil {
		db.Close()
		t.Fatal("OpenReadOnly opened a database that does not exist")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("OpenReadOnly created %s (stat err %v)", path, err)
	}
}
