package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/storage"
)

func TestConfigWechatSyncToggle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Redirect config Save to a temp dir so the test never touches real state.
	t.Setenv("RWC_STATE_DIR", t.TempDir())

	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	h := &ConfigHandler{cfg: &config.Config{Port: 18081}, store: store}

	r := gin.New()
	r.PUT("/api/config", h.Update)
	r.GET("/api/config", h.Get)

	// Enable via PUT.
	body := strings.NewReader(`{"wechat_sync_enabled":true}`)
	req := httptest.NewRequest(http.MethodPut, "/api/config", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT code = %d, body %s", rec.Code, rec.Body.String())
	}

	// GET reflects it.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["wechat_sync_enabled"] != true {
		t.Fatalf("wechat_sync_enabled = %v, want true", got["wechat_sync_enabled"])
	}
}

func newConfigNode(t *testing.T) (*gin.Engine, *storage.Storage, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	dir := t.TempDir()
	store, err := storage.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &ConfigHandler{cfg: &config.Config{Port: 18081, DataDir: dir}, store: store}
	r := gin.New()
	r.PUT("/api/config", h.Update)
	r.GET("/api/config", h.Get)
	return r, store, dir
}

func putConfig(r *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestConfigUpdateKeepsTheOldDataDirWhenTheNewOneFails(t *testing.T) {
	r, store, old := newConfigNode(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0644); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"data_dir": filepath.Join(blocker, "x")})
	if rec := putConfig(r, string(body)); rec.Code != http.StatusInternalServerError {
		t.Fatalf("PUT = %d %s, want 500", rec.Code, rec.Body.String())
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["data_dir"] != old {
		t.Errorf("GET data_dir = %v, want the old %s", got["data_dir"], old)
	}
	if store.DataDir() != old || !store.Available() {
		t.Errorf("store = %q available %v, want the old folder, available", store.DataDir(), store.Available())
	}
}

func TestProjectsCanLiveOutsideTheBackupFolder(t *testing.T) {
	r, _, data := newConfigNode(t)
	get := func() map[string]any {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := get(); got["project_root"] != filepath.Join(data, "projects") {
		t.Fatalf("default project_root = %v", got["project_root"])
	}
	if rec := putConfig(r, `{"projects_dir":"projects"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("relative PUT = %d, want 400", rec.Code)
	}
	dir := filepath.Join(t.TempDir(), "rwc", "projects")
	body, _ := json.Marshal(map[string]string{"projects_dir": dir + string(filepath.Separator)})
	if rec := putConfig(r, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body.String())
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("projects dir not made: %v", err)
	}
	if got := get(); got["projects_dir"] != dir || got["project_root"] != dir {
		t.Fatalf("after PUT: projects_dir %v, project_root %v", got["projects_dir"], got["project_root"])
	}
}

func TestConfigUpdateAsksForADriveCheck(t *testing.T) {
	r, store, _ := newConfigNode(t)
	drive := installFakeDrive(t, store, true)
	drive.c.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); drive.c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-stopped })
	deadline := time.Now().Add(2 * time.Second)
	for drive.statfs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	before := drive.statfs.Load()
	if before < 2 {
		t.Fatal("the checker's first check did not run")
	}

	if rec := putConfig(r, `{"secondary_backup_enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body.String())
	}
	deadline = time.Now().Add(2 * time.Second)
	for drive.statfs.Load() == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if drive.statfs.Load() == before {
		t.Fatal("a config change did not make the node look at the drive")
	}
}
