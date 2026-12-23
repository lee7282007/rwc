//go:build !lite

package main

import (
	"context"
	"sync"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
)

// startStorageHealth watches the data folder and the secondary mirror folder
// (移动硬盘状态提醒): at once, then every minute, and right after any failed
// write (uploads, the drive snapshots, the mirror). /api/system/status,
// /library/status and the upload endpoints read it. On macOS, with
// autoRemount not nil, every look also goes to a Remounter, which brings a
// drive macOS dropped back while autoRemount() (the auto_remount_drive
// switch) says so. tune, when not nil, may set the checker's fields before
// it starts (tests: a fake Statfs, a long Interval). stopped is closed when
// the checker's Run (and the remounter's Loop) return.
func startStorageHealth(ctx context.Context, store *storage.Storage, autoRemount func() bool,
	tune func(*storagehealth.Checker)) (c *storagehealth.Checker, stopped <-chan struct{}) {
	c = storagehealth.New(store.DataDir, func() string {
		dir, enabled, _, _ := store.SecondaryStatus()
		if !enabled {
			return ""
		}
		return dir
	})
	// A store that started without its drive becomes usable once it is back.
	c.OnDataOK = func() { store.Reattach() }
	var remounter *storagehealth.Remounter
	if autoRemount != nil {
		if remounter = storagehealth.NewRemounter(autoRemount, c.CheckSoon); remounter != nil {
			c.OnLooked = remounter.Notify
		}
	}
	if tune != nil {
		tune(c)
	}
	storagehealth.SetGlobal(c)
	sqlitesnap.SetFailureHook(storagehealth.CheckSoon)
	store.SetSecondaryHealth(storagehealth.CheckSoon,
		func() bool { return storagehealth.Blocking(c.Status().SecondaryState) })
	var wg sync.WaitGroup
	if remounter != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			remounter.Loop(ctx)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.Run(ctx)
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	return c, done
}

// withStorageWaiting appends the data drive's reason (WaitingReason) to a
// /library/status payload's "waiting", unless that exact reason is there
// already (移动硬盘未连接 is also added by the library and faces); a missing
// or nil list becomes []string.
func withStorageWaiting(payload map[string]any, st model.StorageHealth) map[string]any {
	waiting, _ := payload["waiting"].([]string)
	if reason := storagehealth.WaitingReason(st.State); reason != "" {
		seen := false
		for _, w := range waiting {
			if w == reason {
				seen = true
				break
			}
		}
		if !seen {
			waiting = append(waiting, reason)
		}
	}
	if waiting == nil {
		waiting = []string{}
	}
	payload["waiting"] = waiting
	return payload
}
