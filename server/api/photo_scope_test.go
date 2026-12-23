package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

// scopedNode builds a node owned by "owner-1" holding one photo for the owner
// and one for a family member, served behind real auth middleware.
func scopedNode(t *testing.T, callerUserID string) *gin.Engine {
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

	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, p := range []struct{ id, owner string }{
		{"owner-photo", "owner-1"},
		{"member-photo", "member-2"},
	} {
		if err := db.CreatePhoto(&model.Photo{
			ID: p.id, Filename: p.id + ".jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: p.id + "-sum", DeviceID: "d1", TakenAt: &at,
			OwnerUserID: p.owner,
		}); err != nil {
			t.Fatalf("CreatePhoto(%s) error = %v", p.id, err)
		}
	}

	h := &PhotoHandler{db: db, store: store, cfg: &config.Config{UserID: "owner-1"}}
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)

	r := gin.New()
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	r.GET("/api/photos", h.List)
	r.GET("/api/photos/:id", h.Get)
	r.POST("/api/photos/thumbs", h.ThumbBatch)
	return r
}

func listIDs(t *testing.T, r *gin.Engine) map[string]bool {
	t.Helper()
	return listIDsAt(t, r, "/api/photos?scope=all")
}

func listIDsAt(t *testing.T, r *gin.Engine, url string) map[string]bool {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", w.Code, w.Body.String())
	}

	var body struct {
		Photos []struct {
			ID string `json:"id"`
		} `json:"photos"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	ids := map[string]bool{}
	for _, p := range body.Photos {
		ids[p.ID] = true
	}
	if body.Total != len(body.Photos) {
		t.Errorf("total = %d but page had %d — the count must use the same scope",
			body.Total, len(body.Photos))
	}
	return ids
}

// The owner's own timeline holds only the owner's photos: the family's are
// not mixed in (decided 2026-12-03).
func TestListAsOwnerShowsOnlyTheOwnersPhotosByDefault(t *testing.T) {
	ids := listIDs(t, scopedNode(t, "owner-1"))

	if !ids["owner-photo"] || ids["member-photo"] {
		t.Errorf("owner saw %v, want only owner-photo", ids)
	}
}

// ?view=all is the owner's 管理视图: the whole node, for tidying up space.
func TestListAsOwnerWithViewAllSeesEveryAccount(t *testing.T) {
	ids := listIDsAt(t, scopedNode(t, "owner-1"), "/api/photos?scope=all&view=all")

	if !ids["owner-photo"] || !ids["member-photo"] {
		t.Errorf("owner's 管理视图 showed %v, want both photos", ids)
	}
}

// Only the owner gets the 管理视图; a member asking for it gets their own.
func TestListAsMemberIgnoresViewAll(t *testing.T) {
	ids := listIDsAt(t, scopedNode(t, "member-2"), "/api/photos?scope=all&view=all")

	if ids["owner-photo"] || !ids["member-photo"] {
		t.Errorf("member asking for view=all saw %v, want only member-photo", ids)
	}
}

// A photo the 管理视图 lists must still open for the owner.
func TestOwnerCanStillOpenAMembersPhoto(t *testing.T) {
	r := scopedNode(t, "owner-1")

	req := httptest.NewRequest(http.MethodGet, "/api/photos/member-photo", nil)
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestListAsMemberHidesTheOwnersPhotos(t *testing.T) {
	ids := listIDs(t, scopedNode(t, "member-2"))

	if ids["owner-photo"] {
		t.Error("member saw the owner's photo")
	}
	if !ids["member-photo"] {
		t.Errorf("member could not see their own photo; got %v", ids)
	}
}

// Knowing a photo id must not be enough. 404 rather than 403: whether it exists
// on another account is not this account's business.
func TestFetchingAnotherAccountsPhotoIsNotFound(t *testing.T) {
	r := scopedNode(t, "member-2")

	req := httptest.NewRequest(http.MethodGet, "/api/photos/owner-photo", nil)
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
}

// The batch endpoint takes a list of ids straight from the client, so it is the
// easiest place to accidentally hand back someone else's picture.
func TestThumbBatchSkipsAnotherAccountsPhotos(t *testing.T) {
	r := scopedNode(t, "member-2")

	req := httptest.NewRequest(http.MethodPost, "/api/photos/thumbs",
		strings.NewReader(`{"ids":["owner-photo","member-photo"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	got := decodeBatch(t, w.Body.Bytes())
	if len(got["owner-photo"]) != 0 {
		t.Errorf("batch returned %d bytes for another account's photo",
			len(got["owner-photo"]))
	}
}

// Nothing verified yet is how every request looks while enforcement is off.
// It lists as the node's owner — the account its upload would land under —
// and cannot ask for the 管理视图, so a family member's photos stay out of it.
func TestUnverifiedRequestListsAsTheNodeOwner(t *testing.T) {
	r := scopedNode(t, "owner-1")

	req := httptest.NewRequest(http.MethodGet, "/api/photos?scope=all&view=all", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var body struct {
		Photos []struct {
			ID string `json:"id"`
		} `json:"photos"`
	}
	json.Unmarshal(w.Body.Bytes(), &body)
	if len(body.Photos) != 1 || body.Photos[0].ID != "owner-photo" {
		t.Errorf("unverified request saw %+v, want only owner-photo", body.Photos)
	}
}
