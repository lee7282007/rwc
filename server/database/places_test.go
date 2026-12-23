package database

import (
	"math"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func addLocated(t *testing.T, db *DB, id string, lat, lon float64, takenAt time.Time) {
	t.Helper()
	at := takenAt
	p := &model.Photo{
		ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: id + "-sum", DeviceID: "d1", TakenAt: &at,
		Latitude: &lat, Longitude: &lon,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", id, err)
	}
}

func addUnlocated(t *testing.T, db *DB, id string) {
	t.Helper()
	at := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	p := &model.Photo{
		ID: id, Filename: id + ".mov", MimeType: "video/quicktime", Size: 1,
		Checksum: id + "-sum", DeviceID: "d1", TakenAt: &at,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", id, err)
	}
}

func TestListPlacesGroupsNearbyPhotos(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	base := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	// Three within metres of each other in Beijing.
	addLocated(t, db, "bj-1", 39.9103, 116.4074, base)
	addLocated(t, db, "bj-2", 39.9104, 116.4075, base.Add(time.Hour))
	addLocated(t, db, "bj-3", 39.9105, 116.4076, base.Add(2*time.Hour))
	// One far away in Xiamen.
	addLocated(t, db, "xm-1", 24.4554, 118.0904, base)
	// Videos with no fix must not appear at all.
	addUnlocated(t, db, "clip")

	places, err := db.ListPlaces("", 0.05)
	if err != nil {
		t.Fatalf("ListPlaces() error = %v", err)
	}
	if len(places) != 2 {
		t.Fatalf("got %d places, want 2 (Beijing + Xiamen); %+v", len(places), places)
	}

	// Ordered by size, so Beijing comes first.
	bj := places[0]
	if bj.Count != 3 {
		t.Errorf("Beijing count = %d, want 3", bj.Count)
	}
	if math.Abs(bj.Latitude-39.9104) > 0.001 {
		t.Errorf("Beijing centre lat = %v, want ≈39.9104", bj.Latitude)
	}
	// Cover is the newest photo in the cluster.
	if bj.CoverPhotoID != "bj-3" {
		t.Errorf("cover = %q, want bj-3 (newest)", bj.CoverPhotoID)
	}
	// Bounds must span the cluster so the client can zoom to fit.
	if bj.MinLatitude > 39.9103 || bj.MaxLatitude < 39.9105 {
		t.Errorf("bounds %v..%v don't span the cluster", bj.MinLatitude, bj.MaxLatitude)
	}

	if places[1].Count != 1 {
		t.Errorf("Xiamen count = %d, want 1", places[1].Count)
	}
}

// A coarser grid must merge clusters a fine grid keeps apart — that's what makes
// the pin count sane when zoomed out.
func TestListPlacesRespectsCellSize(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	base := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	addLocated(t, db, "a", 39.80, 116.40, base)
	addLocated(t, db, "b", 39.95, 116.50, base)

	fine, err := db.ListPlaces("", 0.01)
	if err != nil {
		t.Fatalf("ListPlaces(fine) error = %v", err)
	}
	coarse, err := db.ListPlaces("", 10)
	if err != nil {
		t.Fatalf("ListPlaces(coarse) error = %v", err)
	}
	if len(fine) != 2 {
		t.Errorf("fine grid gave %d places, want 2", len(fine))
	}
	if len(coarse) != 1 {
		t.Errorf("coarse grid gave %d places, want 1 merged", len(coarse))
	}
}

func TestListPlacesEmptyLibrary(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addUnlocated(t, db, "clip")
	places, err := db.ListPlaces("", 0.05)
	if err != nil {
		t.Fatalf("ListPlaces() error = %v", err)
	}
	if len(places) != 0 {
		t.Errorf("got %d places, want 0", len(places))
	}
}

func TestListPhotosInBounds(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	base := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	addLocated(t, db, "inside-old", 39.91, 116.40, base)
	addLocated(t, db, "inside-new", 39.92, 116.41, base.Add(time.Hour))
	addLocated(t, db, "outside", 24.45, 118.09, base)
	addUnlocated(t, db, "clip")

	got, err := db.ListPhotosInBounds("", 39.9, 39.95, 116.35, 116.45, 100)
	if err != nil {
		t.Fatalf("ListPhotosInBounds() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d photos, want 2; %+v", len(got), got)
	}
	// Newest first.
	if got[0].ID != "inside-new" {
		t.Errorf("first = %q, want inside-new (newest first)", got[0].ID)
	}
	for _, p := range got {
		if p.ID == "outside" || p.ID == "clip" {
			t.Errorf("%s must not be in bounds", p.ID)
		}
	}
}
