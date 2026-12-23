//go:build !lite

package api

// Refusing a backup while the data drive cannot take it (移动硬盘状态提醒).
//
// Every upload endpoint asks blockedStorageState before it reads the request
// body or writes anything, and sends every failed read or write of the drive
// through driveFailure, which looks at the drive again at once. A drive that
// is missing, read-only, unwritable or full answers 503 with
// code storage_unavailable and the state, so the phone keeps the item queued
// and retries once the node's status says the drive is fine; a drive that is
// fine but cannot take this one item answers state low_space, which the
// phone records against that item alone.
//
// These are helpers each handler calls, never a route or a middleware (the
// routes are wired elsewhere). Calendar and contacts get no gate: they write
// the main database on the Mac's own disk.

import (
	"errors"
	"io/fs"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
)

const storageUnavailableCode = "storage_unavailable"

// storageRefusalText is the refusal's English error for a state.
func storageRefusalText(state string) string {
	switch state {
	case storagehealth.StateMissing:
		return "storage unavailable: backup drive not mounted"
	case storagehealth.StateReadOnly:
		return "storage unavailable: backup drive is read-only"
	case storagehealth.StateUnwritable:
		return "storage unavailable: backup drive cannot be written"
	case storagehealth.StateFull:
		return "storage unavailable: backup drive is full"
	case storagehealth.StateStuck:
		return "storage unavailable: backup drive is not responding"
	case storagehealth.StateLowSpace:
		return "storage unavailable: not enough space on the backup drive for this item"
	}
	return "storage unavailable"
}

// storageRefusalBody is the 503 body for a state.
func storageRefusalBody(state string) gin.H {
	return gin.H{"error": storageRefusalText(state), "code": storageUnavailableCode, "state": state}
}

// refuseStorage answers 503 storageRefusalBody(state) with extra merged in
// (nil = none).
func refuseStorage(c *gin.Context, state string, extra gin.H) {
	body := storageRefusalBody(state)
	for k, v := range extra {
		body[k] = v
	}
	c.JSON(http.StatusServiceUnavailable, body)
}

// blockedStorageState is what to refuse a backup with before anything is read
// or written: the checker's state when it blocks, else missing when the store
// never found its drive, else "".
func blockedStorageState(store *storage.Storage) string {
	if st := storagehealth.Current().State; storagehealth.Blocking(st) {
		return st
	}
	if store != nil && !store.Available() {
		return storagehealth.StateMissing
	}
	return ""
}

// refuseIfDriveUnusable answers the refusal and reports true when the data
// drive cannot be read now: missing, or stuck in the kernel. A request that
// read a stuck drive would wait as long as the drive does, which on 11-18
// was forever.
func refuseIfDriveUnusable(c *gin.Context) bool {
	if storagehealth.Usable() {
		return false
	}
	refuseStorage(c, storagehealth.Current().State, nil)
	return true
}

// refuseIfStorageBlocked answers the refusal and reports true when the data
// drive cannot take a backup now.
func refuseIfStorageBlocked(c *gin.Context, store *storage.Storage) bool {
	if st := blockedStorageState(store); st != "" {
		refuseStorage(c, st, nil)
		return true
	}
	return false
}

// storageStateAfterWriteFailure is called after a read or write of the data
// drive failed with err: it rechecks the drive at once (storagehealth.Recheck,
// which always looks again after the failure) and returns the recheck's state
// when it blocks; else low_space when err itself is ENOSPC/EDQUOT (this item
// does not fit); else "" (the caller answers as it did before).
func storageStateAfterWriteFailure(err error) string {
	if err == nil {
		return ""
	}
	if st := storagehealth.Recheck().State; storagehealth.Blocking(st) {
		return st
	}
	if st, _ := storagehealth.ClassifyWriteError(err); st == storagehealth.StateFull {
		return storagehealth.StateLowSpace
	}
	return ""
}

// driveFailure answers a failed read or write of the data drive (the staging
// folder, a session's .json or .part, an original, a recording): 503
// storage_unavailable with extra merged in when storageStateAfterWriteFailure
// gives a state, else status with body, exactly as before.
func driveFailure(c *gin.Context, err error, status int, body gin.H, extra gin.H) {
	if st := storageStateAfterWriteFailure(err); st != "" {
		refuseStorage(c, st, extra)
		return
	}
	c.JSON(status, body)
}

// writeSideError is the error to treat as a failed write after copying a
// request body into a file: closeErr, else copyErr when it is a file error
// (*fs.PathError), else nil (the client went away; no recheck).
func writeSideError(copyErr, closeErr error) error {
	if closeErr != nil {
		return closeErr
	}
	var pe *fs.PathError
	if errors.As(copyErr, &pe) {
		return copyErr
	}
	return nil
}

// refuseIfItemWontFit answers 503 low_space when the data drive's free space
// now (storagehealth.FreeNow), less FullBelow, cannot take the bytes still to
// come: size minus what partPath already holds. It never refuses when free
// space is unknown, and it makes no session.
func refuseIfItemWontFit(c *gin.Context, size int64, partPath string) bool {
	free, ok := storagehealth.FreeNow()
	if !ok {
		return false
	}
	need := size
	if fi, err := os.Stat(partPath); err == nil {
		need -= fi.Size()
	}
	if need <= 0 {
		return false
	}
	var room uint64
	if free > storagehealth.FullBelow {
		room = free - storagehealth.FullBelow
	}
	if uint64(need) <= room {
		return false
	}
	refuseStorage(c, storagehealth.StateLowSpace, nil)
	return true
}
