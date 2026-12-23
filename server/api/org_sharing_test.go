package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A viewer looks; only contributors and the owner add photos.
func TestViewerCannotAddPhotos(t *testing.T) {
	owner := newAlbumNode(t, "owner-1")
	id := albumIDFrom(t, owner.do(t, http.MethodPost, "/api/albums", `{"name":"资料"}`))
	if w := owner.do(t, http.MethodPost, "/api/albums/"+id+"/members", `{"user_id":"member-2","role":"viewer"}`); w.Code != http.StatusOK {
		t.Fatalf("add viewer status = %d, body = %s", w.Code, w.Body.String())
	}

	member := viewAs(t, owner.db, "member-2")
	if w := member.do(t, http.MethodPost, "/api/albums/"+id+"/photos", `{"photo_ids":["member-photo"]}`); w.Code != http.StatusForbidden {
		t.Errorf("viewer add photos status = %d, want 403", w.Code)
	}

	if w := owner.do(t, http.MethodPost, "/api/albums/"+id+"/members", `{"user_id":"member-2","role":"contributor"}`); w.Code != http.StatusOK {
		t.Fatalf("promote status = %d", w.Code)
	}
	if w := member.do(t, http.MethodPost, "/api/albums/"+id+"/photos", `{"photo_ids":["member-photo"]}`); w.Code != http.StatusOK {
		t.Errorf("contributor add photos status = %d, body = %s", w.Code, w.Body.String())
	}

	if w := owner.do(t, http.MethodPost, "/api/albums/"+id+"/members", `{"user_id":"member-2","role":"owner"}`); w.Code != http.StatusBadRequest {
		t.Errorf("granting ownership status = %d, want 400", w.Code)
	}
}

// An album created for everyone reaches a registered user with no member row,
// and the list says what they may do.
func TestAudienceAllAlbumOverTheAPI(t *testing.T) {
	owner := newAlbumNode(t, "owner-1")
	if _, err := owner.db.IssueDeviceCredential("phone-2", "member-2"); err != nil {
		t.Fatal(err)
	}
	id := albumIDFrom(t, owner.do(t, http.MethodPost, "/api/albums", `{"name":"公告","audience":"all"}`))

	member := viewAs(t, owner.db, "member-2")
	w := member.do(t, http.MethodGet, "/api/albums", "")
	var body struct {
		Albums []struct {
			ID       string `json:"id"`
			Audience string `json:"audience"`
			MyRole   string `json:"my_role"`
		} `json:"albums"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Albums) != 1 || body.Albums[0].ID != id || body.Albums[0].Audience != "all" || body.Albums[0].MyRole != "contributor" {
		t.Errorf("albums = %+v, want the album for all as contributor", body.Albums)
	}

	if w := owner.do(t, http.MethodPost, "/api/albums", `{"name":"x","audience":"everyone"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad audience status = %d, want 400", w.Code)
	}
}
