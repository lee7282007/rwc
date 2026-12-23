package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/wechat"
)

type fakeClaudeFinder struct {
	inst agents.Install
	err  error
}

func (f fakeClaudeFinder) Find(string) (agents.Install, error) { return f.inst, f.err }

func mcpURL() string { return fmt.Sprintf("http://127.0.0.1:%d/mcp", wechat.LocalPort) }

// writeClaudeJSON leaves a ~/.claude.json whose rwc entry is entry
// (nil: none), beside another server that must stay.
func writeClaudeJSON(t *testing.T, home string, entry map[string]any) string {
	t.Helper()
	servers := map[string]any{"other": map[string]any{"type": "stdio", "command": "x"}}
	if entry != nil {
		servers["rwc"] = entry
	}
	b, _ := json.Marshal(map[string]any{"numStartups": 3, "mcpServers": servers})
	p := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func tokenFor(t *testing.T, secret string, perms []string) string {
	t.Helper()
	tok, err := plugin.Sign(plugin.TokenClaims{UserID: "u1", PluginID: "wechat.mcp", Permissions: perms,
		ExpiresAt: time.Now().Add(time.Hour).Unix()}, secret)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestClaudeHasMCP(t *testing.T) {
	cfg := &config.Config{PairingSecret: "s1", UserID: "u1"}
	home := t.TempDir()
	entry, err := claudeMCPEntry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var good map[string]any
	_ = json.Unmarshal(entry, &good)

	if claudeHasMCP(filepath.Join(home, "missing.json"), mcpURL(), pluginSecret(cfg)) {
		t.Error("no file counts as registered")
	}
	p := writeClaudeJSON(t, home, nil)
	if claudeHasMCP(p, mcpURL(), pluginSecret(cfg)) {
		t.Error("no rwc entry counts as registered")
	}
	p = writeClaudeJSON(t, home, good)
	if !claudeHasMCP(p, mcpURL(), pluginSecret(cfg)) {
		t.Error("the node's own entry is not recognized")
	}
	if claudeHasMCP(p, "http://[::1]:18083/mcp", pluginSecret(cfg)) {
		t.Error("another address (the old SSH tunnel) counts as registered")
	}
	if claudeHasMCP(p, mcpURL(), "other-node:plugin") {
		t.Error("a token of another node counts as registered")
	}
	old := map[string]any{"type": "http", "url": mcpURL(),
		"headers": map[string]any{"Authorization": "Bearer " + tokenFor(t, pluginSecret(cfg), []string{"wechat.read"})}}
	p = writeClaudeJSON(t, home, old)
	if claudeHasMCP(p, mcpURL(), pluginSecret(cfg)) {
		t.Error("a token missing permissions counts as registered")
	}
}

func TestEnsureClaudeMCP(t *testing.T) {
	cfg := &config.Config{PairingSecret: "s1", UserID: "u1"}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var added []string
	old := addUserMCP
	addUserMCP = func(inst agents.Install, _ *agents.User, name string, entry []byte) error {
		added = append(added, inst.Path+" "+name)
		// As Claude Code would: write the entry into ~/.claude.json.
		var e map[string]any
		_ = json.Unmarshal(entry, &e)
		writeClaudeJSON(t, home, e)
		return nil
	}
	defer func() { addUserMCP = old }()
	find := fakeClaudeFinder{inst: agents.Install{Path: "/bin/claude"}}

	if err := ensureClaudeMCP(cfg, find); err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || added[0] != "/bin/claude rwc" {
		t.Fatalf("added %v", added)
	}
	// Already there: Claude Code is not run again.
	if err := ensureClaudeMCP(cfg, find); err != nil || len(added) != 1 {
		t.Fatalf("second pass: err %v, added %v", err, added)
	}
	// Reset (as on 2026-12-06 on the Windows PC): added back.
	writeClaudeJSON(t, home, nil)
	if err := ensureClaudeMCP(cfg, find); err != nil || len(added) != 2 {
		t.Fatalf("after reset: err %v, added %v", err, added)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	var doc map[string]map[string]any
	_ = json.Unmarshal(b, &doc)
	if _, ok := doc["mcpServers"]["other"]; !ok {
		t.Error("another MCP server was lost")
	}
}

func TestEnsureClaudeMCPWithoutClaudeCode(t *testing.T) {
	cfg := &config.Config{PairingSecret: "s1", UserID: "u1"}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	old := addUserMCP
	addUserMCP = func(agents.Install, *agents.User, string, []byte) error {
		t.Fatal("nothing to register with")
		return nil
	}
	defer func() { addUserMCP = old }()
	if err := ensureClaudeMCP(cfg, fakeClaudeFinder{err: agents.ErrProviderMissing}); err != nil {
		t.Fatalf("no Claude Code is no error: %v", err)
	}
	if err := ensureClaudeMCP(cfg, fakeClaudeFinder{err: errors.New("broken")}); err == nil {
		t.Fatal("a Claude Code that does not run is reported")
	}
}
