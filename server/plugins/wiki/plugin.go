// Package wiki is the Wiki plugin (rwc 文档区与 LLM Wiki 设计,
// 2026-12-08): pages about the owner's people, trips, places, projects and
// topics that AI tools write while they work, citing the documents, chats
// and photos the facts came from, so the next conversation starts from what
// an earlier one found. The pages are kept by the core (package database);
// the plugin owns the switch (wikis.SetEnabled) and the /api/wiki routes.
package wiki

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/wikis"
)

// ID names the plugin in routes and settings.
const ID = "wiki"

// Plugin is Wiki.
type Plugin struct {
	mount func(api *gin.RouterGroup)
}

// New is the plugin whose routes mount puts on the /api group. The wiki is
// off until the host starts the plugin.
func New(mount func(api *gin.RouterGroup)) *Plugin {
	wikis.SetEnabled(false)
	return &Plugin{mount: mount}
}

func (p *Plugin) ID() string { return ID }

func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Name:        "Wiki",
		Description: "AI 在对话里整理出的长期记忆：人物、旅行、地点、项目各一页，写明出自哪份文档、哪段聊天；电脑和手机上都能看",
		DefaultOn:   true,
	}
}

func (p *Plugin) Routes(*gin.RouterGroup) {}

// LegacyRoutes puts /api/wiki on the /api group, beside the 文档区's
// /api/documents.
func (p *Plugin) LegacyRoutes(api *gin.RouterGroup) {
	if p.mount != nil {
		p.mount(api)
	}
}

func (p *Plugin) Start(context.Context, pluginhost.Core) error {
	wikis.SetEnabled(true)
	return nil
}

func (p *Plugin) Stop(context.Context) error {
	wikis.SetEnabled(false)
	return nil
}

func (p *Plugin) Health() pluginhost.Health { return pluginhost.Health{Status: "ok"} }
