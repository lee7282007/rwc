package sqlitesnap

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE notes (text TEXT)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func count(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	return n
}

func TestSnapshotWritesAWholeCopyAndReplacesTheOldOne(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "index", "copy.db")
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("old snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Snapshot(db, dest); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if n := count(t, dest); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1", n)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

func TestSnapshotterWritesChangedDatabasesAtMostOncePerInterval(t *testing.T) {
	db := testDB(t)
	volume := t.TempDir()
	dest := filepath.Join(volume, "ai-index", "copy.db")
	s := New(db, volume, dest, 10*time.Minute)
	start := time.Unix(1_800_000_000, 0)

	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if wrote, _ := s.MaybeSnapshot(start.Add(time.Hour)); wrote {
		t.Fatal("an unchanged database must not be copied again")
	}
	if _, err := db.Exec(`INSERT INTO notes VALUES ('b')`); err != nil {
		t.Fatal(err)
	}
	if wrote, _ := s.MaybeSnapshot(start.Add(time.Hour + time.Minute)); !wrote {
		t.Fatal("a changed database must be copied once the interval has passed")
	}
	if _, err := db.Exec(`INSERT INTO notes VALUES ('c')`); err != nil {
		t.Fatal(err)
	}
	if wrote, _ := s.MaybeSnapshot(start.Add(time.Hour + 5*time.Minute)); wrote {
		t.Fatal("a second copy within the interval must wait")
	}
	if got := s.LastAt(); !got.Equal(start.Add(time.Hour + time.Minute)) {
		t.Fatalf("LastAt = %v", got)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}
}

func TestSnapshotterNeverWritesToAMissingVolume(t *testing.T) {
	db := testDB(t)
	volume := filepath.Join(t.TempDir(), "unplugged")
	s := New(db, volume, filepath.Join(volume, "ai-index", "copy.db"), time.Minute)
	if wrote, err := s.MaybeSnapshot(time.Now()); wrote || err != ErrVolumeUnavailable {
		t.Fatalf("wrote=%v err=%v; want ErrVolumeUnavailable", wrote, err)
	}
	if _, err := os.Stat(volume); !os.IsNotExist(err) {
		t.Fatalf("volume dir was created (err %v)", err)
	}
}

// dirNames lists the names in dir; a dir that does not exist fails the test.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestSnapshotStagedWritesAWholeCopyThroughTheStageDir(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(t.TempDir(), "snapshot-staging")
	dest := filepath.Join(t.TempDir(), "databases", "rwc.db")
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("old snapshot"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := SnapshotStaged(db, stage, dest); err != nil {
		t.Fatalf("SnapshotStaged: %v", err)
	}
	if n := count(t, dest); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1", n)
	}
	if left := dirNames(t, stage); len(left) != 0 {
		t.Fatalf("staged files left behind: %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left beside dest: %v", left)
	}
	// VACUUM INTO creates its file 0644; the copy step writes 0600.
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("dest mode = %v, want -rw------- from the copy step", perm)
	}
}

// A crash can leave a staged file behind, and VACUUM INTO refuses an
// existing file.
func TestSnapshotStagedReplacesAStaleStagedFile(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, ".rwc.db.stage"), []byte("half a copy"), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "databases", "rwc.db")
	if err := SnapshotStaged(db, stage, dest); err != nil {
		t.Fatalf("SnapshotStaged over a stale staged file: %v", err)
	}
	if n := count(t, dest); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1", n)
	}
	if left := dirNames(t, stage); len(left) != 0 {
		t.Fatalf("staged files left behind: %v", left)
	}
}

// When the copy cannot be put in place, both the staged file and the
// temporary beside dest are removed and the error names the package.
func TestSnapshotStagedCleansUpWhenTheCopyFails(t *testing.T) {
	db := testDB(t)
	stage := t.TempDir()
	dir := t.TempDir()
	dest := filepath.Join(dir, "rwc.db")
	// A directory where dest should be: the rename over it fails.
	if err := os.MkdirAll(filepath.Join(dest, "keep"), 0700); err != nil {
		t.Fatal(err)
	}
	err := SnapshotStaged(db, stage, dest)
	if err == nil || !strings.HasPrefix(err.Error(), "sqlitesnap: ") {
		t.Fatalf("SnapshotStaged onto a directory = %v; want a sqlitesnap error", err)
	}
	if left := dirNames(t, stage); len(left) != 0 {
		t.Fatalf("staged files left behind: %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
		t.Fatalf("temporary files left beside dest: %v", left)
	}
}

func TestStagedSnapshotterWritesChangedDatabasesAtMostOncePerInterval(t *testing.T) {
	db := testDB(t)
	volume := t.TempDir()
	dest := filepath.Join(volume, "databases", "rwc.db")
	stage := filepath.Join(t.TempDir(), "snapshot-staging")
	s := NewStaged(db, volume, dest, stage, time.Hour)
	start := time.Unix(1_800_000_000, 0)

	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if n := count(t, dest); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1", n)
	}
	if left := dirNames(t, stage); len(left) != 0 {
		t.Fatalf("staged files left behind: %v", left)
	}
	if _, err := db.Exec(`INSERT INTO notes VALUES ('b')`); err != nil {
		t.Fatal(err)
	}
	if wrote, _ := s.MaybeSnapshot(start.Add(30 * time.Minute)); wrote {
		t.Fatal("a second copy within the interval must wait")
	}
	if wrote, err := s.MaybeSnapshot(start.Add(time.Hour)); err != nil || !wrote {
		t.Fatalf("changed database after the interval wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if wrote, _ := s.MaybeSnapshot(start.Add(3 * time.Hour)); wrote {
		t.Fatal("an unchanged database must not be copied again")
	}
	if got := s.LastAt(); !got.Equal(start.Add(time.Hour)) {
		t.Fatalf("LastAt = %v", got)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}
	if left := dirNames(t, stage); len(left) != 0 {
		t.Fatalf("staged files left behind: %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left beside dest: %v", left)
	}
}

func TestStagedSnapshotterNeverWritesToAMissingVolume(t *testing.T) {
	db := testDB(t)
	volume := filepath.Join(t.TempDir(), "unplugged")
	stage := filepath.Join(t.TempDir(), "snapshot-staging")
	s := NewStaged(db, volume, filepath.Join(volume, "databases", "rwc.db"), stage, time.Hour)
	if wrote, err := s.MaybeSnapshot(time.Now()); wrote || err != ErrVolumeUnavailable {
		t.Fatalf("wrote=%v err=%v; want ErrVolumeUnavailable", wrote, err)
	}
	if _, err := os.Stat(volume); !os.IsNotExist(err) {
		t.Fatalf("volume dir was created (err %v)", err)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("stage dir was created (err %v)", err)
	}
}

// blockRename makes every snapshot attempt at dest fail reliably: dest is a
// non-empty directory, so the rename-into-place at the end of Snapshot and
// SnapshotStaged always errors.
func blockRename(t *testing.T, dest string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dest, "keep"), 0700); err != nil {
		t.Fatal(err)
	}
}

// TestSnapshotterBacksOffDoublingAndCappingAtTheInterval drives a
// persistently failing Snapshotter with an injected clock (no real sleeps):
// each failure must not be retried before its backoff elapses, the backoff
// must double each time (5, 10, 20, 40 minutes), and it must cap at the
// snapshot interval instead of growing past it.
func TestSnapshotterBacksOffDoublingAndCappingAtTheInterval(t *testing.T) {
	db := testDB(t)
	volume := t.TempDir()
	dest := filepath.Join(volume, "ai-index", "copy.db")
	blockRename(t, dest)
	interval := time.Hour
	s := New(db, volume, dest, interval)
	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1_800_000_000, 0)
	wantBackoffs := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}
	for i, want := range wantBackoffs {
		// A tick one second before the retry time must not attempt again
		// (except the very first attempt, which has no prior backoff).
		if i > 0 {
			if wrote, err := s.MaybeSnapshot(now.Add(-time.Second)); wrote || err != nil {
				t.Fatalf("attempt %d: retried before the backoff elapsed: wrote=%v err=%v", i, wrote, err)
			}
		}
		wrote, err := s.MaybeSnapshot(now)
		if wrote || err == nil {
			t.Fatalf("attempt %d: wrote=%v err=%v; want a failure", i, wrote, err)
		}
		if got := s.NextRetry().Sub(now); got != want {
			t.Fatalf("attempt %d: backoff = %v, want %v", i, got, want)
		}
		now = s.NextRetry()
	}
}

// TestSnapshotterResetsBackoffAfterASuccess checks that a success clears the
// pending backoff, and that a later failure starts over at the initial
// 5-minute backoff rather than continuing a prior failure streak.
func TestSnapshotterResetsBackoffAfterASuccess(t *testing.T) {
	db := testDB(t)
	volume := t.TempDir()
	dest := filepath.Join(volume, "ai-index", "copy.db")
	blockRename(t, dest)
	interval := 10 * time.Minute
	s := New(db, volume, dest, interval)
	if _, err := db.Exec(`INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}

	start := time.Unix(1_800_000_000, 0)
	if wrote, err := s.MaybeSnapshot(start); wrote || err == nil {
		t.Fatalf("first attempt wrote=%v err=%v; want a failure", wrote, err)
	}
	if got := s.NextRetry().Sub(start); got != 5*time.Minute {
		t.Fatalf("backoff after first failure = %v, want 5m", got)
	}

	// Fix the underlying problem; the next attempt can now succeed, but only
	// once the backoff elapses.
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.MaybeSnapshot(start.Add(time.Minute)); wrote || err != nil {
		t.Fatalf("retried before the backoff elapsed: wrote=%v err=%v", wrote, err)
	}
	if wrote, err := s.MaybeSnapshot(start.Add(5 * time.Minute)); err != nil || !wrote {
		t.Fatalf("attempt after the backoff elapsed wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if got := s.NextRetry(); !got.IsZero() {
		t.Fatalf("NextRetry after a success = %v, want zero", got)
	}

	// A failure after the interval has passed again must start the backoff
	// over at 5 minutes, not continue from some larger prior value.
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	blockRename(t, dest)
	if _, err := db.Exec(`INSERT INTO notes VALUES ('b')`); err != nil {
		t.Fatal(err)
	}
	retryAt := start.Add(5*time.Minute + interval)
	if wrote, err := s.MaybeSnapshot(retryAt); wrote || err == nil {
		t.Fatalf("second failure wrote=%v err=%v; want a failure", wrote, err)
	}
	if got := s.NextRetry().Sub(retryAt); got != 5*time.Minute {
		t.Fatalf("backoff after the new failure = %v, want 5m (reset, not continued)", got)
	}
}

// TestSnapshotterDoesNotBackOffForAMissingVolume checks that
// ErrVolumeUnavailable stays cheap: it never starts a backoff, so the very
// next tick retries normally once the volume is back.
func TestSnapshotterDoesNotBackOffForAMissingVolume(t *testing.T) {
	db := testDB(t)
	volume := filepath.Join(t.TempDir(), "unplugged")
	s := New(db, volume, filepath.Join(volume, "ai-index", "copy.db"), time.Hour)
	start := time.Unix(1_800_000_000, 0)
	if wrote, err := s.MaybeSnapshot(start); wrote || err != ErrVolumeUnavailable {
		t.Fatalf("wrote=%v err=%v; want ErrVolumeUnavailable", wrote, err)
	}
	if wrote, err := s.MaybeSnapshot(start.Add(time.Minute)); wrote || err != ErrVolumeUnavailable {
		t.Fatalf("wrote=%v err=%v; want ErrVolumeUnavailable on the very next tick", wrote, err)
	}
	if got := s.NextRetry(); !got.IsZero() {
		t.Fatalf("NextRetry = %v; want zero (a missing volume must not back off)", got)
	}
}
