package database

import (
	"reflect"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Face grouping counts a burst as one moment: every member maps to the shot
// that stands for its run, and a representative maps to itself.
func TestBurstRepsMapsMembersToTheirRepresentative(t *testing.T) {
	db := openTestDB(t)
	got, err := db.BurstReps()
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("BurstReps with no bursts = %v, %v; want an empty map", got, err)
	}
	members := map[string]string{
		"IMG_0101": "IMG_0101", "IMG_0102": "IMG_0101", "IMG_0103": "IMG_0101",
		"IMG_0200": "IMG_0200", "IMG_0201": "IMG_0200",
	}
	if err := db.ReplaceBurstMembers(members); err != nil {
		t.Fatal(err)
	}
	got, err = db.BurstReps()
	if err != nil || !reflect.DeepEqual(got, members) {
		t.Fatalf("BurstReps = %v, %v; want %v", got, err, members)
	}
}

// "我" is looked for in the phone's selfie album, which iOS names exactly
// Selfies (自拍 in some languages); a user album that only contains the word,
// or spells it differently, is not that album.
func TestSmartAlbumPhotoIDsMatchesExactNamesOnly(t *testing.T) {
	db := openTestDB(t)
	taken := time.Date(2026, 5, 1, 9, 30, 0, 0, time.UTC)
	for _, id := range []string{"s1", "s2", "z1", "m1", "x1"} {
		addLibraryPhoto(t, db, id, "image/heic", "asset-"+id, taken)
	}
	save := func(device, photoID string, albums ...model.LocalAlbum) {
		t.Helper()
		if err := db.SaveLocalAlbumMemberships(device, photoID, "asset-"+photoID, albums); err != nil {
			t.Fatal(err)
		}
	}
	selfies := model.LocalAlbum{LocalID: "smart-selfies", Name: "Selfies"}
	mine := model.LocalAlbum{LocalID: "user-1", Name: "My Selfies"}
	save("iphone-15", "s1", selfies)
	save("iphone-15", "s2", selfies, mine)
	save("ipad", "z1", model.LocalAlbum{LocalID: "smart-zipai", Name: "自拍"})
	save("iphone-15", "m1", mine)
	save("iphone-15", "x1", model.LocalAlbum{LocalID: "user-2", Name: "selfies"})

	got, err := db.SmartAlbumPhotoIDs([]string{"Selfies", "自拍"})
	want := map[string]string{"s1": "iphone-15", "s2": "iphone-15", "z1": "ipad"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("SmartAlbumPhotoIDs = %v, %v; want %v", got, err, want)
	}
	if got, err := db.SmartAlbumPhotoIDs(nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("SmartAlbumPhotoIDs(nil) = %v, %v; want an empty map", got, err)
	}
}
