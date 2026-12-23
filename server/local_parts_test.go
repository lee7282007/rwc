package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mcp"
)

// The MCP server answers only while its plugin is on (step 5).
func TestMCPAnswersOnlyWhileItsPluginIsOn(t *testing.T) {
	t.Cleanup(func() { mcpOff.Store(false) })
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	h := newLocalServer(cfg, mcp.Media{}, nil, nil, nil).Handler

	mcpOff.Store(true)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodPost, "/mcp"))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "设置 › 插件") {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
	mcpOff.Store(false)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodPost, "/mcp"))
	if rec.Code == http.StatusServiceUnavailable {
		t.Fatalf("on: %d %s", rec.Code, rec.Body.String())
	}
}

// Switched off, 微信 is as if it were not there; switched on, it is
// starting at once.
func TestWechatSwitchedOffHidesItsRoutes(t *testing.T) {
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	parts := newLocalParts(cfg, nil, nil, nil, nil)
	h := newLocalServer(cfg, mcp.Media{}, parts.wechat, nil, nil).Handler

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
	if parts.wechat.starting() || parts.wechat.get() != nil {
		t.Fatal("off, yet starting or running")
	}

	parts.wechat.off.Store(false)
	parts.wechat.done.Store(false)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"starting":true`) {
		t.Fatalf("on: %d %s", rec.Code, rec.Body.String())
	}

	parts.stopWechat()
	if parts.wechat.enabled() || parts.wechat.starting() {
		t.Fatal("still on after stop")
	}
}

// The 人物 routes follow whichever 人物识别 runtime runs: none, 404.
func TestPeopleRoutesWithoutFacesAreNotFound(t *testing.T) {
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	var fh facesHolder
	h := newLocalServer(cfg, mcp.Media{}, nil, nil, &fh).Handler
	for _, path := range []string{"/people", "/people/p-1"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, loopbackReq(http.MethodGet, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
}

// 人物识别 and 微信 were settings: their plugins' switches start from them,
// and the settings read the switches after.
func TestOldSettingsSeedThePluginSwitches(t *testing.T) {
	cfg := &config.Config{FaceRecognitionOff: true, WechatSyncEnabled: true}
	seedSwitch(cfg, "faces", !cfg.FaceRecognitionOff)
	seedSwitch(cfg, "wechat", cfg.WechatSyncEnabled)
	if cfg.FaceRecognitionEnabled() || !cfg.WechatSyncOn() {
		t.Fatalf("seeded: faces %v wechat %v", cfg.FaceRecognitionEnabled(), cfg.WechatSyncOn())
	}
	if !cfg.PluginEnabled("wechat", false) || cfg.PluginEnabled("faces", true) {
		t.Fatalf("plugins: %v", cfg.Plugins)
	}
	cfg.SetPluginEnabled("faces", true)
	seedSwitch(cfg, "faces", false) // only the first time
	if !cfg.FaceRecognitionEnabled() {
		t.Fatal("the plugin switch does not lead")
	}
}
