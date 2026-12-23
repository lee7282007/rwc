// Package mcp is the AI 工具接口（MCP） plugin (rwc 核心与插件分层, step 5,
// 2026-11-20). It lets AI tools on this computer (Claude Code and the like) search the
// photos, chats, recordings, calendar and memos at 127.0.0.1:18083/mcp.
// Its engine stays in the core for now (package mcp); package main gives the
// plugin its life through pluginhost.Hooks.
package mcp

import "github.com/lee7282007/rwc/server/pluginhost"

// ID names the plugin in routes and settings.
const ID = "mcp"

// New is AI 工具接口（MCP） with the life package main hands in.
func New(h pluginhost.Hooks) pluginhost.Plugin {
	return pluginhost.Hooked{PluginID: ID, Hooks: h, Man: pluginhost.Manifest{
		Name:        "AI 工具接口（MCP）",
		Description: "让这台电脑上的 Claude Code 等 AI 工具查你的照片、聊天、录音、日程和备忘录",
		Permissions: []string{"serve:local"},
		DefaultOn:   true,
	}}
}
