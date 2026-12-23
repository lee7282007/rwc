package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func addAsset(t *testing.T, db *DB, id, clientAssetID, mime string) {
	t.Helper()
	at := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	p := &model.Photo{
		ID: id, Filename: id, MimeType: mime, Size: 1, Checksum: id + "-sum",
		DeviceID: "d1", ClientAssetID: clientAssetID, TakenAt: &at,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", id, err)
	}
}

// A motion clip is half of a Live Photo, not standalone media: listing it
// separately puts a near-duplicate one-second video beside every Live Photo.
func TestListingsHideLiveMotionClips(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addAsset(t, db, "still", "ASSET-1", "image/heic")
	addAsset(t, db, "motion", "ASSET-1#live", "video/quicktime")
	addAsset(t, db, "plain", "ASSET-2", "image/jpeg")

	got, err := db.ListPhotos("", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("listed %d photos, want 2 (motion clip hidden)", len(got))
	}
	for _, p := range got {
		if p.ID == "motion" {
			t.Error("motion clip appeared as its own timeline entry")
		}
	}

	// The count must agree with the listing, or the header shows a total the
	// user can never scroll to.
	n, err := db.CountPhotos("", "")
	if err != nil {
		t.Fatalf("CountPhotos() error = %v", err)
	}
	if n != 2 {
		t.Errorf("CountPhotos = %d, want 2", n)
	}
}

func TestAttachLiveMotionLinksStillToItsClip(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addAsset(t, db, "still", "ASSET-1", "image/heic")
	addAsset(t, db, "motion", "ASSET-1#live", "video/quicktime")
	addAsset(t, db, "plain", "ASSET-2", "image/jpeg")

	photos, _ := db.ListPhotos("", nil, 50)
	if err := db.AttachLiveMotion(photos); err != nil {
		t.Fatalf("AttachLiveMotion() error = %v", err)
	}

	var still, plain *model.Photo
	for _, p := range photos {
		switch p.ID {
		case "still":
			still = p
		case "plain":
			plain = p
		}
	}
	if still == nil || plain == nil {
		t.Fatal("expected both stills in the listing")
	}
	if still.LivePhotoID != "motion" {
		t.Errorf("LivePhotoID = %q, want motion", still.LivePhotoID)
	}
	// A photo with no motion clip must not claim one.
	if plain.LivePhotoID != "" {
		t.Errorf("plain photo got LivePhotoID %q, want empty", plain.LivePhotoID)
	}
}

// The motion clip must still be fetchable by id — it is hidden from listings,
// not deleted, and the viewer needs to play it.
func TestMotionClipRemainsFetchable(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addAsset(t, db, "motion", "ASSET-1#live", "video/quicktime")
	got, err := db.GetPhoto("motion")
	if err != nil {
		t.Fatalf("GetPhoto() error = %v", err)
	}
	if got == nil {
		t.Fatal("motion clip is no longer retrievable by id")
	}
}

func TestAttachLiveMotionHandlesNoMatches(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addAsset(t, db, "plain", "ASSET-2", "image/jpeg")
	photos, _ := db.ListPhotos("", nil, 50)
	if err := db.AttachLiveMotion(photos); err != nil {
		t.Errorf("AttachLiveMotion() error = %v", err)
	}
	if err := db.AttachLiveMotion(nil); err != nil {
		t.Errorf("AttachLiveMotion(nil) error = %v", err)
	}
}
