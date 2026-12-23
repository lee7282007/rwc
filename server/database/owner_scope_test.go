package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func addOwnedPhoto(t *testing.T, db *DB, id, owner, device string, lat, lon float64) {
	t.Helper()
	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	p := &model.Photo{
		ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: id + "-sum", DeviceID: device, TakenAt: &at,
		OwnerUserID: owner, ClientAssetID: id + "-asset",
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", id, err)
	}
	if lat != 0 || lon != 0 {
		if err := db.UpdateLocation(id, &lat, &lon); err != nil {
			t.Fatalf("UpdateLocation(%s) error = %v", id, err)
		}
	}
}

func twoAccountLibrary(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	addOwnedPhoto(t, db, "mine-1", "user-a", "phone-a", 39.90, 116.40)
	addOwnedPhoto(t, db, "mine-2", "user-a", "phone-a", 0, 0)
	addOwnedPhoto(t, db, "theirs-1", "user-b", "phone-b", 39.91, 116.41)
	addOwnedPhoto(t, db, "theirs-2", "user-b", "phone-b", 0, 0)
	return db
}

func idsOf(photos []*model.Photo) map[string]bool {
	out := map[string]bool{}
	for _, p := range photos {
		out[p.ID] = true
	}
	return out
}

// The owner of the node sees the whole library. That is the product decision
// for family use: they can read the files off the disk anyway.
func TestEmptyScopeSeesEveryAccount(t *testing.T) {
	db := twoAccountLibrary(t)

	got, err := db.ListPhotos("", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("unscoped list returned %d, want 4", len(got))
	}
}

func TestScopedListsHideOtherAccounts(t *testing.T) {
	db := twoAccountLibrary(t)

	got, err := db.ListPhotos("user-a", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	ids := idsOf(got)
	if len(ids) != 2 || !ids["mine-1"] || !ids["mine-2"] {
		t.Errorf("scoped list = %v, want only user-a's photos", ids)
	}
}

// A cursor page must stay scoped, or the second screen of an infinite scroll
// would leak what the first one hid.
func TestScopedListStaysScopedAcrossPages(t *testing.T) {
	db := twoAccountLibrary(t)
	cutoff := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

	// A time-only cursor (old clients) and a (time, id) one.
	for _, cur := range []PageCursor{{Before: cutoff}, {Before: cutoff, BeforeID: "zzz"}} {
		got, err := db.ListPhotos("user-a", &cur, 50)
		if err != nil {
			t.Fatalf("ListPhotos(%+v) error = %v", cur, err)
		}
		if len(got) == 0 {
			t.Fatalf("ListPhotos(%+v) returned nothing", cur)
		}
		for _, p := range got {
			if p.OwnerUserID != "user-a" {
				t.Errorf("page after %+v leaked %s owned by %q", cur, p.ID, p.OwnerUserID)
			}
		}
	}
}

func TestScopedDeviceListsHideOtherAccounts(t *testing.T) {
	db := twoAccountLibrary(t)

	// Asking for someone else's device by name must not be a way around it.
	got, err := db.ListPhotosForDevice("user-a", "phone-b", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotosForDevice() error = %v", err)
	}
	if len(got) != 0 {
		t.Errorf("naming another account's device returned %d photos, want 0", len(got))
	}

	mine, err := db.ListPhotosByDevice("user-a", "phone-a", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotosByDevice() error = %v", err)
	}
	if len(mine) != 2 {
		t.Errorf("own device returned %d, want 2", len(mine))
	}
}

// The header count has to agree with the grid, or it reads as missing photos.
func TestScopedCountMatchesTheScopedList(t *testing.T) {
	db := twoAccountLibrary(t)

	n, err := db.CountPhotos("user-a", "")
	if err != nil {
		t.Fatalf("CountPhotos() error = %v", err)
	}
	if n != 2 {
		t.Errorf("scoped count = %d, want 2", n)
	}

	all, _ := db.CountPhotos("", "")
	if all != 4 {
		t.Errorf("unscoped count = %d, want 4", all)
	}
}

// The map is a second way into the same photos and has to obey the same rule.
func TestScopedMapQueriesHideOtherAccounts(t *testing.T) {
	db := twoAccountLibrary(t)

	places, err := db.ListPlaces("user-a", 0.05)
	if err != nil {
		t.Fatalf("ListPlaces() error = %v", err)
	}
	total := 0
	for _, p := range places {
		total += p.Count
	}
	if total != 1 {
		t.Errorf("scoped places covered %d photos, want 1", total)
	}

	inBounds, err := db.ListPhotosInBounds("user-a", 39.0, 40.0, 116.0, 117.0, 100)
	if err != nil {
		t.Fatalf("ListPhotosInBounds() error = %v", err)
	}
	if len(inBounds) != 1 || inBounds[0].ID != "mine-1" {
		t.Errorf("scoped bounds = %v, want only mine-1", idsOf(inBounds))
	}
}

// This list drives "which photos are safe to delete from the phone". Leaking
// another account's asset ids here could mark a photo as backed up when this
// account never backed it up.
func TestScopedBackedUpAssetsHideOtherAccounts(t *testing.T) {
	db := twoAccountLibrary(t)

	ids, err := db.ListBackedUpAssetIDs("user-a")
	if err != nil {
		t.Fatalf("ListBackedUpAssetIDs() error = %v", err)
	}
	for _, id := range ids {
		if id == "theirs-1-asset" || id == "theirs-2-asset" {
			t.Errorf("leaked another account's asset id %q", id)
		}
	}
	if len(ids) != 2 {
		t.Errorf("got %d asset ids, want 2", len(ids))
	}
}

// Legacy rows predate the owner column. They belong to the node's owner, who
// is unscoped anyway — but a scoped member must not inherit them.
func TestScopedListExcludesUnownedLegacyRows(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	addOwnedPhoto(t, db, "legacy", "", "old-device", 0, 0)
	addOwnedPhoto(t, db, "mine", "user-a", "phone-a", 0, 0)

	got, err := db.ListPhotos("user-a", nil, 50)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "mine" {
		t.Errorf("scoped list = %v, want only mine", idsOf(got))
	}
}
