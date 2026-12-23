package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

// TestListFiltersByDeviceAcrossPages is the regression test for the desktop
// device picker showing "0 张图片". Imported photos are older than every phone
// photo, so they never appear in the newest page — filtering must happen in the
// query, not on whatever page the client happens to hold.
func TestListFiltersByDeviceAcrossPages(t *testing.T) {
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

	// 150 recent phone photos, then 3 much older imported ones.
	base := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 150; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		mustCreatePhoto(t, db, fmt.Sprintf("phone-%d", i), "phone-device", at)
	}
	old := time.Date(2023, 11, 7, 23, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		at := old.Add(time.Duration(i) * time.Minute)
		mustCreatePhoto(t, db, fmt.Sprintf("imported-%d", i), importDeviceID, at)
	}

	h := &PhotoHandler{db: db, store: store}
	r := gin.New()
	r.GET("/api/photos", h.List)

	// A default page holds only the newest photos — none of them imported.
	firstPage := listPhotos(t, r, "/api/photos?limit=100&scope=all")
	for _, p := range firstPage {
		if p.DeviceID == importDeviceID {
			t.Fatal("setup wrong: imported photo appeared in the newest page")
		}
	}

	// Filtering by device must still find them.
	got := listPhotos(t, r, "/api/photos?limit=100&scope=all&device_id="+importDeviceID)
	if len(got) != 3 {
		t.Fatalf("device_id filter returned %d photos, want 3", len(got))
	}
	for _, p := range got {
		if p.DeviceID != importDeviceID {
			t.Errorf("photo %s has device %q, want %q", p.Filename, p.DeviceID, importDeviceID)
		}
	}

	// And the phone filter must not pick up the imported ones.
	phone := listPhotos(t, r, "/api/photos?limit=200&scope=all&device_id=phone-device")
	if len(phone) != 150 {
		t.Fatalf("phone filter returned %d photos, want 150", len(phone))
	}
}

// TestListDeviceFilterExcludesLegacyRows guards the strict-filter choice: an
// explicit picker selection must not fold in legacy rows with no device_id.
func TestListDeviceFilterExcludesLegacyRows(t *testing.T) {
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

	at := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	mustCreatePhoto(t, db, "legacy", "", at)
	mustCreatePhoto(t, db, "imported", importDeviceID, at.Add(time.Minute))

	h := &PhotoHandler{db: db, store: store}
	r := gin.New()
	r.GET("/api/photos", h.List)

	got := listPhotos(t, r, "/api/photos?limit=50&scope=all&device_id="+importDeviceID)
	if len(got) != 1 {
		t.Fatalf("returned %d photos, want 1 (legacy row must be excluded)", len(got))
	}
	if got[0].Filename != "imported" {
		t.Errorf("returned %q, want %q", got[0].Filename, "imported")
	}
}

func mustCreatePhoto(t *testing.T, db *database.DB, name, deviceID string, takenAt time.Time) {
	t.Helper()
	at := takenAt
	p := &model.Photo{
		ID:       name + "-id",
		Filename: name,
		MimeType: "image/jpeg",
		Size:     1,
		Checksum: name + "-sum",
		DeviceID: deviceID,
		TakenAt:  &at,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto(%s) error = %v", name, err)
	}
}

func listPhotos(t *testing.T, r *gin.Engine, url string) []*model.Photo {
	t.Helper()
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, url, nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d; body=%s", url, resp.Code, resp.Body.String())
	}
	var body struct {
		Photos []*model.Photo `json:"photos"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error = %v; body=%s", err, resp.Body.String())
	}
	return body.Photos
}

// TestListReportsLibraryTotal covers the header count: it must reflect the
// whole library (or the filtered device), not the size of the returned page.
func TestListReportsLibraryTotal(t *testing.T) {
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

	base := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 150; i++ {
		mustCreatePhoto(t, db, fmt.Sprintf("phone-%d", i), "phone-device", base.Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 7; i++ {
		mustCreatePhoto(t, db, fmt.Sprintf("imported-%d", i), importDeviceID,
			time.Date(2019, 3, 1, 0, i, 0, 0, time.UTC))
	}

	h := &PhotoHandler{db: db, store: store}
	r := gin.New()
	r.GET("/api/photos", h.List)

	// A 100-row page out of 157 photos must still report 157.
	if got, want := listTotal(t, r, "/api/photos?limit=100&scope=all"), 157; got != want {
		t.Errorf("total = %d, want %d (page held 100)", got, want)
	}
	// Filtered view reports the filtered total.
	if got, want := listTotal(t, r, "/api/photos?limit=100&scope=all&device_id="+importDeviceID), 7; got != want {
		t.Errorf("filtered total = %d, want %d", got, want)
	}
}

func listTotal(t *testing.T, r *gin.Engine, url string) int {
	t.Helper()
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, url, nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", url, resp.Code)
	}
	var body struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error = %v", err)
	}
	return body.Total
}

// The list carries burst grouping so the app can collapse runs stored in full.
func TestListAttachesBursts(t *testing.T) {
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
	base := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	mustCreatePhoto(t, db, "one", "phone", base)
	mustCreatePhoto(t, db, "two", "phone", base.Add(time.Second))
	mustCreatePhoto(t, db, "solo", "phone", base.Add(time.Hour))
	if err := db.ReplaceBurstMembers(map[string]string{"one-id": "two-id", "two-id": "two-id"}); err != nil {
		t.Fatal(err)
	}

	h := &PhotoHandler{db: db, store: store}
	r := gin.New()
	r.GET("/api/photos", h.List)
	got := map[string]*model.Photo{}
	for _, p := range listPhotos(t, r, "/api/photos?limit=100&scope=all") {
		got[p.ID] = p
	}
	if got["two-id"].BurstRepID != "two-id" || got["two-id"].BurstCount != 2 {
		t.Errorf("representative = %+v", got["two-id"])
	}
	if got["one-id"].BurstRepID != "two-id" || got["one-id"].BurstCount != 0 {
		t.Errorf("member = %+v", got["one-id"])
	}
	if got["solo-id"].BurstRepID != "" {
		t.Errorf("solo = %+v", got["solo-id"])
	}
}
