package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/sqlitesnap"
)

// mainDBFixture opens a node's main database in a temporary state dir, the
// way main does, with one photo in it. RWC_STATE_DIR points at that dir,
// so nothing here touches the real ~/Library/Application Support/RWC.
func mainDBFixture(t *testing.T, dataDir string) (cfg *config.Config, db *database.DB, stateDir string) {
	t.Helper()
	stateDir = t.TempDir()
	t.Setenv("RWC_STATE_DIR", stateDir)
	cfg = &config.Config{DataDir: dataDir, UserID: "u1"}
	db, err := database.Open(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	taken := time.Date(2026, 9, 28, 14, 30, 5, 0, time.UTC)
	if err := db.CreatePhoto(&model.Photo{ID: "p1", Filename: "IMG_4821.HEIC", MimeType: "image/heic", Size: 2_481_152, Checksum: "9f86d081884c7d65", DeviceID: "d1", TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	return cfg, db, stateDir
}

func TestMainDBSnapshotLandsInTheDataDirDatabasesFolder(t *testing.T) {
	cfg, db, stateDir := mainDBFixture(t, t.TempDir())
	if got, want := mainDBSnapshotPath(cfg.DataDir), filepath.Join(cfg.DataDir, "databases", "rwc.db"); got != want {
		t.Fatalf("mainDBSnapshotPath = %s, want %s", got, want)
	}

	s := newMainDBSnapshotter(cfg, db)
	if wrote, err := s.MaybeSnapshot(time.Now()); err != nil || !wrote {
		t.Fatalf("MaybeSnapshot wrote=%v err=%v; want a snapshot", wrote, err)
	}

	// The copy is a whole main database: database.Open reads it as one.
	copied, err := database.Open(filepath.Join(cfg.DataDir, "databases"))
	if err != nil {
		t.Fatalf("open the copy: %v", err)
	}
	defer copied.Close()
	p, err := copied.GetPhoto("p1")
	if err != nil || p == nil || p.Filename != "IMG_4821.HEIC" || p.OwnerUserID != "u1" {
		t.Fatalf("photo in the copy = %+v, %v", p, err)
	}

	// Staged on the Mac's disk, then removed.
	stage := filepath.Join(stateDir, "snapshot-staging")
	if got := mainDBSnapshotStageDir(stateDir); got != stage {
		t.Fatalf("mainDBSnapshotStageDir = %s, want %s", got, stage)
	}
	entries, err := os.ReadDir(stage)
	if err != nil || len(entries) != 0 {
		t.Fatalf("stage dir %s = %v, %v; want it present and empty", stage, entries, err)
	}
	if left, _ := filepath.Glob(filepath.Join(cfg.DataDir, "databases", ".*")); len(left) != 0 {
		t.Fatalf("temporary files left beside the copy: %v", left)
	}
}

func TestMainDBSnapshotSkipsAnUnpluggedDrive(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "My Passport", "rwc")
	cfg, db, stateDir := mainDBFixture(t, dataDir)

	s := newMainDBSnapshotter(cfg, db)
	if wrote, err := s.MaybeSnapshot(time.Now()); wrote || !errors.Is(err, sqlitesnap.ErrVolumeUnavailable) {
		t.Fatalf("wrote=%v err=%v; want ErrVolumeUnavailable", wrote, err)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("data dir was created (err %v)", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "snapshot-staging")); !os.IsNotExist(err) {
		t.Fatalf("stage dir was created (err %v)", err)
	}
}

// The first copy waits mainDBSnapshotDelay, clear of node startup's database
// calls; a snapshotter stopped before then has written nothing.
func TestMainDBSnapshotWaitsBeforeTheFirstCopy(t *testing.T) {
	if mainDBSnapshotDelay != time.Minute || mainDBSnapshotInterval != time.Hour {
		t.Fatalf("delay %v, interval %v; want 1m0s and 1h0m0s", mainDBSnapshotDelay, mainDBSnapshotInterval)
	}
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := startMainDBSnapshot(ctx, cfg, db)
	time.Sleep(300 * time.Millisecond)
	if at := s.LastAt(); !at.IsZero() {
		t.Fatalf("a copy was written at %v, before the start delay", at)
	}
	if _, err := os.Stat(mainDBSnapshotPath(cfg.DataDir)); !os.IsNotExist(err) {
		t.Fatalf("snapshot exists before the start delay (err %v)", err)
	}
}
