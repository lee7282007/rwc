package database

import (
	"strings"
	"testing"
)

// ListPhotosAfterID pages by id, so a maintenance pass visits every row once
// even while taken_at is stored in different zones (and so sorts out of
// order as text). Live Photo motion clips stay out, as in ListPhotos.
func TestListPhotosAfterIDVisitsEveryRowOnce(t *testing.T) {
	db := openUTCTestDB(t)
	for _, r := range []struct{ id, takenAt, asset string }{
		{"c", "2026-07-30 12:00:00 +0000 UTC", ""},
		{"a", "2026-07-30 11:59:59 -0400 EDT", ""},
		{"e", "2019-06-03 19:39:40 -0400 EDT", ""},
		{"b", "2026-07-30 11:59:58 -0400 EDT", "x"},
		{"d", "2026-07-30 10:00:00 +0000 UTC", "x#live"},
	} {
		if _, err := db.conn.Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, checksum, device_id, client_asset_id)
			VALUES (?, ?, 'video/mp4', 1, ?, ?, 'd1', ?)`, r.id, r.id+".mp4", r.takenAt, "sum-"+r.id, r.asset); err != nil {
			t.Fatal(err)
		}
	}
	var pages []string
	for after := ""; ; {
		batch, err := db.ListPhotosAfterID(after, 2)
		if err != nil {
			t.Fatalf("ListPhotosAfterID(%q) error = %v", after, err)
		}
		var ids []string
		for _, p := range batch {
			ids = append(ids, p.ID)
		}
		pages = append(pages, strings.Join(ids, ","))
		if len(batch) < 2 {
			break
		}
		after = batch[len(batch)-1].ID
	}
	if got := strings.Join(pages, " | "); got != "a,b | c,e | " {
		t.Errorf("pages = %q, want \"a,b | c,e | \" (by id, the motion clip d left out)", got)
	}
}
