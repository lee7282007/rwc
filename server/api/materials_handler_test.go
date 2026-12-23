//go:build !lite

package api

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/materials"
)

func newMaterialNode(t *testing.T) (*docNode, *materials.Store) {
	t.Helper()
	n := newDocNode(t)
	s := &materials.Store{DB: n.db, DataDir: func() string { return n.data }, NodeOwner: func() string { return "owner-1" }}
	registerMaterialRoutes(n.r.Group("/api"), s, materials.NewMedia(s), n.db, &config.Config{UserID: "owner-1"})
	return n, s
}

func matUpload(t *testing.T, n *docNode, fields [][2]string, name, content string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range fields {
		w.WriteField(f[0], f[1])
	}
	fw, _ := w.CreateFormFile("file", name)
	fw.Write([]byte(content))
	w.Close()
	return n.do(t, http.MethodPost, "/api/materials", [2]string{w.FormDataContentType(), buf.String()})
}

func matID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m, ok := decode(t, rec)["material"].(map[string]any)
	if !ok {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return itoa(int64(m["id"].(float64)))
}

func TestMaterialsAPI(t *testing.T) {
	n, _ := newMaterialNode(t)
	rec := matUpload(t, n, [][2]string{{"folder", "惯导"}}, "a.mp4", "0123456789")
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}
	id := matID(t, rec)
	if rec := matUpload(t, n, nil, "a.exe", "x"); rec.Code != http.StatusBadRequest {
		t.Fatalf("not media = %d", rec.Code)
	}
	if left, _ := os.ReadDir(filepath.Join(n.data, ".material-tmp")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	list := decode(t, n.do(t, http.MethodGet, "/api/materials?folder="+url.QueryEscape("惯导"), nil))["materials"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %v", list)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/materials/"+id+"/file", nil)
	req.Header.Set("Range", "bytes=2-4")
	rec = httptest.NewRecorder()
	n.r.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "234" || rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec := n.do(t, http.MethodGet, "/api/materials/"+id+"/thumb", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("no cover yet = %d", rec.Code)
	}
	if rec := n.do(t, http.MethodPatch, "/api/materials/"+id, map[string]string{"folder": "../../etc"}); rec.Code == http.StatusOK {
		if _, err := os.Stat(filepath.Join(n.data, "materials", "etc", "a.mp4")); err != nil {
			t.Fatal("a folder with .. left materials/")
		}
	}
	if rec := n.do(t, http.MethodPost, "/api/materials/folders", map[string]string{"folder": "新的"}); rec.Code != http.StatusNoContent {
		t.Fatalf("make folder = %d %s", rec.Code, rec.Body)
	}
	if rec := n.do(t, http.MethodPatch, "/api/materials/folders", map[string]string{"from": "etc", "to": "新的"}); rec.Code != http.StatusConflict {
		t.Fatalf("folder onto another = %d %s", rec.Code, rec.Body)
	}
	if rec := n.do(t, http.MethodDelete, "/api/materials/"+id, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec := n.do(t, http.MethodPost, "/api/materials/"+id+"/undelete", nil); rec.Code != http.StatusOK {
		t.Fatalf("undelete = %d %s", rec.Code, rec.Body)
	}
}

func TestMaterialsStayOutOfPhotos(t *testing.T) {
	n, s := newMaterialNode(t)
	os.MkdirAll(filepath.Join(n.data, "materials"), 0o755)
	os.WriteFile(filepath.Join(n.data, "materials", "a.png"), []byte("x"), 0o644)
	if _, err := s.Rescan("owner-1"); err != nil {
		t.Fatal(err)
	}
	photos, err := n.db.ListPhotosAfterID("", 10)
	if err != nil || len(photos) != 0 {
		t.Fatalf("photos = %d, %v", len(photos), err)
	}
}

// A member sees and changes only their own, and a scan they ask for finds
// things for the node's owner, not for them.
func TestMaterialsAreTheirOwners(t *testing.T) {
	n, s := newMaterialNode(t)
	member := gin.New()
	member.Use(func(c *gin.Context) { c.Set(authUserIDKey, "member-2") })
	registerMaterialRoutes(member.Group("/api"), s, materials.NewMedia(s), n.db, &config.Config{UserID: "owner-1"})
	m := &docNode{r: member, db: n.db, data: n.data}

	id := matID(t, matUpload(t, n, nil, "a.mp4", "a"))
	for _, c := range [][2]string{{"GET", ""}, {"GET", "/file"}, {"GET", "/play"}, {"GET", "/thumb"}, {"DELETE", ""}, {"POST", "/undelete"}} {
		if rec := m.do(t, c[0], "/api/materials/"+id+c[1], nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d", c[0], c[1], rec.Code)
		}
	}
	os.WriteFile(filepath.Join(n.data, "materials", "b.mp4"), []byte("b"), 0o644)
	if rec := m.do(t, http.MethodPost, "/api/materials/rescan", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("rescan = %d", rec.Code)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if ms, _ := n.db.LiveMaterials("owner-1"); len(ms) == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the scan did not list the file for the owner")
		}
	}
	if body := m.do(t, http.MethodGet, "/api/materials", nil).Body.String(); strings.Contains(body, ".mp4") {
		t.Errorf("the member's list = %s", body)
	}
}
