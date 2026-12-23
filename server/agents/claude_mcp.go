package agents

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AddUserMCP puts the MCP server name, described by entry (its JSON as in
// mcpServers), into Claude Code's own user configuration through Claude
// Code itself (`claude mcp add-json --scope user`): it writes ~/.claude.json,
// which a running Claude Code writes too, so rwc never edits it
// directly. An entry of that name already there is replaced.
func AddUserMCP(inst Install, user *User, name string, entry []byte) error {
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := command(ctx, inst.Path, args...)
		cmd.Env = inst.Env
		configureProc(cmd)
		runAs(cmd, user)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	// Not there is fine: remove only clears the way for add-json, which
	// refuses a name that exists.
	_, _ = run("mcp", "remove", name, "--scope", "user")
	if out, err := run("mcp", "add-json", name, string(entry), "--scope", "user"); err != nil {
		return fmt.Errorf("claude mcp add-json: %v: %s", err, out)
	}
	return nil
}
