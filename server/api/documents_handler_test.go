package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/documents"
)

type docNode struct {
	r        *gin.Engine
	db       *database.DB
	data     string
	projects string
}

func newDocNode(t *testing.T) *docNode {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	data, projects := t.TempDir(), t.TempDir()
	cfg := &config.Config{UserID: "owner-1", ProjectsDir: projects}
	docs := &documents.Store{DB: db, DataDir: func() string { return data }}
	r := gin.New()
	g := r.Group("/api")
	registerDocumentRoutes(g, docs, db, cfg)
	WikiRoutes(g, db, cfg)
	return &docNode{r: r, db: db, data: data, projects: projects}
}

func (n *docNode) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	ct := "application/json"
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case *bytes.Buffer:
		rd = bytes.NewReader(b.Bytes())
	case [2]string: // multipart: content type, body
		ct, rd = b[0], bytes.NewReader([]byte(b[1]))
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	n.r.ServeHTTP(rec, req)
	return rec
}

func upload(t *testing.T, n *docNode, folder, name, content string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	w.WriteField("folder", folder)
	fw, _ := w.CreateFormFile("file", name)
	fw.Write([]byte(content))
	w.Close()
	return n.do(t, http.MethodPost, "/api/documents", [2]string{w.FormDataContentType(), buf.String()})
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestDocumentsAPI(t *testing.T) {
	n := newDocNode(t)
	rec := upload(t, n, "合同", "维护合同.txt", "第一版")
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	doc := decode(t, rec)["document"].(map[string]any)
	id := int(doc["id"].(float64))
	if rec := upload(t, n, "合同", "维护合同.txt", "第二版"); decode(t, rec)["outcome"] != "version" {
		t.Fatalf("second upload = %s", rec.Body.String())
	}
	path := "/api/documents/" + itoa(int64(id))

	got := decode(t, n.do(t, http.MethodGet, path, nil))
	if vs := got["versions"].([]any); len(vs) != 1 {
		t.Fatalf("versions = %v", vs)
	}
	rec = n.do(t, http.MethodGet, path+"/file?download=1", nil)
	if rec.Body.String() != "第二版" || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), url.PathEscape("维护合同.txt")) {
		t.Fatalf("file = %q %v", rec.Body.String(), rec.Header())
	}
	if rec := n.do(t, http.MethodGet, path+"/file?rev=1", nil); rec.Body.String() != "第一版" {
		t.Fatalf("rev 1 = %q", rec.Body.String())
	}
	if rec := n.do(t, http.MethodPatch, path, map[string]string{"folder": "合同/2026"}); rec.Code != http.StatusOK {
		t.Fatalf("move = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(n.data, "documents", "合同", "2026", "维护合同.txt")); err != nil {
		t.Fatal("not moved on disk")
	}
	folders := decode(t, n.do(t, http.MethodGet, "/api/documents/folders", nil))
	if fs := folders["folders"].([]any); len(fs) != 1 || fs[0].(map[string]any)["path"] != "合同/2026" {
		t.Fatalf("folders = %v", fs)
	}
	if rec := n.do(t, http.MethodDelete, path, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if list := decode(t, n.do(t, http.MethodGet, "/api/documents?trash=1", nil))["documents"].([]any); len(list) != 1 {
		t.Fatalf("trash = %v", list)
	}
	if rec := n.do(t, http.MethodPost, path+"/undelete", nil); rec.Code != http.StatusOK {
		t.Fatalf("undelete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := n.do(t, http.MethodGet, "/api/documents/999", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing = %d", rec.Code)
	}
}

func TestDocumentsArchiveAndImport(t *testing.T) {
	n := newDocNode(t)
	os.MkdirAll(filepath.Join(n.projects, "guji", "docs"), 0o755)
	os.MkdirAll(filepath.Join(n.projects, "guji", "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(n.projects, "guji", "docs", "方案.docx"), []byte("docx"), 0o644)
	os.WriteFile(filepath.Join(n.projects, "guji", "node_modules", "x", "readme.pdf"), []byte("no"), 0o644)
	os.WriteFile(filepath.Join(n.projects, "guji", "main.go"), []byte("code"), 0o644)
	os.WriteFile(filepath.Join(n.projects, "loose.pdf"), []byte("loose"), 0o644)
	outside := filepath.Join(t.TempDir(), "secret.pdf")
	os.WriteFile(outside, []byte("secret"), 0o644)

	cands := decode(t, n.do(t, http.MethodGet, "/api/documents/import-candidates", nil))["candidates"].([]any)
	if len(cands) != 1 || cands[0].(map[string]any)["rel"] != "docs/方案.docx" || cands[0].(map[string]any)["archived"] != false {
		t.Fatalf("candidates = %v", cands)
	}
	p := cands[0].(map[string]any)["path"].(string)
	rec := n.do(t, http.MethodPost, "/api/documents/archive", map[string]string{"path": p})
	doc := decode(t, rec)["document"].(map[string]any)
	if rec.Code != http.StatusOK || doc["folder"] != "项目归档/guji" || doc["source_ref"] != "guji:docs/方案.docx" {
		t.Fatalf("archive = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("archiving must leave the project's file in place")
	}
	cands = decode(t, n.do(t, http.MethodGet, "/api/documents/import-candidates", nil))["candidates"].([]any)
	if cands[0].(map[string]any)["archived"] != true {
		t.Fatalf("archived not marked: %v", cands)
	}
	if list := decode(t, n.do(t, http.MethodGet, "/api/documents?project=guji", nil))["documents"].([]any); len(list) != 1 {
		t.Fatalf("by project = %v", list)
	}
	for _, bad := range []string{outside, filepath.Join(n.projects, "loose.pdf"), filepath.Join(n.projects, "guji", "..", "..", "x")} {
		if rec := n.do(t, http.MethodPost, "/api/documents/archive", map[string]string{"path": bad}); rec.Code != http.StatusBadRequest {
			t.Errorf("archive %s = %d", bad, rec.Code)
		}
	}
}

func TestWikiAPI(t *testing.T) {
	n := newDocNode(t)
	upload(t, n, "", "方案.docx", "x")
	page := map[string]any{"slug": "古籍 项目", "kind": "project", "body": "见 [[宋人文集]]。", "sources": []string{"doc:1 方案", "doc:9"}, "base_rev": 0}
	if rec := n.do(t, http.MethodPut, "/api/wiki/page", page); rec.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
	}
	got := decode(t, n.do(t, http.MethodGet, "/api/wiki/page?slug="+url.QueryEscape("古籍  项目"), nil))
	srcs := got["sources"].([]any)
	if got["missing"].([]any)[0] != "宋人文集" || srcs[0].(map[string]any)["document_name"] != "方案.docx" || srcs[1].(map[string]any)["missing"] != true {
		t.Fatalf("get = %v", got)
	}
	if rec := n.do(t, http.MethodPut, "/api/wiki/page", page); rec.Code != http.StatusConflict {
		t.Fatalf("stale put = %d", rec.Code)
	}
	wiki := decode(t, n.do(t, http.MethodGet, "/api/documents/1", nil))["wiki"].([]any)
	if len(wiki) != 1 || wiki[0].(map[string]any)["slug"] != "古籍 项目" {
		t.Fatalf("document's wiki = %v", wiki)
	}
	list := decode(t, n.do(t, http.MethodGet, "/api/wiki?q=宋人", nil))["pages"].([]any)
	if len(list) != 1 {
		t.Fatalf("search = %v", list)
	}
	if rec := n.do(t, http.MethodDelete, "/api/wiki/page?slug="+url.QueryEscape("古籍 项目")+"&base_rev=1", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if revs := decode(t, n.do(t, http.MethodGet, "/api/wiki/history?slug="+url.QueryEscape("古籍 项目"), nil))["revisions"].([]any); len(revs) != 2 {
		t.Fatalf("history = %v", revs)
	}
}
