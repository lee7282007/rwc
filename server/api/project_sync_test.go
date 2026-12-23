package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/projsync"
)

// newPrimary is a 主节点 keeping its projects under root.
func newPrimary(t *testing.T, root string) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	t.Setenv("RWC_LOCAL_TOKEN", agentsLocalToken)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := agents.New(db, agents.Options{Launcher: &quietClaude{}, ClaudeProjects: t.TempDir()})
	t.Cleanup(m.Close)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(auth.New(stubLookup{userID: "owner-1"}, time.Minute, time.Hour), NewAuthStats(), db))
	registerAgentRoutes(r.Group("/api"), &AgentsHandler{m: m, cfg: &config.Config{UserID: "owner-1", ProjectsDir: root}})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func TestThePrimaryLendsItsProjectsOverHTTP(t *testing.T) {
	root := t.TempDir()
	zc := filepath.Join(root, "zhongcan")
	if err := os.MkdirAll(filepath.Join(zc, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(zc, "src", "menu.md"), []byte("宫保鸡丁\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newPrimary(t, root)
	rm := &projsync.HTTPRemote{URL: srv.URL, Client: srv.Client(), Token: "account-token"}
	ctx := context.Background()
	here := t.TempDir()

	if err := rm.Lease(ctx, "zhongcan", "linuxbox.pb", projsync.LeaseTTL); err != nil {
		t.Fatal(err)
	}
	var held *projsync.HeldError
	if err := rm.Lease(ctx, "zhongcan", "win.pb", projsync.LeaseTTL); !errors.As(err, &held) || held.Holder != "linuxbox.pb" {
		t.Fatalf("a second host borrowed it: %v", err)
	}
	if res, err := projsync.Pull(ctx, rm, "zhongcan", here); err != nil || res.Files != 1 {
		t.Fatalf("pull %+v %v", res, err)
	}
	b, _ := os.ReadFile(filepath.Join(here, "src", "menu.md"))
	if string(b) != "宫保鸡丁\n" {
		t.Fatalf("pulled %q", b)
	}
	if err := os.WriteFile(filepath.Join(here, "src", "menu.md"), []byte("宫保鸡丁\n麻婆豆腐\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(here, "src", "menu.md"), later, later)

	// Another host cannot push while linuxbox has it.
	if _, err := projsync.Push(ctx, rm, "zhongcan", "win.pb", here); !errors.As(err, &held) {
		t.Fatalf("win pushed into linuxbox's turn: %v", err)
	}
	if res, err := projsync.Push(ctx, rm, "zhongcan", "linuxbox.pb", here); err != nil || res.Files != 1 {
		t.Fatalf("push %+v %v", res, err)
	}
	b, _ = os.ReadFile(filepath.Join(zc, "src", "menu.md"))
	if string(b) != "宫保鸡丁\n麻婆豆腐\n" {
		t.Fatalf("the 主节点 has %q", b)
	}
	if err := rm.Release(ctx, "zhongcan", "linuxbox.pb"); err != nil {
		t.Fatal(err)
	}
	if err := rm.Lease(ctx, "zhongcan", "win.pb", projsync.LeaseTTL); err != nil {
		t.Fatalf("given back, still held: %v", err)
	}

	// A project the 主节点 has no folder for in its project root is not lent.
	if _, err := projsync.Pull(ctx, rm, "rwc", t.TempDir()); !errors.Is(err, projsync.ErrNoProject) {
		t.Fatalf("err %v", err)
	}
	// Nor to anyone but the owner.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+projsync.Base+"zhongcan/manifest", nil)
	if resp, err := srv.Client().Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no credential: %v %v", resp.StatusCode, err)
	}
}
