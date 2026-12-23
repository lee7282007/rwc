package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/wechat"
)

// Claude Code on a computer with rwc has rwc's MCP without anyone
// setting it up: the node puts it into Claude Code's user configuration,
// pointing at this host's own MCP, which hands what lives on the 主节点 on
// to it (api.MCPForwarder). Only a desktop node, like the memory hooks
// (setUpDirectSessionSync). It looks again every hour: Claude Code may be
// installed later, or its configuration reset.

const (
	claudeMCPName  = "rwc"
	claudeMCPEvery = time.Hour
)

func keepClaudeMCP(cfg *config.Config) {
	if os.Getenv("RWC_LOCAL_TOKEN") == "" || os.Getenv("RWC_CLAUDE_MCP") == "0" {
		return
	}
	for {
		if err := ensureClaudeMCP(cfg, agents.ExecLauncher{}); err != nil {
			log.Printf("agents: rwc MCP for Claude Code: %v", err)
		}
		time.Sleep(claudeMCPEvery)
	}
}

// claudeMCPFinder finds Claude Code; tests replace it.
type claudeMCPFinder interface {
	Find(provider string) (agents.Install, error)
}

// addUserMCP registers the entry; tests replace it.
var addUserMCP = agents.AddUserMCP

// ensureClaudeMCP registers rwc's MCP with Claude Code unless it is
// there already as it should be.
func ensureClaudeMCP(cfg *config.Config, find claudeMCPFinder) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/mcp", wechat.LocalPort)
	if claudeHasMCP(filepath.Join(home, ".claude.json"), url, pluginSecret(cfg)) {
		return nil
	}
	inst, err := find.Find(agents.ProviderClaude)
	if errors.Is(err, agents.ErrProviderMissing) {
		return nil // no Claude Code here (yet)
	}
	if err != nil {
		return err
	}
	entry, err := claudeMCPEntry(cfg)
	if err != nil {
		return err
	}
	if err := addUserMCP(inst, nil, claudeMCPName, entry); err != nil {
		return err
	}
	log.Printf("agents: Claude Code here now has the rwc MCP (%s)", url)
	return nil
}

// claudeMCPEntry is rwc's server entry, as 复制 MCP 配置 gives it.
func claudeMCPEntry(cfg *config.Config) ([]byte, error) {
	text, err := mcpConfigJSON(cfg)
	if err != nil {
		return nil, err
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	entry, ok := doc.MCPServers[claudeMCPName]
	if !ok {
		return nil, errors.New("no rwc entry in the MCP configuration")
	}
	return entry, nil
}

// claudeHasMCP reports whether Claude Code's user configuration at path
// has rwc's MCP at url with a token of this node that carries every
// permission.
func claudeHasMCP(path, url, secret string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return false
	}
	s, ok := doc.MCPServers[claudeMCPName]
	if !ok || s.URL != url {
		return false
	}
	tok, ok := strings.CutPrefix(s.Headers["Authorization"], "Bearer ")
	if !ok {
		return false
	}
	claims, err := plugin.Verify(strings.TrimSpace(tok), secret)
	if err != nil || claims.PluginID != "wechat.mcp" {
		return false
	}
	have := map[string]bool{}
	for _, p := range claims.Permissions {
		have[p] = true
	}
	for _, p := range api.MCPPermissions {
		if !have[p] {
			return false
		}
	}
	return true
}
