package wechat

import (
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/sqlitesnap"
)

// ErrMediaVolumeUnavailable means the data dir (an external volume) is not
// mounted, so nothing may be written there.
var ErrMediaVolumeUnavailable = sqlitesnap.ErrVolumeUnavailable

// SnapshotPath is where the store's snapshot lives under the data dir, beside
// the media copies, so the volume alone holds the full chat history.
func SnapshotPath(dataDir string) string {
	return filepath.Join(dataDir, "wechat-media", "index", "wechat.db")
}

// Snapshot writes a consistent copy of the store to dest, read through the
// store's snapshot connection, so the store keeps answering meanwhile.
func (s *Store) Snapshot(dest string) error { return sqlitesnap.Snapshot(s.snapshotSource(), dest) }

// Snapshotter keeps a copy of the store on the media volume.
type Snapshotter = sqlitesnap.Snapshotter

// NewSnapshotter copies the store to SnapshotPath(dataDir) through the
// store's read-only snapshot connection: VACUUM INTO straight onto the
// (slow) data drive takes seconds, and the store's own single connection
// stays free for get_day, search and sync meanwhile. Store.Close closes it.
func NewSnapshotter(store *Store, dataDir string, interval time.Duration) *Snapshotter {
	return sqlitesnap.NewWithReader(store.db, store.snapshotSource(), dataDir, SnapshotPath(dataDir), interval)
}
