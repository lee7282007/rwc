package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/pluginhost"
)

// HeadlessRouter is the API of a server with no photo library
// (rwc-server mesh run): 电脑上的 AI, which the desktop on another host
// drives through 主机互联 with the owner's login, and the built-in plugins
// of plugins (远程桌面's RustDesk, so the other hosts can see this one).
// home and projectRoot are those of the account Claude Code runs as.
func HeadlessRouter(cfg *config.Config, verifier *auth.Verifier, m *agents.Manager, home, projectRoot string, plugins *pluginhost.Host) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	api := r.Group("/api")
	api.Use(ShadowAuth(verifier, NewAuthStats(), nil))
	api.GET("/system/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "running", "headless": true})
	})
	registerAgentRoutes(api, &AgentsHandler{m: m, cfg: cfg, home: home, projectRoot: projectRoot})
	if plugins != nil {
		plugins.Mount(api, LocalOnly(cfg))
	}
	return r
}
