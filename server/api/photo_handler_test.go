package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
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

func TestUploadDetectsVideoFromOctetStreamUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	handler := &PhotoHandler{db: db, store: store}
	router := gin.New()
	router.POST("/api/photos/upload", handler.Upload)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if err := writer.WriteField("filename", "upload.bin"); err != nil {
		t.Fatalf("WriteField(filename) error = %v", err)
	}
	if err := writer.WriteField("asset_id", "asset-video-1"); err != nil {
		t.Fatalf("WriteField(asset_id) error = %v", err)
	}
	if err := writer.WriteField("taken_at", time.Date(2026, 7, 7, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)); err != nil {
		t.Fatalf("WriteField(taken_at) error = %v", err)
	}
	part, err := writer.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="file"; filename="upload.bin"`},
		"Content-Type":        {"application/octet-stream"},
	})
	if err != nil {
		t.Fatalf("CreatePart() error = %v", err)
	}
	if _, err := part.Write(minimalMP4()); err != nil {
		t.Fatalf("Write(file) error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/photos/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body=%s", resp.Code, http.StatusCreated, resp.Body.String())
	}

	var photo model.Photo
	if err := json.Unmarshal(resp.Body.Bytes(), &photo); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !strings.HasPrefix(photo.MimeType, "video/") {
		t.Fatalf("MimeType = %q, want video/*", photo.MimeType)
	}
	if !strings.HasSuffix(strings.ToLower(photo.Filename), ".mp4") {
		t.Fatalf("Filename = %q, want .mp4 suffix", photo.Filename)
	}
	if photo.Size != int64(len(minimalMP4())) {
		t.Fatalf("Size = %d, want %d", photo.Size, len(minimalMP4()))
	}
	wantTakenAt := time.Date(2026, 7, 7, 12, 0, 0, 0, time.UTC)
	if photo.TakenAt == nil || !photo.TakenAt.Equal(wantTakenAt) {
		t.Fatalf("TakenAt = %v, want %v (from form field)", photo.TakenAt, wantTakenAt)
	}

	videoCount, err := db.VideoCount()
	if err != nil {
		t.Fatalf("VideoCount() error = %v", err)
	}
	if videoCount != 1 {
		t.Fatalf("VideoCount() = %d, want 1", videoCount)
	}
	if _, err := store.OriginalPath(photo.ID, ".mp4"); err != nil {
		t.Fatalf("OriginalPath() error = %v", err)
	}
}

func minimalMP4() []byte {
	return []byte{
		0x00, 0x00, 0x00, 0x18,
		'f', 't', 'y', 'p',
		'm', 'p', '4', '2',
		0x00, 0x00, 0x00, 0x00,
		'm', 'p', '4', '2',
		'i', 's', 'o', 'm',
		0x00, 0x00, 0x00, 0x08,
		'm', 'd', 'a', 't',
	}
}
