package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// startClaudeSync keeps this computer's Claude Code setup the same as the
// 主节点's: every 10 minutes it pulls ~/.claude/CLAUDE.shared.md and the
// 项目名册 from the 主节点 over 主机互联 (see package sharedcfg). Each project
// gets a folder under the backup folder's projects/ — or ~/rwc/projects
// on a server with no backup folder (headless) — so the backup keeps it too.
// On the 主节点 itself it finds nothing to pull from and stays idle.
// RWC_CLAUDE_SYNC=0 turns it off.
func startClaudeSync(cfg *config.Config, headless bool) {
	if os.Getenv("RWC_CLAUDE_SYNC") == "0" {
		return
	}
	token := func() string { return cfg.AccessToken }
	s := &sharedcfg.Syncer{
		Primary: claudeSyncPrimary,
		Client:  &http.Client{Transport: meshhosts.Transport(meshhosts.Dial), Timeout: 60 * time.Second},
		Token:   token,
		Self:    claudeSyncSelf,
		Logf:    log.Printf,
	}
	// Read once at node start: the desktop restarts the node after a change.
	switch root := cfg.ProjectRoot(); {
	case headless && cfg.ProjectsDir == "":
		s.ProjectRoot = func(home string) string { return filepath.Join(home, "rwc", "projects") }
	case root != "":
		s.ProjectRoot = func(string) string { return root }
	}
	// 新对话 makes a project on the 主节点 and has the host it runs on pull
	// it at once.
	api.PullProjectsNow = s.Once
	go s.Run(context.Background())
}

// claudeSyncPrimary is the 主节点's rwc API, when it is another host
// that is online and runs one.
func claudeSyncPrimary() (sharedcfg.Target, bool) {
	for _, h := range (meshhosts.Mesh{}).List() {
		if h.Role != "primary" {
			continue
		}
		if h.Self || !h.Online || h.Port == 0 {
			return sharedcfg.Target{}, false
		}
		return sharedcfg.Target{Name: h.Name, Port: h.Port}, true
	}
	return sharedcfg.Target{}, false
}

// claudeSyncSelf is this host's name on 主机互联.
func claudeSyncSelf() string {
	for _, h := range (meshhosts.Mesh{}).List() {
		if h.Self {
			return h.Name
		}
	}
	return ""
}
