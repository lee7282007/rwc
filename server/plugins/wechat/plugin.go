// Package wechat is the 微信聊天记录 plugin (rwc 核心与插件分层, step 5,
// 2026-11-20). It backs up this computer's WeChat chats, pictures and voice messages,
// for the AI tools.
// Its engine stays in the core for now (package wechat); package main gives the
// plugin its life through pluginhost.Hooks.
package wechat

import "github.com/lee7282007/rwc/server/pluginhost"

// ID names the plugin in routes and settings.
const ID = "wechat"

// New is 微信聊天记录 with the life package main hands in.
func New(h pluginhost.Hooks) pluginhost.Plugin {
	return pluginhost.Hooked{PluginID: ID, Hooks: h, Man: pluginhost.Manifest{
		Name:        "微信聊天记录",
		Description: "把这台电脑上微信的聊天记录、图片和语音备份下来，AI 能查能搜",
		Permissions: []string{"read:wechat", "exec"},
		DefaultOn:   false,
	}}
}
