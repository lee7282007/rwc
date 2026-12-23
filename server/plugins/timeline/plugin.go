// Package timeline is the 时间线 plugin (rwc 核心与插件分层, step 5,
// 2026-11-20). It lays each day's photos, chats, recordings and calendar out as a
// rebuildable index, for the AI tools.
// Its engine stays in the core for now (package timeline); package main gives the
// plugin its life through pluginhost.Hooks.
package timeline

import "github.com/lee7282007/rwc/server/pluginhost"

// ID names the plugin in routes and settings.
const ID = "timeline"

// New is 时间线 with the life package main hands in.
func New(h pluginhost.Hooks) pluginhost.Plugin {
	return pluginhost.Hooked{PluginID: ID, Hooks: h, Man: pluginhost.Manifest{
		Name:        "时间线",
		Description: "把每天的照片、聊天、录音和日程排成按天的时间线，AI 能回答「那天在哪、和谁、做了什么」",
		Permissions: []string{"read:photos", "read:wechat", "read:recordings", "read:personal"},
		DefaultOn:   true,
	}}
}
