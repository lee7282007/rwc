package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
)

func newHostProxyNode(t *testing.T, callerUserID string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("RWC_LOCAL_TOKEN", agentsLocalToken)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v := auth.New(stubLookup{userID: callerUserID}, time.Minute, time.Hour)
	r := gin.New()
	r.Use(DeviceIdentity())
	r.Use(ShadowAuth(v, NewAuthStats(), db))
	registerHostProxyRoutes(r.Group("/api"), &config.Config{UserID: "owner-1"})
	return r
}

func TestProxyTakesTheBareAgentsPathWithoutRedirecting(t *testing.T) {
	r := newHostProxyNode(t, "owner-1")
	// No such host here, so the proxy itself answers: a redirect instead
	// would send a client to this node's own /api/agents.
	w := agentReq(t, r, bearer, http.MethodGet, "/api/dispatch/hosts/n2/api/agents", nil)
	if w.Code != http.StatusNotFound || codeOf(t, w) != "not_found" {
		t.Fatalf("bare agents path: %d %s", w.Code, w.Body)
	}
}

func TestHostProxyRefusesAnotherAccount(t *testing.T) {
	r := newHostProxyNode(t, "someone-else")
	if w := agentReq(t, r, bearer, http.MethodGet, "/api/dispatch/hosts/n2/api/agents/threads/x", nil); w.Code != http.StatusForbidden {
		t.Fatalf("another account through the proxy: %d %s", w.Code, w.Body)
	}
	if w := agentReq(t, r, nobody, http.MethodGet, "/api/dispatch/hosts/n2/api/agents", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d %s", w.Code, w.Body)
	}
}
