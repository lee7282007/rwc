package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Claude Code opened on this computer outside rwc (its desktop app, a
// terminal) does not go through rwc's turns, so the project memory it
// writes stayed on this computer (2026-11-22). Two hooks in its settings
// hand each session to rwc: SessionStart brings the project's memory,
// Stop pushes back what each turn wrote (rwc-server claude hook).

// MemoryHookEvents are the Claude Code hook events rwc listens on.
var MemoryHookEvents = []string{"SessionStart", "Stop"}

// MemoryHookTimeout is how long, in seconds, Claude Code lets the hook run:
// a push borrows the project from the 主节点 over 主机互联.
const MemoryHookTimeout = 150

// memoryHookMark is in every command rwc puts there, to find its own.
const memoryHookMark = " claude hook"

// MemoryHookCommand is the hook command that runs exe, rwc-server.
// Forward slashes: Claude Code on Windows may run it through Git Bash.
func MemoryHookCommand(exe string) string {
	return `"` + strings.ReplaceAll(exe, `\`, "/") + `"` + memoryHookMark
}

func isMemoryHook(cmd string) bool {
	return strings.HasSuffix(cmd, memoryHookMark) && strings.Contains(cmd, "rwc-server")
}

// InstallMemoryHooks makes the Claude Code settings at path run command on
// MemoryHookEvents, replacing rwc's earlier ones (an older binary's
// path) and leaving every other setting and hook as it was. It writes only
// when something changed, keeping the file before as path.rwc.bak.
// Settings it cannot read are not touched.
func InstallMemoryHooks(path, command string) (bool, error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	settings := map[string]any{}
	if len(bytes.TrimSpace(old)) > 0 {
		d := json.NewDecoder(bytes.NewReader(old))
		d.UseNumber()
		if err := d.Decode(&settings); err != nil {
			return false, errors.New(path + " 读不懂，没有改：" + err.Error())
		}
	}
	before, _ := json.Marshal(settings)
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		if _, there := settings["hooks"]; there {
			return false, errors.New(path + " 的 hooks 不是对象，没有改")
		}
		hooks = map[string]any{}
	}
	for _, ev := range MemoryHookEvents {
		groups, _ := hooks[ev].([]any)
		if _, there := hooks[ev]; there && groups == nil {
			return false, errors.New(path + " 的 hooks." + ev + " 不是列表，没有改")
		}
		hooks[ev] = append(withoutMemoryHooks(groups), map[string]any{
			"hooks": []any{map[string]any{
				"type":    "command",
				"command": command,
				"timeout": json.Number(strconv.Itoa(MemoryHookTimeout)),
			}},
		})
	}
	settings["hooks"] = hooks
	after, _ := json.Marshal(settings)
	if bytes.Equal(before, after) {
		return false, nil
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return false, err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if len(old) > 0 {
		if err := os.WriteFile(path+".rwc.bak", old, mode); err != nil {
			return false, err
		}
	}
	tmp := path + ".rwc.tmp"
	if err := os.WriteFile(tmp, out.Bytes(), mode); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

// withoutMemoryHooks is groups with rwc's own hooks taken out, and the
// groups that held only those dropped.
func withoutMemoryHooks(groups []any) []any {
	out := []any{}
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			out = append(out, g)
			continue
		}
		hs, ok := gm["hooks"].([]any)
		if !ok {
			out = append(out, g)
			continue
		}
		var keep []any
		for _, h := range hs {
			if hm, ok := h.(map[string]any); ok {
				if cmd, _ := hm["command"].(string); isMemoryHook(cmd) {
					continue
				}
			}
			keep = append(keep, h)
		}
		if len(keep) == 0 {
			continue
		}
		if len(keep) != len(hs) {
			cp := map[string]any{}
			for k, v := range gm {
				cp[k] = v
			}
			cp["hooks"] = keep
			g = cp
		}
		out = append(out, g)
	}
	return out
}
