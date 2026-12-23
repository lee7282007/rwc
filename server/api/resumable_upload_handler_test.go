package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

func newResumableTestRouter(t *testing.T) (*gin.Engine, *database.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	handler := &PhotoHandler{db: db, store: store}
	router := gin.New()
	router.POST("/api/photos/resumable/init", handler.ResumableInit)
	router.GET("/api/photos/resumable/:id", handler.ResumableStatus)
	router.PUT("/api/photos/resumable/:id", handler.ResumableAppend)
	router.POST("/api/photos/resumable/:id/complete", handler.ResumableComplete)
	return router, db
}

func resumableInit(t *testing.T, router *gin.Engine, payload map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/photos/resumable/init", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("init status = %d, body=%s", resp.Code, resp.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatalf("init unmarshal: %v", err)
	}
	return out
}

func resumableAppend(t *testing.T, router *gin.Engine, id string, offset int, chunk []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(
		http.MethodPut,
		fmt.Sprintf("/api/photos/resumable/%s?offset=%d", id, offset),
		bytes.NewReader(chunk),
	)
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	return resp
}

func TestResumableUploadLifecycle(t *testing.T) {
	router, db := newResumableTestRouter(t)

	content := minimalMP4()
	sum := sha256.Sum256(content)
	checksum := hex.EncodeToString(sum[:])
	takenAt := time.Date(2026, 7, 8, 9, 0, 0, 0, time.UTC)

	initPayload := map[string]any{
		"checksum": checksum,
		"size":     len(content),
		"filename": "IMG_0042.mp4",
		"asset_id": "asset-video-42",
		"taken_at": takenAt.Format(time.RFC3339),
	}

	out := resumableInit(t, router, initPayload)
	id, _ := out["upload_id"].(string)
	if id == "" {
		t.Fatalf("init returned no upload_id: %v", out)
	}
	if out["offset"].(float64) != 0 {
		t.Fatalf("fresh session offset = %v, want 0", out["offset"])
	}

	// Append first chunk.
	split := len(content) / 2
	if resp := resumableAppend(t, router, id, 0, content[:split]); resp.Code != http.StatusOK {
		t.Fatalf("append#1 status = %d body=%s", resp.Code, resp.Body.String())
	}

	// Re-init simulates an app restart: it must report the received offset.
	out = resumableInit(t, router, initPayload)
	if got := int(out["offset"].(float64)); got != split {
		t.Fatalf("resumed offset = %d, want %d", got, split)
	}

	// Appending at a stale offset must 409 and report the server offset.
	resp := resumableAppend(t, router, id, 0, content[:split])
	if resp.Code != http.StatusConflict {
		t.Fatalf("stale append status = %d, want 409", resp.Code)
	}
	var conflict map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("conflict unmarshal: %v", err)
	}
	if got := int(conflict["offset"].(float64)); got != split {
		t.Fatalf("conflict offset = %d, want %d", got, split)
	}

	// Append the rest and complete.
	if resp := resumableAppend(t, router, id, split, content[split:]); resp.Code != http.StatusOK {
		t.Fatalf("append#2 status = %d body=%s", resp.Code, resp.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil)
	req.Header.Set("X-Device-ID", "device-1")
	resp = httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("complete status = %d body=%s", resp.Code, resp.Body.String())
	}
	var photo model.Photo
	if err := json.Unmarshal(resp.Body.Bytes(), &photo); err != nil {
		t.Fatalf("photo unmarshal: %v", err)
	}
	if photo.Checksum != checksum {
		t.Fatalf("Checksum = %q, want %q", photo.Checksum, checksum)
	}
	if !strings.HasPrefix(photo.MimeType, "video/") {
		t.Fatalf("MimeType = %q, want video/*", photo.MimeType)
	}
	if photo.ClientAssetID != "asset-video-42" {
		t.Fatalf("ClientAssetID = %q", photo.ClientAssetID)
	}
	if photo.TakenAt == nil || !photo.TakenAt.Equal(takenAt) {
		t.Fatalf("TakenAt = %v, want %v", photo.TakenAt, takenAt)
	}

	count, err := db.VideoCount()
	if err != nil || count != 1 {
		t.Fatalf("VideoCount = %d err=%v, want 1", count, err)
	}

	// A fresh init for the same content must now short-circuit as duplicate.
	out = resumableInit(t, router, initPayload)
	if dup, _ := out["duplicate"].(bool); !dup {
		t.Fatalf("re-init after complete = %v, want duplicate=true", out)
	}
}

func TestResumableCompleteRejectsChecksumMismatch(t *testing.T) {
	router, _ := newResumableTestRouter(t)

	content := []byte("not the promised bytes")
	initPayload := map[string]any{
		"checksum": strings.Repeat("ab", 32),
		"size":     len(content),
		"filename": "clip.mp4",
		"asset_id": "asset-bad",
	}
	out := resumableInit(t, router, initPayload)
	id := out["upload_id"].(string)

	if resp := resumableAppend(t, router, id, 0, content); resp.Code != http.StatusOK {
		t.Fatalf("append status = %d", resp.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil)
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("complete status = %d, want 422; body=%s", resp.Code, resp.Body.String())
	}

	// The corrupt session must be discarded so the client restarts from 0.
	out = resumableInit(t, router, initPayload)
	if got := int(out["offset"].(float64)); got != 0 {
		t.Fatalf("offset after failed complete = %d, want 0", got)
	}
}
