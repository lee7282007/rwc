package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/wechat"
)

// With the mirror connected, a snapshot put in place on the data drive is
// copied to the same place in the secondary folder by the mirror's worker
// alone (the startup sync is already done, and immediate mode has no nightly
// sync).
func TestConnectMirrorCopiesASnapshotAsItIsWritten(t *testing.T) {
	data, sec := t.TempDir(), t.TempDir()
	store, err := storage.New(data)
	if err != nil {
		t.Fatal(err)
	}
	store.SetSecondaryBackup(sec, true, storage.SecondaryModeImmediate)
	store.SyncToSecondary() // the startup sync
	connectMirror(&config.Config{DataDir: data}, store)
	t.Cleanup(func() {
		sqlitesnap.SetWrittenHook(nil)
		wechat.SetMediaWrittenHook(nil)
	})
	store.StartSecondaryIdleWorker()

	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE notes (text TEXT); INSERT INTO notes VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	dest := mainDBSnapshotPath(data)
	if wrote, err := sqlitesnap.New(db, data, dest, time.Hour).MaybeSnapshot(time.Now()); err != nil || !wrote {
		t.Fatalf("snapshot = %v, %v", wrote, err)
	}

	mirrored := filepath.Join(sec, storage.DatabasesDirName, "rwc.db")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(mirrored); err == nil && len(b) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the snapshot was not copied to the secondary folder")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
