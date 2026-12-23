package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/util"
	"github.com/lee7282007/rwc/server/util/exiftest"
)

// The package's tests run the way the node runs: the Mac is on New York
// time while its owner and their phone are on Beijing time. time.Local is set
// once, before any test starts, because uploads leave goroutines behind
// (the secondary copy) that read it.
func TestMain(m *testing.M) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	time.Local = ny
	os.Exit(m.Run())
}

// macInNewYork marks a test that depends on the Mac being on New York time
// (TestMain sets it).
func macInNewYork(t *testing.T) {
	t.Helper()
	if time.Local.String() != "America/New_York" {
		t.Fatalf("time.Local = %v, want America/New_York", time.Local)
	}
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func at(y int, mo time.Month, d, h, mi, s int) time.Time {
	return time.Date(y, mo, d, h, mi, s, 0, time.UTC)
}

// The capture time comes from the most trustworthy source present: an exact
// instant in the file, then the phone's own exact instant, then the file's
// wall clock read in the home zone, then the importer's guess.
func TestResolveCaptureTimeOrder(t *testing.T) {
	macInNewYork(t)
	shanghai := mustZone(t, "Asia/Shanghai")
	exact := at(2026, 7, 30, 6, 26, 42)
	wall := at(2026, 7, 30, 14, 26, 42) // the same moment on a Beijing clock
	client := at(2026, 3, 14, 1, 0, 0)  // adjusted in Photos: differs on purpose
	hint := at(2020, 1, 1, 0, 0, 0)

	cases := []struct {
		name   string
		ex     *util.ExifData
		client string
		hint   *time.Time
		want   *time.Time
	}{
		{"exif instant beats the client", &util.ExifData{TakenAt: &exact, TakenWall: &wall}, client.Format(time.RFC3339), &hint, &exact},
		{"client beats a zone-less exif clock", &util.ExifData{TakenWall: &wall}, client.Format(time.RFC3339Nano), &hint, &client},
		{"dart's toIso8601String", &util.ExifData{TakenWall: &wall}, "2026-03-14T01:00:00.000Z", nil, &client},
		{"exif clock in the home zone beats the hint", &util.ExifData{TakenWall: &wall}, "", &hint, &exact},
		{"unreadable client field is ignored", &util.ExifData{TakenWall: &wall}, "yesterday", nil, &exact},
		{"hint when the file has no time", &util.ExifData{}, "", &hint, &hint},
		{"nothing", &util.ExifData{}, "", nil, nil},
	}
	for _, c := range cases {
		got := resolveCaptureTime(c.ex, c.client, c.hint, shanghai)
		switch {
		case c.want == nil && got != nil:
			t.Errorf("%s: got %v, want nil", c.name, got)
		case c.want != nil && (got == nil || !got.Equal(*c.want)):
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		case got != nil && got.Location() != time.UTC:
			t.Errorf("%s: location %v, want UTC", c.name, got.Location())
		}
	}
}

type captureFixture struct {
	db      *database.DB
	handler *PhotoHandler
	router  *gin.Engine
}

func newCaptureFixture(t *testing.T, cfg *config.Config) *captureFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("storage.New error = %v", err)
	}
	h := &PhotoHandler{db: db, store: store, cfg: cfg}
	r := gin.New()
	r.POST("/api/photos/upload", h.Upload)
	r.POST("/api/photos/resumable/init", h.ResumableInit)
	r.PUT("/api/photos/resumable/:id", h.ResumableAppend)
	r.POST("/api/photos/resumable/:id/complete", h.ResumableComplete)
	r.POST("/api/import", h.StartImport)
	r.GET("/api/import/status", h.ImportStatus)
	return &captureFixture{db: db, handler: h, router: r}
}

func (f *captureFixture) upload(t *testing.T, filename string, data []byte, takenAt string) *model.Photo {
	t.Helper()
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	if takenAt != "" {
		_ = w.WriteField("taken_at", takenAt)
	}
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	part.Write(data)
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/photos/upload", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Device-ID", "phone-1")
	resp := httptest.NewRecorder()
	f.router.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("upload %s = %d %s", filename, resp.Code, resp.Body.String())
	}
	var p model.Photo
	if err := json.Unmarshal(resp.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// stored reads a photo back from the database, as the timeline will.
func (f *captureFixture) stored(t *testing.T, id string) *time.Time {
	t.Helper()
	p, err := f.db.GetPhoto(id)
	if err != nil || p == nil {
		t.Fatalf("GetPhoto(%s) = %v, %v", id, p, err)
	}
	return p.TakenAt
}

func wantInstant(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()
	if got == nil || !got.Equal(want) {
		t.Errorf("%s: taken_at = %v, want %v", what, got, want)
	}
}

// An iPhone JPEG with an offset tag is stored at its real instant, not 12
// hours late, and the EXIF instant wins over the phone's own field.
func TestUploadStoresTheEXIFInstant(t *testing.T) {
	macInNewYork(t)
	f := newCaptureFixture(t, nil)
	jpg := exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2026:07:30 14:26:42", OffsetTimeOriginal: "+08:00"})
	p := f.upload(t, "IMG_0001.JPG", jpg, "2026-03-14T01:00:00.000Z")
	wantInstant(t, "response", p.TakenAt, at(2026, 7, 30, 6, 26, 42))
	wantInstant(t, "stored", f.stored(t, p.ID), at(2026, 7, 30, 6, 26, 42))
}

// A screenshot's EXIF clock has no zone; the phone's exact instant is used.
func TestUploadPrefersThePhonesInstantToAZonelessClock(t *testing.T) {
	macInNewYork(t)
	f := newCaptureFixture(t, nil)
	png := exiftest.PNG(exiftest.Fields{DateTime: "2026:09:24 16:41:54"})
	p := f.upload(t, "IMG_0002.PNG", png, "2026-09-24T08:41:54.000Z")
	wantInstant(t, "stored", f.stored(t, p.ID), at(2026, 9, 24, 8, 41, 54))
}

// With no client instant, a zone-less clock is read in the home zone setting.
func TestUploadReadsAZonelessClockInTheHomeZone(t *testing.T) {
	macInNewYork(t)
	f := newCaptureFixture(t, &config.Config{MobileBackupEnabled: true, HomeTimeZone: "Asia/Tokyo"})
	jpg := exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2026:07:30 14:26:42"})
	p := f.upload(t, "IMG_0003.JPG", jpg, "")
	wantInstant(t, "stored", f.stored(t, p.ID), at(2026, 7, 30, 5, 26, 42))
}

// The resumable path shares the pipeline: a HEIC's offset tag is honoured.
func TestResumableUploadStoresTheEXIFInstant(t *testing.T) {
	macInNewYork(t)
	f := newCaptureFixture(t, nil)
	heic := exiftest.HEIC(exiftest.Fields{DateTimeOriginal: "2026:09:23 19:24:58", OffsetTimeOriginal: "+08:00"})
	sum := sha256.Sum256(heic)
	out := resumableInit(t, f.router, map[string]any{
		"checksum": hex.EncodeToString(sum[:]), "size": len(heic), "filename": "IMG_0004.HEIC",
		"asset_id": "asset-4", "taken_at": "2026-09-23T11:24:58.000Z",
	})
	id := out["upload_id"].(string)
	if resp := resumableAppend(t, f.router, id, 0, heic); resp.Code != http.StatusOK {
		t.Fatalf("append = %d %s", resp.Code, resp.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/api/photos/resumable/"+id+"/complete", nil)
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	f.router.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", resp.Code, resp.Body.String())
	}
	var p model.Photo
	json.Unmarshal(resp.Body.Bytes(), &p)
	wantInstant(t, "stored", f.stored(t, p.ID), at(2026, 9, 23, 11, 24, 58))
}

// A folder import of a Beijing library on a New York Mac: every source of a
// date is read in the home zone, or taken as the exact instant it is.
func TestImportReadsDatesInTheHomeZone(t *testing.T) {
	macInNewYork(t)
	f := newCaptureFixture(t, nil)
	src := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, data, 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("IMG_0010.jpg", exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2016:05:01 09:00:00"}))
	write("2016-05-02 090000.jpg", exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2016:05:02 09:00:00", OffsetTimeOriginal: "+02:00"}))
	write("2018-10-26 084952.png", exiftest.PNG(exiftest.Fields{Width: 1}))
	write("2019-06-03 193940.mp4", exiftest.MP4(at(2019, 6, 3, 11, 39, 40)))
	write("2019-06-04 193940.mov", exiftest.MP4(time.Time{}))
	// An mvhd 20 hours off the filename date is a camera with an unset
	// clock; the filename wins.
	write("2019-06-05 193940.mp4", exiftest.MP4(at(2019, 6, 6, 7, 39, 40)))
	undated := write("vacation.png", exiftest.PNG(exiftest.Fields{Width: 2}))
	mtime := at(2017, 2, 3, 4, 5, 6)
	if err := os.Chtimes(undated, mtime, mtime); err != nil {
		t.Fatal(err)
	}

	if resp := startImport(t, f.router, src); resp.Code != http.StatusAccepted {
		t.Fatalf("StartImport = %d %s", resp.Code, resp.Body.String())
	}
	if st := waitForImport(t, f.router); st["imported"] != float64(7) {
		t.Fatalf("import status %v, want 7 imported", st)
	}
	photos, err := f.db.ListPhotos("", nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*time.Time{}
	for _, p := range photos {
		got[p.Filename] = p.TakenAt
	}
	for name, want := range map[string]time.Time{
		"IMG_0010.jpg":          at(2016, 5, 1, 1, 0, 0),     // EXIF clock in Shanghai
		"2016-05-02 090000.jpg": at(2016, 5, 2, 7, 0, 0),     // EXIF offset beats the filename
		"2018-10-26 084952.png": at(2018, 10, 26, 0, 49, 52), // filename in Shanghai
		"2019-06-03 193940.mp4": at(2019, 6, 3, 11, 39, 40),  // mvhd, UTC
		"2019-06-04 193940.mov": at(2019, 6, 4, 11, 39, 40),  // no mvhd: filename in Shanghai
		"2019-06-05 193940.mp4": at(2019, 6, 5, 11, 39, 40),  // implausible mvhd: filename
		"vacation.png":          mtime,                       // the file's mtime, an instant
	} {
		wantInstant(t, name, got[name], want)
	}
	var text string
	if err := f.db.SQL().QueryRow(`SELECT CAST(taken_at AS TEXT) FROM photos WHERE filename = 'IMG_0010.jpg'`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(text, "+0000 UTC") {
		t.Errorf("stored taken_at %q, want UTC text", text)
	}
}
