package main

import (
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/wechat"
)

// The calendar and contacts tools fall back to the node's home zone setting,
// and a change made in the desktop settings applies without a restart.
func TestPersonalStoreUsesTheHomeZoneSetting(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := &config.Config{HomeTimeZone: "Asia/Tokyo"}
	people, err := openPersonal(db, cfg)
	if err != nil {
		t.Fatalf("openPersonal: %v", err)
	}
	if loc, err := people.DisplayZone("u-1"); err != nil || loc.String() != "Asia/Tokyo" {
		t.Fatalf("DisplayZone = %v, %v; want Asia/Tokyo", loc, err)
	}
	if err := cfg.SetHomeTimeZone("Europe/London"); err != nil {
		t.Fatal(err)
	}
	if loc, err := people.DisplayZone("u-1"); err != nil || loc.String() != "Europe/London" {
		t.Fatalf("after the setting changed: DisplayZone = %v, %v; want Europe/London", loc, err)
	}
}

// The loopback MCP server shows WeChat (and photo and transcript) times in
// the node's home zone setting, not the Mac's own zone, and follows a change
// made in the desktop settings without a restart.
func TestLocalMCPUsesTheHomeZoneSetting(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	savedLocal := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = savedLocal })

	store, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	store.UpsertChats([]wechat.Chat{{ID: "wxid_friend", DisplayName: "老王", LastAt: time.Unix(1700000100, 0)}})
	// 22:15 UTC on 14 November 2023.
	store.InsertMessages([]wechat.Message{{ChatID: "wxid_friend", LocalID: 1, Kind: "text", Text: "报价", SentAt: time.Unix(1700000100, 0)}})
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1", HomeTimeZone: "Asia/Tokyo"}
	holder := &wechatHolder{}
	holder.set(&wechatRuntime{store: store})
	h := newLocalServer(cfg, mcp.Media{}, holder, nil, nil).Handler
	call := map[string]any{"name": "get_messages", "arguments": map[string]any{"chat": "wxid_friend"}}

	if reply := mcpToolText(t, h, cfg, "tools/call", call); !strings.Contains(reply, "[2023-11-15 07:15] #1") {
		t.Fatalf("get_messages in Asia/Tokyo = %s", reply)
	}
	if err := cfg.SetHomeTimeZone("Europe/London"); err != nil {
		t.Fatal(err)
	}
	if reply := mcpToolText(t, h, cfg, "tools/call", call); !strings.Contains(reply, "[2023-11-14 22:15] #1") {
		t.Fatalf("get_messages after the setting changed to Europe/London = %s", reply)
	}
}
