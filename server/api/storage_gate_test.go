package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
)

// fakeDrive is the drive check with a fake volume the test can change.
type fakeDrive struct {
	c           *storagehealth.Checker
	readOnly    atomic.Bool // the data folder's volume
	secReadOnly atomic.Bool // the secondary folder's volume
	free, total atomic.Uint64
	probeErr    atomic.Pointer[error]
	statfs      atomic.Int64
	probes      atomic.Int64
}

// installFakeDrive makes a checker over store's folders with a fake statfs
// (100 GiB, 50 GiB free) and probe, checks once and makes it the global one
// until the test ends.
func installFakeDrive(t *testing.T, store *storage.Storage, withSecondary bool) *fakeDrive {
	t.Helper()
	d := &fakeDrive{}
	d.free.Store(50 << 30)
	d.total.Store(100 << 30)
	var secondary func() string
	if withSecondary {
		secondary = func() string {
			dir, enabled, _, _ := store.SecondaryStatus()
			if !enabled {
				return ""
			}
			return dir
		}
	}
	c := storagehealth.New(store.DataDir, secondary)
	c.Statfs = func(path string) (storagehealth.Volume, error) {
		d.statfs.Add(1)
		ro := d.readOnly.Load()
		if path != store.DataDir() {
			ro = d.secReadOnly.Load()
		}
		return storagehealth.Volume{ReadOnly: ro, Free: d.free.Load(), Total: d.total.Load()}, nil
	}
	c.Probe = func(string) error {
		d.probes.Add(1)
		if p := d.probeErr.Load(); p != nil {
			return *p
		}
		return nil
	}
	c.Logf = func(string, ...any) {}
	d.c = c
	c.Check(true)
	storagehealth.SetGlobal(c)
	t.Cleanup(func() { storagehealth.SetGlobal(nil) })
	return d
}

// gateNode serves the upload routes over a data folder of its own.
type gateNode struct {
	r       *gin.Engine
	db      *database.DB
	store   *storage.Storage
	dataDir string
	drive   *fakeDrive
}

func newGateNodeAt(t *testing.T, dataDir string, withDrive bool) *gateNode {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ph := &PhotoHandler{db: db, store: store}
	rh := &RecordingHandler{db: db, store: store, cfg: &config.Config{UserID: "owner-1"}}
	r := gin.New()
	r.Use(DeviceIdentity())
	r.POST("/api/photos/upload", ph.Upload)
	r.POST("/api/photos/resumable/init", ph.ResumableInit)
	r.PUT("/api/photos/resumable/:id", ph.ResumableAppend)
	r.POST("/api/photos/resumable/:id/complete", ph.ResumableComplete)
	r.POST("/api/recordings/upload/init", rh.UploadInit)
	r.POST("/api/recordings/upload/:id/complete", rh.UploadComplete)
	r.POST("/api/import", ph.StartImport)
	r.GET("/api/import/status", ph.ImportStatus)
	n := &gateNode{r: r, db: db, store: store, dataDir: dataDir}
	if withDrive {
		n.drive = installFakeDrive(t, store, false)
	}
	return n
}

func newGateNode(t *testing.T) *gateNode {
	return newGateNodeAt(t, filepath.Join(t.TempDir(), "rwc"), true)
}

func (n *gateNode) do(method, url string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, body)
	req.Header.Set("X-Device-ID", "device-1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	n.r.ServeHTTP(w, req)
	return w
}

// setReadOnly turns the fake volume read-only (or back) and stores a check.
func (n *gateNode) setReadOnly(ro bool) {
	n.drive.readOnly.Store(ro)
	n.drive.c.Check(true)
}

func bodyOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %d %q: %v", w.Code, w.Body.String(), err)
	}
	return out
}

func wantRefusal(t *testing.T, w *httptest.ResponseRecorder, state string) map[string]any {
	t.Helper()
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d %s, want 503", w.Code, w.Body.String())
	}
	out := bodyOf(t, w)
	if out["code"] != storageUnavailableCode || out["state"] != state {
		t.Fatalf("refusal = %v, want code %s state %s", out, storageUnavailableCode, state)
	}
	return out
}

// watchedBody records whether a handler read the request body.
type watchedBody struct {
	r    io.Reader
	read atomic.Bool
}

func (b *watchedBody) Read(p []byte) (int, error) {
	b.read.Store(true)
	return b.r.Read(p)
}

func jpegBytes(t *testing.T, shade uint8) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "p.jpg")
	writeTestJPEG(t, path, shade)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func multipartPhoto(t *testing.T, content []byte) ([]byte, string) {
	t.Helper()
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	w.WriteField("filename", "IMG_0001.jpg")
	w.WriteField("taken_at", "2026-07-07T12:00:00Z")
	part, err := w.CreateFormFile("file", "IMG_0001.jpg")
	if err != nil {
		t.Fatal(err)
	}
	part.Write(content)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), w.FormDataContentType()
}

func jsonOf(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && path != dir {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func TestUploadsAreRefusedWhileTheDriveIsReadOnly(t *testing.T) {
	n := newGateNode(t)
	n.setReadOnly(true)
	id := strings.Repeat("a", 64)
	folder := t.TempDir()
	writeTestJPEG(t, filepath.Join(folder, "a.jpg"), 10)
	upload, uploadType := multipartPhoto(t, jpegBytes(t, 20))

	for _, tc := range []struct {
		name, method, url, contentType string
		body                           []byte
		unread                         bool
	}{
		{"multipart upload", http.MethodPost, "/api/photos/upload", uploadType, upload, true},
		{"resumable init", http.MethodPost, "/api/photos/resumable/init", "application/json",
			jsonOf(map[string]any{"checksum": "abc", "size": 10}), false},
		{"append", http.MethodPut, "/api/photos/resumable/" + id + "?offset=0", "", []byte("0123456789"), true},
		{"complete", http.MethodPost, "/api/photos/resumable/" + id + "/complete", "", nil, false},
		{"recording init", http.MethodPost, "/api/recordings/upload/init", "application/json",
			jsonOf(map[string]any{"checksum": "abc", "size": 10, "recorded_at": "2026-09-24T06:30:00Z"}), false},
		{"recording complete", http.MethodPost, "/api/recordings/upload/" + id + "/complete", "", nil, false},
		{"import", http.MethodPost, "/api/import", "application/json", jsonOf(map[string]string{"path": folder}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &watchedBody{r: bytes.NewReader(tc.body)}
			wantRefusal(t, n.do(tc.method, tc.url, body, tc.contentType), storagehealth.StateReadOnly)
			if tc.unread && body.read.Load() {
				t.Error("the request body was read before the refusal")
			}
		})
	}
	if got := entries(t, filepath.Join(n.dataDir, "originals")); len(got) != 0 {
		t.Errorf("originals/ holds %v", got)
	}
	if _, err := os.Stat(filepath.Join(n.dataDir, ".uploads")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".uploads exists (stat err = %v)", err)
	}
	if count, _ := n.db.PhotoCount(); count != 0 {
		t.Errorf("the DB holds %d photos", count)
	}
}

func TestUploadIsRefusedAsMissingWhenTheStoreNeverFoundItsDrive(t *testing.T) {
	storagehealth.SetGlobal(nil)
	drive := filepath.Join(t.TempDir(), "drive")
	if err := os.WriteFile(drive, []byte("placeholder"), 0644); err != nil {
		t.Fatal(err)
	}
	n := newGateNodeAt(t, filepath.Join(drive, "rwc"), false)
	upload, uploadType := multipartPhoto(t, jpegBytes(t, 20))
	out := wantRefusal(t, n.do(http.MethodPost, "/api/photos/upload", bytes.NewReader(upload), uploadType), storagehealth.StateMissing)
	if out["error"] != "storage unavailable: backup drive not mounted" {
		t.Errorf("error = %q", out["error"])
	}
}

// stageResumable opens a session for content and sends its first n bytes.
func (n *gateNode) stageResumable(t *testing.T, content []byte, sent int) (id, checksum string) {
	t.Helper()
	checksum = sum(content)
	w := n.do(http.MethodPost, "/api/photos/resumable/init", bytes.NewReader(jsonOf(map[string]any{
		"checksum": checksum, "size": len(content), "filename": "IMG_0042.mp4", "taken_at": "2026-07-08T09:00:00Z",
	})), "application/json")
	if w.Code != http.StatusOK {
		t.Fatalf("init = %d %s", w.Code, w.Body.String())
	}
	id, _ = bodyOf(t, w)["upload_id"].(string)
	if sent > 0 {
		if w := n.do(http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=0", id), bytes.NewReader(content[:sent]), ""); w.Code != http.StatusOK {
			t.Fatalf("append = %d %s", w.Code, w.Body.String())
		}
	}
	return id, checksum
}

func TestResumableCompleteKeepsTheStagedFilesWhenRefused(t *testing.T) {
	n := newGateNode(t)
	content := minimalMP4()
	id, _ := n.stageResumable(t, content, len(content))
	part := filepath.Join(n.dataDir, ".uploads", id+".part")
	meta := filepath.Join(n.dataDir, ".uploads", id+".json")

	n.setReadOnly(true)
	wantRefusal(t, n.do(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil, ""), storagehealth.StateReadOnly)
	for _, p := range []string{part, meta} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s gone after a refused complete: %v", filepath.Base(p), err)
		}
	}

	n.setReadOnly(false)
	if w := n.do(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil, ""); w.Code != http.StatusCreated {
		t.Fatalf("complete on a fine drive = %d %s, want 201", w.Code, w.Body.String())
	}
}

func skipChmod(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not stop writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
}

// lockDir makes dir 0555 until the test ends.
func lockDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0755) })
}

func TestAFailedSaveAnswers503WhenTheDriveTurnedReadOnly(t *testing.T) {
	skipChmod(t)
	n := newGateNode(t)
	n.drive.readOnly.Store(true) // no Check: the node still thinks the drive is fine
	lockDir(t, filepath.Join(n.dataDir, "originals"))
	upload, uploadType := multipartPhoto(t, jpegBytes(t, 20))
	wantRefusal(t, n.do(http.MethodPost, "/api/photos/upload", bytes.NewReader(upload), uploadType), storagehealth.StateReadOnly)
	if st := storagehealth.Current().State; st != storagehealth.StateReadOnly {
		t.Fatalf("Current() = %q after the failed save, want read_only (the recheck ran)", st)
	}
}

func TestAFailedSaveStays500WhenTheDriveIsFine(t *testing.T) {
	skipChmod(t)
	n := newGateNode(t)
	lockDir(t, filepath.Join(n.dataDir, "originals"))
	probes := n.drive.probes.Load()
	upload, uploadType := multipartPhoto(t, jpegBytes(t, 20))
	w := n.do(http.MethodPost, "/api/photos/upload", bytes.NewReader(upload), uploadType)
	if w.Code != http.StatusInternalServerError || bodyOf(t, w)["error"] != "save failed" {
		t.Fatalf("upload = %d %s, want 500 save failed", w.Code, w.Body.String())
	}
	if got := n.drive.probes.Load(); got != probes+1 {
		t.Fatalf("probes = %d, want %d (one recheck)", got, probes+1)
	}
}

func TestAnUnpluggedDriveMidUploadIsRefusedAsMissing(t *testing.T) {
	n := newGateNode(t)
	content := minimalMP4()
	id, _ := n.stageResumable(t, content, 10)
	if err := os.Rename(n.dataDir, n.dataDir+"-gone"); err != nil {
		t.Fatal(err)
	}
	if st := storagehealth.Current().State; st != storagehealth.StateOK {
		t.Fatalf("Current() = %q right after the unplug, want ok (nothing looked yet)", st)
	}
	out := wantRefusal(t, n.do(http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=10", id), bytes.NewReader(content[10:]), ""), storagehealth.StateMissing)
	if _, ok := out["offset"]; ok {
		t.Errorf("refusal before the part file was opened carries an offset: %v", out)
	}
	if st := storagehealth.Current().State; st != storagehealth.StateMissing {
		t.Fatalf("Current() = %q, want missing (the recheck ran)", st)
	}
	wantRefusal(t, n.do(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil, ""), storagehealth.StateMissing)
}

// failAfter writes its first left bytes to w, then fails like a volume that
// turned read-only.
type failAfter struct {
	w    io.WriteCloser
	left int
}

func (f *failAfter) Write(p []byte) (int, error) {
	if len(p) <= f.left {
		f.left -= len(p)
		return f.w.Write(p)
	}
	n, _ := f.w.Write(p[:f.left])
	f.left = 0
	return n, &fs.PathError{Op: "write", Path: "x.part", Err: syscall.EROFS}
}

func (f *failAfter) Close() error { return f.w.Close() }

func TestAWriteThatFailsMidAppendIs503WithTheOffset(t *testing.T) {
	n := newGateNode(t)
	content := bytes.Repeat([]byte("x"), 100)
	id, _ := n.stageResumable(t, content, 0)
	orig := openPartForAppend
	openPartForAppend = func(path string) (io.WriteCloser, error) {
		w, err := orig(path)
		if err != nil {
			return nil, err
		}
		return &failAfter{w: w, left: 10}, nil
	}
	t.Cleanup(func() { openPartForAppend = orig })
	n.drive.readOnly.Store(true)

	out := wantRefusal(t, n.do(http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=0", id), bytes.NewReader(content), ""), storagehealth.StateReadOnly)
	if out["offset"] != float64(10) {
		t.Fatalf("offset = %v, want 10", out["offset"])
	}
	if fi, err := os.Stat(filepath.Join(n.dataDir, ".uploads", id+".part")); err != nil || fi.Size() != 10 {
		t.Fatalf("part file = %v, %v; want 10 bytes", fi, err)
	}
}

func TestAnUnknownSessionStays404WhenTheDriveIsFine(t *testing.T) {
	n := newGateNode(t)
	w := n.do(http.MethodPut, "/api/photos/resumable/"+strings.Repeat("b", 64)+"?offset=0", bytes.NewReader([]byte("x")), "")
	if w.Code != http.StatusNotFound || bodyOf(t, w)["error"] != "unknown upload session" {
		t.Fatalf("append for no session = %d %s, want 404", w.Code, w.Body.String())
	}
	if st := storagehealth.Current().State; st != storagehealth.StateOK {
		t.Fatalf("Current() = %q, want ok", st)
	}
}

// stagePart puts a part file of size bytes where session id keeps its bytes.
func stagePart(t *testing.T, store *storage.Storage, id string, size int64) {
	t.Helper()
	dir, err := store.StagingDir()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, id+".part"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

func TestResumableInitRefusesAnItemThatWillNotFit(t *testing.T) {
	n := newGateNode(t)
	n.drive.free.Store(1<<30 + 10<<20)
	init := func(checksum string, size int) *httptest.ResponseRecorder {
		return n.do(http.MethodPost, "/api/photos/resumable/init",
			bytes.NewReader(jsonOf(map[string]any{"checksum": checksum, "size": size})), "application/json")
	}

	wantRefusal(t, init("c1", 20<<20), storagehealth.StateLowSpace)
	if _, err := os.Stat(filepath.Join(n.dataDir, ".uploads", resumableUploadID("device-1", "c1")+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused init wrote its session (stat err = %v)", err)
	}
	if w := init("c2", 5<<20); w.Code != http.StatusOK {
		t.Fatalf("init of an item that fits = %d %s", w.Code, w.Body.String())
	}
	stagePart(t, n.store, resumableUploadID("device-1", "c3"), 15<<20)
	if w := init("c3", 20<<20); w.Code != http.StatusOK {
		t.Fatalf("init whose remaining bytes fit = %d %s", w.Code, w.Body.String())
	}
}

func TestRecordingInitRefusesAnItemThatWillNotFit(t *testing.T) {
	n := newGateNode(t)
	n.drive.free.Store(1<<30 + 10<<20)
	init := func(checksum string, size int) *httptest.ResponseRecorder {
		return n.do(http.MethodPost, "/api/recordings/upload/init", bytes.NewReader(jsonOf(map[string]any{
			"checksum": checksum, "size": size, "title": "周会", "recorded_at": "2026-09-24T06:30:00Z",
		})), "application/json")
	}
	wantRefusal(t, init("c1", 20<<20), storagehealth.StateLowSpace)
	if _, err := os.Stat(filepath.Join(n.dataDir, ".uploads", resumableUploadID("device-1", "recording\x00c1")+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused init wrote its session (stat err = %v)", err)
	}
	if w := init("c2", 5<<20); w.Code != http.StatusOK {
		t.Fatalf("init of a recording that fits = %d %s", w.Code, w.Body.String())
	}
	stagePart(t, n.store, resumableUploadID("device-1", "recording\x00c3"), 15<<20)
	if w := init("c3", 20<<20); w.Code != http.StatusOK {
		t.Fatalf("init whose remaining bytes fit = %d %s", w.Code, w.Body.String())
	}
}

func TestAFullWriteIsRefusedAsLowSpaceForThatItem(t *testing.T) {
	n := newGateNode(t)
	enospc := &fs.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
	if st := storageStateAfterWriteFailure(enospc); st != storagehealth.StateLowSpace {
		t.Fatalf("ENOSPC on a fine drive = %q, want low_space", st)
	}
	n.drive.readOnly.Store(true)
	if st := storageStateAfterWriteFailure(enospc); st != storagehealth.StateReadOnly {
		t.Fatalf("ENOSPC on a read-only drive = %q, want read_only", st)
	}
	n.drive.readOnly.Store(false)
	if st := storageStateAfterWriteFailure(errors.New("x")); st != "" {
		t.Fatalf("another error on a fine drive = %q, want none", st)
	}
}

// brokenBody hands over some bytes, then fails like a client that went away.
type brokenBody struct{ sent bool }

func (b *brokenBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, "0123456789"), nil
	}
	return 0, errors.New("client went away")
}

func TestAClientThatGoesAwayDoesNotRecheckTheDrive(t *testing.T) {
	n := newGateNode(t)
	id, _ := n.stageResumable(t, bytes.Repeat([]byte("x"), 100), 0)
	statfs, probes := n.drive.statfs.Load(), n.drive.probes.Load()
	w := n.do(http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=0", id), &brokenBody{}, "")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("append = %d %s, want 500", w.Code, w.Body.String())
	}
	if out := bodyOf(t, w); out["offset"] != float64(10) || out["code"] != nil {
		t.Fatalf("append body = %v, want offset 10 and no refusal code", out)
	}
	if n.drive.statfs.Load() != statfs || n.drive.probes.Load() != probes {
		t.Fatal("a client that went away made the node look at the drive")
	}
}

func TestStorageRefusalTexts(t *testing.T) {
	for state, want := range map[string]string{
		storagehealth.StateMissing:    "storage unavailable: backup drive not mounted",
		storagehealth.StateReadOnly:   "storage unavailable: backup drive is read-only",
		storagehealth.StateUnwritable: "storage unavailable: backup drive cannot be written",
		storagehealth.StateFull:       "storage unavailable: backup drive is full",
		storagehealth.StateLowSpace:   "storage unavailable: not enough space on the backup drive for this item",
	} {
		body := storageRefusalBody(state)
		if body["error"] != want || body["code"] != storageUnavailableCode || body["state"] != state {
			t.Errorf("storageRefusalBody(%q) = %v", state, body)
		}
	}
}
