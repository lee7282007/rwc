// Package docsearch is the 文档检索 plugin (rwc 文档区与 LLM Wiki 设计,
// 2026-12-08): it reads the text out of the 文档区's documents and keeps a
// full-text index of it, for the desktop's and the phone's search and the
// MCP tools search_documents and get_document. The 文档区 itself (the files,
// versions, trash) is the core's: off, documents are still kept and backed
// up, and found by name. Its engine is package doctext; package main gives
// it its life through pluginhost.Hooks.
package docsearch

import "github.com/lee7282007/rwc/server/pluginhost"

// ID names the plugin in routes and settings.
const ID = "docsearch"

// New is 文档检索 with the life package main hands in.
func New(h pluginhost.Hooks) pluginhost.Plugin {
	return pluginhost.Hooked{PluginID: ID, Hooks: h, Man: pluginhost.Manifest{
		Name:        "文档检索",
		Description: "读出文档区里 Word、PDF、Excel、PPT 的文字，按内容搜文档；AI 工具也能搜、能读全文",
		DefaultOn:   true,
	}}
}
