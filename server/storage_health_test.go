package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
)

func TestWithStorageWaiting(t *testing.T) {
	for _, tc := range []struct {
		name    string
		waiting any
		state   string
		want    []string
	}{
		{"read_only", []string{"缺少识别工具 rwc-vision"}, storagehealth.StateReadOnly,
			[]string{"缺少识别工具 rwc-vision", "移动硬盘只读，备份暂停"}},
		{"missing already named", []string{"移动硬盘未连接"}, storagehealth.StateMissing, []string{"移动硬盘未连接"}},
		{"missing", []string{}, storagehealth.StateMissing, []string{"移动硬盘未连接"}},
		{"low_space", []string{}, storagehealth.StateLowSpace, []string{"移动硬盘空间不足"}},
		{"full", []string{}, storagehealth.StateFull, []string{"移动硬盘空间已满，备份暂停"}},
		{"unwritable", []string{}, storagehealth.StateUnwritable, []string{"移动硬盘写不进去，备份暂停"}},
		{"ok", []string{"x"}, storagehealth.StateOK, []string{"x"}},
		{"unknown", []string{"x"}, storagehealth.StateUnknown, []string{"x"}},
		{"nil list", nil, storagehealth.StateReadOnly, []string{"移动硬盘只读，备份暂停"}},
		{"nil list, ok", nil, storagehealth.StateOK, []string{}},
	} {
		payload := map[string]any{"ready": true}
		if tc.waiting != nil {
			payload["waiting"] = tc.waiting
		}
		got := withStorageWaiting(payload, model.StorageHealth{State: tc.state})
		if w, _ := got["waiting"].([]string); !reflect.DeepEqual(w, tc.want) {
			t.Errorf("%s: waiting = %#v, want %#v", tc.name, got["waiting"], tc.want)
		}
		if got["ready"] != true {
			t.Errorf("%s: ready = %v, want it untouched", tc.name, got["ready"])
		}
	}
}

func TestLibraryStatusNamesTheReadOnlyDrive(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dataDir := t.TempDir()
	store, err := storage.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	c := storagehealth.New(store.DataDir, nil)
	c.Statfs = func(string) (storagehealth.Volume, error) {
		return storagehealth.Volume{ReadOnly: true, Free: 50 << 30, Total: 100 << 30}, nil
	}
	c.Logf = func(string, ...any) {}
	c.Check(true)
	storagehealth.SetGlobal(c)
	t.Cleanup(func() { storagehealth.SetGlobal(nil) })

	got := libraryStatusOf(t, &libraryRuntime{svc: library.NewService(idx, db, store, "u1"), visionReady: true})
	waiting, _ := got["waiting"].([]any)
	n := 0
	for _, w := range waiting {
		if w == "移动硬盘只读，备份暂停" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("waiting = %v, want the read-only drive named once", waiting)
	}
	if got["ready"] != true {
		t.Fatalf("ready = %v, want true", got["ready"])
	}
}

// startTestStorageHealth starts the drive check with a fake read-write
// statfs (100 GiB, 50 GiB free) that counts its calls, and stops it when the
// test ends.
func startTestStorageHealth(t *testing.T, store *storage.Storage) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	_, stopped := startStorageHealth(ctx, store, nil, func(c *storagehealth.Checker) {
		c.Statfs = func(string) (storagehealth.Volume, error) {
			calls.Add(1)
			return storagehealth.Volume{Free: 50 << 30, Total: 100 << 30}, nil
		}
		c.Interval = time.Hour
		c.Logf = func(string, ...any) {}
	})
	t.Cleanup(func() {
		cancel()
		<-stopped
		storagehealth.SetGlobal(nil)
		sqlitesnap.SetFailureHook(nil)
	})
	return &calls
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestStartStorageHealthReattachesADriveThatComesBack(t *testing.T) {
	drive := filepath.Join(t.TempDir(), "drive")
	if err := os.WriteFile(drive, []byte("placeholder"), 0644); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(drive, "rwc")
	store, err := storage.New(dataDir)
	if err != nil || store.Available() {
		t.Fatalf("storage.New = %v, available %v; want an unavailable store", err, store.Available())
	}
	startTestStorageHealth(t, store)
	eventually(t, "the drive reported missing", func() bool {
		return storagehealth.Current().State == storagehealth.StateMissing
	})

	if err := os.Remove(drive); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "originals"), 0755); err != nil {
		t.Fatal(err)
	}
	storagehealth.CheckSoon()
	eventually(t, "the drive back and the store usable", func() bool {
		return storagehealth.Current().State == storagehealth.StateOK && store.Available()
	})
}

func TestStartStorageHealthChecksAgainAfterAFailedSnapshot(t *testing.T) {
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls := startTestStorageHealth(t, store)
	eventually(t, "the first check", func() bool { return calls.Load() >= 1 })
	before := calls.Load()

	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	volume := t.TempDir()
	blocker := filepath.Join(volume, "databases")
	if err := os.WriteFile(blocker, nil, 0644); err != nil {
		t.Fatal(err)
	}
	snap := sqlitesnap.New(db.SQL(), volume, filepath.Join(blocker, "rwc.db"), time.Hour)
	if _, err := snap.MaybeSnapshot(time.Now()); err == nil {
		t.Fatal("a snapshot under a regular file succeeded")
	}
	eventually(t, "a check after the failed snapshot", func() bool { return calls.Load() > before })
}

// On macOS the drive check hands every look to the remounter, which brings
// the drive back after macOS drops it; elsewhere, and with no switch, it
// does not. The folders here are not under /Volumes, so nothing is run.
func TestStartStorageHealthWiresTheRemounterOnMacOS(t *testing.T) {
	for _, withSwitch := range []bool{true, false} {
		store, err := storage.New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var on func() bool
		if withSwitch {
			on = func() bool { return true }
		}
		ctx, cancel := context.WithCancel(context.Background())
		c, stopped := startStorageHealth(ctx, store, on, func(c *storagehealth.Checker) {
			c.Statfs = func(string) (storagehealth.Volume, error) {
				return storagehealth.Volume{Free: 50 << 30, Total: 100 << 30}, nil
			}
			c.Interval = time.Hour
			c.Logf = func(string, ...any) {}
		})
		want := withSwitch && runtime.GOOS == "darwin"
		if got := c.OnLooked != nil; got != want {
			t.Errorf("switch given %v on %s: remounter wired = %v, want %v", withSwitch, runtime.GOOS, got, want)
		}
		cancel()
		<-stopped
		storagehealth.SetGlobal(nil)
		sqlitesnap.SetFailureHook(nil)
	}
}
