//go:build !lite

package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
)

// mainDBSnapshotInterval: the main database is copied at most once an hour,
// and only when it changed.
const mainDBSnapshotInterval = time.Hour

// mainDBSnapshotDelay keeps the first copy out of node startup, which shares
// the database's single connection.
const mainDBSnapshotDelay = time.Minute

// mainDBSnapshotPath is where the main database's copy lives on the data drive.
func mainDBSnapshotPath(dataDir string) string {
	return filepath.Join(dataDir, storage.DatabasesDirName, "rwc.db")
}

// mainDBSnapshotStageDir is where the copy is first written, on the Mac's own
// disk, so the database is never held while the data drive is written.
func mainDBSnapshotStageDir(stateDir string) string {
	return filepath.Join(stateDir, "snapshot-staging")
}

func newMainDBSnapshotter(cfg *config.Config, db *database.DB) *sqlitesnap.Snapshotter {
	return sqlitesnap.NewStaged(db.SQL(), cfg.DataDir, mainDBSnapshotPath(cfg.DataDir),
		mainDBSnapshotStageDir(cfg.StateDir()), mainDBSnapshotInterval)
}

// startMainDBSnapshot keeps <data_dir>/databases/rwc.db current until ctx
// ends, starting mainDBSnapshotDelay after launch.
func startMainDBSnapshot(ctx context.Context, cfg *config.Config, db *database.DB) *sqlitesnap.Snapshotter {
	s := newMainDBSnapshotter(cfg, db)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(mainDBSnapshotDelay):
		}
		s.Run(ctx, time.Minute)
	}()
	return s
}
