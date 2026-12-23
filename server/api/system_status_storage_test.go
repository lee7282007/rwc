package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// systemStatusOf answers GET /api/system/status for store and returns the
// raw body and its storage object.
func systemStatusOf(t *testing.T, store *storage.Storage) (raw string, body, st map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	sh := &SystemHandler{db: db, store: store, thumbWorker: thumbnail.NewWorker(store, db, 10)}
	r := gin.New()
	r.GET("/api/system/status", sh.Status)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	st, ok := body["storage"].(map[string]any)
	if !ok {
		t.Fatalf("storage = %#v, want an object", body["storage"])
	}
	return w.Body.String(), body, st
}

func newStatusStore(t *testing.T) (*storage.Storage, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "rwc")
	store, err := storage.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return store, dir
}

func TestSystemStatusSaysTheDriveIsUnknownBeforeAnyCheck(t *testing.T) {
	storagehealth.SetGlobal(nil)
	store, _ := newStatusStore(t)
	_, body, st := systemStatusOf(t, store)
	if st["state"] != storagehealth.StateUnknown {
		t.Errorf("storage.state = %v, want unknown", st["state"])
	}
	if body["storage_available"] != true {
		t.Errorf("storage_available = %v, want true", body["storage_available"])
	}
	for _, key := range []string{"since", "checked_at", "error", "secondary_state"} {
		if _, ok := st[key]; ok {
			t.Errorf("storage.%s present before any check: %v", key, st)
		}
	}
}

func TestSystemStatusReportsAReadOnlyDrive(t *testing.T) {
	store, dir := newStatusStore(t)
	drive := installFakeDrive(t, store, false)
	drive.readOnly.Store(true)
	drive.c.Check(true)

	raw, body, st := systemStatusOf(t, store)
	if st["state"] != storagehealth.StateReadOnly || body["storage_available"] != false {
		t.Fatalf("storage = %v, storage_available = %v; want read_only and false", st, body["storage_available"])
	}
	if _, ok := st["error"]; ok {
		t.Errorf("storage.error on read_only: %v", st)
	}
	if st["free_bytes"] != float64(drive.free.Load()) {
		t.Errorf("free_bytes = %v, want %d", st["free_bytes"], drive.free.Load())
	}
	for _, key := range []string{"since", "checked_at"} {
		if _, ok := st[key]; !ok {
			t.Errorf("storage.%s missing: %v", key, st)
		}
	}
	if strings.Contains(raw, dir) || strings.Contains(raw, "rwc") {
		t.Errorf("the public status names the data folder: %s", raw)
	}
}

func TestSystemStatusKeepsStorageAvailableOnLowSpace(t *testing.T) {
	store, _ := newStatusStore(t)
	drive := installFakeDrive(t, store, false)
	drive.free.Store(3 << 29) // 1.5 GiB
	drive.c.Check(true)
	_, body, st := systemStatusOf(t, store)
	if st["state"] != storagehealth.StateLowSpace || body["storage_available"] != true {
		t.Fatalf("storage = %v, storage_available = %v; want low_space and true", st, body["storage_available"])
	}
}

func TestSystemStatusReportsTheSecondaryState(t *testing.T) {
	store, _ := newStatusStore(t)
	store.SetSecondaryBackup(t.TempDir(), true, storage.SecondaryModeIdle)
	drive := installFakeDrive(t, store, true)
	drive.secReadOnly.Store(true)
	drive.c.Check(true)
	_, body, st := systemStatusOf(t, store)
	if st["state"] != storagehealth.StateOK || st["secondary_state"] != storagehealth.StateReadOnly {
		t.Fatalf("storage = %v, want ok with secondary read_only", st)
	}
	if body["storage_available"] != true {
		t.Errorf("storage_available = %v with only the secondary blocked, want true", body["storage_available"])
	}
}
