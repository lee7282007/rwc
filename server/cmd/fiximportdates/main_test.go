package main

import (
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

func macInNewYork(t *testing.T) {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = old })
}

func importedPhoto(t *testing.T, db *database.DB, id, name string, takenAt time.Time) {
	t.Helper()
	if err := db.CreatePhoto(&model.Photo{ID: id, Filename: name, MimeType: "image/png", Size: 1,
		Checksum: "sum-" + id, DeviceID: "local-import", TakenAt: &takenAt}); err != nil {
		t.Fatal(err)
	}
}

func takenAt(t *testing.T, db *database.DB, id string) time.Time {
	t.Helper()
	p, err := db.GetPhoto(id)
	if err != nil || p == nil || p.TakenAt == nil {
		t.Fatalf("GetPhoto(%s) = %v, %v", id, p, err)
	}
	return *p.TakenAt
}

// The filename's clock is read in the home zone. Run on the node's New York
// Mac, this command used to write New York instants: 12-13 hours late, and
// over rows the time-zone backfill had already corrected.
func TestFixImportDatesReadsFilenamesInTheHomeZone(t *testing.T) {
	macInNewYork(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	copyDay := time.Date(2023, 11, 7, 23, 11, 42, 0, time.UTC)
	correct := time.Date(2017, 8, 11, 5, 0, 41, 0, time.UTC) // 13:00:41 in Beijing
	importedPhoto(t, db, "bogus", "2017-08-11 130041.png", copyDay)
	importedPhoto(t, db, "fixed", "2017-08-11 130041(1).png", correct)

	stats, err := fixImportDates(db, "local-import", "", shanghai, true, io.Discard)
	if err != nil {
		t.Fatalf("fixImportDates: %v", err)
	}
	if got := takenAt(t, db, "bogus"); !got.Equal(correct) {
		t.Errorf("copy-dated row = %v, want %v", got.UTC(), correct)
	}
	if got := takenAt(t, db, "fixed"); !got.Equal(correct) {
		t.Errorf("already-correct row rewritten to %v, want it left at %v", got.UTC(), correct)
	}
	if stats.changed != 1 || stats.alreadyGood != 1 {
		t.Errorf("stats = %+v, want 1 changed, 1 already good", stats)
	}
}

// -only-day names the bogus copy day as the owner saw it, in the home zone.
func TestFixImportDatesOnlyDayIsAHomeZoneDay(t *testing.T) {
	macInNewYork(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// 2023-11-07 23:11 UTC is already 11-08 in Beijing (and 11-07 in New York).
	importedPhoto(t, db, "p", "2017-08-11 130041.png", time.Date(2023, 11, 7, 23, 11, 42, 0, time.UTC))
	if _, err := fixImportDates(db, "local-import", "2023-11-07", shanghai, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := takenAt(t, db, "p"); got.Year() != 2023 {
		t.Errorf("a row outside -only-day (in Beijing) was rewritten to %v", got)
	}
	if _, err := fixImportDates(db, "local-import", "2023-11-08", shanghai, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := takenAt(t, db, "p"); got.Year() != 2017 {
		t.Errorf("the row on -only-day was not rewritten: %v", got)
	}
}

// A dry run writes nothing.
func TestFixImportDatesDryRun(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	copyDay := time.Date(2023, 11, 7, 23, 11, 42, 0, time.UTC)
	importedPhoto(t, db, "p", "2017-08-11 130041.png", copyDay)
	stats, err := fixImportDates(db, "local-import", "", shanghai, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if stats.changed != 1 {
		t.Errorf("dry run counted %d to change, want 1", stats.changed)
	}
	if got := takenAt(t, db, "p"); !got.Equal(copyDay) {
		t.Errorf("dry run wrote %v", got)
	}
}

// Before the fixtakenzone backfill the imports' taken_at is New York text
// and the phone uploads' UTC text, which sort out of order as text. The
// pass pages by id, so it reads each of the device's rows exactly once:
// paging by capture time it read the first 500 twice and stopped.
func TestFixImportDatesVisitsEveryRowOnMixedZoneRows(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	insert := func(id, device, takenAt string) {
		t.Helper()
		if _, err := db.SQL().Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, checksum, device_id, client_asset_id)
			VALUES (?, ?, 'image/png', 1, ?, ?, ?, '')`, id, "scan-"+id+".png", takenAt, "sum-"+id, device); err != nil {
			t.Fatal(err)
		}
	}
	insert("u", "local-import", "2026-07-30 12:00:00 +0000 UTC")
	base := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	for k := 1; k <= 549; k++ {
		insert(fmt.Sprintf("n%03d", k), "local-import", base.Add(-time.Duration(k)*time.Second).Format("2006-01-02 15:04:05")+" -0400 EDT")
	}
	insert("phone", "phone-1", "2026-07-30 11:00:00 +0000 UTC") // another device: not read

	stats, err := fixImportDates(db, "local-import", "", shanghai, false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if stats.scanned != 550 || stats.noDate != 550 {
		t.Errorf("stats = %+v, want each of the 550 local-import rows read once", stats)
	}
}
