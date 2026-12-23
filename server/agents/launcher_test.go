package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTheDesktopAppsNewestClaudeCodeIsFound(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the desktop app keeps its own Claude Code there only on Linux")
	}
	home := t.TempDir()
	for _, v := range []string{"2.1.99", "2.1.308", "2.1.31"} {
		dir := filepath.Join(home, ".config", "Claude", "claude-code", v, "6f87")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := bundledClaude(home)
	if !strings.Contains(got, "/2.1.308/") {
		t.Fatalf("found %q", got)
	}
	if bundledClaude(t.TempDir()) != "" {
		t.Fatal("found one where there is none")
	}
}

// The Claude desktop app from the Microsoft Store keeps its Claude Code in
// LOCALAPPDATA, under a folder named after its publisher; a Windows
// computer with only the desktop app has no other (2026-11-19).
func TestTheWindowsDesktopAppsNewestClaudeCodeIsFound(t *testing.T) {
	local := t.TempDir()
	for _, v := range []string{"2.1.99", "2.1.326", "2.1.31"} {
		dir := filepath.Join(local, "Claude-Data", "claude_pzs8sxrjxfjjc", "claude-code", v, "d31a4581af92")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "claude.exe"), []byte("MZ"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := bundledClaudeOn("windows", t.TempDir(), local)
	if !strings.Contains(got, "2.1.326") || !strings.HasSuffix(got, "claude.exe") {
		t.Fatalf("found %q", got)
	}
	// Without LOCALAPPDATA it is the home's AppData\Local.
	home := t.TempDir()
	dir := filepath.Join(home, "AppData", "Local", "Claude-Data", "claude_x", "claude-code", "2.1.1", "b")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "claude.exe"), []byte("MZ"), 0o644)
	if got := bundledClaudeOn("windows", home, ""); !strings.Contains(got, "2.1.1") {
		t.Fatalf("from home: %q", got)
	}
	if bundledClaudeOn("windows", t.TempDir(), t.TempDir()) != "" {
		t.Fatal("found one where there is none")
	}
}

func TestToolsRunWithTheirAccountsHome(t *testing.T) {
	env := userEnv([]string{"HOME=/root", "USER=root", "PATH=/usr/bin", "XDG_RUNTIME_DIR=/run/user/0"},
		&User{Name: "linuxbox", Uid: 1000, Gid: 1000, Home: "/home/linuxbox"})
	got := strings.Join(env, " ")
	if got != "PATH=/usr/bin HOME=/home/linuxbox USER=linuxbox LOGNAME=linuxbox" {
		t.Fatalf("env = %s", got)
	}
}
