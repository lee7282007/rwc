package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// waitParkedOnLock waits until a goroutine running fn is parked on a
// sync.Mutex, so a test can queue requests behind a session lock in a known
// order without guessing with sleeps.
func waitParkedOnLock(t *testing.T, fn string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	buf := make([]byte, 1<<20)
	for time.Now().Before(deadline) {
		n := runtime.Stack(buf, true)
		for _, g := range strings.Split(string(buf[:n]), "\n\n") {
			if strings.Contains(g, "[sync.Mutex.Lock") && strings.Contains(g, fn) {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("no goroutine in %s parked on a mutex", fn)
}

// stagingLeft lists what is left in the staging folder.
func stagingLeft(t *testing.T, store *storage.Storage) []string {
	t.Helper()
	es, err := os.ReadDir(store.StagingPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

type photoRaceNode struct {
	r     *gin.Engine
	db    *database.DB
	store *storage.Storage
}

func newPhotoRaceNode(t *testing.T) *photoRaceNode {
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
	h := &PhotoHandler{db: db, store: store}
	r := gin.New()
	r.Use(DeviceIdentity())
	r.POST("/api/photos/resumable/init", h.ResumableInit)
	r.PUT("/api/photos/resumable/:id", h.ResumableAppend)
	r.POST("/api/photos/resumable/:id/complete", h.ResumableComplete)
	return &photoRaceNode{r: r, db: db, store: store}
}

func (n *photoRaceNode) do(method, url string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Device-ID", "device-1")
	w := httptest.NewRecorder()
	n.r.ServeHTTP(w, req)
	return w
}

// An init that passed its duplicate check while a complete for the same file
// held the session lock used to write a fresh .json once the complete had
// stored the photo: an orphan nothing would ever finish or delete. Four such
// leftovers were found on the live node.
func TestResumableInitQueuedBehindCompleteLeavesNoOrphanMeta(t *testing.T) {
	n := newPhotoRaceNode(t)
	content := minimalMP4()
	sum := sha256.Sum256(content)
	checksum := hex.EncodeToString(sum[:])
	payload, _ := json.Marshal(map[string]any{"checksum": checksum, "size": len(content), "filename": "a.mp4"})

	var out struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(n.do(http.MethodPost, "/api/photos/resumable/init", payload).Body.Bytes(), &out)
	id := out.UploadID
	if w := n.do(http.MethodPut, "/api/photos/resumable/"+id+"?offset=0", content); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}

	// Queue the complete, then the init, behind the session lock.
	mu := resumableLock(id)
	mu.Lock()
	var wg sync.WaitGroup
	var complete, init *httptest.ResponseRecorder
	wg.Add(2)
	go func() {
		defer wg.Done()
		complete = n.do(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil)
	}()
	waitParkedOnLock(t, "(*PhotoHandler).ResumableComplete")
	go func() { defer wg.Done(); init = n.do(http.MethodPost, "/api/photos/resumable/init", payload) }()
	waitParkedOnLock(t, "(*PhotoHandler).ResumableInit")
	mu.Unlock()
	wg.Wait()

	if complete.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", complete.Code, complete.Body)
	}
	if init.Code != http.StatusOK || !strings.Contains(init.Body.String(), `"duplicate":true`) {
		t.Errorf("init after complete = %d %s, want duplicate", init.Code, init.Body)
	}
	if left := stagingLeft(t, n.store); len(left) != 0 {
		t.Errorf("staging left %v after complete + queued init", left)
	}
}

// A request that took the session lock before a complete and one that comes
// after it must still exclude each other: complete used to drop the lock from
// the table, so the later request got a different mutex for the same id.
func TestResumableCompleteKeepsTheSessionLock(t *testing.T) {
	n := newPhotoRaceNode(t)
	content := minimalMP4()
	sum := sha256.Sum256(content)
	checksum := hex.EncodeToString(sum[:])
	payload, _ := json.Marshal(map[string]any{"checksum": checksum, "size": len(content), "filename": "a.mp4"})
	var out struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(n.do(http.MethodPost, "/api/photos/resumable/init", payload).Body.Bytes(), &out)
	id := out.UploadID
	if w := n.do(http.MethodPut, "/api/photos/resumable/"+id+"?offset=0", content); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}
	before := resumableLock(id)
	if w := n.do(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil); w.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", w.Code, w.Body)
	}
	if after := resumableLock(id); after != before {
		t.Fatal("complete replaced the session lock; a waiter and a new request would not exclude each other")
	}
}

// The same race for recordings: UploadInit also checked for a duplicate only
// before taking the lock.
func TestRecordingInitQueuedBehindCompleteLeavesNoOrphanMeta(t *testing.T) {
	n := newRecNode(t, "owner-1")
	audio := []byte(strings.Repeat("meeting audio ", 100))
	initBody := func() *bytes.Reader {
		b, _ := json.Marshal(map[string]any{
			"checksum": sum(audio), "size": len(audio), "title": "周会", "duration_ms": 90000,
			"recorded_at": "2026-09-24T06:30:00Z", "tz_offset_min": 480,
		})
		return bytes.NewReader(b)
	}
	first := n.do(t, http.MethodPost, "/api/recordings/upload/init", "phone", initBody())
	var s struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(first.Body.Bytes(), &s)
	if w := n.do(t, http.MethodPut, "/api/photos/resumable/"+s.UploadID+"?offset=0", "phone", bytes.NewReader(audio)); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}

	mu := resumableLock(s.UploadID)
	mu.Lock()
	var wg sync.WaitGroup
	var complete, init *httptest.ResponseRecorder
	wg.Add(2)
	go func() {
		defer wg.Done()
		complete = n.do(t, http.MethodPost, "/api/recordings/upload/"+s.UploadID+"/complete", "phone", nil)
	}()
	waitParkedOnLock(t, "(*RecordingHandler).UploadComplete")
	go func() {
		defer wg.Done()
		init = n.do(t, http.MethodPost, "/api/recordings/upload/init", "phone", initBody())
	}()
	waitParkedOnLock(t, "(*RecordingHandler).UploadInit")
	mu.Unlock()
	wg.Wait()

	if complete.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", complete.Code, complete.Body)
	}
	if init.Code != http.StatusOK || !strings.Contains(init.Body.String(), `"duplicate":true`) {
		t.Errorf("init after complete = %d %s, want duplicate", init.Code, init.Body)
	}
	if left := stagingLeft(t, n.store); len(left) != 0 {
		t.Errorf("staging left %v after complete + queued init", left)
	}
	if _, err := os.Stat(filepath.Join(n.store.StagingPath(), s.UploadID+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan meta: %v", err)
	}
}
