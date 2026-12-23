// Package memo is the 备忘录 plugin (rwc 核心与插件分层, step 3,
// 2026-11-19): the owner's to-do list on the phone's 工作 tab, which the AI
// tools on the owner's computers claim and report back on through MCP.
//
// The list is kept by the core (package database), as the library's
// transcripts are: the plugin interface gives no database. The plugin owns
// the switch (memos.SetEnabled) and the /api/memos and /api/memo-workers
// routes, at the addresses they had before.
package memo

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/memos"
	"github.com/lee7282007/rwc/server/pluginhost"
)

// Plugin is 备忘录.
type Plugin struct {
	mount func(api *gin.RouterGroup)
}

// New is the plugin whose routes mount puts on the /api group. The 备忘录
// is off until the host starts the plugin.
func New(mount func(api *gin.RouterGroup)) *Plugin {
	memos.SetEnabled(false)
	return &Plugin{mount: mount}
}

func (p *Plugin) ID() string { return "memo" }

func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Name:        "备忘录",
		Description: "手机「工作」页里的待办清单：电脑上的 Claude Code、Codex 通过 MCP 认领，做完写明做了什么",
		DefaultOn:   true,
	}
}

func (p *Plugin) Routes(*gin.RouterGroup) {}

// LegacyRoutes are the addresses from before it was a plugin, which the
// phone and the relay already use.
func (p *Plugin) LegacyRoutes(api *gin.RouterGroup) {
	if p.mount != nil {
		p.mount(api)
	}
}

func (p *Plugin) Start(context.Context, pluginhost.Core) error {
	memos.SetEnabled(true)
	return nil
}

func (p *Plugin) Stop(context.Context) error {
	memos.SetEnabled(false)
	return nil
}

func (p *Plugin) Health() pluginhost.Health { return pluginhost.Health{Status: "ok"} }
