package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/fsprobe"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

func TestNewProjectName(t *testing.T) {
	at := time.Date(2026, 11, 23, 3, 10, 0, 0, time.Local)
	if got := newProjectName(at, func(string) bool { return false }); got != "chat-20261123-0310" {
		t.Fatalf("name = %q", got)
	}
	taken := map[string]bool{"chat-20261123-0310": true, "chat-20261123-0310-2": true}
	if got := newProjectName(at, func(n string) bool { return taken[n] }); got != "chat-20261123-0310-3" {
		t.Fatalf("name = %q", got)
	}
}

func TestProjectTitle(t *testing.T) {
	if got := projectTitle("  帮我\n看看  行情 "); got != "帮我 看看 行情" {
		t.Fatalf("title = %q", got)
	}
	long := strings.Repeat("长", 30)
	if got := projectTitle(long); got != strings.Repeat("长", 10)+"…" {
		t.Fatalf("title = %q", got)
	}
	if got := projectTitle(strings.Repeat("a", 30)); got != strings.Repeat("a", 24)+"…" {
		t.Fatalf("title = %q", got)
	}
}

func newProjectsNode(t *testing.T, role string) (*gin.Engine, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_LOCAL_TOKEN", agentsLocalToken)
	t.Setenv("RWC_STATE_DIR", t.TempDir())
	old := selfRole
	selfRole = func() string { return role }
	t.Cleanup(func() { selfRole = old })
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := agents.New(db, agents.Options{Launcher: &quietClaude{}, ClaudeProjects: t.TempDir()})
	t.Cleanup(m.Close)
	root := filepath.Join(t.TempDir(), "projects")
	v := auth.New(stubLookup{userID: "owner-1"}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	registerAgentRoutes(r.Group("/api"), &AgentsHandler{m: m, cfg: &config.Config{UserID: "owner-1", ProjectsDir: root}})
	return r, root
}

func TestNewProjectGoesInThePrimarysProjectRoot(t *testing.T) {
	r, root := newProjectsNode(t, "primary")
	if w := agentReq(t, r, nobody, http.MethodPost, "/api/agents/project-new", map[string]any{"title": "x"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
	var got []struct {
		Project sharedcfg.Project `json:"project"`
		Folder  string            `json:"folder"`
	}
	for _, title := range []string{"帮我看看行情", "第二个"} {
		w := agentReq(t, r, bearer, http.MethodPost, "/api/agents/project-new", map[string]any{"title": title})
		if w.Code != http.StatusOK {
			t.Fatalf("new: %d %s", w.Code, w.Body)
		}
		var one struct {
			Project sharedcfg.Project `json:"project"`
			Folder  string            `json:"folder"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &one); err != nil {
			t.Fatal(err)
		}
		got = append(got, one)
	}
	if got[0].Project.Name == got[1].Project.Name || !strings.HasPrefix(got[0].Project.Name, "chat-") {
		t.Fatalf("names %q %q", got[0].Project.Name, got[1].Project.Name)
	}
	for _, g := range got {
		if g.Folder != filepath.Join(root, g.Project.Name) || !fsprobe.IsDir(g.Folder) {
			t.Fatalf("folder %q", g.Folder)
		}
	}
	w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/project-registry", nil)
	if !strings.Contains(w.Body.String(), "帮我看看行情") || !strings.Contains(w.Body.String(), got[1].Project.Name) {
		t.Fatalf("registry: %s", w.Body)
	}
	w = agentReq(t, r, bearer, http.MethodGet, "/api/agents/project-folders", nil)
	if !strings.Contains(w.Body.String(), got[0].Project.Name) {
		t.Fatalf("folders: %s", w.Body)
	}
}

func TestNewProjectOnlyOnThePrimary(t *testing.T) {
	r, root := newProjectsNode(t, "secondary")
	w := agentReq(t, r, bearer, http.MethodPost, "/api/agents/project-new", map[string]any{"title": "x"})
	if w.Code != http.StatusConflict || codeOf(t, w) != "not_primary" {
		t.Fatalf("secondary: %d %s", w.Code, w.Body)
	}
	if fsprobe.IsDir(root) {
		t.Fatal("made a folder on a secondary")
	}
}

func TestPullProjectsPullsNowAndListsFolders(t *testing.T) {
	r, root := newProjectsNode(t, "secondary")
	old := PullProjectsNow
	t.Cleanup(func() { PullProjectsNow = old })
	pulls := 0
	PullProjectsNow = func(context.Context) error {
		pulls++
		return os.MkdirAll(filepath.Join(root, "chat-20261123-0310"), 0o755)
	}
	w := agentReq(t, r, bearer, http.MethodPost, "/api/agents/project-pull", nil)
	if w.Code != http.StatusOK || pulls != 1 || !strings.Contains(w.Body.String(), "chat-20261123-0310") {
		t.Fatalf("pull: %d %d %s", w.Code, pulls, w.Body)
	}
	PullProjectsNow = func(context.Context) error { return errors.New("down") }
	if w := agentReq(t, r, bearer, http.MethodPost, "/api/agents/project-pull", nil); w.Code != http.StatusBadGateway {
		t.Fatalf("failed pull: %d %s", w.Code, w.Body)
	}
	PullProjectsNow = func(context.Context) error { return sharedcfg.ErrNoPrimary }
	if w := agentReq(t, r, bearer, http.MethodPost, "/api/agents/project-pull", nil); w.Code != http.StatusOK {
		t.Fatalf("on the primary: %d %s", w.Code, w.Body)
	}
}
