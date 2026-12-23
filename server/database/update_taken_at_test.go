package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// TestUpdateTakenAtRoundTrips proves a written timestamp reads back as the same
// instant. The repair path for imported photos depends on this: writing a
// format the driver cannot parse back would silently corrupt every date.
func TestUpdateTakenAtRoundTrips(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	original := time.Date(2023, 11, 7, 23, 11, 42, 0, time.Local)
	p := &model.Photo{
		ID:       "photo-1",
		Filename: "2017-08-11 130041.png",
		MimeType: "image/png",
		Size:     1,
		Checksum: "sum-1",
		DeviceID: "local-import",
		TakenAt:  &original,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto() error = %v", err)
	}

	want := time.Date(2017, 8, 11, 13, 0, 41, 0, time.Local)
	if err := db.UpdateTakenAt(p.ID, want); err != nil {
		t.Fatalf("UpdateTakenAt() error = %v", err)
	}

	got, err := db.GetPhoto(p.ID)
	if err != nil {
		t.Fatalf("GetPhoto() error = %v", err)
	}
	if got.TakenAt == nil {
		t.Fatal("TakenAt is nil after update")
	}
	if !got.TakenAt.Equal(want) {
		t.Errorf("TakenAt = %v, want %v", got.TakenAt, want)
	}

	// And it must sort/filter correctly afterwards — the whole point is getting
	// the photo into the right place in the timeline.
	cutoff := time.Date(2018, 1, 1, 0, 0, 0, 0, time.Local)
	older, err := db.ListPhotosForDevice("", "local-import", &PageCursor{Before: cutoff}, 10)
	if err != nil {
		t.Fatalf("ListPhotosForDevice() error = %v", err)
	}
	if len(older) != 1 {
		t.Fatalf("photos before 2018 = %d, want 1 (the repaired date must be queryable)", len(older))
	}
}
