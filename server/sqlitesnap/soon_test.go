package sqlitesnap

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// soonFixture is a staged snapshotter with an hourly interval, as the node
// runs for its main database, and its destination.
func soonFixture(t *testing.T) (*Snapshotter, string) {
	t.Helper()
	db := testDB(t)
	volume := t.TempDir()
	dest := filepath.Join(volume, "databases", "rwc.db")
	return NewStaged(db, volume, dest, filepath.Join(t.TempDir(), "snapshot-staging"), time.Hour), dest
}

// soonInsert changes the database by one row.
func soonInsert(t *testing.T, s *Snapshotter, text string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO notes VALUES (?)`, text); err != nil {
		t.Fatal(err)
	}
}

func TestSoonCopiesAChangeOnceSoonGapHasPassed(t *testing.T) {
	if soonGap != 30*time.Second {
		t.Fatalf("soonGap = %v, want 30s", soonGap)
	}
	s, dest := soonFixture(t)
	start := time.Unix(1_800_000_000, 0)
	soonInsert(t, s, "a")
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}

	soonInsert(t, s, "b")
	if wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second)); err != nil || wrote {
		t.Fatalf("without Soon wrote=%v err=%v; a change must wait for the 1 h interval", wrote, err)
	}
	s.Soon()
	if wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second)); err != nil || !wrote {
		t.Fatalf("Soon 31 s after the last copy wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}

	last := start.Add(31 * time.Second)
	soonInsert(t, s, "c")
	s.Soon()
	if wrote, err := s.MaybeSnapshot(last.Add(10 * time.Second)); err != nil || wrote {
		t.Fatalf("Soon 10 s after the last copy wrote=%v err=%v; want it to wait for soonGap", wrote, err)
	}
	if wrote, err := s.MaybeSnapshot(last.Add(soonGap)); err != nil || !wrote {
		t.Fatalf("the same Soon exactly 30 s after the last copy wrote=%v err=%v; want a snapshot (a tick retries it once soonGap has passed)", wrote, err)
	}
	if n := count(t, dest); n != 3 {
		t.Fatalf("snapshot rows = %d, want 3", n)
	}

	// The copy answered the request: the next change waits for the interval again.
	last = last.Add(soonGap)
	soonInsert(t, s, "d")
	if wrote, err := s.MaybeSnapshot(last.Add(31 * time.Second)); err != nil || wrote {
		t.Fatalf("after a copy wrote=%v err=%v; a copy must clear the Soon request", wrote, err)
	}
	if got := s.LastAt(); !got.Equal(last) {
		t.Fatalf("LastAt = %v, want %v", got, last)
	}
}

func TestSoonWithoutAChangeCopiesNothingAndIsCleared(t *testing.T) {
	s, dest := soonFixture(t)
	start := time.Unix(1_800_000_000, 0)
	soonInsert(t, s, "a")
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}

	s.Soon()
	if wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second)); err != nil || wrote {
		t.Fatalf("Soon on an unchanged database wrote=%v err=%v; want no copy", wrote, err)
	}
	// That pass answered the request, so a later change waits for the interval.
	soonInsert(t, s, "b")
	if wrote, err := s.MaybeSnapshot(start.Add(62 * time.Second)); err != nil || wrote {
		t.Fatalf("later change wrote=%v err=%v; the unchanged pass must have cleared the Soon request", wrote, err)
	}
	if n := count(t, dest); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1", n)
	}
}

func TestSoonBeforeTheFirstCopyChangesNothing(t *testing.T) {
	var none *Snapshotter
	none.Soon() // safe on nil

	s, dest := soonFixture(t)
	// Repeated requests never block, even with no Run reading them.
	s.Soon()
	s.Soon()
	s.Soon()
	start := time.Unix(1_800_000_000, 0)
	soonInsert(t, s, "a")
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	// The first copy answered the requests made before it.
	soonInsert(t, s, "b")
	if wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second)); err != nil || wrote {
		t.Fatalf("wrote=%v err=%v; the first copy must clear the Soon request", wrote, err)
	}
	if n := count(t, dest); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1", n)
	}
}

func TestSoonKeepsTheFailureBackoff(t *testing.T) {
	s, dest := soonFixture(t)
	start := time.Unix(1_800_000_000, 0)
	soonInsert(t, s, "a")
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	blockRename(t, dest)

	soonInsert(t, s, "b")
	s.Soon()
	if wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second)); wrote || err == nil {
		t.Fatalf("wrote=%v err=%v; want the blocked copy to fail", wrote, err)
	}
	if got := s.NextRetry().Sub(start.Add(31 * time.Second)); got != initialSnapshotBackoff {
		t.Fatalf("backoff = %v, want %v", got, initialSnapshotBackoff)
	}
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.MaybeSnapshot(start.Add(62 * time.Second)); err != nil || wrote {
		t.Fatalf("wrote=%v err=%v; Soon must not skip the failure backoff", wrote, err)
	}
	// The failure kept the request: once the backoff is over the change is
	// copied, long before the 1 h interval.
	if wrote, err := s.MaybeSnapshot(start.Add(31*time.Second + initialSnapshotBackoff)); err != nil || !wrote {
		t.Fatalf("after the backoff wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}
}

// An unplugged drive holds a Soon request back without using it up or
// starting a backoff; the copy comes once the drive is back.
func TestSoonWaitsForTheVolume(t *testing.T) {
	s, dest := soonFixture(t)
	volume := filepath.Dir(filepath.Dir(dest))
	start := time.Unix(1_800_000_000, 0)
	soonInsert(t, s, "a")
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	// The drive is unplugged.
	if err := os.RemoveAll(volume); err != nil {
		t.Fatal(err)
	}

	soonInsert(t, s, "b")
	s.Soon()
	if wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second)); wrote || err != ErrVolumeUnavailable {
		t.Fatalf("wrote=%v err=%v; want ErrVolumeUnavailable while the drive is unplugged", wrote, err)
	}
	if _, err := os.Stat(volume); !os.IsNotExist(err) {
		t.Fatalf("volume dir was created (err %v)", err)
	}
	if got := s.NextRetry(); !got.IsZero() {
		t.Fatalf("NextRetry = %v; want zero (a missing volume must not back off)", got)
	}

	// Plugged back in: the request outlived the unplugged pass.
	if err := os.MkdirAll(volume, 0700); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.MaybeSnapshot(start.Add(62 * time.Second)); err != nil || !wrote {
		t.Fatalf("drive back wrote=%v err=%v; want the Soon request copied, not left for the 1 h interval", wrote, err)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}
}

// A pass reads the change count only once it holds mu. An edit that commits,
// and whose Soon gets mu, while a pass waits for mu is copied by that pass.
// A pass that counted before taking mu would see no change, clear the
// request, and leave the edit for the hourly pass.
func TestSoonMadeWhileAPassWaitsIsNotLost(t *testing.T) {
	s, dest := soonFixture(t)
	start := time.Unix(1_800_000_000, 0)
	soonInsert(t, s, "a")
	if wrote, err := s.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}

	type pass struct {
		wrote bool
		err   error
	}
	passed := make(chan pass, 1)
	s.mu.Lock() // the pass below must wait for mu
	go func() {
		wrote, err := s.MaybeSnapshot(start.Add(31 * time.Second))
		passed <- pass{wrote, err}
	}()
	time.Sleep(100 * time.Millisecond) // the pass is now waiting for mu
	soonInsert(t, s, "b")              // the edit commits
	s.soon = true                      // and its Soon has mu: what Soon sets
	s.mu.Unlock()

	p := <-passed
	if p.err != nil || !p.wrote {
		t.Fatalf("pass wrote=%v err=%v; want it to copy the edit whose Soon came in while it waited for mu", p.wrote, p.err)
	}
	if n := count(t, dest); n != 2 {
		t.Fatalf("snapshot rows = %d, want 2", n)
	}
}

// Both constructors make the kick channel, so Run wakes on Soon whichever
// built the snapshotter.
func TestRunWakesOnSoon(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(t *testing.T) (*Snapshotter, string)
	}{
		{"NewStaged", soonFixture},
		{"New", func(t *testing.T) (*Snapshotter, string) {
			staged, dest := soonFixture(t)
			return New(staged.db, staged.volume, dest, time.Hour), dest
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dest := tc.build(t)
			soonInsert(t, s, "a")
			// The last copy was a minute ago, so soonGap has passed.
			first := time.Now().Add(-time.Minute)
			if wrote, err := s.MaybeSnapshot(first); err != nil || !wrote {
				t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.Run(ctx, time.Hour)
			}()
			t.Cleanup(func() {
				cancel()
				<-done
			})
			// Run's first pass finds nothing new and waits for its 1 h tick.
			time.Sleep(100 * time.Millisecond)
			if got := s.LastAt(); !got.Equal(first) {
				t.Fatalf("Run copied an unchanged database at %v", got)
			}

			soonInsert(t, s, "b")
			s.Soon()
			deadline := time.Now().Add(2 * time.Second)
			for s.LastAt().Equal(first) {
				if time.Now().After(deadline) {
					t.Fatal("no copy within 2 s of Soon; Run must wake on it, not wait for its 1 h tick")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if n := count(t, dest); n != 2 {
				t.Fatalf("snapshot rows = %d, want 2", n)
			}
		})
	}
}
