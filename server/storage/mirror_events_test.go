package storage

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/sqlitesnap"

	_ "modernc.org/sqlite"
)

// countCopies counts the files the mirror copies (each copyFile that got as
// far as copying bytes) until the test ends.
func countCopies(t *testing.T) func() int {
	t.Helper()
	var n atomic.Int64
	copyFileProbe = func(string) { n.Add(1) }
	t.Cleanup(func() { copyFileProbe = nil })
	return func() int { return int(n.Load()) }
}

// setClock makes s's clock read *at.
func setClock(s *Storage, at *time.Time) {
	s.now = func() time.Time { return *at }
}

// mirroredFiles lists the regular files under sec, relative and sorted.
func mirroredFiles(t *testing.T, sec string) []string {
	t.Helper()
	var out []string
	filepath.Walk(sec, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			rel, _ := filepath.Rel(sec, path)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func TestCopyFileToSecondaryCopiesThatOneFileToItsPlace(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	failures := failureCounter(s, nil)
	copies := countCopies(t)
	past := time.Now().Add(-time.Hour)
	writeAt(t, filepath.Join(data, "originals", "2024", "05", "a.jpg"), "photo", past)
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "x.pdf"), "file", past)
	snap := filepath.Join(data, AIIndexDirName, "library_index.db")
	writeAt(t, snap, "snapshot", past)

	s.CopyFileToSecondary(snap)
	if n := copies(); n != 1 {
		t.Fatalf("%d copies, want 1", n)
	}
	if got := mirroredFiles(t, sec); len(got) != 1 || got[0] != "ai-index/library_index.db" {
		t.Fatalf("secondary holds %q, want only ai-index/library_index.db", got)
	}
	if b, _ := os.ReadFile(filepath.Join(sec, AIIndexDirName, "library_index.db")); string(b) != "snapshot" {
		t.Fatalf("secondary copy = %q", b)
	}
	s.CopyFileToSecondary(snap)
	if n := copies(); n != 1 {
		t.Fatalf("an unchanged file was copied again: %d copies", n)
	}
	if n := failures.Load(); n != 0 {
		t.Fatalf("%d failures reported", n)
	}
}

// Only files in the mirrored trees are copied, never a hidden temporary or
// anything in a hidden folder, nor a path outside the data folder.
func TestCopyFileToSecondaryLeavesOtherPathsAlone(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	failures := failureCounter(s, nil)
	copies := countCopies(t)
	past := time.Now().Add(-time.Hour)
	outside := filepath.Join(t.TempDir(), "elsewhere.db")
	paths := []string{
		filepath.Join(data, "thumbnails", "thumb", "a.jpg"),
		filepath.Join(data, WechatMediaDirName, "ab", ".media-123"),
		filepath.Join(data, WechatMediaDirName, "index", ".wechat.db.tmp"),
		filepath.Join(data, WechatMediaDirName, ".voice-tmp", "media-1.plain"),
		filepath.Join(data, "top-level.db"),
		outside,
	}
	for _, p := range paths {
		writeAt(t, p, "x", past)
		s.CopyFileToSecondary(p)
		s.QueueCopyToSecondary(p)
	}
	s.CopyFileToSecondary(filepath.Join(data, AIIndexDirName, "missing.db"))
	s.mirrorStep(time.Now().Add(time.Hour))
	if got := mirroredFiles(t, sec); len(got) != 0 {
		t.Fatalf("secondary holds %q, want nothing", got)
	}
	if n := copies(); n != 0 {
		t.Fatalf("%d copies, want 0", n)
	}
	if n := failures.Load(); n != 0 {
		t.Fatalf("%d failures reported", n)
	}
}

// A snapshot written through sqlitesnap with the hook wired the way main
// wires it makes exactly one copy, of that file, to the same place under the
// secondary folder, and no full walk.
func TestASnapshotWriteCopiesExactlyThatFile(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.UTC)
	setClock(s, &now)
	past := now.Add(-time.Hour)
	writeAt(t, filepath.Join(data, "originals", "2024", "05", "a.jpg"), "photo", past)
	s.SyncToSecondary() // the startup sync
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "later.pdf"), "not this one", past)
	copies := countCopies(t)
	sqlitesnap.SetWrittenHook(s.QueueCopyToSecondary)
	t.Cleanup(func() { sqlitesnap.SetWrittenHook(nil) })

	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE notes (text TEXT); INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(data, AIIndexDirName, "library_index.db")
	snap := sqlitesnap.New(db, data, dest, time.Hour)
	if wrote, err := snap.MaybeSnapshot(now); err != nil || !wrote {
		t.Fatalf("snapshot = %v, %v", wrote, err)
	}

	now = now.Add(20 * time.Second)
	s.mirrorStep(now)
	if n := copies(); n != 1 {
		t.Fatalf("%d copies after one snapshot, want 1", n)
	}
	want, _ := os.ReadFile(dest)
	if got, err := os.ReadFile(filepath.Join(sec, AIIndexDirName, "library_index.db")); err != nil || string(got) != string(want) {
		t.Fatalf("secondary copy: %d bytes, %v; want the snapshot's %d bytes", len(got), err, len(want))
	}
	if _, err := os.Stat(filepath.Join(sec, WechatMediaDirName, "ab", "later.pdf")); !os.IsNotExist(err) {
		t.Fatalf("a full walk ran: later.pdf was copied (err %v)", err)
	}
	now = now.Add(20 * time.Second)
	s.mirrorStep(now)
	if n := copies(); n != 1 {
		t.Fatalf("%d copies after another tick, want still 1", n)
	}
}

// With the mirror off nothing is copied, queued or synced, whatever the time.
func TestMirrorOffCopiesNothing(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, false, SecondaryModeIdle)
	copies := countCopies(t)
	night := time.Date(2026, 10, 13, 3, 0, 0, 0, time.Local)
	setClock(s, &night)
	past := night.Add(-time.Hour)
	snap := filepath.Join(data, DatabasesDirName, "rwc.db")
	writeAt(t, snap, "snapshot", past)
	original(t, s, "a")
	at := time.Date(2024, 5, 6, 12, 0, 0, 0, time.UTC)

	s.CopyFileToSecondary(snap)
	s.QueueCopyToSecondary(snap)
	s.CopyToSecondary("a", ".jpg", &at)
	for i := 0; i < 3; i++ {
		night = night.Add(2 * time.Minute)
		if s.idleSyncDue(night) {
			t.Fatal("a full sync is due with the mirror off")
		}
		s.mirrorStep(night)
	}
	if n := copies(); n != 0 {
		t.Fatalf("%d copies with the mirror off", n)
	}
	if got := mirroredFiles(t, sec); len(got) != 0 {
		t.Fatalf("secondary holds %q", got)
	}
	if n := s.pendingCopies(); n != 0 {
		t.Fatalf("%d copies queued with the mirror off", n)
	}
}

// After the startup sync, idle ticks all day long run no full walk, even
// when the secondary is behind.
func TestIdleTicksDuringTheDayRunNoFullSync(t *testing.T) {
	s, data, _ := mirrorFixture(t)
	home := time.FixedZone("home", 8*3600)
	s.SetHomeLocation(func() *time.Location { return home })
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, home).UTC()
	setClock(s, &now)
	original(t, s, "a")
	if !s.idleSyncDue(now) {
		t.Fatal("no startup sync")
	}
	s.SyncToSecondary()
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "b.pdf"), "behind", now)

	nightStart := time.Date(2026, 10, 13, 2, 0, 0, 0, home)
	for now = now.Add(20 * time.Second); now.Before(nightStart); now = now.Add(20 * time.Second) {
		if s.idleSyncDue(now) {
			t.Fatalf("a full sync is due at %s home time", now.In(home).Format("15:04:05"))
		}
	}
}

// Entering the night window (02:00–05:00 home time) runs one full sync that
// day once uploads are quiet, and the next night another.
func TestTheNightWindowRunsOneFullSyncADay(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	home := time.FixedZone("home", 8*3600)
	s.SetHomeLocation(func() *time.Location { return home })
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, home).UTC()
	setClock(s, &now)
	original(t, s, "a")
	s.SyncToSecondary() // the startup sync
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "b.pdf"), "behind", now)
	// An upload just before the window holds the sync off a minute.
	s.lastUploadNanos.Store(time.Date(2026, 10, 13, 1, 59, 50, 0, home).UnixNano())

	var at []time.Time
	end := time.Date(2026, 10, 14, 6, 0, 0, 0, home)
	for now = now.Add(20 * time.Second); now.Before(end); now = now.Add(20 * time.Second) {
		if s.idleSyncDue(now) {
			at = append(at, now.In(home))
			s.SyncToSecondary()
		}
	}
	if len(at) != 2 {
		t.Fatalf("full syncs at %v, want one each night", at)
	}
	first, second := at[0], at[1]
	if first.Day() != 13 || first.Hour() != 2 || first.Minute() < 1 {
		t.Fatalf("first nightly sync at %s, want 02:01 or later on the 13th (after the upload went quiet)", first)
	}
	if second.Day() != 14 || second.Hour() != 2 {
		t.Fatalf("second nightly sync at %s, want 02:00 on the 14th", second)
	}
	if b, err := os.ReadFile(filepath.Join(sec, WechatMediaDirName, "ab", "b.pdf")); err != nil || string(b) != "behind" {
		t.Fatalf("the nightly sync did not copy b.pdf: %q, %v", b, err)
	}
}

// The night window only runs in idle mode; immediate mode copies as it goes.
func TestTheNightWindowIsForIdleModeOnly(t *testing.T) {
	s, _, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary()
	now = time.Date(2026, 10, 13, 3, 0, 0, 0, time.Local)
	if s.idleSyncDue(now) {
		t.Fatal("a nightly sync in immediate mode")
	}
}

// Pointing the mirror at another folder, or turning it on, syncs that
// folder in full; setting the same folder again does not.
func TestANewSecondaryFolderGetsAFullSync(t *testing.T) {
	s, _, sec := mirrorFixture(t)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary()
	s.SetSecondaryBackup(sec, true, SecondaryModeIdle)
	if s.idleSyncDue(now) {
		t.Fatal("setting the same folder again made a full sync due")
	}
	s.SetSecondaryBackup(t.TempDir(), true, SecondaryModeIdle)
	if !s.idleSyncDue(now) {
		t.Fatal("no full sync for a new secondary folder")
	}
	s.SyncToSecondary()
	s.SetSecondaryBackup(sec, false, SecondaryModeIdle)
	s.SetSecondaryBackup(sec, true, SecondaryModeIdle)
	if !s.idleSyncDue(now) {
		t.Fatal("no full sync after the mirror was turned back on")
	}
}

// In idle mode an upload's copy waits until uploads are quiet, then copies
// that file alone, without a full walk.
func TestIdleModeCopiesAnUploadOnceUploadsAreQuiet(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary() // the startup sync
	writeAt(t, filepath.Join(data, WechatMediaDirName, "ab", "later.pdf"), "not this one", now.Add(-time.Hour))
	copies := countCopies(t)
	original(t, s, "b")
	at := time.Date(2024, 5, 6, 12, 0, 0, 0, time.UTC)
	s.CopyToSecondary("b", ".jpg", &at)

	s.mirrorStep(now.Add(10 * time.Second))
	if n := copies(); n != 0 {
		t.Fatalf("copied while uploads are active: %d copies", n)
	}
	now = now.Add(secondaryIdleAfter + time.Second)
	s.mirrorStep(now)
	if n := copies(); n != 1 {
		t.Fatalf("%d copies once quiet, want 1", n)
	}
	if b, err := os.ReadFile(filepath.Join(sec, "originals", "2024", "05", "b.jpg")); err != nil || string(b) != "photo b" {
		t.Fatalf("secondary copy of b.jpg = %q, %v", b, err)
	}
}

// More queued copies than the queue holds fall back to one full sync.
func TestAnOverflowingQueueFallsBackToAFullSync(t *testing.T) {
	s, data, _ := mirrorFixture(t)
	s.SetSecondaryBackup(s.secondaryDir, true, SecondaryModeImmediate)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary()
	old := maxPendingCopies
	maxPendingCopies = 2
	t.Cleanup(func() { maxPendingCopies = old })
	for _, name := range []string{"a", "b", "c"} {
		p := filepath.Join(data, WechatMediaDirName, "ab", name+".pdf")
		writeAt(t, p, name, now)
		s.QueueCopyToSecondary(p)
	}
	if !s.idleSyncDue(now) {
		t.Fatal("no full sync after the queue overflowed")
	}
}

func TestCopyFileDiscardsACopyWhoseSourceChangedMidCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "wechat.db")
	dst := filepath.Join(dir, "mirror", "wechat.db")
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	changes := map[string]func(){
		"rewritten in place": func() {
			writeAt(t, src, "new bytes, longer", time.Now())
		},
		"same size, newer": func() {
			writeAt(t, src, "NEW-BYTES", time.Now())
		},
		"replaced by rename, same size and time": func() {
			next := filepath.Join(dir, ".wechat.db.tmp")
			writeAt(t, next, "NEW-BYTES", past)
			if err := os.Rename(next, src); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		for _, before := range []string{"", "previous copy"} {
			writeAt(t, src, "old-bytes", past)
			os.Remove(dst)
			if before != "" {
				writeAt(t, dst, before, past)
			}
			copyFileProbe = func(string) { change() }
			err := copyFile(src, dst)
			copyFileProbe = nil
			if !errors.Is(err, errSourceChanged) {
				t.Fatalf("%s: copyFile = %v, want errSourceChanged", name, err)
			}
			b, err := os.ReadFile(dst)
			if before == "" && !os.IsNotExist(err) {
				t.Fatalf("%s: a copy was committed: %q, %v", name, b, err)
			}
			if before != "" && string(b) != before {
				t.Fatalf("%s: the earlier copy became %q, %v", name, b, err)
			}
			if _, err := os.Stat(dst + ".tmp"); !os.IsNotExist(err) {
				t.Fatalf("%s: the temporary copy was left behind (err %v)", name, err)
			}
		}
	}
	writeAt(t, src, "old-bytes", past)
	if err := copyFile(src, dst); err != nil {
		t.Fatalf("an unchanged source: %v", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "old-bytes" {
		t.Fatalf("copy = %q", b)
	}
}

// A file that changed while the mirror copied it is not committed, and is
// copied again on a later tick (not with a full walk, and not as a drive
// failure).
func TestCopyFileToSecondaryRetriesAFileThatChangedMidCopy(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	failures := failureCounter(s, nil)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary()
	snap := filepath.Join(data, WechatMediaDirName, "index", "wechat.db")
	writeAt(t, snap, "old snapshot", now.Add(-time.Hour))
	copyFileProbe = func(string) { writeAt(t, snap, "new snapshot!", now) }
	t.Cleanup(func() { copyFileProbe = nil })

	s.CopyFileToSecondary(snap)
	copyFileProbe = nil
	if _, err := os.Stat(filepath.Join(sec, WechatMediaDirName, "index", "wechat.db")); !os.IsNotExist(err) {
		t.Fatalf("a copy of a changing file was committed (err %v)", err)
	}
	if s.pendingCopies() != 1 {
		t.Fatalf("%d copies queued, want the changed file", s.pendingCopies())
	}
	if s.idleSyncDue(now) {
		t.Fatal("a changed source made a full sync due")
	}
	if n := failures.Load(); n != 0 {
		t.Fatalf("a changed source was reported as a drive failure %d times", n)
	}
	now = now.Add(20 * time.Second)
	s.mirrorStep(now)
	if b, err := os.ReadFile(filepath.Join(sec, WechatMediaDirName, "index", "wechat.db")); err != nil || string(b) != "new snapshot!" {
		t.Fatalf("retried copy = %q, %v", b, err)
	}
}

// A copy that fails for another reason is caught up by a full sync, as a
// failed upload copy is.
func TestAFailedFileCopyIsCaughtUpByAFullSync(t *testing.T) {
	skipChmod(t)
	s, data, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	failures := failureCounter(s, nil)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary()
	snap := filepath.Join(data, DatabasesDirName, "rwc.db")
	writeAt(t, snap, "snapshot", now)
	readOnlyDir(t, sec)
	s.CopyFileToSecondary(snap)
	if n := failures.Load(); n != 1 {
		t.Fatalf("onFailure ran %d times, want 1", n)
	}
	os.Chmod(sec, 0755)
	if !s.idleSyncDue(now) {
		t.Fatal("a failed file copy is never caught up")
	}
}

// In idle mode a new recording is copied by itself once uploads are quiet.
func TestIdleModeCopiesANewRecordingByItself(t *testing.T) {
	s, _, sec := mirrorFixture(t)
	now := time.Date(2026, 10, 12, 14, 0, 0, 0, time.Local)
	setClock(s, &now)
	s.SyncToSecondary() // the startup sync
	copies := countCopies(t)
	rel, err := s.PlaceRecording(staged(t, "meeting"), "周会", time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC), 480)
	if err != nil {
		t.Fatal(err)
	}
	s.CopyRecordingToSecondary(rel)
	s.mirrorStep(now.Add(20 * time.Second))
	if n := copies(); n != 0 {
		t.Fatalf("copied while the upload is fresh: %d copies", n)
	}
	now = now.Add(secondaryIdleAfter + time.Second)
	s.mirrorStep(now)
	if n := copies(); n != 1 {
		t.Fatalf("%d copies, want 1", n)
	}
	if b, err := os.ReadFile(filepath.Join(sec, RecordingsDirName, rel)); err != nil || string(b) != "meeting" {
		t.Fatalf("secondary copy = %q, %v", b, err)
	}
}
