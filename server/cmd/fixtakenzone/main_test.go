package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/util/exiftest"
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

func utc(y int, mo time.Month, d, h, mi, s int) time.Time {
	return time.Date(y, mo, d, h, mi, s, 0, time.UTC)
}

// fixture is a node's state: its database, as the old code left it, and the
// originals on its data drive.
type fixture struct {
	dbPath, dataDir string
	want            map[string]string // id → taken_at text after the repair
	untouched       map[string]string // id → taken_at text that must not change
}

type sample struct {
	id, filename, mime, device string
	takenAt, createdAt         string
	file                       []byte // nil: original missing
	want                       time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	macInNewYork(t)
	state, data := t.TempDir(), t.TempDir()
	db, err := database.Open(state) // schema only; the tool never migrates
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{dbPath: filepath.Join(state, "rwc.db"), dataDir: data,
		want: map[string]string{}, untouched: map[string]string{}}
	month := filepath.Join(data, "originals", "2026", "07")
	if err := os.MkdirAll(month, 0755); err != nil {
		t.Fatal(err)
	}
	samples := []sample{
		// Phone uploads where an EXIF clock won, labelled New York.
		{"p-offset", "IMG_0001.JPG", "image/jpeg", "phone-1", "2026-07-30 14:26:42 -0400 EDT", "2026-07-30 13:10:00",
			exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2026:07:30 14:26:42", OffsetTimeOriginal: "+08:00"}), utc(2026, 7, 30, 6, 26, 42)},
		{"p-trip", "IMG_0002.JPG", "image/jpeg", "phone-1", "2025-08-24 16:54:39 -0400 EDT", "2026-07-09 05:57:00",
			exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2025:08:24 16:54:39", OffsetTimeOriginal: "+02:00"}), utc(2025, 8, 24, 14, 54, 39)},
		{"p-winter", "IMG_0003.JPG", "image/jpeg", "phone-1", "2012-12-24 20:00:00 -0500 EST", "2026-07-09 05:57:00",
			exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2012:12:24 20:00:00", OffsetTimeOriginal: "+08:00"}), utc(2012, 12, 24, 12, 0, 0)},
		{"p-gps", "IMG_0004.JPG", "image/jpeg", "phone-1", "2025-07-01 10:00:00 -0400 EDT", "2026-07-09 05:57:00",
			exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2025:07:01 10:00:00", GPSDateStamp: "2025:07:01", GPSTime: [3]float64{2, 0, 20}}), utc(2025, 7, 1, 2, 0, 0)},
		{"p-screenshot", "IMG_0005.PNG", "image/png", "phone-1", "2026-09-24 16:41:54 -0400 EDT", "2026-09-24 10:06:00",
			exiftest.PNG(exiftest.Fields{DateTime: "2026:09:24 16:41:54"}), utc(2026, 9, 24, 8, 41, 54)},
		// Folder imports.
		{"i-heic", "2019-06-03 193940.heic", "image/heic", "local-import", "2019-06-03 19:39:40 -0400 EDT", "2026-07-26 15:31:00",
			exiftest.HEIC(exiftest.Fields{DateTimeOriginal: "2019:06:03 19:39:41", OffsetTimeOriginal: "+08:00"}), utc(2019, 6, 3, 11, 39, 41)},
		{"i-png", "2018-10-26 084952.png", "image/png", "local-import", "2018-10-26 08:49:52 -0400 EDT", "2026-07-26 15:31:00",
			exiftest.PNG(exiftest.Fields{Width: 1}), utc(2018, 10, 26, 0, 49, 52)},
		{"i-video", "2019-06-03 193940.mp4", "video/mp4", "local-import", "2019-06-03 19:39:40 -0400 EDT", "2026-07-26 15:31:00",
			exiftest.MP4(utc(2019, 6, 3, 11, 39, 39)), utc(2019, 6, 3, 11, 39, 39)},
		{"i-video-bare", "2019-06-04 193940.mov", "video/quicktime", "local-import", "2019-06-04 19:39:40 -0400 EDT", "2026-07-26 15:31:00",
			exiftest.MP4(time.Time{}), utc(2019, 6, 4, 11, 39, 40)},
		// No date in the name or the file: the import used the mtime, which
		// was an exact instant all along.
		{"i-mtime", "vacation.png", "image/png", "local-import", "2017-02-02 23:05:06 -0500 EST", "2026-07-26 15:31:00",
			exiftest.PNG(exiftest.Fields{Width: 2}), utc(2017, 2, 3, 4, 5, 6)},
		{"i-missing", "2016-01-01 120000.jpg", "image/jpeg", "local-import", "2016-01-01 12:00:00 -0500 EST", "2026-07-26 15:31:00",
			nil, utc(2016, 1, 1, 4, 0, 0)},
	}
	for _, s := range samples {
		if _, err := db.SQL().Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, created_at, checksum, device_id)
			VALUES (?, ?, ?, 1, ?, ?, ?, ?)`, s.id, s.filename, s.mime, s.takenAt, s.createdAt, "sum-"+s.id, s.device); err != nil {
			t.Fatal(err)
		}
		if s.file != nil {
			ext := strings.ToLower(filepath.Ext(s.filename))
			if err := os.WriteFile(filepath.Join(month, s.id+ext), s.file, 0644); err != nil {
				t.Fatal(err)
			}
		}
		f.want[s.id] = s.want.String()
	}
	// Exact already: a phone's own UTC instant, and a row with no time.
	for id, text := range map[string]string{"c-utc": "2026-07-30 06:26:42.123 +0000 UTC"} {
		if _, err := db.SQL().Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, checksum, device_id)
			VALUES (?, 'IMG_9.JPG', 'image/jpeg', 1, ?, ?, 'phone-1')`, id, text, "sum-"+id); err != nil {
			t.Fatal(err)
		}
		f.untouched[id] = text
	}
	// The AppleDouble sidecar macOS leaves on an exFAT drive is not the original.
	os.WriteFile(filepath.Join(month, "._p-offset.jpg"), []byte("junk"), 0644)
	db.Close()
	return f
}

func (f *fixture) texts(t *testing.T) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT id, CAST(taken_at AS TEXT) FROM photos`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			t.Fatal(err)
		}
		out[id] = text
	}
	return out
}

func (f *fixture) opts(out *bytes.Buffer) options {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	return options{DBPath: f.dbPath, DataDir: f.dataDir, Home: shanghai, Out: out,
		openers: func(string) ([]string, error) { return nil, nil }}
}

func fileBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A dry run changes nothing and prints counts by category and by shift, and
// samples of ids and times only.
func TestDryRunReportsWithoutWriting(t *testing.T) {
	f := newFixture(t)
	before := f.texts(t)
	dbBytes := fileBytes(t, f.dbPath)
	var out bytes.Buffer
	if err := run(f.opts(&out)); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if !bytes.Equal(dbBytes, fileBytes(t, f.dbPath)) {
		t.Error("the dry run modified the database file")
	}
	after := f.texts(t)
	for id, text := range before {
		if after[id] != text {
			t.Errorf("dry run changed %s: %q → %q", id, text, after[id])
		}
	}
	report := out.String()
	for _, want := range []string{
		"纽约时区（EDT/EST）记录：11 条",
		"phone | image | exif:offset",
		"phone | image | exif:gps-time",
		"phone | image | exif:home-zone",
		"local-import | image | filename:exif-offset",
		"local-import | image | filename:home-zone",
		"local-import | image | mtime:kept",
		"local-import | image | original-missing:home-zone",
		"local-import | video | movie-header:utc",
		"local-import | video | filename:home-zone",
		"     7  12h", // every summer row but the trip and the mtime one
		"     2  13h", // winter, missing original
		"     1  6h",  // the trip
		"     1  0h",  // the mtime row
		"改后仍比上传时间晚 2 分钟以上：0 条",
		"i-heic  2019-06-03 19:39:40 -0400 EDT → 2019-06-03 11:39:41 +0000 UTC",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	for _, name := range []string{"vacation", "IMG_0001", ".png", "193940"} {
		if strings.Contains(report, name) {
			t.Errorf("report shows a file name (%q):\n%s", name, report)
		}
	}
}

// -apply writes every row as its exact UTC instant, after a verified backup,
// and leaves exact rows alone. Running again finds nothing to do.
func TestApplyRewritesInUTCAfterABackup(t *testing.T) {
	f := newFixture(t)
	before := f.texts(t)
	backup := filepath.Join(t.TempDir(), "rwc.db.bak.takenzone")
	var out bytes.Buffer
	o := f.opts(&out)
	o.Apply, o.Backup = true, backup
	if err := run(o); err != nil {
		t.Fatalf("apply: %v\n%s", err, out.String())
	}
	after := f.texts(t)
	for id, want := range f.want {
		if after[id] != want {
			t.Errorf("%s = %q, want %q", id, after[id], want)
		}
	}
	for id, want := range f.untouched {
		if after[id] != want {
			t.Errorf("exact row %s changed: %q", id, after[id])
		}
	}
	if !strings.Contains(out.String(), "校验：已写入 11 条，与计划不符 0 条；仍为纽约时区 0 条；非 UTC 的 taken_at 0 条") {
		t.Errorf("no clean verification summary:\n%s", out.String())
	}

	saved := (&fixture{dbPath: backup}).texts(t)
	for id, text := range before {
		if saved[id] != text {
			t.Errorf("backup has %s = %q, want the old %q", id, saved[id], text)
		}
	}
	undo := string(fileBytes(t, backup+".undo.tsv"))
	if !strings.Contains(undo, "p-trip\t2025-08-24 16:54:39 -0400 EDT\n") {
		t.Errorf("undo list lacks p-trip:\n%s", undo)
	}

	out.Reset()
	if err := run(f.opts(&out)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "纽约时区（EDT/EST）记录：0 条") {
		t.Errorf("second dry run:\n%s", out.String())
	}
}

func TestApplyNeedsAFreshBackupPath(t *testing.T) {
	f := newFixture(t)
	before := f.texts(t)
	var out bytes.Buffer
	o := f.opts(&out)
	o.Apply = true
	if err := run(o); err == nil || !strings.Contains(err.Error(), "-backup") {
		t.Errorf("apply without -backup: err = %v", err)
	}
	o.Backup = filepath.Join(t.TempDir(), "taken")
	os.WriteFile(o.Backup, []byte("an older backup"), 0644)
	if err := run(o); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("apply over an existing backup: err = %v", err)
	}
	if string(fileBytes(t, o.Backup)) != "an older backup" {
		t.Error("an existing backup was overwritten")
	}
	if after := f.texts(t); after["p-offset"] != before["p-offset"] {
		t.Error("a refused apply wrote to the database")
	}
}

// The node writes continuously; the repair waits for it to be quit.
func TestApplyRefusesWhileTheNodeHasTheDatabaseOpen(t *testing.T) {
	f := newFixture(t)
	var out bytes.Buffer
	o := f.opts(&out)
	o.Apply, o.Backup = true, filepath.Join(t.TempDir(), "bak")
	o.openers = func(string) ([]string, error) { return []string{"rwc-server (pid 4242)"}, nil }
	err := run(o)
	if err == nil || !strings.Contains(err.Error(), "rwc-server (pid 4242)") {
		t.Fatalf("apply with the node running: err = %v", err)
	}
	if _, err := os.Stat(o.Backup); !os.IsNotExist(err) {
		t.Error("a refused apply wrote a backup")
	}
	o.openers = func(string) ([]string, error) { return nil, errors.New("lsof: not found") }
	if err := run(o); err == nil || !strings.Contains(err.Error(), "-force") {
		t.Errorf("apply when the check cannot run: err = %v", err)
	}

	o.openers = func(string) ([]string, error) { return []string{"rwc-server (pid 4242)"}, nil }
	o.Force = true
	if err := run(o); err != nil {
		t.Fatalf("apply -force: %v\n%s", err, out.String())
	}
	if got := f.texts(t)["p-offset"]; got != f.want["p-offset"] {
		t.Errorf("-force did not apply: %q", got)
	}
}

// A dry run only reads, but the node opens the database with no busy
// timeout, so it waits for the node to be quit too (or -force).
func TestDryRunRefusesWhileTheNodeHasTheDatabaseOpen(t *testing.T) {
	f := newFixture(t)
	var out bytes.Buffer
	o := f.opts(&out)
	o.openers = func(string) ([]string, error) { return []string{"rwc-server (pid 4242)"}, nil }
	if err := run(o); err == nil || !strings.Contains(err.Error(), "rwc-server (pid 4242)") {
		t.Fatalf("dry run with the node running: err = %v", err)
	}
	o.Force = true
	if err := run(o); err != nil || !strings.Contains(out.String(), "纽约时区（EDT/EST）记录：11 条") {
		t.Fatalf("dry run -force: %v\n%s", err, out.String())
	}
}

// The real check names another process holding the database open.
func TestLsofSeesAnotherProcessHoldingTheDatabase(t *testing.T) {
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("no lsof")
	}
	f := newFixture(t)
	if who, err := lsofOpeners(f.dbPath); err != nil || len(who) != 0 {
		t.Fatalf("nobody has it open: %v, %v", who, err)
	}
	holder := exec.Command("/bin/sh", "-c", `exec 3<"$0"; echo ready; exec sleep 30`, f.dbPath)
	stdout, _ := holder.StdoutPipe()
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Process.Kill(); holder.Wait() })
	buf := make([]byte, 6)
	stdout.Read(buf)
	who, err := lsofOpeners(f.dbPath)
	if err != nil || len(who) != 1 || !strings.Contains(who[0], fmt.Sprintf("(pid %d)", holder.Process.Pid)) {
		t.Fatalf("lsofOpeners = %v, %v; want pid %d holding it", who, err, holder.Process.Pid)
	}
}

// A writer holding the database briefly is waited out, not fatal.
func TestApplyWaitsOutABusyDatabase(t *testing.T) {
	f := newFixture(t)
	other, err := sql.Open("sqlite", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.SetMaxOpenConns(1)
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE photos SET size = 2 WHERE id = 'c-utc'`); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(1500 * time.Millisecond)
		tx.Commit()
	}()
	var out bytes.Buffer
	o := f.opts(&out)
	o.Apply, o.Backup = true, filepath.Join(t.TempDir(), "bak")
	if err := run(o); err != nil {
		t.Fatalf("apply against a briefly busy database: %v\n%s", err, out.String())
	}
	if got := f.texts(t)["p-trip"]; got != f.want["p-trip"] {
		t.Errorf("p-trip = %q", got)
	}
}

// Without the data drive every row would fall back to the home zone,
// wrongly for trips: refuse instead.
func TestRefusesWithoutTheOriginals(t *testing.T) {
	f := newFixture(t)
	var out bytes.Buffer
	o := f.opts(&out)
	o.DataDir = filepath.Join(t.TempDir(), "unplugged")
	if err := run(o); err == nil || !strings.Contains(err.Error(), "originals") {
		t.Errorf("err = %v, want a refusal naming originals", err)
	}
}

// With originals/ there but the originals gone (an empty stray folder on
// the boot disk, or the wrong drive), every row would fall back to the home
// zone, wrongly for trips. The dry run warns; -apply refuses unless
// -allow-missing-originals.
func TestApplyRefusesWhenOriginalsAreMissing(t *testing.T) {
	f := newFixture(t)
	before := f.texts(t)
	if err := os.RemoveAll(filepath.Join(f.dataDir, "originals", "2026")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	o := f.opts(&out)
	if err := run(o); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !strings.Contains(out.String(), "原件缺失 11 条") || !strings.Contains(out.String(), "-allow-missing-originals") {
		t.Errorf("dry run does not warn about the missing originals:\n%s", out.String())
	}

	out.Reset()
	o.Apply, o.Backup = true, filepath.Join(t.TempDir(), "bak")
	err := run(o)
	if err == nil || !strings.Contains(err.Error(), "11 originals") || !strings.Contains(err.Error(), "-allow-missing-originals") {
		t.Fatalf("apply with every original missing: err = %v", err)
	}
	if _, err := os.Stat(o.Backup); !os.IsNotExist(err) {
		t.Error("a refused apply wrote a backup")
	}
	for id, text := range f.texts(t) {
		if text != before[id] {
			t.Errorf("a refused apply changed %s to %q", id, text)
		}
	}

	o.AllowMissing = true
	if err := run(o); err != nil {
		t.Fatalf("apply -allow-missing-originals: %v\n%s", err, out.String())
	}
	if got := f.texts(t)["p-trip"]; got != utc(2025, 8, 24, 8, 54, 39).String() {
		t.Errorf("p-trip without its original = %q, want the clock read in the home zone", got)
	}
}

// A handful of missing originals (removed by hand) does not block -apply.
func TestApplyAcceptsAFewMissingOriginals(t *testing.T) {
	f := newFixture(t) // i-missing has no original
	var out bytes.Buffer
	o := f.opts(&out)
	o.Apply, o.Backup = true, filepath.Join(t.TempDir(), "bak")
	if err := run(o); err != nil {
		t.Fatalf("apply with one original missing: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "-allow-missing-originals") {
		t.Errorf("one missing original drew the warning:\n%s", out.String())
	}
}

// The originals scan takes minutes on the real drive, so the node may have
// been started again meanwhile: the check runs once more just before the
// backup and the writes.
func TestApplyChecksForTheNodeAgainBeforeTheBackup(t *testing.T) {
	f := newFixture(t)
	before := f.texts(t)
	var out bytes.Buffer
	o := f.opts(&out)
	o.Apply, o.Backup = true, filepath.Join(t.TempDir(), "bak")
	calls := 0
	o.openers = func(string) ([]string, error) {
		calls++
		if calls == 1 {
			return nil, nil
		}
		return []string{"rwc-server (pid 4242)"}, nil
	}
	err := run(o)
	if err == nil || !strings.Contains(err.Error(), "rwc-server (pid 4242)") {
		t.Fatalf("apply with the node started during the scan: err = %v", err)
	}
	if calls != 2 {
		t.Errorf("checked %d times, want twice", calls)
	}
	if _, err := os.Stat(o.Backup); !os.IsNotExist(err) {
		t.Error("a refused apply wrote a backup")
	}
	for id, text := range f.texts(t) {
		if text != before[id] {
			t.Errorf("a refused apply changed %s to %q", id, text)
		}
	}
}
