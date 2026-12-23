// Package memos holds the 备忘录's one switch, the 备忘录 plugin's
// (rwc 核心与插件分层, step 3). The items themselves are kept by the
// core (package database); off, the phone's 工作 tab, the MCP memo tools
// and the tab apps' memo calls say where to switch it on, and nothing is
// lost. It is on until something turns it off, so code without the plugin
// (the tests, a server) behaves as before.
package memos

import "sync/atomic"

var off atomic.Bool

// SetEnabled switches the 备忘录 on or off.
func SetEnabled(on bool) { off.Store(!on) }

// Enabled reports whether the 备忘录 is on.
func Enabled() bool { return !off.Load() }

// OffMessage is what a caller is told while it is off.
const OffMessage = "备忘录插件没有打开：到电脑上 rwc 的「设置 › 插件」里打开"
