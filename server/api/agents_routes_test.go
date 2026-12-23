package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
)

// On a desktop node the plugin starts the manager: until then the routes
// say so, then they drive the one it hands over.
func TestTheAIRoutesWaitForThePluginsManager(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_LOCAL_TOKEN", agentsLocalToken)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v := auth.New(stubLookup{userID: "owner-1"}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	routes := NewAgentsRoutes(&config.Config{UserID: "owner-1"})
	routes.Mount(r.Group("/api"))

	if w := agentReq(t, r, bearer, http.MethodGet, "/api/agents", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("before the plugin started: %d %s", w.Code, w.Body)
	}
	m := agents.New(db, agents.Options{Launcher: &quietClaude{}, ClaudeProjects: t.TempDir()})
	t.Cleanup(m.Close)
	routes.Attach(m)
	if w := agentReq(t, r, bearer, http.MethodGet, "/api/agents", nil); w.Code != http.StatusOK {
		t.Fatalf("with the manager: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, nobody, http.MethodGet, "/api/agents", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("still the owner's only: %d", w.Code)
	}
}

// Each host logs in its own Claude Code: the owner's credential from
// another host or the phone may read the login, not change it.
func TestClaudeCodeIsLoggedInOnlyOnItsOwnComputer(t *testing.T) {
	r, _ := newAgentsNode(t, "owner-1")
	if w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/claude-login", nil); w.Code != http.StatusOK {
		t.Fatalf("reading the login from elsewhere: %d %s", w.Code, w.Body)
	}
	for _, rt := range []struct{ method, path string }{
		{http.MethodPost, "/api/agents/claude-login/start"},
		{http.MethodPost, "/api/agents/claude-login/finish"},
		{http.MethodPost, "/api/agents/claude-login/cancel"},
		{http.MethodDelete, "/api/agents/claude-login"},
	} {
		if w := agentReq(t, r, bearer, rt.method, rt.path, map[string]any{}); w.Code != http.StatusForbidden {
			t.Errorf("%s %s from elsewhere: %d", rt.method, rt.path, w.Code)
		}
		if w := agentReq(t, r, localApp, rt.method, rt.path, map[string]any{}); w.Code == http.StatusForbidden {
			t.Errorf("%s %s here: refused %s", rt.method, rt.path, w.Body)
		}
	}
}
