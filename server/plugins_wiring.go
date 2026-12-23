//go:build !lite

package main

import (
	"fmt"
	"log"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/pluginhost"
	aiplugin "github.com/lee7282007/rwc/server/plugins/ai"
	"github.com/lee7282007/rwc/server/plugins/dispatch"
	docsearchplugin "github.com/lee7282007/rwc/server/plugins/docsearch"
	facesplugin "github.com/lee7282007/rwc/server/plugins/faces"
	mcpplugin "github.com/lee7282007/rwc/server/plugins/mcp"
	memoplugin "github.com/lee7282007/rwc/server/plugins/memo"
	"github.com/lee7282007/rwc/server/plugins/remote"
	timelineplugin "github.com/lee7282007/rwc/server/plugins/timeline"
	transcribeplugin "github.com/lee7282007/rwc/server/plugins/transcribe"
	wechatplugin "github.com/lee7282007/rwc/server/plugins/wechat"
	wikiplugin "github.com/lee7282007/rwc/server/plugins/wiki"
	"github.com/lee7282007/rwc/server/transcribe"
)

// newPluginHost is the node's plugin host with every built-in plugin
// registered. Plugins move here one by one (rwc 核心与插件分层,
// 搬迁顺序); package main is the only place that imports them.
// transcriber is the library's speech-to-text worker, nil when whisper or
// its models are missing (what is, in asrMissing): 录音转写 runs it.
// parts are 人物识别, 微信, 时间线 and the MCP server (step 5), nil in
// tests that leave them out.
func newPluginHost(cfg *config.Config, db *database.DB, transcriber *transcribe.Worker, asrMissing []string, parts *localParts) *pluginhost.Host {
	core := nodeCore{cfg}
	h := pluginhost.New(cfg, core)
	h.Register(remote.New(core))
	h.Register(dispatch.NewPlugin(core, cfg.Port))
	h.Register(aiplugin.New(aiplugin.Options{
		Routes: api.NewAgentsRoutes(cfg),
		Open:   func(dir string) (aiplugin.Store, error) { return openAgentsPluginDB(dir, db) },
	}))
	h.Register(transcribeplugin.New(transcriber, asrMissing))
	h.Register(memoplugin.New(func(g *gin.RouterGroup) { api.MemoRoutes(g, db, cfg) }))
	if parts != nil {
		// 人物识别 and 微信 were settings before they were plugins.
		seedSwitch(cfg, facesplugin.ID, !cfg.FaceRecognitionOff)
		seedSwitch(cfg, wechatplugin.ID, cfg.WechatSyncEnabled)
		h.Register(facesplugin.New(parts.facesHooks()))
		h.Register(wechatplugin.New(parts.wechatHooks()))
		h.Register(timelineplugin.New(parts.timelineHooks()))
		h.Register(mcpplugin.New(parts.mcpHooks()))
		if parts.docs != nil {
			h.Register(docsearchplugin.New(docsearchHooks(db, parts.docs)))
		}
		h.Register(wikiplugin.New(func(g *gin.RouterGroup) { api.WikiRoutes(g, db, cfg) }))
	}
	// Programs installed beside rwc (the 微信 plugin): listed, not switched.
	h.AddSource(pluginhost.ProcessPlugins{Dir: filepath.Join(cfg.StateDir(), "plugins")})
	// The phone's tab apps (应用): listed here, switched on the phone.
	h.AddSource(webApps{db: db, owner: cfg.UserID})
	return h
}

// webApps lists the phone's tab apps (应用) among the plugins (插件市场
// step 1). They are switched and granted on the phone, in 我的 › 应用.
type webApps struct {
	db    *database.DB
	owner string
}

func (w webApps) List() []pluginhost.Info {
	apps, err := w.db.ListApps(w.owner)
	if err != nil {
		log.Printf("plugins: list apps: %v", err)
		return nil
	}
	out := make([]pluginhost.Info, 0, len(apps))
	for _, a := range apps {
		info := pluginhost.Info{ID: a.ID, Kind: pluginhost.KindWeb, Enabled: a.Enabled, State: pluginhost.StateInstalled}
		if !a.Enabled {
			info.State = pluginhost.StateOff
		}
		m := a.Manifest
		if m == nil && a.Pending != nil {
			m = &a.Pending.Manifest
		}
		info.Name = a.ID
		if m != nil {
			if m.Name != "" {
				info.Name = m.Name
			}
			info.Description = m.Description
			info.Version = m.Version
			info.Permissions = append([]string(nil), m.Permissions...)
			for _, origin := range m.Network {
				host := strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://")
				info.Permissions = append(info.Permissions, "network:"+host)
			}
		}
		if a.Pending != nil {
			info.Reason = "新版本在等你到手机上同意权限"
		}
		out = append(out, info)
	}
	return out
}

// openAgentsPluginDB is 电脑上的 AI's own database, in its plugin folder on
// this computer's disk. On its first start the conversations, the Claude
// login and the switches are copied there from the node's rwc.db,
// which keeps its copy.
func openAgentsPluginDB(dir string, core *database.DB) (aiplugin.Store, error) {
	adb, err := database.Open(dir)
	if err != nil {
		return nil, err
	}
	from := ""
	if core != nil {
		from = core.Path()
	}
	n, err := adb.CopyAgentsFrom(from)
	if err != nil {
		adb.Close()
		return nil, fmt.Errorf("从 rwc.db 搬对话：%w", err)
	}
	if n > 0 {
		log.Printf("agents: copied %d conversation(s) from rwc.db to %s", n, dir)
	}
	return adb, nil
}
