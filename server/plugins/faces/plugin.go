// Package faces is the 人物识别 plugin (rwc 核心与插件分层, step 5,
// 2026-11-20). It finds the people in the photos and groups them, for the 人物 page
// and the AI tools. Off, nothing new is looked at and what was found stays
// readable.
// Its engine stays in the core for now (package faces); package main gives the
// plugin its life through pluginhost.Hooks.
package faces

import "github.com/lee7282007/rwc/server/pluginhost"

// ID names the plugin in routes and settings.
const ID = "faces"

// New is 人物识别 with the life package main hands in.
func New(h pluginhost.Hooks) pluginhost.Plugin {
	return pluginhost.Hooked{PluginID: ID, Hooks: h, Man: pluginhost.Manifest{
		Name:        "人物识别",
		Description: "认出照片里的人，按人分组：人物页和 AI 都能按人找照片。关掉后不再看新照片，已经分好的人照常能看",
		Permissions: []string{"read:photos", "read:personal", "exec"},
		DefaultOn:   true,
	}}
}
