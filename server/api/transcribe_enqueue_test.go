package api

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
)

// newTranscribingPhotoRouter serves uploads with a transcriber that is never
// started, so queued jobs stay in the queue to be counted.
func newTranscribingPhotoRouter(t *testing.T) (*gin.Engine, *transcribe.Worker) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	h := &PhotoHandler{db: db, store: store, transcriber: tr}
	r := gin.New()
	r.POST("/api/photos/upload", h.Upload)
	return r, tr
}

func uploadVideo(t *testing.T, r *gin.Engine, assetID string) {
	t.Helper()
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	mw.WriteField("filename", "clip.mp4")
	mw.WriteField("asset_id", assetID)
	part, _ := mw.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="file"; filename="clip.mp4"`},
		"Content-Type":        {"video/mp4"},
	})
	part.Write(minimalMP4())
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/photos/upload", body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Device-ID", "device-1")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}
}

func TestVideoUploadQueuesTranscription(t *testing.T) {
	r, tr := newTranscribingPhotoRouter(t)
	uploadVideo(t, r, "asset-clip")
	if tr.QueueLen() != 1 {
		t.Errorf("QueueLen = %d, want 1", tr.QueueLen())
	}
}

// A Live Photo's motion clip is a second of ambient sound, not worth a pass.
func TestLivePhotoClipIsNotTranscribed(t *testing.T) {
	r, tr := newTranscribingPhotoRouter(t)
	uploadVideo(t, r, "asset-still#live")
	if tr.QueueLen() != 0 {
		t.Errorf("QueueLen = %d, want 0", tr.QueueLen())
	}
}

func TestRecordingUploadQueuesTranscription(t *testing.T) {
	db, _ := database.Open(t.TempDir())
	t.Cleanup(func() { db.Close() })
	store, _ := storage.New(t.TempDir())
	tr := transcribe.NewWorker(db, store, transcribe.Tools{}, 10)
	n := newRecNodeWith(t, "owner-1", tr)
	if w := n.upload(t, "phone", "周会", []byte(strings.Repeat("audio ", 50))); w.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", w.Code, w.Body)
	}
	if tr.QueueLen() != 1 {
		t.Errorf("QueueLen = %d, want 1", tr.QueueLen())
	}
}
