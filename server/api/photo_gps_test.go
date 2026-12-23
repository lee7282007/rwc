package api

import (
	"bytes"
	"encoding/binary"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// TestUploadStoresGPSFromExif covers the end of the chain: a photo carrying a
// GPS fix must land in the library with its coordinates indexed, so the app can
// filter by place without re-reading every original.
func TestUploadStoresGPSFromExif(t *testing.T) {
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
	w := multipart.NewWriter(body)
	if err := w.WriteField("filename", "beijing.jpg"); err != nil {
		t.Fatalf("WriteField error = %v", err)
	}
	part, err := w.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="file"; filename="beijing.jpg"`},
		"Content-Type":        {"image/jpeg"},
	})
	if err != nil {
		t.Fatalf("CreatePart error = %v", err)
	}
	if _, err := part.Write(jpegWithGPS()); err != nil {
		t.Fatalf("Write error = %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/photos/upload", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body=%s", resp.Code, http.StatusCreated, resp.Body.String())
	}

	photos, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatalf("ListPhotos error = %v", err)
	}
	if len(photos) != 1 {
		t.Fatalf("stored %d photos, want 1", len(photos))
	}
	p := photos[0]
	if p.Latitude == nil || p.Longitude == nil {
		t.Fatalf("GPS not stored: lat=%v lon=%v", p.Latitude, p.Longitude)
	}
	if *p.Latitude < 39.9 || *p.Latitude > 39.92 {
		t.Errorf("Latitude = %v, want ≈39.91", *p.Latitude)
	}
	if *p.Longitude < 116.4 || *p.Longitude > 116.42 {
		t.Errorf("Longitude = %v, want ≈116.41", *p.Longitude)
	}

	// And it must survive the round trip out through the API.
	got, err := db.GetPhoto(p.ID)
	if err != nil {
		t.Fatalf("GetPhoto error = %v", err)
	}
	if got.Latitude == nil || got.Longitude == nil {
		t.Errorf("GetPhoto lost the GPS fix")
	}
}

// A photo with no GPS must stay null rather than picking up a bogus location.
func TestUploadWithoutGPSStoresNull(t *testing.T) {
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
	w := multipart.NewWriter(body)
	_ = w.WriteField("filename", "clip.mp4")
	part, _ := w.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="file"; filename="clip.mp4"`},
		"Content-Type":        {"video/mp4"},
	})
	part.Write(minimalMP4())
	w.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/photos/upload", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Device-ID", "device-1")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusCreated {
		t.Fatalf("status = %d; body=%s", resp.Code, resp.Body.String())
	}
	photos, _ := db.ListPhotos("", nil, 10)
	if len(photos) != 1 {
		t.Fatalf("stored %d photos, want 1", len(photos))
	}
	if photos[0].Latitude != nil || photos[0].Longitude != nil {
		t.Errorf("expected null GPS, got %v,%v", photos[0].Latitude, photos[0].Longitude)
	}
}

// jpegWithGPS builds a minimal JPEG whose APP1 segment carries a GPS fix at
// roughly Beijing. Only the marker bytes and the EXIF block matter here — the
// upload path sniffs the type and reads EXIF, it never decodes the image.
func jpegWithGPS() []byte {
	be := binary.BigEndian

	// --- TIFF/EXIF block with a GPS IFD ---
	const (
		gpsIFDOff = 26
		latOff    = 80
		lonOff    = 104
	)
	tiff := make([]byte, 128)
	copy(tiff[0:], []byte{'M', 'M', 0, 42})
	be.PutUint32(tiff[4:], 8)
	be.PutUint16(tiff[8:], 1)
	be.PutUint16(tiff[10:], 0x8825) // GPSInfoIFDPointer
	be.PutUint16(tiff[12:], 4)
	be.PutUint32(tiff[14:], 1)
	be.PutUint32(tiff[18:], gpsIFDOff)
	be.PutUint32(tiff[22:], 0)

	be.PutUint16(tiff[gpsIFDOff:], 4)
	e := gpsIFDOff + 2
	entry := func(off int, tag, typ uint16, count uint32, val func([]byte)) {
		be.PutUint16(tiff[off:], tag)
		be.PutUint16(tiff[off+2:], typ)
		be.PutUint32(tiff[off+4:], count)
		val(tiff[off+8:])
	}
	entry(e, 0x0001, 2, 2, func(d []byte) { d[0] = 'N' })
	entry(e+12, 0x0002, 5, 3, func(d []byte) { be.PutUint32(d, latOff) })
	entry(e+24, 0x0003, 2, 2, func(d []byte) { d[0] = 'E' })
	entry(e+36, 0x0004, 5, 3, func(d []byte) { be.PutUint32(d, lonOff) })
	be.PutUint32(tiff[e+48:], 0)

	// 39°54'37.1"N  116°24'26.6"E
	lat := [3][2]uint32{{39, 1}, {54, 1}, {371, 10}}
	lon := [3][2]uint32{{116, 1}, {24, 1}, {266, 10}}
	for i := 0; i < 3; i++ {
		be.PutUint32(tiff[latOff+i*8:], lat[i][0])
		be.PutUint32(tiff[latOff+i*8+4:], lat[i][1])
		be.PutUint32(tiff[lonOff+i*8:], lon[i][0])
		be.PutUint32(tiff[lonOff+i*8+4:], lon[i][1])
	}

	// --- wrap in a JPEG APP1 segment ---
	payload := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xFF, 0xD8, 0xFF, 0xE1}
	size := make([]byte, 2)
	be.PutUint16(size, uint16(len(payload)+2))
	out = append(out, size...)
	out = append(out, payload...)
	return append(out, 0xFF, 0xD9)
}
