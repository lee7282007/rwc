package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func addPhoto(t *testing.T, db *DB, id, owner string) {
	t.Helper()
	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	p := &model.Photo{
		ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: id + "-sum", DeviceID: "d1", TakenAt: &at, OwnerUserID: owner,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", id, err)
	}
}

// Stage 0's whole point: the column exists and round-trips, and nothing filters
// on it yet — a photo with an owner is still visible to the existing queries.
func TestOwnerRoundTripsWithoutChangingVisibility(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addPhoto(t, db, "owned", "user-a")
	addPhoto(t, db, "unowned", "")

	list, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListPhotos returned %d, want 2 — stage 0 must not filter", len(list))
	}

	got, err := db.GetPhoto("owned")
	if err != nil {
		t.Fatalf("GetPhoto() error = %v", err)
	}
	if got.OwnerUserID != "user-a" {
		t.Errorf("OwnerUserID = %q, want %q", got.OwnerUserID, "user-a")
	}
}

func TestAssignMissingOwnersClaimsOnlyUnowned(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addPhoto(t, db, "legacy-1", "")
	addPhoto(t, db, "legacy-2", "")
	addPhoto(t, db, "already", "someone-else")

	before, err := db.CountPhotosWithoutOwner()
	if err != nil {
		t.Fatalf("CountPhotosWithoutOwner() error = %v", err)
	}
	if before != 2 {
		t.Fatalf("unowned before = %d, want 2", before)
	}

	n, err := db.AssignMissingOwners("node-owner")
	if err != nil {
		t.Fatalf("AssignMissingOwners() error = %v", err)
	}
	if n != 2 {
		t.Errorf("claimed = %d, want 2", n)
	}

	after, _ := db.CountPhotosWithoutOwner()
	if after != 0 {
		t.Errorf("unowned after = %d, want 0", after)
	}

	// An existing owner must never be reassigned.
	other, _ := db.GetPhoto("already")
	if other.OwnerUserID != "someone-else" {
		t.Errorf("existing owner overwritten: got %q", other.OwnerUserID)
	}
}

func TestAssignMissingOwnersIsIdempotent(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addPhoto(t, db, "legacy", "")
	if _, err := db.AssignMissingOwners("node-owner"); err != nil {
		t.Fatalf("first AssignMissingOwners() error = %v", err)
	}

	// Runs on every startup, so a second pass must claim nothing.
	n, err := db.AssignMissingOwners("node-owner")
	if err != nil {
		t.Fatalf("second AssignMissingOwners() error = %v", err)
	}
	if n != 0 {
		t.Errorf("second run claimed %d, want 0", n)
	}
}

// An unbound node (no account) must not stamp a bogus owner on everything.
func TestAssignMissingOwnersIgnoresEmptyUser(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addPhoto(t, db, "legacy", "")
	n, err := db.AssignMissingOwners("")
	if err != nil {
		t.Fatalf("AssignMissingOwners() error = %v", err)
	}
	if n != 0 {
		t.Errorf("claimed = %d, want 0 for an unbound node", n)
	}
	unowned, _ := db.CountPhotosWithoutOwner()
	if unowned != 1 {
		t.Errorf("unowned = %d, want 1 (left alone)", unowned)
	}
}

// Migration must be safe to re-run: Open() is called on every node start.
func TestMigrationV8IsRerunnable(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("first Open() error = %v", err)
	}
	addPhoto(t, db, "p1", "user-a")
	db.Close()

	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("second Open() error = %v", err)
	}
	defer db2.Close()

	got, err := db2.GetPhoto("p1")
	if err != nil || got == nil {
		t.Fatalf("GetPhoto after reopen: %v", err)
	}
	if got.OwnerUserID != "user-a" {
		t.Errorf("OwnerUserID = %q, want user-a", got.OwnerUserID)
	}
}
