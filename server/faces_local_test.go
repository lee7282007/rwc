package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
	"github.com/lee7282007/rwc/server/wechat"
)

// faceNodeFixture is a node for the faces runtime tests: its state dir
// (RWC_STATE_DIR, via mainDBFixture), the main DB with photo p1, a data
// dir with storage, and a PATH without rwc-vision.
func faceNodeFixture(t *testing.T) (*config.Config, *database.DB, *storage.Storage) {
	t.Helper()
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	t.Setenv("PATH", t.TempDir())
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, db, store
}

// startTestFaces starts the faces runtime as main does, stopped at cleanup.
func startTestFaces(t *testing.T, cfg *config.Config, db *database.DB, store *storage.Storage) *facesRuntime {
	t.Helper()
	rt := startFaces(context.Background(), cfg, db, store, nil, nil, nil)
	if rt == nil {
		t.Fatal("startFaces returned no runtime")
	}
	t.Cleanup(rt.Stop)
	return rt
}

// facePatternEmbedding is the self-test pattern's reference embedding.
func facePatternEmbedding(t *testing.T) []float32 {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("faces", "auraface_pattern_ref.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Embedding []float32 `json:"embedding"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil || len(ref.Embedding) != faces.EmbeddingDim {
		t.Fatalf("pattern reference: %d values, %v", len(ref.Embedding), err)
	}
	vision.Normalize(ref.Embedding)
	return ref.Embedding
}

// installFakeFaceHelper makes PATH a fresh dir holding a rwc-vision
// script and, withModel, an AuraFace-v1.mlmodelc folder beside it. Its
// self-test prints selfTest; faces finds one face, embedded as face, in
// every image it is given.
func installFakeFaceHelper(t *testing.T, selfTest, face []float32, withModel bool) {
	t.Helper()
	b64 := func(v []float32) string { return base64.StdEncoding.EncodeToString(vision.EncodeHalf(v)) }
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1" in
faces-selftest)
  echo '{"ok":true,"error":null,"model":"auraface-v1","align_ok":true,"norm":9.32,"embedding":"` + b64(selfTest) + `"}'
  ;;
faces)
  shift 3
  for p in "$@"; do
    echo '{"path":"'"$p"'","ok":true,"error":null,"width":1080,"height":810,"engine":"apple-vision-r3","model":"auraface-v1","faces":[{"x":0.41,"y":0.22,"w":0.12,"h":0.16,"confidence":0.99,"quality":0.52,"roll":-3.1,"yaw":8.4,"pitch":-2,"landmarks":[[0.44,0.27],[0.5,0.27],[0.47,0.31],[0.45,0.34],[0.49,0.34]],"norm":20.1,"embedding":"` + b64(face) + `"}]}'
  done
  ;;
*)
  exit 2
  ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "rwc-vision"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if withModel {
		if err := os.MkdirAll(filepath.Join(dir, vision.FaceModelName), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

// addTestPreview writes a photo's 1080 preview into the data dir.
func addTestPreview(t *testing.T, store *storage.Storage, id string) {
	t.Helper()
	if err := os.WriteFile(store.ThumbnailPath(id, "preview"), []byte("\xff\xd8\xff\xe0preview"), 0644); err != nil {
		t.Fatal(err)
	}
}

// faceIndexCount runs a count query on a face index file, read-only, beside
// whatever connection the node holds.
func faceIndexCount(t *testing.T, path, query string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("%s on %s: %v", query, filepath.Base(path), err)
	}
	return n
}

// driveCopyWithFaces writes a face index holding photo p1 with one face to
// dest, the way the hourly snapshot does.
func driveCopyWithFaces(t *testing.T, dest string) {
	t.Helper()
	src, err := faces.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	r := faces.ImageFaces{OK: true, Width: 1080, Height: 810, Faces: []faces.Detected{{Box: grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, Quality: 0.52}}}
	if _, err := src.SaveFaces("p1", faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1, r, time.Unix(1_790_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	if err := sqlitesnap.SnapshotStaged(src.DB(), t.TempDir(), dest); err != nil {
		t.Fatal(err)
	}
}

// waitForFaces polls cond for up to five seconds.
func waitForFaces(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// captureFacesLog sends the standard logger to a buffer for the test.
func captureFacesLog(t *testing.T) *facesLogBuffer {
	t.Helper()
	var b facesLogBuffer
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &b
}

// facesLogBuffer is a log buffer goroutines may write while the test reads.
type facesLogBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *facesLogBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *facesLogBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// facesStatusOf is GET /library/status from a loopback server with lib and rt.
func facesStatusOf(t *testing.T, lib *libraryRuntime, rt *facesRuntime) map[string]any {
	t.Helper()
	h := newLocalServer(&config.Config{PairingSecret: "secret", UserID: "u1"}, mcp.Media{}, nil, lib, rt).Handler
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/library/status"))
	var got map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("/library/status = %d %s", rec.Code, rec.Body)
	}
	return got
}

// statusRuntime is a faces runtime over a face index holding p1's face,
// for the node of cfg, db and store; its drive copy is the data dir's.
func statusRuntime(t *testing.T, cfg *config.Config, db *database.DB, store *storage.Storage, waiting ...string) (*facesRuntime, *faces.Index) {
	t.Helper()
	idx, err := faces.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	r := faces.ImageFaces{OK: true, Width: 1080, Height: 810, Faces: []faces.Detected{{Box: grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, Quality: 0.52}}}
	if _, err := idx.SaveFaces("p1", faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	svc := faces.NewService(faces.ServiceConfig{Index: idx, Library: db, Files: store, Owner: "u1", Info: faces.DefaultInfo,
		Enabled: true, Waiting: waiting, DriveCopies: []string{faceSnapshotPath(cfg.DataDir)}})
	return &facesRuntime{svc: svc}, idx
}

// libraryRuntimeOf is the photo library's runtime over db and store.
func libraryRuntimeOf(t *testing.T, db *database.DB, store *storage.Storage, visionReady bool) *libraryRuntime {
	t.Helper()
	idx, err := library.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	return &libraryRuntime{svc: library.NewService(idx, db, store, "u1"), visionReady: visionReady}
}

// /library/status, the one endpoint the desktop polls, carries 人物识别's
// progress under "faces"; without a faces runtime there is no such key.
func TestLibraryStatusCarriesFaceProgress(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	lib := libraryRuntimeOf(t, db, store, true)
	rt, _ := statusRuntime(t, cfg, db, store)
	got := facesStatusOf(t, lib, rt)
	if want := map[string]any{"enabled": true, "clustered": false, "done": float64(1), "failed": float64(0), "total": float64(1),
		"faces": float64(1), "people": float64(0), "named": float64(0)}; !reflect.DeepEqual(got["faces"], want) {
		t.Fatalf("faces = %v, want %v", got["faces"], want)
	}
	if waiting, _ := got["waiting"].([]any); got["ready"] != true || waiting == nil || len(waiting) != 0 {
		t.Fatalf("status = %v; want ready and nothing waiting", got)
	}
	if got := facesStatusOf(t, lib, nil); got["faces"] != nil {
		t.Fatalf("status without faces = %v; want no faces key", got)
	}
}

// Face reasons are appended to the library's, each said once.
func TestLibraryStatusSaysEachReasonOnce(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(store.OriginalsDir()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name        string
		library     bool // the photo library's index is running
		visionReady bool
		faces       []string
		want        []string
	}{
		{"no helper for either", true, false, []string{"缺少识别工具 rwc-vision"},
			[]string{"缺少识别工具 rwc-vision", "移动硬盘未连接"}},
		{"no face model", true, true, []string{"缺少人脸模型 AuraFace-v1"},
			[]string{"移动硬盘未连接", "缺少人脸模型 AuraFace-v1"}},
		{"no library index", false, true, []string{"缺少人脸模型 AuraFace-v1"},
			[]string{"照片索引未启动，详见节点日志", "缺少人脸模型 AuraFace-v1", "移动硬盘未连接"}},
	} {
		var lib *libraryRuntime
		if c.library {
			lib = libraryRuntimeOf(t, db, store, c.visionReady)
		}
		rt, _ := statusRuntime(t, cfg, db, store, c.faces...)
		waiting, _ := facesStatusOf(t, lib, rt)["waiting"].([]any)
		got := make([]string, len(waiting))
		for i, w := range waiting {
			got[i], _ = w.(string)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: waiting = %q, want %q", c.name, got, c.want)
		}
	}
}

// The desktop deletes the face index through the loopback server only.
func TestFaceIndexDeleteRoute(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	rt, idx := statusRuntime(t, cfg, db, store)
	copyPath := faceSnapshotPath(cfg.DataDir)
	driveCopyWithFaces(t, copyPath)
	h := newLocalServer(cfg, mcp.Media{}, nil, nil, rt).Handler

	remote := loopbackReq(http.MethodPost, "/faces/index/delete")
	remote.RemoteAddr = "10.0.0.5:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remote)
	if rec.Code != http.StatusForbidden || faceIndexCount(t, copyPath, `SELECT count(*) FROM faces`) != 1 {
		t.Fatalf("remote delete = %d; want 403 and nothing deleted", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/faces/index/delete"))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /faces/index/delete = %d, want 405", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodPost, "/faces/index/delete"))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"drive_copies_removed":true,"ok":true}` {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	var faceRows int
	if err := idx.DB().QueryRow(`SELECT count(*) FROM faces`).Scan(&faceRows); err != nil || faceRows != 0 {
		t.Fatalf("%d faces after the delete (%v)", faceRows, err)
	}
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("the drive copy is still there (%v)", err)
	}

	rec = httptest.NewRecorder()
	newLocalServer(cfg, mcp.Media{}, nil, nil, nil).Handler.ServeHTTP(rec, loopbackReq(http.MethodPost, "/faces/index/delete"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete without a face index = %d, want 404", rec.Code)
	}
}

// An internal error is a JSON 500 that names nothing personal; the node log
// says which route failed.
func TestFaceIndexDeleteReportsAnInternalError(t *testing.T) {
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	rt, idx := statusRuntime(t, cfg, db, store)
	idx.Close() // every write now fails
	logged := captureFacesLog(t)
	rec := httptest.NewRecorder()
	newLocalServer(cfg, mcp.Media{}, nil, nil, rt).Handler.ServeHTTP(rec, loopbackReq(http.MethodPost, "/faces/index/delete"))
	if rec.Code != http.StatusInternalServerError || strings.TrimSpace(rec.Body.String()) != `{"error":"internal","message":"出错了，详见节点日志"}` {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(logged.String(), "people: POST /faces/index/delete: sql: database is closed") {
		t.Fatalf("log = %q", logged.String())
	}
}

// Refusals keep their Chinese text and get the codes the desktop checks.
func TestWritePeopleErrorMapsTheRefusals(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{faces.ErrNotFound, 404, "not_found"},
		{faces.ErrNoContact, 404, "contact_not_found"},
		{faces.ErrNoPreview, 404, "no_preview"},
		{faces.ErrMergeCycle, 409, "conflict"},
		{faces.ErrNotMerged, 409, "conflict"},
		{faces.ErrNothingToUndo, 409, "conflict"},
		{faces.ErrNotReady, 409, "not_ready"},
		{faces.ErrBadName, 400, "bad_request"},
		{faces.ErrBadAliases, 400, "bad_request"},
		{faces.ErrNoFaces, 400, "bad_request"},
		{faces.ErrSamePerson, 400, "bad_request"},
		{faces.ErrBadBox, 400, "bad_request"},
		{faces.ErrBadLinkKind, 400, "bad_request"},
	} {
		rec := httptest.NewRecorder()
		writePeopleError(rec, c.err)
		var got map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != c.status || got["error"] != c.code || got["message"] != c.err.Error() {
			t.Errorf("%q = %d %s; want %d %s", c.err.Error(), rec.Code, rec.Body, c.status, c.code)
		}
	}
	rec := httptest.NewRecorder()
	writePeopleError(rec, library.ErrStorageUnavailable)
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != `{"error":"unavailable","message":"移动硬盘未连接"}` {
		t.Fatalf("drive gone = %d %s", rec.Code, rec.Body)
	}
}

func TestFaceRuntimeHelpers(t *testing.T) {
	var rt *facesRuntime
	rt.Stop()
	if rt.service() != nil {
		t.Fatal("a nil runtime has a service")
	}
	if got, want := faceSnapshotPath("/Volumes/My Passport/rwc"), "/Volumes/My Passport/rwc/ai-index/faces_index.db"; got != want {
		t.Fatalf("faceSnapshotPath = %q, want %q", got, want)
	}

	data, secondary := t.TempDir(), t.TempDir()
	store, err := storage.New(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: data}
	if got := faceDriveCopies(cfg, store); !reflect.DeepEqual(got, []string{faceSnapshotPath(data)}) {
		t.Fatalf("faceDriveCopies without a secondary = %v", got)
	}
	store.SetSecondaryBackup(secondary, true, storage.SecondaryModeImmediate)
	want := []string{faceSnapshotPath(data), filepath.Join(secondary, "ai-index", "faces_index.db")}
	if got := faceDriveCopies(cfg, store); !reflect.DeepEqual(got, want) {
		t.Fatalf("faceDriveCopies = %v, want %v", got, want)
	}

	if s := wechatStoreOf(nil)(); s != nil {
		t.Fatal("a nil holder has a WeChat store")
	}
	holder := &wechatHolder{}
	current := wechatStoreOf(holder)
	if current() != nil {
		t.Fatal("a WeChat store before WeChat started")
	}
	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	holder.set(&wechatRuntime{store: ws})
	if current() != ws {
		t.Fatal("wechatStoreOf did not follow the holder once WeChat started")
	}
}

// Without rwc-vision (Windows, a NAS, or a Mac build without it) the
// index still opens, nothing is detected, and the status says what is missing.
func TestStartFacesWithoutTheHelper(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	leftover := filepath.Join(cfg.StateDir(), "faces-tmp", "ct12")
	if err := os.MkdirAll(filepath.Dir(leftover), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftover, []byte("avatar"), 0600); err != nil {
		t.Fatal(err)
	}
	logged := captureFacesLog(t)
	rt := startTestFaces(t, cfg, db, store)
	st := rt.service().Status()
	if !st.Enabled || !reflect.DeepEqual(st.Waiting, []string{"缺少识别工具 rwc-vision"}) || st.Total != 1 {
		t.Fatalf("Status = %+v; want enabled, waiting for rwc-vision, 1 item", st)
	}
	if !strings.Contains(logged.String(), "faces: face recognition waiting (1 reasons)") {
		t.Fatalf("log = %q", logged.String())
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir(), "faces_index.db")); err != nil {
		t.Fatalf("no face index in the state dir: %v", err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("a leftover temp file survived the start (%v)", err)
	}
}

func TestStartFacesWithoutTheModel(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	ref := facePatternEmbedding(t)
	installFakeFaceHelper(t, ref, ref, false)
	rt := startTestFaces(t, cfg, db, store)
	if got := rt.service().Status().Waiting; !reflect.DeepEqual(got, []string{"缺少人脸模型 AuraFace-v1"}) {
		t.Fatalf("Waiting = %q, want the missing model named", got)
	}
}

// With the helper and the model, the self-test runs first; once it passes,
// the worker reads every preview.
func TestStartFacesDetectsAfterTheSelfTest(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	ref := facePatternEmbedding(t)
	installFakeFaceHelper(t, ref, ref, true)
	addTestPreview(t, store, "p1")
	logged := captureFacesLog(t)
	rt := startTestFaces(t, cfg, db, store)
	index := filepath.Join(cfg.StateDir(), "faces_index.db")
	waitForFaces(t, "p1's faces", func() bool {
		return faceIndexCount(t, index, `SELECT count(*) FROM face_analysis WHERE status = 'done'`) == 1
	})
	if st := rt.service().Status(); !st.Enabled || st.Done != 1 || st.Faces != 1 || len(st.Waiting) != 0 {
		t.Fatalf("Status = %+v; want 1 done with 1 face, nothing waiting", st)
	}
	if !strings.Contains(logged.String(), "faces: face recognition on") {
		t.Fatalf("log = %q", logged.String())
	}
}

// A helper whose self-test does not match the reference charges no photo:
// the worker never starts, and the status says the recognizer is broken.
func TestStartFacesStopsAtAFailingSelfTest(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	ref := facePatternEmbedding(t)
	flipped := make([]float32, len(ref))
	for i, v := range ref {
		flipped[i] = -v
	}
	installFakeFaceHelper(t, flipped, ref, true)
	addTestPreview(t, store, "p1")
	logged := captureFacesLog(t)
	rt := startTestFaces(t, cfg, db, store)
	waitForFaces(t, "the broken recognizer named", func() bool {
		return reflect.DeepEqual(rt.service().Status().Waiting, []string{"人物识别工具出错，详见节点日志"})
	})
	if n := faceIndexCount(t, filepath.Join(cfg.StateDir(), "faces_index.db"), `SELECT count(*) FROM face_analysis`); n != 0 {
		t.Fatalf("%d photos touched after a failed self-test", n)
	}
	if !strings.Contains(logged.String(), "faces: face recognizer unusable: face model self-test: cos -1.0000 with the reference, want >= 0.999") {
		t.Fatalf("log = %q", logged.String())
	}
}

// With the switch off nothing reads photos and nothing is restored; the
// index (whatever it holds) is still copied to the drive.
func TestStartFacesWithTheSwitchOff(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	cfg.FaceRecognitionOff = true
	ref := facePatternEmbedding(t)
	installFakeFaceHelper(t, ref, ref, true)
	addTestPreview(t, store, "p1")
	driveCopyWithFaces(t, faceSnapshotPath(cfg.DataDir))
	logged := captureFacesLog(t)
	start := time.Now()
	rt := startTestFaces(t, cfg, db, store)
	if st := rt.service().Status(); st.Enabled || st.Waiting != nil {
		t.Fatalf("Status = %+v; want off with nothing waiting", st)
	}
	waitForFaces(t, "the first snapshot", func() bool { return !rt.snapshot.LastAt().IsZero() })
	time.Sleep(time.Until(start.Add(2 * time.Second)))
	if n := faceIndexCount(t, filepath.Join(cfg.StateDir(), "faces_index.db"), `SELECT count(*) FROM face_analysis`); n != 0 {
		t.Fatalf("%d photos in the local index with the switch off; want none detected or restored", n)
	}
	if !strings.Contains(logged.String(), "faces: face recognition off (switch)") || strings.Contains(logged.String(), "restored") {
		t.Fatalf("log = %q", logged.String())
	}
}

// On a new Mac (empty state dir) the face index comes back from the data
// drive before anything writes that copy.
func TestStartFacesRestoresBeforeTheSnapshot(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	driveCopyWithFaces(t, faceSnapshotPath(cfg.DataDir))
	logged := captureFacesLog(t)
	rt := startTestFaces(t, cfg, db, store)
	waitForFaces(t, "the first snapshot", func() bool { return !rt.snapshot.LastAt().IsZero() })
	if n := faceIndexCount(t, filepath.Join(cfg.StateDir(), "faces_index.db"), `SELECT count(*) FROM faces`); n != 1 {
		t.Fatalf("local index has %d faces, want the drive copy's 1", n)
	}
	if n := faceIndexCount(t, faceSnapshotPath(cfg.DataDir), `SELECT count(*) FROM faces`); n != 1 {
		t.Fatalf("the drive copy has %d faces after the first snapshot, want 1", n)
	}
	if !strings.Contains(logged.String(), "faces: restored the face index from the data drive") {
		t.Fatalf("log = %q", logged.String())
	}
}

// Deleting the face index on a running node stops its snapshot for good;
// stopping the node afterwards does not wait for it again.
func TestFaceIndexDeleteOnARunningNode(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	rt := startTestFaces(t, cfg, db, store)
	waitForFaces(t, "the first snapshot", func() bool { return !rt.snapshot.LastAt().IsZero() })
	h := newLocalServer(cfg, mcp.Media{}, nil, nil, rt).Handler
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodPost, "/faces/index/delete"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"drive_copies_removed":true`) {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(faceSnapshotPath(cfg.DataDir)); !os.IsNotExist(err) {
		t.Fatalf("the drive copy is still there (%v)", err)
	}
	if st := rt.service().Status(); st.Enabled {
		t.Fatalf("Status after the delete = %+v, want off", st)
	}
	stopped := make(chan struct{})
	go func() { rt.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop after a delete did not return")
	}
}

func TestRestoreFaceIndex(t *testing.T) {
	newIndex := func(t *testing.T) *faces.Index {
		idx, err := faces.OpenIndex(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { idx.Close() })
		return idx
	}
	countFaces := func(t *testing.T, idx *faces.Index) int {
		var n int
		if err := idx.DB().QueryRow(`SELECT count(*) FROM faces`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	run := func(ctx context.Context, idx *faces.Index, volume string) chan struct{} {
		done := make(chan struct{})
		go func() {
			restoreFaceIndex(ctx, idx, volume, faceSnapshotPath(volume), filepath.Join(t.TempDir(), "faces-tmp"), 10*time.Millisecond)
			close(done)
		}()
		return done
	}
	returns := func(t *testing.T, done chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("restoreFaceIndex did not return")
		}
	}

	t.Run("an empty index comes back from the drive", func(t *testing.T) {
		volume := t.TempDir()
		driveCopyWithFaces(t, faceSnapshotPath(volume))
		idx := newIndex(t)
		logged := captureFacesLog(t)
		returns(t, run(context.Background(), idx, volume))
		if countFaces(t, idx) != 1 || !strings.Contains(logged.String(), "faces: restored the face index from the data drive") {
			t.Fatalf("%d faces, log %q; want the copy restored", countFaces(t, idx), logged.String())
		}
	})
	t.Run("an index with photos is left alone", func(t *testing.T) {
		volume := t.TempDir()
		driveCopyWithFaces(t, faceSnapshotPath(volume))
		idx := newIndex(t)
		if _, err := idx.SaveFaces("p9", faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1, faces.ImageFaces{OK: true, Width: 1080, Height: 810}, time.Now()); err != nil {
			t.Fatal(err)
		}
		returns(t, run(context.Background(), idx, volume))
		if countFaces(t, idx) != 0 {
			t.Fatal("the drive copy replaced a working index")
		}
	})
	t.Run("a deleted index is left alone", func(t *testing.T) {
		volume := t.TempDir()
		driveCopyWithFaces(t, faceSnapshotPath(volume))
		idx := newIndex(t)
		if err := idx.SetMeta("wiped_at", "1790000000"); err != nil {
			t.Fatal(err)
		}
		returns(t, run(context.Background(), idx, volume))
		if countFaces(t, idx) != 0 {
			t.Fatal("deleted faces came back")
		}
	})
	t.Run("the drive is plugged in later", func(t *testing.T) {
		volume := filepath.Join(t.TempDir(), "My Passport", "rwc")
		idx := newIndex(t)
		done := run(context.Background(), idx, volume)
		time.Sleep(50 * time.Millisecond)
		select {
		case <-done:
			t.Fatal("restoreFaceIndex gave up while the drive was missing")
		default:
		}
		// The volume appears with its copy already on it, in one step, as a
		// mount does: a tick never sees the volume without the copy.
		staged := filepath.Join(t.TempDir(), "rwc")
		driveCopyWithFaces(t, faceSnapshotPath(staged))
		if err := os.MkdirAll(filepath.Dir(volume), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(staged, volume); err != nil {
			t.Fatal(err)
		}
		returns(t, done)
		if countFaces(t, idx) != 1 {
			t.Fatal("the copy on the drive plugged in later was not restored")
		}
	})
	t.Run("the node stops while the drive is missing", func(t *testing.T) {
		idx := newIndex(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := run(ctx, idx, filepath.Join(t.TempDir(), "My Passport", "rwc"))
		time.Sleep(30 * time.Millisecond)
		cancel()
		returns(t, done)
	})
	t.Run("a drive without a copy", func(t *testing.T) {
		idx := newIndex(t)
		returns(t, run(context.Background(), idx, t.TempDir()))
		if ok, _ := idx.Restorable(); !ok {
			t.Fatal("the index changed")
		}
	})
}

// The face snapshot waits for the restore phase: until then an empty index
// must not overwrite the drive's copy.
func TestFaceSnapshotWaitsForTheRestorePhase(t *testing.T) {
	idx, err := faces.OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	volume := t.TempDir()
	dest := faceSnapshotPath(volume)
	snap := sqlitesnap.NewStaged(idx.DB(), volume, dest, t.TempDir(), time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}), make(chan struct{})
	go runFaceSnapshot(ctx, snap, ready, done)
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(dest); !os.IsNotExist(err) || !snap.LastAt().IsZero() {
		t.Fatalf("a copy was written before the restore phase ended (%v)", err)
	}
	close(ready)
	waitForFaces(t, "the first copy", func() bool { _, err := os.Stat(dest); return err == nil })
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runFaceSnapshot did not return after cancel")
	}
}

// grouperNodeFixture is faceNodeFixture's node (no rwc-vision on
// PATH, so no worker runs) with 人物识别 on, or off when switchOff. Its face
// index already holds one face in each of three library photos of u1 ("p1"
// from mainDBFixture and two more), all of one person (pairwise cos 0.7).
// It also returns the main database's people store, for a test that hands
// startFaces one.
func grouperNodeFixture(t *testing.T, switchOff bool) (*config.Config, *database.DB, *storage.Storage, *personal.Store) {
	t.Helper()
	cfg, db, store := faceNodeFixture(t)
	cfg.FaceRecognitionOff = switchOff
	ids := []string{"p1", "8c1f4e2a-7b3d-4a96-b0e5-2d7f9c4a1e38", "e3a9b6d0-1f42-4c87-9e5b-7a2c0d8f6b14"}
	for i, id := range ids[1:] {
		taken := time.Date(2026, 9, 29+i, 10, 0, 0, 0, time.UTC)
		if err := db.CreatePhoto(&model.Photo{ID: id, Filename: []string{"IMG_4830.HEIC", "IMG_4841.HEIC"}[i], MimeType: "image/heic",
			Size: 2_301_440, Checksum: []string{"5be9f2c7a1d04e83", "e07c4a9b3d1f6a25"}[i], DeviceID: "d1", TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
			t.Fatal(err)
		}
	}
	idx, err := faces.OpenIndex(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		vec := make([]float32, faces.EmbeddingDim)
		vec[0], vec[10+i] = float32(math.Sqrt(0.7)), float32(math.Sqrt(0.3))
		face := faces.Detected{Box: grouping.Box{X: 0.31, Y: 0.22, W: 0.12, H: 0.16}, Confidence: 0.98, Quality: 0.62,
			Landmarks: [][2]float64{{0.345, 0.28}, {0.395, 0.28}, {0.37, 0.31}, {0.35, 0.34}, {0.39, 0.34}}, Yaw: -4, Pitch: 3,
			Norm: 21.7, Embedding: vec}
		if _, err := idx.SaveFaces(id, faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1,
			faces.ImageFaces{OK: true, Width: 1080, Height: 810, Faces: []faces.Detected{face}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	return cfg, db, store, users
}

// grouperClustered polls the face index in stateDir, read-only, until a full
// grouping has run (meta clustered_at is set). It is false when wait runs
// out first.
func grouperClustered(t *testing.T, stateDir string, wait time.Duration) bool {
	t.Helper()
	index := filepath.Join(stateDir, faces.IndexFile)
	deadline := time.Now().Add(wait)
	for {
		if faceIndexCount(t, index, `SELECT count(*) FROM face_meta WHERE key = 'clustered_at'`) == 1 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// With the switch on the grouper runs even without a worker (an existing
// index still groups on Windows, a NAS or a Pi), the status reports it, and
// the log line carries counts only.
func TestStartFacesGroupsWithTheSwitchOn(t *testing.T) {
	cfg, db, store, _ := grouperNodeFixture(t, false)
	logged := captureFacesLog(t)
	rt := startTestFaces(t, cfg, db, store)
	if !grouperClustered(t, cfg.StateDir(), 5*time.Second) {
		t.Fatal("no grouping within 5 s")
	}
	if st := rt.service().Status(); !st.Enabled || !st.Clustered || st.People != 1 || st.Faces != 3 {
		t.Fatalf("status = %+v; want enabled, clustered, 1 person shown, 3 faces", st)
	}
	// The grouper logs after its write commits, so the line may still be on its way.
	waitForFaces(t, "the grouping's log line", func() bool { return strings.Contains(logged.String(), " (first)") })
	if line := logged.String(); !strings.Contains(line, "faces: grouped 3 faces into 1 groups (1 shown) in ") {
		t.Fatalf("log = %q", line)
	}
}

// With the switch off the grouper never runs: no re-cluster, no forget step.
func TestStartFacesNeverGroupsWithTheSwitchOff(t *testing.T) {
	cfg, db, store, _ := grouperNodeFixture(t, true)
	rt := startTestFaces(t, cfg, db, store)
	if grouperClustered(t, cfg.StateDir(), 500*time.Millisecond) {
		t.Fatal("switch off: the grouper ran")
	}
	if st := rt.service().Status(); st.Enabled || st.Clustered || st.People != 0 {
		t.Fatalf("status with the switch off = %+v; want off, never clustered", st)
	}
}

// A photo detected after the faces were grouped joins its person at once:
// the worker hands its faces to the grouper, and no re-cluster is due.
func TestStartFacesPlacesANewPhotosFaceAtOnce(t *testing.T) {
	cfg, db, store, _ := grouperNodeFixture(t, false)
	idx, err := faces.OpenIndex(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	params, _ := grouping.ParamsFor(faces.ModelAuraFaceV1)
	g := faces.NewGrouper(faces.GrouperConfig{Index: idx, Library: db, Owner: cfg.UserID, Params: params,
		Space: faces.ModelAuraFaceV1, Home: cfg.HomeLocation, Workers: 1})
	if _, err := g.Recluster(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	const id = "5d2e8b17-3c4a-4f90-a6b1-9e0d7c3f2a85"
	taken := time.Date(2026, 10, 2, 18, 30, 0, 0, time.UTC)
	if err := db.CreatePhoto(&model.Photo{ID: id, Filename: "IMG_4852.HEIC", MimeType: "image/heic", Size: 2_301_440,
		Checksum: "c4a81f3e9b2d7065", DeviceID: "d1", TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	addTestPreview(t, store, id)
	vec := make([]float32, faces.EmbeddingDim)
	vec[0], vec[13] = float32(math.Sqrt(0.7)), float32(math.Sqrt(0.3))
	installFakeFaceHelper(t, facePatternEmbedding(t), vec, true)

	startTestFaces(t, cfg, db, store)
	// 20 s, not waitForFaces' 5 s: the node runs the fake helper's self-test
	// and then its faces command, and the first runs of a new script can take
	// seconds on a busy Mac.
	index := filepath.Join(cfg.StateDir(), faces.IndexFile)
	placed := `SELECT count(*) FROM face_assign a JOIN faces f ON f.face_id = a.face_id
		WHERE f.photo_id = '` + id + `' AND a.how = 'inc' AND a.ident = 'g-1'`
	deadline := time.Now().Add(20 * time.Second)
	for faceIndexCount(t, index, placed) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the new photo's face was not placed within 20 s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Deleting the face index stops the node's grouper for good: faces that
// reach the wiped index afterwards are never grouped in this process.
func TestFaceIndexDeleteStopsTheNodesGrouper(t *testing.T) {
	cfg, db, store, _ := grouperNodeFixture(t, false)
	tick := faceGroupTick
	faceGroupTick = 10 * time.Millisecond
	t.Cleanup(func() { faceGroupTick = tick })
	rt := startTestFaces(t, cfg, db, store)
	if !grouperClustered(t, cfg.StateDir(), 5*time.Second) {
		t.Fatal("no grouping within 5 s")
	}
	if _, err := rt.service().DeleteIndex(context.Background()); err != nil {
		t.Fatal(err)
	}

	idx, err := faces.OpenIndex(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	vec := make([]float32, faces.EmbeddingDim)
	vec[0] = 1
	face := faces.Detected{Box: grouping.Box{X: 0.31, Y: 0.22, W: 0.12, H: 0.16}, Confidence: 0.98, Quality: 0.62, Embedding: vec}
	if _, err := idx.SaveFaces("p1", faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1,
		faces.ImageFaces{OK: true, Width: 1080, Height: 810, Faces: []faces.Detected{face}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	if grouperClustered(t, cfg.StateDir(), 300*time.Millisecond) { // 30 grouper ticks
		t.Fatal("the grouper grouped the index again after it was deleted")
	}
}
