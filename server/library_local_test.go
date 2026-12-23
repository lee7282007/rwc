package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

func libraryStatusOf(t *testing.T, lib *libraryRuntime) map[string]any {
	t.Helper()
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	h := newLocalServer(cfg, mcp.Media{}, nil, lib, nil).Handler
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/library/status"))
	var got map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("/library/status = %d %s", rec.Code, rec.Body)
	}
	return got
}

func TestLibraryStatusReportsProgress(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	now := time.Now()
	if err := db.CreatePhoto(&model.Photo{ID: "p", Filename: "p.jpg", MimeType: "image/jpeg", Size: 1, Checksum: "p", DeviceID: "d1", TakenAt: &now}); err != nil {
		t.Fatal(err)
	}
	lib := &libraryRuntime{svc: library.NewService(idx, db, store, "u1")}
	got := libraryStatusOf(t, lib)
	ocr, _ := got["ocr"].(map[string]any)
	if got["ready"] != true || ocr["total"] != float64(1) || ocr["done"] != float64(0) {
		t.Fatalf("status = %v", got)
	}
	waiting, _ := got["waiting"].([]any)
	if len(waiting) != 1 || waiting[0] != "缺少识别工具 rwc-vision" {
		t.Fatalf("waiting = %v, want the missing helper named", got["waiting"])
	}
}

func TestLibraryStatusWithoutIndex(t *testing.T) {
	got := libraryStatusOf(t, nil)
	if got["ready"] != false {
		t.Fatalf("status without an index = %v", got)
	}
}

// The drive unplugged while the node runs: the store's flag stays true, but
// status names the missing drive.
func TestLibraryStatusNamesADriveUnpluggedAtRuntime(t *testing.T) {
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
	if err := os.RemoveAll(store.OriginalsDir()); err != nil {
		t.Fatal(err)
	}
	lib := &libraryRuntime{svc: library.NewService(idx, db, store, "u1"), visionReady: true}
	waiting, _ := libraryStatusOf(t, lib)["waiting"].([]any)
	if len(waiting) != 1 || waiting[0] != "移动硬盘未连接" {
		t.Fatalf("waiting = %v, want the unplugged drive named", waiting)
	}
}

// A progress query that fails is logged; the progress fields stay absent.
func TestLibraryStatusLogsAProgressError(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx.Close() // every progress query now fails
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	got := libraryStatusOf(t, &libraryRuntime{svc: library.NewService(idx, db, store, "u1"), visionReady: true})
	if _, ok := got["ocr"]; ok {
		t.Fatalf("status = %v; want no progress fields when the query fails", got)
	}
	if !strings.Contains(logged.String(), "library: status") {
		t.Fatalf("log = %q; want the progress error logged", logged.String())
	}
}
