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

// albumNode is a node owned by "owner-1" whose two accounts each have a photo,
// served behind the real auth middleware as callerUserID.
type albumNode struct {
	r  *gin.Engine
	db *database.DB
}

func newAlbumNode(t *testing.T, callerUserID string) albumNode {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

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
	for _, id := range []string{"owner-1", "member-2"} {
		if err := db.AddNodeUser(id); err != nil {
			t.Fatal(err)
		}
	}
	return viewAs(t, db, callerUserID)
}

// viewAs opens a second view over the same node as a different account, which
// is what every cross-account assertion here needs.
func viewAs(t *testing.T, db *database.DB, callerUserID string) albumNode {
	t.Helper()
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	cfg := &config.Config{UserID: "owner-1"}
	ah := &AlbumHandler{db: db, cfg: cfg}
	ph := &PhotoHandler{db: db, store: store, cfg: cfg}
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)

	r := gin.New()
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	r.POST("/api/albums", ah.Create)
	r.GET("/api/albums", ah.List)
	r.GET("/api/albums/:id", ah.Get)
	r.POST("/api/albums/:id/photos", ah.AddPhotos)
	r.POST("/api/albums/:id/members", ah.AddMember)
	r.DELETE("/api/albums/:id/members/:user_id", ah.RemoveMember)
	r.PUT("/api/albums/:id", ah.Update)
	r.GET("/api/photos/:id", ph.Get)
	return albumNode{r: r, db: db}
}

func (n albumNode) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	n.r.ServeHTTP(w, req)
	return w
}

func albumIDFrom(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != http.StatusCreated {
		t.Fatalf("create album status = %d, body = %s", w.Code, w.Body.String())
	}
	var a struct {
		ID          string `json:"id"`
		OwnerUserID string `json:"owner_user_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("decode album: %v", err)
	}
	return a.ID
}

func TestCreatedAlbumBelongsToTheAccountThatMadeIt(t *testing.T) {
	n := newAlbumNode(t, "member-2")
	id := albumIDFrom(t, n.do(t, http.MethodPost, "/api/albums", `{"name":"Trip"}`))

	members, err := n.db.ListAlbumMembers(id)
	if err != nil {
		t.Fatalf("ListAlbumMembers() error = %v", err)
	}
	if len(members) != 1 || members[0].UserID != "member-2" {
		t.Errorf("members = %+v, want member-2 as owner", members)
	}
}

// An album is private until it is shared, and the list must reflect that.
func TestAlbumListOnlyShowsAlbumsYouAreOn(t *testing.T) {
	owner := newAlbumNode(t, "owner-1")
	id := albumIDFrom(t, owner.do(t, http.MethodPost, "/api/albums", `{"name":"Family"}`))

	// A second view over the same node, acting as the other account.
	other := viewAs(t, owner.db, "member-2")
	w := other.do(t, http.MethodGet, "/api/albums", "")
	var body struct {
		Albums []struct {
			ID string `json:"id"`
		} `json:"albums"`
	}
	json.Unmarshal(w.Body.Bytes(), &body)
	for _, a := range body.Albums {
		if a.ID == id {
			t.Error("an album was listed for an account that is not a member")
		}
	}
}

// The whole point of stage 4, end to end: share an album, and the photo inside
// it becomes fetchable by someone who does not own it.
func TestSharingAnAlbumOpensItsPhotosToTheMember(t *testing.T) {
	n := newAlbumNode(t, "owner-1")
	id := albumIDFrom(t, n.do(t, http.MethodPost, "/api/albums", `{"name":"Family"}`))

	if w := n.do(t, http.MethodPost, "/api/albums/"+id+"/photos",
		`{"photo_ids":["owner-photo"]}`); w.Code != http.StatusOK {
		t.Fatalf("add photo status = %d, body = %s", w.Code, w.Body.String())
	}

	// Before sharing, the other account cannot reach that photo.
	member := viewAs(t, n.db, "member-2")
	before := member.do(t, http.MethodGet, "/api/photos/owner-photo", "")
	if before.Code != http.StatusNotFound {
		t.Fatalf("unshared photo status = %d, want 404", before.Code)
	}

	if w := n.do(t, http.MethodPost, "/api/albums/"+id+"/members",
		`{"user_id":"member-2"}`); w.Code != http.StatusOK {
		t.Fatalf("add member status = %d, body = %s", w.Code, w.Body.String())
	}

	after := member.do(t, http.MethodGet, "/api/photos/owner-photo", "")
	if after.Code != http.StatusOK {
		t.Errorf("shared photo status = %d, want 200 — sharing did not reach the photo",
			after.Code)
	}
}

// Sharing has to be revocable, and revoking has to close the photo again.
func TestRemovingAMemberClosesThePhotoAgain(t *testing.T) {
	n := newAlbumNode(t, "owner-1")
	id := albumIDFrom(t, n.do(t, http.MethodPost, "/api/albums", `{"name":"Family"}`))
	n.do(t, http.MethodPost, "/api/albums/"+id+"/photos", `{"photo_ids":["owner-photo"]}`)
	n.do(t, http.MethodPost, "/api/albums/"+id+"/members", `{"user_id":"member-2"}`)

	member := viewAs(t, n.db, "member-2")
	if w := member.do(t, http.MethodGet, "/api/photos/owner-photo", ""); w.Code != http.StatusOK {
		t.Fatalf("photo not shared to begin with: %d", w.Code)
	}

	if w := n.do(t, http.MethodDelete, "/api/albums/"+id+"/members/member-2", ""); w.Code != http.StatusOK {
		t.Fatalf("remove member status = %d, body = %s", w.Code, w.Body.String())
	}

	if w := member.do(t, http.MethodGet, "/api/photos/owner-photo", ""); w.Code != http.StatusNotFound {
		t.Errorf("photo status after revoking = %d, want 404", w.Code)
	}
}

// An album must not become a way to pull in any photo id on the node.
func TestCannotShareAPhotoYouCannotSee(t *testing.T) {
	n := newAlbumNode(t, "member-2")
	id := albumIDFrom(t, n.do(t, http.MethodPost, "/api/albums", `{"name":"Mine"}`))

	w := n.do(t, http.MethodPost, "/api/albums/"+id+"/photos",
		`{"photo_ids":["owner-photo"]}`)
	if w.Code != http.StatusForbidden {
		t.Errorf("adding another account's photo = %d, want 403", w.Code)
	}
}

// Being on an album lets you look, not administer.
func TestAMemberCannotRenameSomeoneElsesAlbum(t *testing.T) {
	n := newAlbumNode(t, "owner-1")
	id := albumIDFrom(t, n.do(t, http.MethodPost, "/api/albums", `{"name":"Family"}`))
	n.do(t, http.MethodPost, "/api/albums/"+id+"/members", `{"user_id":"member-2"}`)

	member := viewAs(t, n.db, "member-2")
	if w := member.do(t, http.MethodGet, "/api/albums/"+id, ""); w.Code != http.StatusOK {
		t.Fatalf("member cannot open the album they were added to: %d", w.Code)
	}

	w := member.do(t, http.MethodPut, "/api/albums/"+id, `{"name":"Renamed"}`)
	if w.Code != http.StatusForbidden {
		t.Errorf("member renaming the album = %d, want 403", w.Code)
	}
}
