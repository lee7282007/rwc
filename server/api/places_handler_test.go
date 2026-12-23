package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

func placesRouter(t *testing.T) (*gin.Engine, *database.DB) {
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
	r.GET("/api/photos/places", h.Places)
	r.GET("/api/photos/in-bounds", h.PhotosInBounds)
	return r, db
}

func located(t *testing.T, db *database.DB, id string, lat, lon float64, at time.Time) {
	t.Helper()
	ts := at
	p := &model.Photo{
		ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1,
		Checksum: id + "-sum", DeviceID: "d1", TakenAt: &ts,
		Latitude: &lat, Longitude: &lon,
	}
	if err := db.CreatePhoto(p); err != nil {
		t.Fatalf("CreatePhoto error = %v", err)
	}
}

func TestPlacesEndpoint(t *testing.T) {
	r, db := placesRouter(t)
	base := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	located(t, db, "bj-1", 39.9103, 116.4074, base)
	located(t, db, "bj-2", 39.9104, 116.4075, base.Add(time.Hour))
	located(t, db, "xm-1", 24.4554, 118.0904, base)

	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/photos/places?cell=0.05", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.Code, resp.Body.String())
	}
	var body struct {
		Places       []*model.Place `json:"places"`
		LocatedTotal int            `json:"located_total"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error = %v", err)
	}
	if len(body.Places) != 2 {
		t.Fatalf("got %d places, want 2", len(body.Places))
	}
	if body.LocatedTotal != 3 {
		t.Errorf("located_total = %d, want 3", body.LocatedTotal)
	}
	if body.Places[0].Count != 2 {
		t.Errorf("largest cluster count = %d, want 2", body.Places[0].Count)
	}
}

func TestPhotosInBoundsEndpoint(t *testing.T) {
	r, db := placesRouter(t)
	base := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	located(t, db, "inside", 39.91, 116.40, base)
	located(t, db, "outside", 24.45, 118.09, base)

	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet,
		"/api/photos/in-bounds?min_lat=39.9&max_lat=39.95&min_lon=116.35&max_lon=116.45", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.Code, resp.Body.String())
	}
	var body struct {
		Photos []*model.Photo `json:"photos"`
		Total  int            `json:"total"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	if body.Total != 1 || body.Photos[0].ID != "inside" {
		t.Errorf("got %+v, want just 'inside'", body.Photos)
	}
}

// A box given corner-first (max before min) should still work rather than
// silently returning nothing.
func TestPhotosInBoundsToleratesSwappedCorners(t *testing.T) {
	r, db := placesRouter(t)
	located(t, db, "inside", 39.91, 116.40, time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC))

	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet,
		"/api/photos/in-bounds?min_lat=39.95&max_lat=39.9&min_lon=116.45&max_lon=116.35", nil))
	var body struct {
		Total int `json:"total"`
	}
	json.Unmarshal(resp.Body.Bytes(), &body)
	if body.Total != 1 {
		t.Errorf("total = %d, want 1", body.Total)
	}
}

func TestPhotosInBoundsRequiresAllParams(t *testing.T) {
	r, _ := placesRouter(t)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, httptest.NewRequest(http.MethodGet,
		"/api/photos/in-bounds?min_lat=39.9", nil))
	if resp.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.Code)
	}
}
