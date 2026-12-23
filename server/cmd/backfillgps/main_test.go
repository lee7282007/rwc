package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/util/exiftest"
)

// A stored image's GPS fix is read from its original and written.
func TestBackfillGPSStoresTheFixFromTheOriginal(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lat, lon := 39.99907, 116.27461
	path := filepath.Join(t.TempDir(), "p.jpg")
	if err := os.WriteFile(path, exiftest.JPEG(exiftest.Fields{Latitude: &lat, Longitude: &lon}), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, checksum, device_id, client_asset_id)
		VALUES ('p', 'IMG_0001.JPG', 'image/jpeg', 1, '2026-07-30 12:00:00 +0000 UTC', 'sum-p', 'd1', '')`); err != nil {
		t.Fatal(err)
	}
	st, err := backfillGPS(db, map[string]string{"p": path}, true, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.GetPhoto("p")
	if err != nil || p == nil || p.Latitude == nil || p.Longitude == nil {
		t.Fatalf("GetPhoto = %+v, %v; want a stored fix", p, err)
	}
	if fmt.Sprintf("%.5f,%.5f", *p.Latitude, *p.Longitude) != "39.99907,116.27461" || st.found != 1 {
		t.Errorf("stored %.5f,%.5f (stats %+v), want 39.99907,116.27461", *p.Latitude, *p.Longitude, st)
	}
}

// Before the fixtakenzone backfill, taken_at mixes New York and UTC text,
// which sorts out of order as text. The pass pages by id and reads each row
// once: paging by capture time it read the first 500 twice and stopped.
func TestBackfillGPSVisitsEveryRowOnMixedZoneRows(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	insert := func(id, takenAt string) {
		t.Helper()
		if _, err := db.SQL().Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, checksum, device_id, client_asset_id)
			VALUES (?, ?, 'image/jpeg', 1, ?, ?, 'd1', '')`, id, id+".jpg", takenAt, "sum-"+id); err != nil {
			t.Fatal(err)
		}
	}
	insert("u", "2026-07-30 12:00:00 +0000 UTC")
	base := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	for k := 1; k <= 549; k++ {
		insert(fmt.Sprintf("n%03d", k), base.Add(-time.Duration(k)*time.Second).Format("2006-01-02 15:04:05")+" -0400 EDT")
	}
	st, err := backfillGPS(db, map[string]string{}, false, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if st.scanned != 550 || st.missing != 550 {
		t.Errorf("stats = %+v, want each of the 550 rows read once", st)
	}
}
