package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// newImportTestRouter wires a handler over throwaway db/storage dirs.
func newImportTestRouter(t *testing.T) (*gin.Engine, *database.DB) {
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

	h := &PhotoHandler{db: db, store: store}
	r := gin.New()
	r.POST("/api/import", h.StartImport)
	r.GET("/api/import/status", h.ImportStatus)
	return r, db
}

func writeTestJPEG(t *testing.T, path string, shade uint8) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{R: shade, G: shade, B: shade, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create(%s) error = %v", path, err)
	}
	defer f.Close()
	if err := jpeg.Encode(f, img, nil); err != nil {
		t.Fatalf("jpeg.Encode error = %v", err)
	}
}

// waitForImport polls the status endpoint until the run finishes.
func waitForImport(t *testing.T, r *gin.Engine) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resp := httptest.NewRecorder()
		r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/import/status", nil))
		var st map[string]any
		if err := json.Unmarshal(resp.Body.Bytes(), &st); err != nil {
			t.Fatalf("status decode error = %v; body=%s", err, resp.Body.String())
		}
		if st["running"] == false && st["done"] == true {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("import did not finish within 15s")
	return nil
}

func startImport(t *testing.T, r *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"path": path})
	req := httptest.NewRequest(http.MethodPost, "/api/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	return resp
}

// TestImportCopiesFolderIntoLibrary is the end-to-end happy path: media under
// the chosen folder lands in the library, non-media is ignored, and — critically
// — the user's source files are left untouched (import copies, never moves).
func TestImportCopiesFolderIntoLibrary(t *testing.T) {
	r, db := newImportTestRouter(t)

	src := t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 10)
	writeTestJPEG(t, filepath.Join(src, "b.jpg"), 20)
	// Nested folders are walked too.
	sub := filepath.Join(src, "2019", "trip")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}
	writeTestJPEG(t, filepath.Join(sub, "c.jpg"), 30)
	if err := os.WriteFile(filepath.Join(src, "video.mp4"), minimalMP4(), 0644); err != nil {
		t.Fatalf("WriteFile(video) error = %v", err)
	}
	// Non-media must be ignored, not failed.
	if err := os.WriteFile(filepath.Join(src, "notes.txt"), []byte("hi"), 0644); err != nil {
		t.Fatalf("WriteFile(notes) error = %v", err)
	}

	if resp := startImport(t, r, src); resp.Code != http.StatusAccepted {
		t.Fatalf("StartImport status = %d, want %d; body=%s",
			resp.Code, http.StatusAccepted, resp.Body.String())
	}

	st := waitForImport(t, r)
	if got, want := st["total"], float64(4); got != want {
		t.Errorf("total = %v, want %v (3 jpg + 1 mp4, txt ignored)", got, want)
	}
	if got, want := st["imported"], float64(4); got != want {
		t.Errorf("imported = %v, want %v; status=%+v", got, want, st)
	}
	if got := st["failed"]; got != float64(0) {
		t.Errorf("failed = %v, want 0; status=%+v", got, st)
	}

	// The user's originals must still be on their drive.
	for _, p := range []string{"a.jpg", "b.jpg", "video.mp4", "2019/trip/c.jpg"} {
		if _, err := os.Stat(filepath.Join(src, p)); err != nil {
			t.Errorf("source file %s missing after import (import must copy, not move): %v", p, err)
		}
	}

	photos, err := db.ListPhotos("", nil, 100)
	if err != nil {
		t.Fatalf("ListPhotos error = %v", err)
	}
	if len(photos) != 4 {
		t.Fatalf("library has %d photos, want 4", len(photos))
	}
	for _, p := range photos {
		if p.DeviceID != importDeviceID {
			t.Errorf("photo %s device = %q, want %q", p.Filename, p.DeviceID, importDeviceID)
		}
		if p.Size == 0 {
			t.Errorf("photo %s stored with size 0", p.Filename)
		}
	}
}

// TestImportSkipsAlreadyImportedFiles covers re-running an import over the same
// folder (e.g. after adding a few new files): existing files dedup by checksum
// instead of piling up duplicates.
func TestImportSkipsAlreadyImportedFiles(t *testing.T) {
	r, _ := newImportTestRouter(t)

	src := t.TempDir()
	writeTestJPEG(t, filepath.Join(src, "a.jpg"), 10)

	if resp := startImport(t, r, src); resp.Code != http.StatusAccepted {
		t.Fatalf("first StartImport status = %d; body=%s", resp.Code, resp.Body.String())
	}
	waitForImport(t, r)

	// Second pass over the same folder plus one new file.
	writeTestJPEG(t, filepath.Join(src, "new.jpg"), 99)
	if resp := startImport(t, r, src); resp.Code != http.StatusAccepted {
		t.Fatalf("second StartImport status = %d; body=%s", resp.Code, resp.Body.String())
	}
	st := waitForImport(t, r)

	if got, want := st["skipped"], float64(1); got != want {
		t.Errorf("skipped = %v, want %v (a.jpg already imported); status=%+v", got, want, st)
	}
	if got, want := st["imported"], float64(1); got != want {
		t.Errorf("imported = %v, want %v (only new.jpg); status=%+v", got, want, st)
	}
}

// TestImportRejectsBadPath keeps the obvious user mistakes as clean 400s.
func TestImportRejectsBadPath(t *testing.T) {
	r, _ := newImportTestRouter(t)

	if resp := startImport(t, r, filepath.Join(t.TempDir(), "nope")); resp.Code != http.StatusBadRequest {
		t.Errorf("missing dir status = %d, want %d", resp.Code, http.StatusBadRequest)
	}
	if resp := startImport(t, r, ""); resp.Code != http.StatusBadRequest {
		t.Errorf("empty path status = %d, want %d", resp.Code, http.StatusBadRequest)
	}

	// A file (not a directory) is also a bad path.
	f := filepath.Join(t.TempDir(), "a.jpg")
	writeTestJPEG(t, f, 10)
	if resp := startImport(t, r, f); resp.Code != http.StatusBadRequest {
		t.Errorf("file-as-path status = %d, want %d", resp.Code, http.StatusBadRequest)
	}
}

// TestImportGeneratesThumbnailsForEveryFile is an integration smoke test that
// imported files come out renderable. It does not by itself reproduce the
// queue-overflow regression (at this scale the worker keeps up either way) —
// TestEnqueueWaitDeliversEveryJob in the thumbnail package covers the drop
// semantics deterministically.
func TestImportGeneratesThumbnailsForEveryFile(t *testing.T) {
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

	// A deliberately tiny queue: with the old non-blocking send this overflows
	// almost immediately and most files end up with no thumbnail.
	worker := thumbnail.NewWorker(store, db, 2)
	worker.Start()

	h := &PhotoHandler{db: db, store: store, thumbWorker: worker}
	r := gin.New()
	r.POST("/api/import", h.StartImport)
	r.GET("/api/import/status", h.ImportStatus)

	src := t.TempDir()
	const n = 25
	for i := 0; i < n; i++ {
		writeTestJPEG(t, filepath.Join(src, fmt.Sprintf("p%02d.jpg", i)), uint8(i*7))
	}

	if resp := startImport(t, r, src); resp.Code != http.StatusAccepted {
		t.Fatalf("StartImport status = %d; body=%s", resp.Code, resp.Body.String())
	}
	st := waitForImport(t, r)
	if got := st["imported"]; got != float64(n) {
		t.Fatalf("imported = %v, want %d; status=%+v", got, n, st)
	}

	// Let the worker drain the queue it was throttled against.
	deadline := time.Now().Add(30 * time.Second)
	var missing []string
	for time.Now().Before(deadline) {
		photos, err := db.ListPhotosWithoutThumb()
		if err != nil {
			t.Fatalf("ListPhotosWithoutThumb error = %v", err)
		}
		missing = missing[:0]
		for _, p := range photos {
			missing = append(missing, p.Filename)
		}
		if len(missing) == 0 {
			return // every imported file got a thumbnail
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%d of %d imported files still have no thumbnail: %v", len(missing), n, missing)
}
