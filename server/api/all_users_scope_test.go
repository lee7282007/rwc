package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Multi-user rules (decided 2026-12-03): recordings and memos are private to
// whoever made them. The node's owner, who may see every photo in the
// 管理视图, sees none of the other users' recordings or memos.

func TestTheOwnerDoesNotSeeAMembersRecordings(t *testing.T) {
	n := newRecNode(t, "owner-1")
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)
	for _, r := range []struct{ id, owner string }{{"mine", "owner-1"}, {"members", "member-2"}} {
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
		t.Errorf("owner saw %+v, want only their own", l.Recordings)
	}
	if w := n.do(t, http.MethodGet, "/api/recordings/members/file", "phone", nil); w.Code != http.StatusNotFound {
		t.Errorf("owner fetched a member's recording: %d", w.Code)
	}
}

func TestTheOwnerDoesNotSeeAMembersMemos(t *testing.T) {
	n := newMemoNode(t, "owner-1")
	if err := n.db.CreateMemo(&model.Memo{Text: "the member's", OwnerUserID: "member-2"}); err != nil {
		t.Fatal(err)
	}
	if err := n.db.CreateMemo(&model.Memo{Text: "the owner's", OwnerUserID: "owner-1"}); err != nil {
		t.Fatal(err)
	}
	w := n.do(t, http.MethodGet, "/api/memos", "phone", nil)
	if strings.Contains(w.Body.String(), "the member's") || !strings.Contains(w.Body.String(), "the owner's") {
		t.Errorf("owner sees %s", w.Body)
	}
}

// A member's private album stays out of the owner's album list; the
// 管理视图 (?view=all) still shows it.
func TestAMembersPrivateAlbumIsOnlyInTheOwnersViewAll(t *testing.T) {
	member := newAlbumNode(t, "member-2")
	id := albumIDFrom(t, member.do(t, http.MethodPost, "/api/albums", `{"name":"Mine"}`))

	owner := viewAs(t, member.db, "owner-1")
	listed := func(url string) bool {
		var body struct {
			Albums []struct {
				ID string `json:"id"`
			} `json:"albums"`
		}
		json.Unmarshal(owner.do(t, http.MethodGet, url, "").Body.Bytes(), &body)
		for _, a := range body.Albums {
			if a.ID == id {
				return true
			}
		}
		return false
	}
	if listed("/api/albums") {
		t.Error("a member's private album was in the owner's album list")
	}
	if !listed("/api/albums?view=all") {
		t.Error("the owner's 管理视图 left out a member's album")
	}
}
