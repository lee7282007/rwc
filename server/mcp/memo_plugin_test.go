package mcp

import (
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/memos"
)

// Switched off in 设置 › 插件, the 备忘录's tools are not listed, and one
// called by name says where to switch it on. 主机互联's list_hosts stays.
func TestMemoToolsWaitForThePlugin(t *testing.T) {
	h, _ := newMemoHandler(t)
	memos.SetEnabled(false)
	t.Cleanup(func() { memos.SetEnabled(true) })
	body := do(t, h, "tools/list", map[string]any{}, withToken(tokenWith(t, memoReadPermission, memoWritePermission))).Body.String()
	if strings.Contains(body, "list_memos") || strings.Contains(body, "claim_memo") {
		t.Error("memo tools listed while the plugin is off")
	}
	if !strings.Contains(body, "list_hosts") {
		t.Error("list_hosts went away with the 备忘录")
	}
	text, isErr := callText(t, h, "list_memos", map[string]any{}, memoReadPermission)
	if !isErr || !strings.Contains(text, "设置 › 插件") {
		t.Errorf("list_memos while off = %q %v", text, isErr)
	}
}
