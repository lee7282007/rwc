//go:build !lite

package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/meshhosts"
)

// Another host's 电脑上的 AI, through this node, for the phone:
//
//	ANY /api/dispatch/hosts/:node/api/agents/*path → that host's /api/agents
//
// The address is from when only 调度助手 used it. The 项目 page uses it too,
// so it stays in the core and works with the 调度助手 plugin off.
// Like 电脑上的 AI, it is the node owner's only.
type hostProxy struct {
	hosts meshhosts.Hosts
	token func() string
	rt    http.RoundTripper
}

func registerHostProxyRoutes(api *gin.RouterGroup, cfg *config.Config) {
	p := &hostProxy{
		hosts: meshhosts.Mesh{SelfPort: cfg.Port},
		token: func() string { return cfg.AccessToken },
		rt:    meshhosts.Transport(meshhosts.Dial),
	}
	owner := (&AgentsHandler{cfg: cfg}).ownerOnly
	// The bare path too: without it gin answers /hosts/:node/api/agents with a
	// redirect to …/agents/, which the host redirects back to /api/agents —
	// this node's own list, not that host's.
	api.Any("/dispatch/hosts/:node/api/agents", owner, p.serve)
	api.Any("/dispatch/hosts/:node/api/agents/*path", owner, p.serve)
}

func (p *hostProxy) serve(c *gin.Context) {
	host, ok := meshhosts.ByNode(p.hosts.List(), c.Param("node"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "主机互联里没有这台主机", "code": "not_found"})
		return
	}
	path := c.Param("path")
	if strings.Contains(path, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	meshhosts.Proxy(host, "/api/agents"+path, p.rt, p.token).ServeHTTP(c.Writer, c.Request)
}
