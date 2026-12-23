package database

import (
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func openUTCTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func putPhoto(t *testing.T, db *DB, id string, takenAt time.Time) {
	t.Helper()
	if err := db.CreatePhoto(&model.Photo{
		ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: "sum-" + id, DeviceID: "phone-1", TakenAt: &takenAt,
	}); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", id, err)
	}
}

func storedText(t *testing.T, db *DB, id string) string {
	t.Helper()
	var s string
	if err := db.conn.QueryRow(`SELECT CAST(taken_at AS TEXT) FROM photos WHERE id = ?`, id).Scan(&s); err != nil {
		t.Fatalf("read taken_at text: %v", err)
	}
	return s
}

// A capture time read from an EXIF offset tag carries an unnamed fixed zone.
// The driver writes such a time as "... +0800 +0800", which it cannot parse
// back, and then every list query fails. Stored as UTC it round-trips.
func TestCreatePhotoStoresAFixedZoneTimeAsUTC(t *testing.T) {
	db := openUTCTestDB(t)
	shot := time.Date(2026, 7, 30, 14, 26, 42, 0, time.FixedZone("", 8*3600))
	putPhoto(t, db, "fixed", shot)

	if got := storedText(t, db, "fixed"); got != "2026-07-30 06:26:42 +0000 UTC" {
		t.Errorf("stored taken_at = %q, want UTC text", got)
	}
	got, err := db.GetPhoto("fixed")
	if err != nil {
		t.Fatalf("GetPhoto() error = %v", err)
	}
	if got.TakenAt == nil || !got.TakenAt.Equal(shot) {
		t.Errorf("GetPhoto TakenAt = %v, want %v", got.TakenAt, shot)
	}
	list, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if len(list) != 1 || !list[0].TakenAt.Equal(shot) {
		t.Fatalf("ListPhotos = %v, want the one photo at %v", list, shot)
	}
}

func TestUpdateTakenAtStoresUTC(t *testing.T) {
	db := openUTCTestDB(t)
	putPhoto(t, db, "p", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTakenAt("p", time.Date(2026, 7, 30, 2, 26, 42, 0, ny)); err != nil {
		t.Fatalf("UpdateTakenAt() error = %v", err)
	}
	if got := storedText(t, db, "p"); got != "2026-07-30 06:26:42 +0000 UTC" {
		t.Errorf("stored taken_at = %q, want UTC text", got)
	}
}

// taken_at is compared as text, so rows written in different zones list out
// of order. Written in UTC they list by instant, and a cursor in any zone
// pages them correctly.
func TestListPhotosOrdersMixedZonesByInstant(t *testing.T) {
	db := openUTCTestDB(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 7, 30, 0, 0, 0, 0, time.UTC)
	putPhoto(t, db, "utc-02", base.Add(2*time.Hour))
	putPhoto(t, db, "sha-01", base.Add(1*time.Hour).In(shanghai))
	putPhoto(t, db, "ny-00", base.In(ny))

	ids := func(ps []*model.Photo) string {
		var s []string
		for _, p := range ps {
			s = append(s, p.ID)
		}
		return strings.Join(s, ",")
	}
	list, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	if got := ids(list); got != "utc-02,sha-01,ny-00" {
		t.Errorf("ListPhotos order = %s, want utc-02,sha-01,ny-00", got)
	}

	// 01:30Z, given in Shanghai time as a client might send it.
	cursor := &PageCursor{Before: base.Add(90 * time.Minute).In(time.FixedZone("", 8*3600))}
	for name, list := range map[string]func() ([]*model.Photo, error){
		"ListPhotos":          func() ([]*model.Photo, error) { return db.ListPhotos("", cursor, 10) },
		"ListPhotosByDevice":  func() ([]*model.Photo, error) { return db.ListPhotosByDevice("", "phone-1", cursor, 10) },
		"ListPhotosForDevice": func() ([]*model.Photo, error) { return db.ListPhotosForDevice("", "phone-1", cursor, 10) },
	} {
		got, err := list()
		if err != nil {
			t.Fatalf("%s() error = %v", name, err)
		}
		if s := ids(got); s != "sha-01,ny-00" {
			t.Errorf("%s(before 01:30Z) = %s, want sha-01,ny-00", name, s)
		}
	}
}

// An album page cursor arrives in whatever zone the client wrote it in;
// added_at is UTC text.
func TestListAlbumPhotosCursorIsZoneIndependent(t *testing.T) {
	db := openUTCTestDB(t)
	putPhoto(t, db, "a", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	putPhoto(t, db, "b", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if _, err := db.conn.Exec(`INSERT INTO shared_albums (id, name, created_by) VALUES ('al', 'trip', 'dev')`); err != nil {
		t.Fatalf("insert album: %v", err)
	}
	for id, at := range map[string]string{"a": "2026-10-03 04:00:00", "b": "2026-10-03 06:00:00"} {
		if _, err := db.conn.Exec(`INSERT INTO shared_album_photos (album_id, photo_id, added_by, added_at) VALUES ('al', ?, 'dev', ?)`, id, at); err != nil {
			t.Fatalf("insert album photo: %v", err)
		}
	}
	// 05:00Z written as Shanghai time: only "a" was added before it.
	before := time.Date(2026, 10, 3, 13, 0, 0, 0, time.FixedZone("", 8*3600))
	got, err := db.ListAlbumPhotos("al", &PageCursor{Before: before}, 10)
	if err != nil {
		t.Fatalf("ListAlbumPhotos() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != "a" {
		var s []string
		for _, e := range got {
			s = append(s, e.ID)
		}
		t.Errorf("ListAlbumPhotos(before 05:00Z) = %v, want [a]", s)
	}
}

// AddPhotosToAlbum inserts a whole batch in one transaction with the default
// added_at = datetime('now'), so the batch usually shares one second. The album page
// cursor is the last entry's added_at, so when a page ends inside such a
// batch the next page must still include that second, or the rest of the
// batch is never shown.
func TestListAlbumPhotosPagingKeepsASameSecondBatch(t *testing.T) {
	db := openUTCTestDB(t)
	if _, err := db.conn.Exec(`INSERT INTO shared_albums (id, name, created_by) VALUES ('al', 'trip', 'dev')`); err != nil {
		t.Fatalf("insert album: %v", err)
	}
	added := map[string]string{
		"n2": "2026-10-03 04:00:02",
		"n1": "2026-10-03 04:00:01",
		"b1": "2026-10-03 04:00:00", // one batch, one second
		"b2": "2026-10-03 04:00:00",
		"b3": "2026-10-03 04:00:00",
		"o1": "2026-10-03 03:59:59",
		"o2": "2026-10-03 03:59:58",
	}
	for id, at := range added {
		putPhoto(t, db, id, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if _, err := db.conn.Exec(`INSERT INTO shared_album_photos (album_id, photo_id, added_by, added_at) VALUES ('al', ?, 'dev', ?)`, id, at); err != nil {
			t.Fatalf("insert album photo: %v", err)
		}
	}

	// Page the way AlbumHandler.Get and the phone do: a cursor only when the
	// page is full, carried as RFC 3339 text.
	const limit = 4
	seen := map[string]bool{}
	var before *PageCursor
	for page := 0; ; page++ {
		if page == 10 {
			t.Fatalf("paging did not end after %d pages", page)
		}
		got, err := db.ListAlbumPhotos("al", before, limit)
		if err != nil {
			t.Fatalf("ListAlbumPhotos() error = %v", err)
		}
		for _, e := range got {
			seen[e.ID] = true
		}
		if len(got) < limit {
			break
		}
		cursor, err := time.Parse(time.RFC3339, got[len(got)-1].AddedAt.Format(time.RFC3339))
		if err != nil {
			t.Fatalf("parse cursor: %v", err)
		}
		before = &PageCursor{Before: cursor}
	}
	var missing []string
	for id := range added {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		t.Errorf("paging the album never returned %v", missing)
	}
}
