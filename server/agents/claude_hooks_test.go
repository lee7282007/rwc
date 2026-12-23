package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readSettings(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return m
}

func memoryCommands(m map[string]any, ev string) []string {
	var out []string
	hooks, _ := m["hooks"].(map[string]any)
	groups, _ := hooks[ev].([]any)
	for _, g := range groups {
		hs, _ := g.(map[string]any)["hooks"].([]any)
		for _, h := range hs {
			out = append(out, h.(map[string]any)["command"].(string))
		}
	}
	return out
}

// TestMemoryHooksGoInOnceAndLeaveTheRestAlone: the owner's settings and
// hooks stay; rwc's hook is there once per event and follows the
// binary when it moves; an unchanged file is not rewritten.
func TestMemoryHooksGoInOnceAndLeaveTheRestAlone(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := `{
  "model": "opus[1m]",
  "permissions": {"allow": ["Read"], "defaultMode": "bypassPermissions"},
  "hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "say done", "timeout": 5}]}]},
  "big": 12345678901234567890
}`
	if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := MemoryHookCommand(`C:\Program Files\rwc\rwc-server.exe`)
	if cmd != `"C:/Program Files/rwc/rwc-server.exe" claude hook` {
		t.Fatalf("command %s", cmd)
	}
	changed, err := InstallMemoryHooks(p, cmd)
	if err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	m := readSettings(t, p)
	if m["model"] != "opus[1m]" || m["permissions"].(map[string]any)["defaultMode"] != "bypassPermissions" {
		t.Fatalf("settings lost: %v", m)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), "12345678901234567890") {
		t.Fatal("a big number was rounded")
	}
	if got := memoryCommands(m, "Stop"); len(got) != 2 || got[0] != "say done" || got[1] != cmd {
		t.Fatalf("Stop hooks %v", got)
	}
	if got := memoryCommands(m, "SessionStart"); len(got) != 1 || got[0] != cmd {
		t.Fatalf("SessionStart hooks %v", got)
	}
	if b, _ := os.ReadFile(p + ".rwc.bak"); string(b) != orig {
		t.Fatal("the file before was not kept")
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}

	if changed, err := InstallMemoryHooks(p, cmd); err != nil || changed {
		t.Fatalf("rewrote an unchanged file: %v %v", changed, err)
	}

	moved := MemoryHookCommand("/Applications/rwc.app/Contents/MacOS/rwc-server")
	if changed, err := InstallMemoryHooks(p, moved); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	m = readSettings(t, p)
	if got := memoryCommands(m, "Stop"); len(got) != 2 || got[1] != moved {
		t.Fatalf("Stop hooks after the move %v", got)
	}
	if got := memoryCommands(m, "SessionStart"); len(got) != 1 || got[0] != moved {
		t.Fatalf("SessionStart hooks after the move %v", got)
	}
}

func TestMemoryHooksNewFileAndUnreadableOne(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".claude", "settings.json")
	if changed, err := InstallMemoryHooks(p, MemoryHookCommand("/x/rwc-server")); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	if got := memoryCommands(readSettings(t, p), "Stop"); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{not json"), 0o644)
	if _, err := InstallMemoryHooks(bad, "x"); err == nil {
		t.Fatal("rewrote settings it could not read")
	}
	if b, _ := os.ReadFile(bad); string(b) != "{not json" {
		t.Fatal("touched settings it could not read")
	}
}

// memSync is a ProjectSync that also syncs direct sessions.
type memSync struct{ fakeSync }

func (s *memSync) SyncMemory(context.Context, string) (string, error) {
	s.add("sync")
	return "", nil
}

// TestDirectSessionLeavesRWCTurnsAlone: the hooks of a conversation
// rwc runs fire too; its own turn syncs that folder, so they do nothing.
func TestDirectSessionLeavesRWCTurnsAlone(t *testing.T) {
	m := &Manager{}
	s := &memSync{}
	m.SetProjectSync(s)
	dir := t.TempDir()
	ctx := context.Background()
	if _, err := m.SyncDirectSession(ctx, dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SyncDirectSession(ctx, dir, false); err != nil {
		t.Fatal(err)
	}
	if s.seen() != "prepare,sync" {
		t.Fatalf("calls %q", s.seen())
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	m.turns.mu.Lock()
	m.turns.thread, m.turns.count = map[string]string{"t": link}, map[string]int{link: 1}
	m.turns.mu.Unlock()
	m.SyncDirectSession(ctx, dir, true)
	m.SyncDirectSession(ctx, dir, false)
	if s.seen() != "prepare,sync" {
		t.Fatalf("synced under a rwc turn: %q", s.seen())
	}
}
