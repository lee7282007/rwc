package mcp

import (
	"strings"
	"testing"
)

// A drafted WeChat reply has to be copyable with one click and nothing else:
// Claude and ChatGPT both put a copy button on code blocks, so the reply goes
// alone in one. The rule is told to the AI twice: in the server instructions,
// and on the tool it reads a chat with — some clients ignore instructions.
func TestDraftedRepliesAreCopyable(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)

	init := decodeResult(t, do(t, h, "initialize", nil))
	instr, _ := init["instructions"].(string)
	if !strings.Contains(instr, "代码块") || !strings.Contains(instr, "回复") {
		t.Errorf("instructions = %q, want the copyable-reply rule", instr)
	}

	tools := decodeResult(t, do(t, h, "tools/list", nil))["tools"].([]any)
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] != "get_messages" {
			continue
		}
		if !strings.Contains(tool["description"].(string), "代码块") {
			t.Errorf("get_messages does not carry the copyable-reply rule")
		}
		return
	}
	t.Fatal("get_messages not listed")
}
