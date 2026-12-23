package api

import (
	"bytes"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/lee7282007/rwc/server/storagehealth"
)

// resetImport clears the one import job's progress, as StartImport does.
func resetImport() {
	gImport.mu.Lock()
	defer gImport.mu.Unlock()
	gImport.running, gImport.path = false, ""
	gImport.total, gImport.imported, gImport.skipped, gImport.failed = 0, 0, 0, 0
	gImport.current, gImport.done, gImport.errMsg, gImport.storageState = "", false, "", ""
}

func importFolder(t *testing.T, files int) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < files; i++ {
		writeTestJPEG(t, filepath.Join(dir, fmt.Sprintf("p%d.jpg", i)), uint8(40*i+10))
	}
	return dir
}

func TestImportStopsWhenTheDriveTurnsReadOnly(t *testing.T) {
	skipChmod(t)
	n := newGateNode(t)
	h := &PhotoHandler{db: n.db, store: n.store}
	folder := importFolder(t, 3)
	n.drive.readOnly.Store(true) // the node still thinks the drive is fine
	lockDir(t, filepath.Join(n.dataDir, "originals"))
	resetImport()
	t.Cleanup(resetImport)

	h.runImport(folder)
	got := gImport.snapshot()
	if got["imported"] != 0 || got["failed"] != 0 {
		t.Errorf("imported %v, failed %v; want 0 and 0 (files not attempted are not failures)", got["imported"], got["failed"])
	}
	if got["storage_state"] != storagehealth.StateReadOnly {
		t.Errorf("storage_state = %v, want read_only", got["storage_state"])
	}
	if got["error"] != "storage unavailable: backup drive is read-only" {
		t.Errorf("error = %v", got["error"])
	}
}

func TestImportStopsBeforeAnyFileWhileTheDriveBlocks(t *testing.T) {
	n := newGateNode(t)
	h := &PhotoHandler{db: n.db, store: n.store}
	folder := importFolder(t, 2)
	n.setReadOnly(true)
	resetImport()
	t.Cleanup(resetImport)

	h.runImport(folder)
	got := gImport.snapshot()
	if got["imported"] != 0 || got["failed"] != 0 || got["storage_state"] != storagehealth.StateReadOnly {
		t.Fatalf("snapshot = %v, want a stop before any file", got)
	}
	if count, _ := n.db.PhotoCount(); count != 0 {
		t.Fatalf("the DB holds %d photos", count)
	}
}

func TestImportStartsWithAClearStorageState(t *testing.T) {
	n := newGateNode(t)
	resetImport()
	t.Cleanup(resetImport)
	gImport.mu.Lock()
	gImport.storageState, gImport.errMsg, gImport.done = storagehealth.StateReadOnly, "storage unavailable: backup drive is read-only", true
	gImport.mu.Unlock()

	folder := importFolder(t, 1)
	if w := n.do(http.MethodPost, "/api/import", bytes.NewReader(jsonOf(map[string]string{"path": folder})), "application/json"); w.Code != http.StatusAccepted {
		t.Fatalf("start = %d %s", w.Code, w.Body.String())
	}
	got := waitForImport(t, n.r)
	if got["storage_state"] != "" || got["error"] != "" {
		t.Fatalf("snapshot = %v, want a clear storage_state and error", got)
	}
	if got["imported"] != float64(1) {
		t.Fatalf("imported = %v, want 1", got["imported"])
	}
}
