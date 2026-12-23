package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func TestSaveLocalAlbumMembershipsPersistsPhotoAlbums(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	photo := &model.Photo{
		ID:            "photo-1",
		Filename:      "IMG_0001.JPG",
		MimeType:      "image/jpeg",
		Size:          123,
		TakenAt:       ptrTime(time.Date(2026, 7, 5, 8, 0, 0, 0, time.UTC)),
		Checksum:      "checksum-1",
		DeviceID:      "device-1",
		ClientAssetID: "asset-1",
	}
	if err := db.CreatePhoto(photo); err != nil {
		t.Fatalf("CreatePhoto() error = %v", err)
	}

	albums := []model.LocalAlbum{
		{DeviceID: "device-1", LocalID: "album-vue", Name: "VUE"},
		{DeviceID: "device-1", LocalID: "album-family", Name: "家庭"},
	}
	if err := db.SaveLocalAlbumMemberships("device-1", photo.ID, photo.ClientAssetID, albums); err != nil {
		t.Fatalf("SaveLocalAlbumMemberships() error = %v", err)
	}

	got, err := db.ListLocalAlbumsForPhoto(photo.ID)
	if err != nil {
		t.Fatalf("ListLocalAlbumsForPhoto() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].Name != "VUE" || got[1].Name != "家庭" {
		t.Fatalf("album names = %q, %q", got[0].Name, got[1].Name)
	}
}

func TestListBackedUpAssetIDsReturnsUniqueClientAssetIDs(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	photos := []*model.Photo{
		{
			ID:            "photo-1",
			Filename:      "IMG_0001.JPG",
			MimeType:      "image/jpeg",
			Size:          123,
			Checksum:      "checksum-1",
			DeviceID:      "old-device",
			ClientAssetID: "asset-a",
		},
		{
			ID:            "photo-2",
			Filename:      "IMG_0002.JPG",
			MimeType:      "image/jpeg",
			Size:          456,
			Checksum:      "checksum-2",
			DeviceID:      "new-device",
			ClientAssetID: "asset-b",
		},
		{
			ID:            "photo-3",
			Filename:      "IMG_0003.JPG",
			MimeType:      "image/jpeg",
			Size:          789,
			Checksum:      "checksum-3",
			DeviceID:      "new-device",
			ClientAssetID: "asset-a",
		},
		{
			ID:            "photo-4",
			Filename:      "IMG_0004.JPG",
			MimeType:      "image/jpeg",
			Size:          111,
			Checksum:      "checksum-4",
			DeviceID:      "new-device",
			ClientAssetID: "",
		},
	}
	for _, photo := range photos {
		if err := db.CreatePhoto(photo); err != nil {
			t.Fatalf("CreatePhoto(%s) error = %v", photo.ID, err)
		}
	}

	got, err := db.ListBackedUpAssetIDs("")
	if err != nil {
		t.Fatalf("ListBackedUpAssetIDs() error = %v", err)
	}
	want := []string{"asset-a", "asset-b"}
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d; got %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q; all=%v", i, got[i], want[i], got)
		}
	}
}

func ptrTime(t time.Time) *time.Time {
	return &t
}
