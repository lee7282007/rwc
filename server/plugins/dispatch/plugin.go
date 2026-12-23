package dispatch

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// Plugin is 调度助手 as a built-in plugin (rwc 核心与插件分层, step 3,
// 2026-11-18): the phone talks with it on the account's 主节点, and it hands
// work to the AI on the hosts over 主机互联 with the account login. Switched
// off, the model is never called and /api/dispatch answers plugin_off; what
// was said and the key stay in <state>/dispatch for when it is on again.
type Plugin struct {
	core pluginhost.Core
	port int
	mu   sync.Mutex
}

// NewPlugin is the plugin on a node whose rwc API is on port.
func NewPlugin(core pluginhost.Core, port int) *Plugin { return &Plugin{core: core, port: port} }

func (p *Plugin) ID() string { return "dispatch" }

func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Name:        "调度助手",
		Description: "在手机上跟调度助手说要做什么，它用 DeepSeek 听懂，再把活派给各台电脑上的 AI",
		Permissions: []string{"mesh:dial", "network:api.deepseek.com"},
		DefaultOn:   true,
	}
}

func (p *Plugin) Routes(g *gin.RouterGroup) { p.mount(g) }

// LegacyRoutes is the address from before it was a plugin.
func (p *Plugin) LegacyRoutes(api *gin.RouterGroup) { p.mount(api.Group("/dispatch")) }

func (p *Plugin) Start(context.Context, pluginhost.Core) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if Global() != nil {
		return nil
	}
	dir := filepath.Join(p.core.StateDir(), "dispatch")
	settings := NewSettingsStore(dir)
	agents := NewHTTPAgents(meshhosts.Dial, p.core.AccessToken)
	pusher := NewPusher(dir, p.core.Logf)
	d, err := New(Options{
		Dir:      dir,
		LLM:      NewChatAPI(settings.Get),
		Hosts:    meshhosts.Mesh{SelfPort: p.port},
		Agents:   agents,
		Settings: settings.Get,
		Projects: sharedcfg.OpenStore(filepath.Join(p.core.StateDir(), "projects")).Entries,
		Logf:     p.core.Logf,
		Notify: func(text string) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if _, err := pusher.Notify(ctx, "助手", text); err != nil && !errors.Is(err, errNoKey) {
					p.core.Logf("dispatch: push: %v", err)
				}
			}()
		},
	})
	if err != nil {
		return err
	}
	SetGlobal(&Node{D: d, Settings: settings, Agents: agents, Push: pusher})
	return nil
}

// Stop ends the conversation's worker. A task already handed to a host's
// AI keeps running there.
func (p *Plugin) Stop(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := Global(); n != nil {
		SetGlobal(nil)
		n.D.Close()
	}
	return nil
}

func (p *Plugin) Health() pluginhost.Health {
	n := Global()
	switch {
	case n == nil:
		return pluginhost.Health{Status: "ok", Detail: "没有在运行"}
	case !n.Settings.Get().Ready():
		return pluginhost.Health{Status: "degraded", Detail: "还没填 DeepSeek 的 API Key"}
	}
	return pluginhost.Health{Status: "ok", Detail: "在运行"}
}
