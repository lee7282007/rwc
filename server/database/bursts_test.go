package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func burstDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func addStill(t *testing.T, db *DB, id, device string, at time.Time, thumb bool) {
	t.Helper()
	p := &model.Photo{ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: id, DeviceID: device, TakenAt: &at, HasThumb: thumb}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s): %v", id, err)
	}
	if thumb {
		if err := db.SetThumbReady(id); err != nil {
			t.Fatalf("SetThumbReady(%s): %v", id, err)
		}
	}
}

func TestWorkListIsStillsWithThumbsAndNoSignature(t *testing.T) {
	db := burstDB(t)
	now := time.Now()
	addStill(t, db, "signed", "d", now, true)
	addStill(t, db, "todo", "d", now, true)
	addStill(t, db, "nothumb", "d", now, false)
	if err := db.CreatePhoto(&model.Photo{ID: "clip", Filename: "c.mov", MimeType: "video/quicktime",
		Size: 1, Checksum: "clip", HasThumb: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSignatures([]PhotoSignature{{PhotoID: "signed", Hash: 1, Sharpness: 1}}); err != nil {
		t.Fatal(err)
	}

	got, err := db.ListImagesWithoutSignature()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "todo" {
		t.Errorf("work list = %v, want just todo", ids(got))
	}
}

func ids(ps []*model.Photo) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

// A hash uses all 64 bits; SQLite integers are signed. It must come back
// unchanged whichever way the top bit falls.
func TestSignatureHashRoundTripsHighBit(t *testing.T) {
	db := burstDB(t)
	addStill(t, db, "p", "d", time.Now(), true)
	const hash = uint64(0xF0F0F0F0F0F0F0F0)
	if err := db.SaveSignatures([]PhotoSignature{{PhotoID: "p", Hash: hash, Sharpness: 2.5}}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ListSignatures()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Hash != hash || rows[0].Sharpness != 2.5 || rows[0].DeviceID != "d" {
		t.Errorf("rows = %+v", rows)
	}
}

func TestAttachBurstsMarksMembersAndCountsWholeGroup(t *testing.T) {
	db := burstDB(t)
	now := time.Now()
	for _, id := range []string{"a", "b", "c", "solo"} {
		addStill(t, db, id, "d", now, true)
	}
	if err := db.ReplaceBurstMembers(map[string]string{"a": "b", "b": "b", "c": "b"}); err != nil {
		t.Fatal(err)
	}

	// A page holding only the representative and a stranger.
	page := []*model.Photo{{ID: "b"}, {ID: "solo"}}
	if err := db.AttachBursts(page); err != nil {
		t.Fatal(err)
	}
	if page[0].BurstRepID != "b" || page[0].BurstCount != 3 {
		t.Errorf("representative = %+v, want rep b count 3 (whole group, not the page)", page[0])
	}
	if page[1].BurstRepID != "" || page[1].BurstCount != 0 {
		t.Errorf("solo photo was marked: %+v", page[1])
	}

	member := []*model.Photo{{ID: "a"}}
	if err := db.AttachBursts(member); err != nil {
		t.Fatal(err)
	}
	if member[0].BurstRepID != "b" || member[0].BurstCount != 0 {
		t.Errorf("member = %+v, want rep b and no count", member[0])
	}
}

func TestReplaceBurstMembersDropsTheOldGrouping(t *testing.T) {
	db := burstDB(t)
	if err := db.ReplaceBurstMembers(map[string]string{"a": "a", "b": "a"}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceBurstMembers(map[string]string{"x": "x", "y": "x"}); err != nil {
		t.Fatal(err)
	}
	page := []*model.Photo{{ID: "a"}, {ID: "x"}}
	if err := db.AttachBursts(page); err != nil {
		t.Fatal(err)
	}
	if page[0].BurstRepID != "" || page[1].BurstRepID != "x" {
		t.Errorf("page = %+v, %+v", page[0], page[1])
	}
}

// Deleting the representative must not leave members pointing at nothing:
// the app hides members behind their representative, so they would vanish.
func TestDeletingARepresentativeDissolvesItsGroup(t *testing.T) {
	db := burstDB(t)
	now := time.Now()
	for _, id := range []string{"a", "b"} {
		addStill(t, db, id, "d", now, true)
	}
	if err := db.ReplaceBurstMembers(map[string]string{"a": "b", "b": "b"}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeletePhoto("b"); err != nil {
		t.Fatal(err)
	}
	page := []*model.Photo{{ID: "a"}}
	if err := db.AttachBursts(page); err != nil {
		t.Fatal(err)
	}
	if page[0].BurstRepID != "" {
		t.Errorf("a still points at deleted representative %q", page[0].BurstRepID)
	}
}
