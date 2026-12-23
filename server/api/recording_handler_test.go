package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
)

type recNode struct {
	r     *gin.Engine
	db    *database.DB
	store *storage.Storage
}

// newRecNode serves the recording routes (and the shared chunk route) for a
// node owned by owner-1, with the caller's account set by callerUserID.
func newRecNode(t *testing.T, callerUserID string) *recNode {
	return newRecNodeWith(t, callerUserID, nil)
}

// newRecNodeWith is newRecNode with a transcriber wired into the handler.
func newRecNodeWith(t *testing.T, callerUserID string, tr *transcribe.Worker) *recNode {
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
	cfg := &config.Config{UserID: "owner-1"}
	ph := &PhotoHandler{db: db, store: store, cfg: cfg}
	rh := &RecordingHandler{db: db, store: store, cfg: cfg, transcriber: tr}
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)

	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	r.PUT("/api/photos/resumable/:id", ph.ResumableAppend)
	r.POST("/api/recordings/upload/init", rh.UploadInit)
	r.POST("/api/recordings/upload/:id/complete", rh.UploadComplete)
	r.GET("/api/recordings", rh.List)
	r.PATCH("/api/recordings/:id", rh.Rename)
	r.GET("/api/recordings/:id/file", rh.File)
	return &recNode{r: r, db: db, store: store}
}

func (n *recNode) do(t *testing.T, method, url, device string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, body)
	if device != "" {
		req.Header.Set("X-Device-ID", device)
	}
	req.Header.Set("Authorization", "Bearer tok")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	n.r.ServeHTTP(w, req)
	return w
}

func jsonBody(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// upload sends audio through init → two chunks → complete, as the phone does.
func (n *recNode) upload(t *testing.T, device, title string, audio []byte) *httptest.ResponseRecorder {
	t.Helper()
	init := n.do(t, http.MethodPost, "/api/recordings/upload/init", device, jsonBody(map[string]any{
		"checksum": sum(audio), "size": len(audio), "title": title, "duration_ms": 90000,
		"recorded_at": "2026-09-24T06:30:00Z", "tz_offset_min": 480,
	}))
	if init.Code != http.StatusOK {
		t.Fatalf("init = %d %s", init.Code, init.Body)
	}
	var s struct {
		UploadID  string `json:"upload_id"`
		Offset    int    `json:"offset"`
		Duplicate bool   `json:"duplicate"`
	}
	json.Unmarshal(init.Body.Bytes(), &s)
	if s.Duplicate {
		return init
	}
	half := len(audio) / 2
	for _, part := range [][2]int{{s.Offset, half}, {half, len(audio)}} {
		w := n.do(t, http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=%d", s.UploadID, part[0]),
			device, bytes.NewReader(audio[part[0]:part[1]]))
		if w.Code != http.StatusOK {
			t.Fatalf("append = %d %s", w.Code, w.Body)
		}
	}
	return n.do(t, http.MethodPost, "/api/recordings/upload/"+s.UploadID+"/complete", device, nil)
}

func TestRecordingUploadFilesItUnderTheRecordingsFolder(t *testing.T) {
	n := newRecNode(t, "owner-1")
	audio := []byte(strings.Repeat("meeting audio ", 100))
	w := n.upload(t, "phone", "周会", audio)
	if w.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", w.Code, w.Body)
	}
	var got model.Recording
	json.Unmarshal(w.Body.Bytes(), &got)
	if got.Title != "周会" || got.DurationMs != 90000 || got.TzOffsetMin != 480 {
		t.Errorf("recording = %+v", got)
	}
	want := filepath.Join("2026", "2026-09-24 1430 周会.m4a")
	if got.RelPath != want {
		t.Errorf("rel = %q, want %q", got.RelPath, want)
	}
	b, err := os.ReadFile(filepath.Join(n.store.RecordingsDir(), want))
	if err != nil || !bytes.Equal(b, audio) {
		t.Errorf("stored file wrong: %v", err)
	}
	if got.Path != "" {
		t.Error("a phone was given the node's file path")
	}
	// Never in the photo library.
	if photos, _ := n.db.ListPhotos("", nil, 100); len(photos) != 0 {
		t.Errorf("recording leaked into photos: %d", len(photos))
	}
}

// uploadMeeting is upload with a meeting's item list; it returns the complete
// response and the upload id, for completing again.
func (n *recNode) uploadMeeting(t *testing.T, device string, audio []byte, items []map[string]any) (*httptest.ResponseRecorder, string) {
	t.Helper()
	init := n.do(t, http.MethodPost, "/api/recordings/upload/init", device, jsonBody(map[string]any{
		"checksum": sum(audio), "size": len(audio), "title": "周会", "duration_ms": 90000,
		"recorded_at": "2026-10-20T06:41:00Z", "tz_offset_min": 480,
		"meeting_id": "rec-1", "items": items,
	}))
	if init.Code != http.StatusOK {
		t.Fatalf("init = %d %s", init.Code, init.Body)
	}
	var s struct {
		UploadID  string `json:"upload_id"`
		Duplicate bool   `json:"duplicate"`
	}
	json.Unmarshal(init.Body.Bytes(), &s)
	if s.Duplicate {
		return init, ""
	}
	if w := n.do(t, http.MethodPut, "/api/photos/resumable/"+s.UploadID+"?offset=0", device,
		bytes.NewReader(audio)); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}
	return n.complete(t, device, s.UploadID), s.UploadID
}

func (n *recNode) complete(t *testing.T, device, uploadID string) *httptest.ResponseRecorder {
	t.Helper()
	return n.do(t, http.MethodPost, "/api/recordings/upload/"+uploadID+"/complete", device, nil)
}

// addLibraryFile puts a video or photo in the library as the photo upload
// would, with its original on disk.
func (n *recNode) addLibraryFile(t *testing.T, id, filename, mime string, data []byte) {
	t.Helper()
	dir := filepath.Join(n.store.DataDir(), "originals", "2026", "10")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+filepath.Ext(filename)), data, 0644); err != nil {
		t.Fatal(err)
	}
	taken := time.Date(2026, 10, 20, 6, 46, 0, 0, time.UTC)
	if err := n.db.CreatePhoto(&model.Photo{ID: id, Filename: filename, MimeType: mime,
		Size: int64(len(data)), TakenAt: &taken, Checksum: sum(data), DeviceID: "phone",
		OwnerUserID: "owner-1"}); err != nil {
		t.Fatal(err)
	}
}

// noMeetingTools runs a test as on a node without ffmpeg.
func noMeetingTools(t *testing.T) {
	old := meetingTools
	meetingTools = func() (string, string) { return "", "" }
	t.Cleanup(func() { meetingTools = old })
}

func meetingItems(videoSum, photoSum string) []map[string]any {
	return []map[string]any{
		{"id": "aud-000", "kind": "audio", "started_at": "2026-10-20T06:41:00Z", "duration_ms": 60000},
		{"id": "vid-000", "kind": "video", "started_at": "2026-10-20T06:42:00Z", "duration_ms": 10000, "checksum": videoSum},
		{"id": "pic-000", "kind": "photo", "started_at": "2026-10-20T06:42:05Z", "checksum": photoSum},
		{"id": "aud-001", "kind": "audio", "started_at": "2026-10-20T06:42:11Z", "duration_ms": 30000},
	}
}

// The phone completes before its video reached the library: the node names
// what it lacks and keeps the audio; once the video is there, the meeting is
// stored with every item placed.
func TestMeetingWaitsForItsVideosThenStoresEveryItem(t *testing.T) {
	noMeetingTools(t)
	n := newRecNode(t, "owner-1")
	videoBytes, photoBytes := []byte("video bytes"), []byte("photo bytes")
	n.addLibraryFile(t, "p-photo", "IMG_1.jpg", "image/jpeg", photoBytes)
	audio := []byte(strings.Repeat("meeting audio ", 100))

	w, uploadID := n.uploadMeeting(t, "phone", audio, meetingItems(sum(videoBytes), sum(photoBytes)))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"missing":["vid-000"]`) {
		t.Fatalf("complete without the video = %d %s", w.Code, w.Body)
	}
	if all, _ := n.db.ListRecordings(""); len(all) != 0 {
		t.Fatalf("stored %d recordings before the video arrived", len(all))
	}

	n.addLibraryFile(t, "p-video", "IMG_2.MOV", "video/quicktime", videoBytes)
	w = n.complete(t, "phone", uploadID)
	if w.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", w.Code, w.Body)
	}
	var got model.Recording
	json.Unmarshal(w.Body.Bytes(), &got)
	byID := map[string]model.MeetingItem{}
	for _, it := range got.Items {
		byID[it.ItemID] = it
	}
	if v := byID["vid-000"]; v.PhotoID != "p-video" || v.Checksum != sum(videoBytes) || v.OffsetMs != 60000 {
		t.Errorf("video = %+v", v)
	}
	if p := byID["pic-000"]; p.PhotoID != "p-photo" || p.OffsetMs != 60000 {
		t.Errorf("photo = %+v", p)
	}
	if a := byID["aud-001"]; a.OffsetMs != 60000 || a.PhotoID != "" {
		t.Errorf("second stretch = %+v", a)
	}
	// Without ffmpeg the phone's audio is stored as it is.
	b, err := os.ReadFile(filepath.Join(n.store.RecordingsDir(), got.RelPath))
	if err != nil || !bytes.Equal(b, audio) {
		t.Errorf("stored file wrong: %v", err)
	}
	if got.Checksum != sum(audio) {
		t.Errorf("checksum = %s", got.Checksum)
	}
	stored, _ := n.db.MeetingItems(got.ID)
	if len(stored) != 4 {
		t.Errorf("stored %d items", len(stored))
	}

	// Asked again, the node answers with the items too: the phone checks them
	// before it deletes its copies.
	w, _ = n.uploadMeeting(t, "phone", audio, meetingItems(sum(videoBytes), sum(photoBytes)))
	if !strings.Contains(w.Body.String(), `"duplicate":true`) || !strings.Contains(w.Body.String(), `"photo_id":"p-video"`) {
		t.Errorf("duplicate init = %s", w.Body)
	}
}

func TestMeetingInitRejectsABadItemList(t *testing.T) {
	n := newRecNode(t, "owner-1")
	for _, items := range [][]map[string]any{
		{{"id": "a", "kind": "audio", "started_at": "2026-10-20T06:41:00Z"}, {"id": "a", "kind": "audio", "started_at": "2026-10-20T06:42:00Z"}},
		{{"id": "x", "kind": "sticker", "started_at": "2026-10-20T06:41:00Z"}},
		{{"id": "v", "kind": "video", "started_at": "2026-10-20T06:41:00Z"}},
		{{"id": "a", "kind": "audio", "started_at": "soon"}},
	} {
		w := n.do(t, http.MethodPost, "/api/recordings/upload/init", "phone", jsonBody(map[string]any{
			"checksum": "x", "size": 1, "recorded_at": "2026-10-20T06:41:00Z", "items": items,
		}))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%v → %d", items, w.Code)
		}
	}
}

// With ffmpeg, the stored recording is the phone's audio with the video's
// sound spliced in where it was taken.
func TestMeetingSplicesTheVideosSoundIn(t *testing.T) {
	ffmpeg, ffprobe := transcribe.LookTool("ffmpeg"), transcribe.LookTool("ffprobe")
	if ffmpeg == "" || ffprobe == "" {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	dir := t.TempDir()
	gen := func(out string, args ...string) []byte {
		cmd := exec.Command(ffmpeg, append(append([]string{"-nostdin", "-y", "-v", "error"}, args...), out)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, b)
		}
		b, _ := os.ReadFile(out)
		return b
	}
	audio := gen(filepath.Join(dir, "a.m4a"), "-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-c:a", "aac")
	video := gen(filepath.Join(dir, "v.mp4"), "-f", "lavfi", "-i", "testsrc=size=64x64:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=2", "-shortest", "-c:v", "libx264", "-c:a", "aac")

	n := newRecNode(t, "owner-1")
	n.addLibraryFile(t, "p-video", "v.mp4", "video/mp4", video)
	w, _ := n.uploadMeeting(t, "phone", audio, []map[string]any{
		{"id": "aud-000", "kind": "audio", "started_at": "2026-10-20T06:41:00Z", "duration_ms": 1000},
		{"id": "vid-000", "kind": "video", "started_at": "2026-10-20T06:41:01Z", "checksum": sum(video)},
		{"id": "aud-001", "kind": "audio", "started_at": "2026-10-20T06:41:03Z"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", w.Code, w.Body)
	}
	var got model.Recording
	json.Unmarshal(w.Body.Bytes(), &got)
	if got.DurationMs < 5900 || got.DurationMs > 6200 {
		t.Errorf("duration = %d, want about 6 s (4 s audio + 2 s video)", got.DurationMs)
	}
	stored, err := os.ReadFile(filepath.Join(n.store.RecordingsDir(), got.RelPath))
	if err != nil || bytes.Equal(stored, audio) {
		t.Fatalf("stored file is not the spliced meeting: %v", err)
	}
	if got.Size != int64(len(stored)) {
		t.Errorf("size = %d, file has %d", got.Size, len(stored))
	}
	if got.Items[2].ItemID != "aud-001" || got.Items[2].OffsetMs < 2900 || got.Items[2].OffsetMs > 3100 {
		t.Errorf("second stretch = %+v", got.Items[2])
	}
	// Nothing left behind in staging.
	staging, _ := n.store.StagingDir()
	if left, _ := filepath.Glob(filepath.Join(staging, "*")); len(left) != 0 {
		t.Errorf("staging left %v", left)
	}
}

func TestRecordingUploadTwiceIsADuplicate(t *testing.T) {
	n := newRecNode(t, "owner-1")
	audio := []byte("same meeting twice over")
	if w := n.upload(t, "phone", "周会", audio); w.Code != http.StatusCreated {
		t.Fatalf("first = %d", w.Code)
	}
	w := n.upload(t, "phone", "周会", audio)
	if !strings.Contains(w.Body.String(), `"duplicate":true`) {
		t.Errorf("second init = %s", w.Body)
	}
	all, _ := n.db.ListRecordings("")
	if len(all) != 1 {
		t.Errorf("stored %d recordings", len(all))
	}
}

func TestRecordingUploadWithBadBytesStoresNothing(t *testing.T) {
	n := newRecNode(t, "owner-1")
	init := n.do(t, http.MethodPost, "/api/recordings/upload/init", "phone", jsonBody(map[string]any{
		"checksum": sum([]byte("expected")), "size": 8, "title": "x",
		"recorded_at": "2026-09-24T06:30:00Z",
	}))
	var s struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(init.Body.Bytes(), &s)
	n.do(t, http.MethodPut, "/api/photos/resumable/"+s.UploadID+"?offset=0", "phone", strings.NewReader("garbage!"))
	w := n.do(t, http.MethodPost, "/api/recordings/upload/"+s.UploadID+"/complete", "phone", nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("complete = %d", w.Code)
	}
	if all, _ := n.db.ListRecordings(""); len(all) != 0 {
		t.Errorf("stored %d", len(all))
	}
}

func TestRecordingInitRejectsMissingFields(t *testing.T) {
	n := newRecNode(t, "owner-1")
	for _, body := range []map[string]any{
		{"size": 1, "recorded_at": "2026-09-24T06:30:00Z"},
		{"checksum": "x", "recorded_at": "2026-09-24T06:30:00Z"},
		{"checksum": "x", "size": 1, "recorded_at": "yesterday"},
	} {
		if w := n.do(t, http.MethodPost, "/api/recordings/upload/init", "phone", jsonBody(body)); w.Code != http.StatusBadRequest {
			t.Errorf("%v → %d", body, w.Code)
		}
	}
}

type recList struct {
	Recordings []model.Recording `json:"recordings"`
	Folder     string            `json:"folder"`
}

func (n *recNode) list(t *testing.T, device string) recList {
	t.Helper()
	w := n.do(t, http.MethodGet, "/api/recordings", device, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d", w.Code)
	}
	var l recList
	json.Unmarshal(w.Body.Bytes(), &l)
	return l
}

func TestRecordingListGivesTheDesktopPathsAndHidesDeletedFiles(t *testing.T) {
	n := newRecNode(t, "owner-1")
	n.upload(t, "phone", "保留", []byte("keep this one"))
	n.upload(t, "phone", "删掉", []byte("delete this one"))

	desk := n.list(t, "")
	if len(desk.Recordings) != 2 || desk.Folder != n.store.RecordingsDir() {
		t.Fatalf("desktop list = %+v", desk)
	}
	for _, r := range desk.Recordings {
		if r.Path != n.store.RecordingPath(r.RelPath) {
			t.Errorf("path = %q", r.Path)
		}
		if r.Title == "删掉" {
			os.Remove(r.Path)
		}
	}
	phone := n.list(t, "phone")
	if len(phone.Recordings) != 1 || phone.Recordings[0].Title != "保留" {
		t.Errorf("after deleting in Finder: %+v", phone.Recordings)
	}
	if phone.Folder != "" || phone.Recordings[0].Path != "" {
		t.Error("the phone was given node paths")
	}
}

func TestAMemberOnlySeesTheirOwnRecordings(t *testing.T) {
	n := newRecNode(t, "member-2")
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)
	for _, r := range []struct{ id, owner string }{{"mine", "member-2"}, {"owners", "owner-1"}} {
		rel, err := n.store.PlaceRecording(writeTemp(t, r.id), r.id, at, 480)
		if err != nil {
			t.Fatal(err)
		}
		if err := n.db.CreateRecording(&model.Recording{ID: r.id, Title: r.id, RelPath: rel, Size: 1,
			RecordedAt: at, Checksum: r.id, DeviceID: "d", OwnerUserID: r.owner}); err != nil {
			t.Fatal(err)
		}
	}
	l := n.list(t, "phone")
	if len(l.Recordings) != 1 || l.Recordings[0].ID != "mine" {
		t.Errorf("member saw %+v", l.Recordings)
	}
	if w := n.do(t, http.MethodGet, "/api/recordings/owners/file", "phone", nil); w.Code != http.StatusNotFound {
		t.Errorf("member fetched the owner's recording: %d", w.Code)
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte(content), 0644)
	return p
}

func TestRenamingARecordingRenamesTheFile(t *testing.T) {
	n := newRecNode(t, "owner-1")
	w := n.upload(t, "phone", "会议", []byte("rename me"))
	var r model.Recording
	json.Unmarshal(w.Body.Bytes(), &r)

	w = n.do(t, http.MethodPatch, "/api/recordings/"+r.ID, "", jsonBody(map[string]string{"title": "季度/复盘"}))
	if w.Code != http.StatusOK {
		t.Fatalf("rename = %d %s", w.Code, w.Body)
	}
	var got model.Recording
	json.Unmarshal(w.Body.Bytes(), &got)
	if got.Title != "季度复盘" || got.RelPath != filepath.Join("2026", "2026-09-24 1430 季度复盘.m4a") {
		t.Errorf("renamed = %+v", got)
	}
	if _, err := os.Stat(got.Path); err != nil {
		t.Errorf("renamed file missing: %v", err)
	}
	if w := n.do(t, http.MethodPatch, "/api/recordings/"+r.ID, "", jsonBody(map[string]string{"title": "  "})); w.Code != http.StatusBadRequest {
		t.Errorf("blank title = %d", w.Code)
	}
}

func TestRecordingFileSupportsRange(t *testing.T) {
	n := newRecNode(t, "owner-1")
	audio := []byte("0123456789abcdef")
	w := n.upload(t, "phone", "会议", audio)
	var r model.Recording
	json.Unmarshal(w.Body.Bytes(), &r)

	full := n.do(t, http.MethodGet, "/api/recordings/"+r.ID+"/file", "phone", nil)
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), audio) {
		t.Errorf("full = %d %q", full.Code, full.Body)
	}
	part := n.do(t, http.MethodGet, "/api/recordings/"+r.ID+"/file", "phone", nil, "Range", "bytes=10-")
	if part.Code != http.StatusPartialContent || part.Body.String() != "abcdef" {
		t.Errorf("range = %d %q", part.Code, part.Body)
	}
	if w := n.do(t, http.MethodGet, "/api/recordings/nope/file", "phone", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown = %d", w.Code)
	}
}

// stage sends audio through init and every chunk but does not complete.
func (n *recNode) stage(t *testing.T, device, title string, audio []byte) string {
	t.Helper()
	init := n.do(t, http.MethodPost, "/api/recordings/upload/init", device, jsonBody(map[string]any{
		"checksum": sum(audio), "size": len(audio), "title": title, "duration_ms": 90000,
		"recorded_at": "2026-09-24T06:30:00Z", "tz_offset_min": 480,
	}))
	if init.Code != http.StatusOK {
		t.Fatalf("init = %d %s", init.Code, init.Body)
	}
	var s struct {
		UploadID string `json:"upload_id"`
	}
	json.Unmarshal(init.Body.Bytes(), &s)
	if w := n.do(t, http.MethodPut, fmt.Sprintf("/api/photos/resumable/%s?offset=0", s.UploadID), device, bytes.NewReader(audio)); w.Code != http.StatusOK {
		t.Fatalf("append = %d %s", w.Code, w.Body)
	}
	return s.UploadID
}

func TestRecordingCompleteIsRefusedWhenTheDriveTurnedReadOnly(t *testing.T) {
	skipChmod(t)
	n := newRecNode(t, "owner-1")
	drive := installFakeDrive(t, n.store, false)
	id := n.stage(t, "phone", "周会", []byte("0123456789abcdef"))
	lockDir(t, n.store.RecordingsDir())
	drive.readOnly.Store(true)

	wantRefusal(t, n.do(t, http.MethodPost, "/api/recordings/upload/"+id+"/complete", "phone", nil), "read_only")
	for _, ext := range []string{".part", ".json"} {
		if _, err := os.Stat(filepath.Join(n.store.StagingPath(), id+ext)); err != nil {
			t.Errorf("staged %s gone after a refused complete: %v", ext, err)
		}
	}
}

func TestRecordingCompleteIsRefusedAsMissingAfterAnUnplug(t *testing.T) {
	n := newRecNode(t, "owner-1")
	installFakeDrive(t, n.store, false)
	id := n.stage(t, "phone", "周会", []byte("0123456789abcdef"))
	dataDir := n.store.DataDir()
	if err := os.Rename(dataDir, dataDir+"-gone"); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, n.do(t, http.MethodPost, "/api/recordings/upload/"+id+"/complete", "phone", nil), "missing")
}
