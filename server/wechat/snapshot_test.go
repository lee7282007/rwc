package wechat

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSnapshotWritesReadableCopy(t *testing.T) {
	s := testStore(t)
	if _, err := s.InsertMessages([]Message{{ChatID: "c", LocalID: 1, Kind: "text", Text: "明天见", SentAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "index", "wechat.db")
	if err := s.Snapshot(dest); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	copyDB, err := sql.Open("sqlite", dest+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var n int
	if err := copyDB.QueryRow(`SELECT count(*) FROM messages`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("snapshot messages = %d, %v; want 1", n, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

// A snapshot replaces the previous one whole.
func TestSnapshotReplacesPreviousCopy(t *testing.T) {
	s := testStore(t)
	dest := filepath.Join(t.TempDir(), "wechat.db")
	if err := os.WriteFile(dest, []byte("old snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Snapshot(dest); err != nil {
		t.Fatalf("Snapshot over an existing copy: %v", err)
	}
	copyDB, err := sql.Open("sqlite", dest+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	if _, err := copyDB.Exec(`SELECT count(*) FROM messages`); err != nil {
		t.Fatalf("replaced snapshot unreadable: %v", err)
	}
}

// The snapshotter writes on its first pass, then only once the store has
// changed and the interval has passed.
func TestSnapshotterWritesOnlyChangedStoresAtMostOncePerInterval(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	sn := NewSnapshotter(s, dataDir, 10*time.Minute)
	start := time.Unix(1_800_000_000, 0)

	if wrote, err := sn.MaybeSnapshot(start); err != nil || !wrote {
		t.Fatalf("first pass wrote=%v err=%v; want a snapshot", wrote, err)
	}
	if _, err := os.Stat(SnapshotPath(dataDir)); err != nil {
		t.Fatalf("snapshot missing: %v", err)
	}
	if wrote, _ := sn.MaybeSnapshot(start.Add(time.Hour)); wrote {
		t.Fatal("an unchanged store must not be snapshotted again")
	}
	if _, err := s.InsertMessages([]Message{{ChatID: "c", LocalID: 1, Kind: "text", Text: "新消息", SentAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if wrote, _ := sn.MaybeSnapshot(start.Add(time.Hour + time.Minute)); !wrote {
		t.Fatal("a changed store must be snapshotted once the interval has passed")
	}
	if _, err := s.InsertMessages([]Message{{ChatID: "c", LocalID: 2, Kind: "text", Text: "又一条", SentAt: time.Unix(2, 0)}}); err != nil {
		t.Fatal(err)
	}
	if wrote, _ := sn.MaybeSnapshot(start.Add(time.Hour + 5*time.Minute)); wrote {
		t.Fatal("a second snapshot within the interval must wait")
	}
	if got := sn.LastAt(); !got.Equal(start.Add(time.Hour + time.Minute)) {
		t.Fatalf("LastAt = %v, want the last written snapshot's time", got)
	}
}

// With the media volume unplugged, nothing is written anywhere.
func TestSnapshotterWaitsForMissingVolume(t *testing.T) {
	s := testStore(t)
	dataDir := filepath.Join(t.TempDir(), "unplugged")
	sn := NewSnapshotter(s, dataDir, 10*time.Minute)
	if wrote, err := sn.MaybeSnapshot(time.Now()); wrote || err != ErrMediaVolumeUnavailable {
		t.Fatalf("wrote=%v err=%v; want no snapshot and ErrMediaVolumeUnavailable", wrote, err)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("data dir was created on a missing volume (err %v)", err)
	}
}

// holdStoreConn takes the store's one connection, as a long read or write
// would, until the returned func gives it back.
func holdStoreConn(t *testing.T, s *Store) func() {
	t.Helper()
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { conn.Close() }) }
	t.Cleanup(release)
	return release
}

// A snapshot does not take the store's one connection, so get_day and
// search never wait for a copy onto the slow data drive; the other way
// round, a snapshot finishes while that connection is busy.
func TestSnapshotDoesNotUseTheStoresConnection(t *testing.T) {
	s := testStore(t)
	if _, err := s.InsertMessages([]Message{{ChatID: "c", LocalID: 1, Kind: "text", Text: "明天见", SentAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	release := holdStoreConn(t, s)
	dest := filepath.Join(t.TempDir(), "index", "wechat.db")
	done := make(chan error, 1)
	go func() { done <- s.Snapshot(dest) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("the snapshot waited for the store's connection")
	}
	release()
	copyDB, err := sql.Open("sqlite", dest+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var n int
	if err := copyDB.QueryRow(`SELECT count(*) FROM messages`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("snapshot messages = %d, %v; want 1", n, err)
	}
}

// The media-volume snapshotter copies through the store's read-only
// connection, not the store's own one.
func TestSnapshotterCopiesThroughTheReadConnection(t *testing.T) {
	s := testStore(t)
	dataDir := t.TempDir()
	sn := NewSnapshotter(s, dataDir, 10*time.Minute)
	if _, err := s.snap.Exec(`CREATE TABLE x (y)`); err == nil {
		t.Fatal("the snapshot connection can write")
	}
	if err := s.snap.Close(); err != nil {
		t.Fatal(err)
	}
	if wrote, err := sn.MaybeSnapshot(time.Now()); wrote || err == nil {
		t.Fatalf("with the read connection closed wrote=%v err=%v; want a failure", wrote, err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM messages`).Scan(&n); err != nil {
		t.Fatalf("store read after a failed snapshot: %v", err)
	}
}

// Closing the store closes its snapshot connection too.
func TestCloseClosesTheSnapshotConnection(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.snap.Ping(); err == nil {
		t.Fatal("the snapshot connection is still open after Close")
	}
}
