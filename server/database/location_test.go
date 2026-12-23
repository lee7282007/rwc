package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func TestUpdateLocationRoundTrips(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	p := &model.Photo{
		ID: "p1", Filename: "a.jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: "c1", DeviceID: "d1", TakenAt: &at,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto() error = %v", err)
	}

	// Starts null.
	got, _ := db.GetPhoto("p1")
	if got.Latitude != nil || got.Longitude != nil {
		t.Fatalf("expected null GPS on insert, got %v,%v", got.Latitude, got.Longitude)
	}

	lat, lon := 39.9103, 116.4074
	if err := db.UpdateLocation("p1", &lat, &lon); err != nil {
		t.Fatalf("UpdateLocation() error = %v", err)
	}
	got, _ = db.GetPhoto("p1")
	if got.Latitude == nil || got.Longitude == nil {
		t.Fatal("GPS not stored")
	}
	if *got.Latitude != lat || *got.Longitude != lon {
		t.Errorf("got %v,%v want %v,%v", *got.Latitude, *got.Longitude, lat, lon)
	}

	n, err := db.CountPhotosWithLocation()
	if err != nil {
		t.Fatalf("CountPhotosWithLocation() error = %v", err)
	}
	if n != 1 {
		t.Errorf("count = %d, want 1", n)
	}
}

// GPS must survive CreatePhoto directly, not only the update path.
func TestCreatePhotoPersistsLocation(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	lat, lon := -33.85, -151.2
	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	p := &model.Photo{
		ID: "p1", Filename: "a.jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: "c1", DeviceID: "d1", TakenAt: &at,
		Latitude: &lat, Longitude: &lon,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto() error = %v", err)
	}

	list, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(list) != 1 || list[0].Latitude == nil {
		t.Fatalf("GPS not persisted through CreatePhoto")
	}
	if *list[0].Latitude != lat || *list[0].Longitude != lon {
		t.Errorf("got %v,%v want %v,%v", *list[0].Latitude, *list[0].Longitude, lat, lon)
	}
}
