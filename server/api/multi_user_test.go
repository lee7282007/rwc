//go:build !lite

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// orgNode is a whole node (SetupRouter, enforcement on) with a registry
// beside it whose roster a test can change: the owner, one member, and an
// account that belongs to neither.
type orgNode struct {
	t   *testing.T
	r   *gin.Engine
	db  *database.DB
	cfg *config.Config

	mu     sync.Mutex
	roster []string
	down   bool
}

var orgTokens = map[string]string{"owner-tok": "owner-1", "member-tok": "member-2", "stranger-tok": "stranger-3"}

type tokenLookup struct{}

func (tokenLookup) LookupUser(token string) (string, error) {
	if id := orgTokens[token]; id != "" {
		return id, nil
	}
	return "", errors.New("unknown token")
}

func newOrgNode(t *testing.T) *orgNode {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_ENFORCE_AUTH", "1")
	n := &orgNode{t: t, roster: []string{"owner-1", "member-2"}}

	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		on := func(id string) bool {
			for _, m := range n.roster {
				if m == id {
					return true
				}
			}
			return false
		}
		switch r.URL.Path {
		case "/console/api/nodes/node-1/members":
			ck, err := r.Cookie("pb_session")
			if err != nil || orgTokens[ck.Value] != "owner-1" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			list := []map[string]string{}
			for _, id := range n.roster {
				m := map[string]string{"user_id": id, "phone": "138****0002"}
				if id == "owner-1" {
					m["nickname"] = "老板"
				}
				list = append(list, m)
			}
			json.NewEncoder(w).Encode(map[string]any{"members": list})
		case "/api/auth/me", "/api/servers":
			id := orgTokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			if id == "" {
				w.WriteHeader(http.StatusUnauthorized)
			} else if r.URL.Path == "/api/auth/me" {
				fmt.Fprintf(w, `{"id":%q}`, id)
			} else if on(id) {
				fmt.Fprint(w, `{"servers":[{"node_id":"node-1"}]}`)
			} else {
				fmt.Fprint(w, `{"servers":[]}`)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(reg.Close)

	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n.db = db
	n.cfg = &config.Config{UserID: "owner-1", NodeID: "node-1", RegistryURL: reg.URL,
		AccessToken: "owner-tok", MobileBackupEnabled: true}
	n.r = SetupRouter(db, store, nil, nil, nil, n.cfg, auth.New(tokenLookup{}, time.Minute, time.Hour), nil)
	return n
}

func (n *orgNode) set(roster []string, down bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.roster, n.down = roster, down
}

func (n *orgNode) send(req *http.Request, token, device string) *httptest.ResponseRecorder {
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if device != "" {
		req.Header.Set("X-Device-ID", device)
	}
	w := httptest.NewRecorder()
	n.r.ServeHTTP(w, req)
	return w
}

func (n *orgNode) do(token, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return n.send(req, token, "")
}

func (n *orgNode) want(code int, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	n.t.Helper()
	if w.Code != code {
		n.t.Fatalf("status = %d, want %d: %s", w.Code, code, w.Body)
	}
	return w
}

// join registers a device and returns the credential its phone keeps.
func (n *orgNode) join(token, device string) string {
	n.t.Helper()
	w := n.want(http.StatusCreated, n.do(token, "POST", "/api/devices/register",
		`{"name":"Phone","platform":"ios","device_id":"`+device+`"}`))
	var out struct {
		DeviceToken string `json:"device_token"`
	}
	if json.Unmarshal(w.Body.Bytes(), &out); out.DeviceToken == "" {
		n.t.Fatalf("no device credential in %s", w.Body)
	}
	return out.DeviceToken
}

func (n *orgNode) upload(token, device, content string) *httptest.ResponseRecorder {
	n.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, _ := mw.CreateFormFile("file", "a.jpg")
	fw.Write([]byte(content))
	mw.Close()
	req := httptest.NewRequest("POST", "/api/photos/upload", &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return n.send(req, token, device)
}

func idOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(w.Body.Bytes(), &p); p.ID == "" {
		t.Fatalf("no id in %s", w.Body)
	}
	return p.ID
}

func (n *orgNode) listed(token, query string) map[string]string {
	n.t.Helper()
	w := n.want(http.StatusOK, n.do(token, "GET", "/api/photos?"+query, ""))
	var out struct {
		Photos []struct {
			ID        string `json:"id"`
			OwnerName string `json:"owner_name"`
		} `json:"photos"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		n.t.Fatal(err)
	}
	ids := map[string]string{}
	for _, p := range out.Photos {
		ids[p.ID] = p.OwnerName
	}
	return ids
}

// The same picture in two accounts is two backups. Told "duplicate", the
// second phone would count a photo it cannot see as safe, and offer to
// delete its own copy.
func TestTheSamePictureIsBackedUpForEachUser(t *testing.T) {
	n := newOrgNode(t)
	n.join("owner-tok", "phone-1")
	n.join("member-tok", "phone-2")
	mine := idOf(t, n.want(http.StatusCreated, n.upload("owner-tok", "phone-1", "same bytes")))
	theirs := idOf(t, n.want(http.StatusCreated, n.upload("member-tok", "phone-2", "same bytes")))
	n.want(http.StatusConflict, n.upload("member-tok", "phone-2", "same bytes"))
	// Even one phone signed in to each account in turn.
	n.want(http.StatusCreated, n.upload("owner-tok", "shared-phone", "more bytes"))
	n.want(http.StatusCreated, n.upload("member-tok", "shared-phone", "more bytes"))

	if got := n.listed("owner-tok", ""); len(got) != 2 {
		t.Errorf("owner sees %v, want their own two", got)
	}
	n.want(http.StatusOK, n.send(httptest.NewRequest("DELETE", "/api/photos/"+theirs, nil), "member-tok", "phone-2"))
	n.want(http.StatusOK, n.do("owner-tok", "GET", "/api/photos/"+mine+"/original", ""))
}

func TestAStrangersAccountIsRefused(t *testing.T) {
	n := newOrgNode(t)
	n.want(http.StatusForbidden, n.upload("stranger-tok", "phone-9", "x"))
	n.want(http.StatusForbidden, n.do("stranger-tok", "GET", "/api/photos", ""))
	if w := n.do("stranger-tok", "POST", "/api/devices/register", `{"name":"P","platform":"ios","device_id":"phone-9"}`); w.Code < 400 {
		t.Errorf("a stranger registered a device: %d", w.Code)
	}
}

func TestSharingBetweenTwoUsers(t *testing.T) {
	n := newOrgNode(t)
	n.join("owner-tok", "phone-1")
	n.join("member-tok", "phone-2")
	n.want(http.StatusOK, n.do("owner-tok", "POST", "/api/system/users/sync", ""))
	mine := idOf(t, n.want(http.StatusCreated, n.upload("owner-tok", "phone-1", "owner pic")))
	theirs := idOf(t, n.want(http.StatusCreated, n.upload("member-tok", "phone-2", "member pic")))

	// The member can see who there is to share with.
	w := n.want(http.StatusOK, n.do("member-tok", "GET", "/api/system/users", ""))
	if !strings.Contains(w.Body.String(), "老板") || !strings.Contains(w.Body.String(), "138****0002") {
		t.Errorf("users = %s", w.Body)
	}

	album := idOf(t, n.want(http.StatusCreated, n.do("owner-tok", "POST", "/api/albums", `{"name":"出游"}`)))
	n.want(http.StatusBadRequest, n.do("owner-tok", "POST", "/api/albums/"+album+"/members", `{"user_id":"nobody"}`))
	n.want(http.StatusOK, n.do("owner-tok", "POST", "/api/albums/"+album+"/members", `{"user_id":"member-2","role":"contributor"}`))
	n.want(http.StatusOK, n.do("owner-tok", "POST", "/api/albums/"+album+"/photos", `{"photo_ids":["`+mine+`"]}`))
	n.want(http.StatusOK, n.do("member-tok", "POST", "/api/albums/"+album+"/photos", `{"photo_ids":["`+theirs+`"]}`))
	// The owner sees everyone's photos, but does not share them for others.
	second := idOf(t, n.want(http.StatusCreated, n.do("member-tok", "POST", "/api/albums", `{"name":"我的"}`)))
	n.want(http.StatusForbidden, n.do("member-tok", "POST", "/api/albums/"+second+"/photos", `{"photo_ids":["`+mine+`"]}`))
	n.want(http.StatusForbidden, n.do("owner-tok", "POST", "/api/albums/"+album+"/photos", `{"photo_ids":["`+theirs+`"]}`))

	w = n.want(http.StatusOK, n.do("member-tok", "GET", "/api/albums/"+album, ""))
	if s := w.Body.String(); !strings.Contains(s, `"owner_name":"老板"`) || !strings.Contains(s, `"my_role":"contributor"`) {
		t.Errorf("album as the member sees it = %s", s)
	}
	if got := n.listed("member-tok", "include_shared=1"); len(got) > 1 && got[mine] != "老板" {
		t.Errorf("shared photo has no owner name: %v", got)
	}

	// Seeing is not deleting, with or without a device header.
	n.want(http.StatusOK, n.do("member-tok", "GET", "/api/photos/"+mine, ""))
	n.want(http.StatusForbidden, n.do("member-tok", "DELETE", "/api/photos/"+mine, ""))
	n.want(http.StatusForbidden, n.send(httptest.NewRequest("DELETE", "/api/photos/"+mine, nil), "member-tok", "phone-1"))

	// And a member may leave.
	n.want(http.StatusOK, n.do("member-tok", "DELETE", "/api/albums/"+album+"/members/member-2", ""))
	n.want(http.StatusNotFound, n.do("member-tok", "GET", "/api/photos/"+mine, ""))
}

func TestRemovingAUserEndsTheirAccess(t *testing.T) {
	n := newOrgNode(t)
	n.join("owner-tok", "phone-1")
	device := n.join("member-tok", "phone-2")
	photo := idOf(t, n.want(http.StatusCreated, n.upload("member-tok", "phone-2", "member pic")))
	withDevice := func() int {
		req := httptest.NewRequest("GET", "/api/photos", nil)
		req.Header.Set("X-Device-Token", device)
		return n.send(req, "", "phone-2").Code
	}
	if c := withDevice(); c != http.StatusOK {
		t.Fatalf("device credential = %d before removal", c)
	}

	n.want(http.StatusOK, n.do("owner-tok", "POST", "/api/system/users/sync", ""))

	// A registry that is down, or answers with some other list, removes nobody.
	n.set([]string{"owner-1"}, true)
	n.want(http.StatusBadGateway, n.do("owner-tok", "POST", "/api/system/users/sync", ""))
	n.set([]string{}, false)
	n.want(http.StatusOK, n.do("owner-tok", "POST", "/api/system/users/sync", ""))
	if c := withDevice(); c != http.StatusOK {
		t.Fatalf("device credential = %d after a bad roster", c)
	}

	// Rows are dated to the second; someone who joined this very second is
	// deliberately left for the next pass.
	if _, err := n.db.SQL().Exec(`UPDATE node_users SET added_at = datetime('now', '-1 hour')`); err != nil {
		t.Fatal(err)
	}
	n.set([]string{"owner-1"}, false)
	n.want(http.StatusOK, n.do("owner-tok", "POST", "/api/system/users/sync", ""))
	if c := withDevice(); c != http.StatusUnauthorized {
		t.Errorf("device credential = %d after removal, want 401", c)
	}
	n.want(http.StatusForbidden, n.do("member-tok", "GET", "/api/photos", ""))
	n.want(http.StatusForbidden, n.upload("member-tok", "phone-2", "another"))
	// What they backed up stays, and still says whose it was.
	if got := n.listed("owner-tok", "view=all"); got[photo] != "138****0002" {
		t.Errorf("owner's whole-node view = %v", got)
	}

	// Invited again, they are back in.
	n.set([]string{"owner-1", "member-2"}, false)
	n.join("member-tok", "phone-2")
	n.want(http.StatusOK, n.do("member-tok", "GET", "/api/photos", ""))
}

func TestNodeSettingsAreTheAdmins(t *testing.T) {
	n := newOrgNode(t)
	n.join("owner-tok", "phone-1")
	n.join("member-tok", "phone-2")
	for _, r := range [][2]string{
		{"PUT", "/api/config"}, {"POST", "/api/import"}, {"GET", "/api/import/status"},
		{"POST", "/api/system/cleanup"}, {"GET", "/api/network/logs"}, {"GET", "/api/network/peers"},
		{"GET", "/api/system/auth-status"}, {"POST", "/api/system/users/sync"}, {"GET", "/api/plugins"},
	} {
		if w := n.do("member-tok", r[0], r[1], "{}"); w.Code != http.StatusForbidden {
			t.Errorf("%s %s as a member = %d, want 403", r[0], r[1], w.Code)
		}
	}
	w := n.want(http.StatusOK, n.do("member-tok", "GET", "/api/config", ""))
	if s := w.Body.String(); strings.Contains(s, "data_dir") || !strings.Contains(s, "home_time_zone") {
		t.Errorf("config for a member = %s", s)
	}
	n.want(http.StatusOK, n.do("owner-tok", "GET", "/api/import/status", ""))

	// Devices: your own only.
	w = n.want(http.StatusOK, n.do("member-tok", "GET", "/api/devices", ""))
	if s := w.Body.String(); strings.Contains(s, "phone-1") || !strings.Contains(s, "phone-2") {
		t.Errorf("devices for a member = %s", s)
	}
	if s := n.do("member-tok", "GET", "/api/network/status", "").Body.String(); strings.Contains(s, "phone-1") {
		t.Errorf("network status shows others' devices: %s", s)
	}
	n.want(http.StatusNotFound, n.do("member-tok", "DELETE", "/api/devices/phone-1", ""))
	n.want(http.StatusOK, n.do("member-tok", "DELETE", "/api/devices/phone-2", ""))
}
