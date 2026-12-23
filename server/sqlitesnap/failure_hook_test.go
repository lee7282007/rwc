package sqlitesnap

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// countFailures points the failure hook at a counter until the test ends.
func countFailures(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	SetFailureHook(func() { n.Add(1) })
	t.Cleanup(func() { SetFailureHook(nil) })
	return &n
}

func TestAFailedSnapshotIsReportedOnce(t *testing.T) {
	failures := countFailures(t)
	db := testDB(t)
	volume := t.TempDir()
	blocker := filepath.Join(volume, "databases")
	if err := os.WriteFile(blocker, []byte("not a folder"), 0644); err != nil {
		t.Fatal(err)
	}
	s := New(db, volume, filepath.Join(blocker, "rwc.db"), time.Hour)
	now := time.Unix(1_800_000_000, 0)

	if _, err := s.MaybeSnapshot(now); err == nil {
		t.Fatal("a snapshot under a regular file succeeded")
	}
	if n := failures.Load(); n != 1 {
		t.Fatalf("failure hook ran %d times, want 1", n)
	}
	if _, err := s.MaybeSnapshot(now.Add(time.Minute)); err != nil {
		t.Fatalf("a pass inside the backoff tried again: %v", err)
	}
	if n := failures.Load(); n != 1 {
		t.Fatalf("failure hook ran %d times after a backed-off pass, want 1", n)
	}

	SetFailureHook(nil)
	if _, err := s.MaybeSnapshot(now.Add(2 * time.Hour)); err == nil {
		t.Fatal("the retry succeeded")
	}
	if n := failures.Load(); n != 1 {
		t.Fatalf("a cleared hook still ran: %d", n)
	}
}

func TestAMissingVolumeIsNotReported(t *testing.T) {
	failures := countFailures(t)
	volume := filepath.Join(t.TempDir(), "unplugged")
	s := New(testDB(t), volume, filepath.Join(volume, "databases", "rwc.db"), time.Hour)
	if _, err := s.MaybeSnapshot(time.Now()); err != ErrVolumeUnavailable {
		t.Fatalf("MaybeSnapshot = %v, want ErrVolumeUnavailable", err)
	}
	if n := failures.Load(); n != 0 {
		t.Fatalf("failure hook ran %d times for a missing volume, want 0", n)
	}
}

func TestASuccessfulSnapshotIsNotReported(t *testing.T) {
	failures := countFailures(t)
	volume := t.TempDir()
	s := NewStaged(testDB(t), volume, filepath.Join(volume, "databases", "rwc.db"), t.TempDir(), time.Hour)
	if wrote, err := s.MaybeSnapshot(time.Now()); err != nil || !wrote {
		t.Fatalf("MaybeSnapshot = %v, %v; want a snapshot", wrote, err)
	}
	if n := failures.Load(); n != 0 {
		t.Fatalf("failure hook ran %d times after a success, want 0", n)
	}
}
