package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// The staging janitor asks whether bytes are in the library on any device:
// a phone whose device id changed finished the same file under its new id.
func TestHasPhotoChecksumMatchesAnyDevice(t *testing.T) {
	db := burstDB(t)
	addStill(t, db, "sum-a", "old-phone", time.Now(), false)
	if ok, err := db.HasPhotoChecksum("", "sum-a"); err != nil || !ok {
		t.Fatalf("HasPhotoChecksum(stored) = %v, %v", ok, err)
	}
	if ok, err := db.HasPhotoChecksum("", "sum-b"); err != nil || ok {
		t.Fatalf("HasPhotoChecksum(absent) = %v, %v", ok, err)
	}
}

func TestHasRecordingChecksumMatchesAnyDevice(t *testing.T) {
	db := burstDB(t)
	if err := db.CreateRecording(rec("r1", "old-phone", "u1", "sum-r", time.Now())); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.HasRecordingChecksum("sum-r"); err != nil || !ok {
		t.Fatalf("HasRecordingChecksum(stored) = %v, %v", ok, err)
	}
	if ok, err := db.HasRecordingChecksum("sum-x"); err != nil || ok {
		t.Fatalf("HasRecordingChecksum(absent) = %v, %v", ok, err)
	}
	// A photo with that checksum is not a recording.
	if err := db.CreatePhoto(&model.Photo{ID: "p", Filename: "p.jpg", MimeType: "image/jpeg",
		Size: 1, Checksum: "sum-p", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.HasRecordingChecksum("sum-p"); err != nil || ok {
		t.Fatalf("HasRecordingChecksum(photo only) = %v, %v", ok, err)
	}
}

// Unlike CheckDuplicates, a failed query is reported, so the janitor keeps
// the session instead of reading "absent".
func TestChecksumLookupsReturnErrors(t *testing.T) {
	db := burstDB(t)
	db.Close()
	if _, err := db.HasPhotoChecksum("", "x"); err == nil {
		t.Fatal("HasPhotoChecksum on a closed DB returned no error")
	}
	if _, err := db.HasRecordingChecksum("x"); err == nil {
		t.Fatal("HasRecordingChecksum on a closed DB returned no error")
	}
}
