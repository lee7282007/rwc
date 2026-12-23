// Package wikis holds the Wiki plugin's one switch (rwc 文档区与 LLM Wiki
// 设计, 2026-12-08). The pages themselves are kept by the core (package
// database), as the 备忘录's are; off, the MCP wiki tools and the /api/wiki
// routes say where to switch it on, and nothing is lost. It is on until
// something turns it off, so code without the plugin (the tests) behaves
// as if it were on.
package wikis

import "sync/atomic"

var off atomic.Bool

// SetEnabled switches the wiki on or off.
func SetEnabled(on bool) { off.Store(!on) }

// Enabled reports whether the wiki is on.
func Enabled() bool { return !off.Load() }

// OffMessage is what a caller is told while it is off.
const OffMessage = "Wiki 插件没有打开：到电脑上 rwc 的「设置 › 插件」里打开"
