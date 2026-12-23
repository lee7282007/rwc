package api

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/config"
)

// liveManager is the manager 电脑上的 AI's plugin is running, nil before it
// first starts.
type liveManager struct {
	p atomic.Pointer[agents.Manager]
}

// mgr is the manager the routes drive: a server's, fixed (HeadlessRouter),
// or the plugin's.
func (h *AgentsHandler) mgr() *agents.Manager {
	if h.m != nil {
		return h.m
	}
	if h.live != nil {
		return h.live.p.Load()
	}
	return nil
}

// needManager answers for routes whose plugin has not started its manager.
func (h *AgentsHandler) needManager(c *gin.Context) {
	if h.mgr() == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "电脑上的 AI 正在启动", "code": "plugin_starting"})
		return
	}
	c.Next()
}

// hook gives m what it needs from this node: keeping projects the same on
// every host, and moving a conversation on when the quota runs out.
func (h *AgentsHandler) hook(m *agents.Manager) {
	m.SetProjectSync(h.nodeSync())
	m.SetMover(&hostMover{h: h, client: meshClient(h.cfg), token: func() string { return h.cfg.AccessToken }})
	startPusherOnce(h, m)
}

var (
	pushersMu sync.Mutex
	pushers   = map[*agents.Manager]bool{}
)

// startPusherOnce keeps the 主节点's copy of m's conversations current,
// once per manager, for as long as the node runs.
func startPusherOnce(h *AgentsHandler, m *agents.Manager) {
	if storePushOff {
		return
	}
	pushersMu.Lock()
	defer pushersMu.Unlock()
	if pushers[m] {
		return
	}
	pushers[m] = true
	h.startStorePusher(context.Background(), m)
	h.startClaudeRecords(context.Background(), m)
}

// storePushOff: tests that build handlers by the dozen push nothing.
var storePushOff = false

// AgentsRoutes is 电脑上的 AI's API on a desktop node, whose plugin starts
// and stops the manager (rwc 核心与插件分层 step 4). The routes stay
// at /api/agents, where the phone and the other hosts look.
type AgentsRoutes struct{ h *AgentsHandler }

// NewAgentsRoutes is the API with no manager yet.
func NewAgentsRoutes(cfg *config.Config) *AgentsRoutes {
	return &AgentsRoutes{h: &AgentsHandler{cfg: cfg, live: &liveManager{}}}
}

// Mount puts the routes on api, the /api group.
func (r *AgentsRoutes) Mount(api *gin.RouterGroup) { registerAgentRoutes(api, r.h) }

// Attach hands the routes the manager the plugin just started.
func (r *AgentsRoutes) Attach(m *agents.Manager) {
	r.h.live.p.Store(m)
	if m != nil {
		r.h.hook(m)
	}
}

// loginHere admits only the rwc on this computer (on a server, a
// terminal on it: rwc-server claude login). Each host logs in its own
// Claude Code; another host, or the phone, cannot log it in or out.
func (h *AgentsHandler) loginHere(c *gin.Context) {
	if !isLocalApp(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Claude Code 只能在这台电脑自己的 rwc 里登录", "code": "local_only"})
		return
	}
	c.Next()
}
