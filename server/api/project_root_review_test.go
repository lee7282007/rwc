package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

func TestProjectRootReview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	data, projects, state := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("RWC_STATE_DIR", state)
	cfg := &config.Config{UserID: "owner-1", ProjectsDir: projects}
	store := sharedcfg.OpenStore(filepath.Join(cfg.StateDir(), "projects"))
	for _, n := range []string{"guji", "chat-20261201-0143", "chat-20261123-0929"} {
		if err := store.Put(sharedcfg.Project{Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(projects, "guji"), 0o755)
	os.MkdirAll(filepath.Join(projects, "chat-20261201-0143"), 0o755)
	os.MkdirAll(filepath.Join(projects, "chat-20261123-0929", ".rwc", "checkpoints"), 0o755)
	os.MkdirAll(filepath.Join(projects, "chat-20261124-2135", "src"), 0o755)
	os.MkdirAll(filepath.Join(projects, "old"), 0o755)
	os.WriteFile(filepath.Join(projects, "反馈.xlsx"), []byte("xlsx"), 0o644)
	os.WriteFile(filepath.Join(projects, "pkg.tgz"), []byte("tgz"), 0o644)

	docs := &documents.Store{DB: db, DataDir: func() string { return data }}
	local := true
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if local {
			c.Set(authStatusKey, AuthLocal)
		}
	})
	registerDocumentRoutes(r.Group("/api"), docs, db, cfg)
	n := &docNode{r: r, db: db, data: data, projects: projects}

	items := decode(t, n.do(t, http.MethodGet, "/api/documents/project-root", nil))["items"].([]any)
	kinds := map[string]string{}
	for _, it := range items {
		m := it.(map[string]any)
		kinds[m["name"].(string)] = m["kind"].(string)
	}
	want := map[string]string{"chat-20261201-0143": rootEmptyChat, "chat-20261123-0929": rootChatNoFile,
		"chat-20261124-2135": rootUnlisted, "old": rootUnlisted, "反馈.xlsx": rootLooseFile, "pkg.tgz": rootLooseFile}
	if len(kinds) != len(want) {
		t.Fatalf("items = %v", kinds)
	}
	for k, v := range want {
		if kinds[k] != v {
			t.Errorf("%s = %q, want %q", k, kinds[k], v)
		}
	}

	for _, bad := range []string{"chat-20261123-0929", "chat-20261124-2135", "guji", "../x", "反馈.xlsx"} {
		if rec := n.do(t, http.MethodPost, "/api/documents/project-root/remove", map[string]string{"name": bad}); rec.Code == http.StatusNoContent {
			t.Errorf("removed %s", bad)
		}
	}
	if rec := n.do(t, http.MethodPost, "/api/documents/project-root/remove", map[string]string{"name": "chat-20261201-0143"}); rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(projects, "chat-20261201-0143")); !os.IsNotExist(err) {
		t.Fatal("folder still there")
	}
	reg, _ := store.Load()
	for _, p := range reg.Projects {
		if p.Name == "chat-20261201-0143" && !p.Archived {
			t.Fatal("project not archived")
		}
	}

	rec := n.do(t, http.MethodPost, "/api/documents/project-root/archive", map[string]string{"name": "反馈.xlsx"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), RootArchiveFolder) {
		t.Fatalf("archive = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(projects, "反馈.xlsx")); err != nil {
		t.Fatal("archiving must leave the file in place")
	}
	items = decode(t, n.do(t, http.MethodGet, "/api/documents/project-root", nil))["items"].([]any)
	for _, it := range items {
		if m := it.(map[string]any); m["name"] == "反馈.xlsx" && m["archived"] != true {
			t.Errorf("not marked archived: %v", m)
		}
	}

	local = false
	if rec := n.do(t, http.MethodGet, "/api/documents/project-root", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("from elsewhere = %d", rec.Code)
	}
}
