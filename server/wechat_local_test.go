package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/wechat"
)

func testServer(t *testing.T) (http.Handler, *config.Config) {
	t.Helper()
	store, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	acct := &wechat.Account{WxID: "wxid_x", DBStorageDir: t.TempDir()}
	syncer := wechat.NewSyncer(store, acct, t.TempDir())
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	return newWechatLocalServer(cfg, store, syncer).Handler, cfg
}

func loopbackReq(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "127.0.0.1:5000"
	req.Host = fmt.Sprintf("127.0.0.1:%d", wechat.LocalPort)
	return req
}

func TestLocalStatusLoopback(t *testing.T) {
	h, _ := testServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d", rec.Code)
	}
	var got map[string]any
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got["enabled"] != true {
		t.Fatalf("status = %v", got)
	}
}

func TestLocalStatusIncludesMediaSummaryWithoutSourcePath(t *testing.T) {
	h, _ := testServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	if strings.Contains(rec.Body.String(), "source_path") {
		t.Fatalf("status leaked source path: %s", rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["media"]; !ok {
		t.Fatalf("status missing media: %v", got)
	}
	if _, ok := got["probe"]; !ok {
		t.Fatalf("status missing probe statistics: %v", got)
	}
}

// The status reports when the chat store was last copied to the media volume;
// 0 until the first snapshot.
func TestLocalStatusIncludesSnapshotTime(t *testing.T) {
	h, _ := testServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if at, ok := got["snapshot_at"].(float64); !ok || at != 0 {
		t.Fatalf("snapshot_at = %v, want 0 before any snapshot", got["snapshot_at"])
	}
	if _, ok := got["link"].(map[string]any); !ok {
		t.Fatalf("status lacks the per-kind link summary: %v", got)
	}
	ocr, ok := got["ocr"].(map[string]any)
	if !ok || ocr["ready"] != false {
		t.Fatalf("ocr = %v, want a summary saying recognition is not running", got["ocr"])
	}
	asr, ok := got["asr"].(map[string]any)
	if !ok || asr["ready"] != false {
		t.Fatalf("asr = %v, want a summary saying transcription is not running", got["asr"])
	}
}

// The status link summary splits each kind's linked messages into those with
// an original or HD copy on this Mac and those with only a thumbnail or video
// cover, and keeps the earlier linked/total keys.
func TestLocalStatusLinkSummarySplitsOriginalFromThumbnailOnly(t *testing.T) {
	store, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	link := func(localID int64, kind, sha, variant string) {
		t.Helper()
		if err := store.UpsertMediaAsset(wechat.MediaAsset{SHA256: sha, RelPath: sha + "/" + sha, MIME: "application/octet-stream", Kind: kind, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetMediaSourceMetadata("/src/"+sha, sha, 1, 1, "imported", wechat.MediaSource{Variant: variant}); err != nil {
			t.Fatal(err)
		}
		if err := store.LinkMessageMedia("c", localID, sha, "file_key"); err != nil {
			t.Fatal(err)
		}
	}
	for localID, kind := range map[int64]string{1: "image", 2: "image", 3: "image", 4: "video", 5: "video", 6: "video"} {
		if err := store.UpsertMediaHint("c", localID, wechat.MediaHint{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	link(1, "image", "i1", "original")
	link(2, "image", "i2t", "thumb")
	link(4, "video", "v4", "original")
	link(5, "video", "v5c", "cover")
	acct := &wechat.Account{WxID: "wxid_x", DBStorageDir: t.TempDir()}
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	h := newWechatLocalServer(cfg, store, wechat.NewSyncer(store, acct, t.TempDir())).Handler

	links, ok := statusOf(t, h)["link"].(map[string]any)
	if !ok {
		t.Fatal("status lacks the per-kind link summary")
	}
	for kind, want := range map[string]map[string]any{
		"image": {"total": 3.0, "linked": 2.0, "original": 1.0, "thumb_only": 1.0, "missing": 1.0},
		"video": {"total": 3.0, "linked": 2.0, "original": 1.0, "thumb_only": 1.0, "missing": 1.0},
	} {
		got, _ := links[kind].(map[string]any)
		for key, v := range want {
			if got[key] != v {
				t.Errorf("link[%s][%s] = %v, want %v (link = %v)", kind, key, got[key], v, links)
			}
		}
	}
}

// The status has a voice section: how many media_N.db shards the last voice
// export saw, its counts and its errors. Here the media volume is unplugged,
// so the run stops after counting the shards and says why.
func TestLocalStatusReportsVoiceMediaShards(t *testing.T) {
	store, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	dbStorage := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dbStorage, "message"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"media_0.db", "media_1.db", "media_0.db-wal", "message_0.db"} {
		if err := os.WriteFile(filepath.Join(dbStorage, "message", name), []byte("stand-in"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	acct := &wechat.Account{WxID: "wxid_x", DBStorageDir: dbStorage}
	importer := wechat.NewMediaImporter(store, acct, filepath.Join(t.TempDir(), "unplugged"))
	if _, err := importer.ExportVoiceOnce(context.Background()); !errors.Is(err, wechat.ErrMediaVolumeUnavailable) {
		t.Fatalf("export with the volume unplugged: %v", err)
	}
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	h := newWechatLocalServer(cfg, store, wechat.NewSyncer(store, acct, t.TempDir()), importer).Handler

	got := statusOf(t, h)
	voice, ok := got["voice"].(map[string]any)
	if !ok {
		t.Fatalf("status lacks a voice section: %v", got)
	}
	if voice["media_dbs"] != float64(2) || voice["running"] != false {
		t.Fatalf("voice = %v, want 2 media shards and a finished run", voice)
	}
	if errs, _ := voice["errors"].([]any); len(errs) == 0 {
		t.Fatalf("voice = %v, want the unplugged volume reported", voice)
	}
	for _, key := range []string{"exported", "reused", "unmatched", "invalid", "skipped", "waiting", "last_run_at",
		"phase", "shard", "rows_done", "rows_total"} {
		if _, ok := voice[key]; !ok {
			t.Fatalf("voice lacks %q: %v", key, voice)
		}
	}
	// The run stopped early, so no run has gone through every shard yet.
	done, ok := voice["last_completed"].(map[string]any)
	if !ok {
		t.Fatalf("voice lacks last_completed: %v", voice)
	}
	for _, key := range []string{"exported", "reused", "unmatched", "invalid", "media_dbs", "skipped", "waiting",
		"errors", "started_at", "finished_at"} {
		if _, ok := done[key]; !ok {
			t.Fatalf("last_completed lacks %q: %v", key, done)
		}
	}
	if done["finished_at"] != float64(0) {
		t.Fatalf("last_completed = %v, want none yet", done)
	}
}

func TestWechatMediaDataDirRequiresMountedExternalVolume(t *testing.T) {
	if !isWechatMediaDataDirExternal("/Volumes/My Passport/rwc") {
		t.Fatal("external volume path should be accepted")
	}
	if isWechatMediaDataDirExternal(t.TempDir()) {
		t.Fatal("local temporary directory must not be accepted for media copies")
	}
}

func TestLocalStatusRejectsRemote(t *testing.T) {
	h, _ := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/wechat/status", nil)
	req.RemoteAddr = "10.0.0.5:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remote status code = %d, want 403", rec.Code)
	}
}

func TestLocalMCPConfig(t *testing.T) {
	h, cfg := testServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/mcp-config"))
	if rec.Code != http.StatusOK {
		t.Fatalf("mcp-config code = %d", rec.Code)
	}
	var got struct {
		Config string `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(got.Config, "127.0.0.1:18083/mcp") {
		t.Fatalf("config missing loopback url: %s", got.Config)
	}
	if !strings.Contains(got.Config, "Bearer ") {
		t.Fatalf("config missing token: %s", got.Config)
	}

	// The embedded token must verify with the wechat.mcp plugin id and read perms.
	var doc struct {
		MCPServers struct {
			RWC struct {
				Headers struct {
					Authorization string `json:"Authorization"`
				} `json:"headers"`
			} `json:"rwc"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(got.Config), &doc); err != nil {
		t.Fatalf("parse config json: %v", err)
	}
	tok := strings.TrimPrefix(doc.MCPServers.RWC.Headers.Authorization, "Bearer ")
	claims, err := plugin.Verify(tok, pluginSecret(cfg))
	if err != nil {
		t.Fatalf("token verify: %v", err)
	}
	if claims.PluginID != "wechat.mcp" {
		t.Fatalf("plugin id = %q", claims.PluginID)
	}
	perms := map[string]bool{}
	for _, p := range claims.Permissions {
		perms[p] = true
	}
	if !perms["wechat.read"] || !perms["media.read"] || !perms["media.organize"] || !perms["calendar.read"] || !perms["contacts.read"] ||
		!perms["people.read"] || !perms["people.write"] {
		t.Fatalf("token perms = %v, want wechat.read, media.read, media.organize, calendar.read, contacts.read, people.read and people.write", claims.Permissions)
	}
}

// The loopback MCP server lists the people tools only when face recognition
// started: facesRuntime.tools() is a nil interface otherwise, never a typed
// nil that mcp would take for a running service.
func TestLocalMCPListsPeopleToolsOnlyWithAFacesService(t *testing.T) {
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	tok, err := plugin.Sign(plugin.TokenClaims{UserID: "u1", PluginID: "wechat.mcp", Permissions: []string{"people.read", "people.write"},
		ExpiresAt: time.Now().Add(time.Hour).Unix()}, pluginSecret(cfg))
	if err != nil {
		t.Fatal(err)
	}
	svc := new(faces.Service) // tools/list never calls the service
	for _, tc := range []struct {
		name   string
		rt     *facesRuntime
		listed bool
	}{
		{"no runtime", nil, false},
		{"runtime without a service", &facesRuntime{}, false},
		{"running service", &facesRuntime{svc: svc}, true},
	} {
		if got, ok := tc.rt.tools().(*faces.Service); tc.listed && (!ok || got != svc) {
			t.Fatalf("%s: tools() = %v, want the service", tc.name, tc.rt.tools())
		}
		if !tc.listed && tc.rt.tools() != nil {
			t.Fatalf("%s: tools() = %#v, want a nil interface", tc.name, tc.rt.tools())
		}
		h := newLocalServer(cfg, mcp.Media{People: tc.rt.tools()}, nil, nil, nil).Handler
		req := loopbackReq(http.MethodPost, "/mcp")
		req.Body = io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: tools/list = %d %s", tc.name, rec.Code, rec.Body)
		}
		for _, tool := range []string{`"list_people"`, `"rename_person"`} {
			if strings.Contains(rec.Body.String(), tool) != tc.listed {
				t.Errorf("%s: %s listed = %v, want %v", tc.name, tool, !tc.listed, tc.listed)
			}
		}
	}
}

// With WeChat sync off the loopback server still serves MCP (for transcripts)
// and the config, but not the WeChat management endpoints.
func TestLocalServerWithoutWechat(t *testing.T) {
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	h := newLocalServer(cfg, mcp.Media{}, nil, nil, nil).Handler

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/mcp-config"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "rwc") {
		t.Fatalf("/mcp-config = %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("/wechat/status = %d, want 404 with WeChat off", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.RemoteAddr = "127.0.0.1:5000"
	req.Host = fmt.Sprintf("127.0.0.1:%d", wechat.LocalPort)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("/mcp without token = %d, want 401", rec.Code)
	}
}

func TestLocalMCPEndpointNeedsToken(t *testing.T) {
	h, _ := testServer(t)
	// A loopback request to /mcp without a token is rejected by mcp.Handler.
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	req := httptest.NewRequest(http.MethodPost, "/mcp", body)
	req.RemoteAddr = "127.0.0.1:5000"
	req.Host = fmt.Sprintf("127.0.0.1:%d", wechat.LocalPort)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("/mcp without token = %d, want 401", rec.Code)
	}
}

// The desktop app and MCP HTTP clients never send Origin and always use the
// loopback Host; a browser page reaching this port would carry a Host that
// doesn't name us (DNS rebinding) or a non-empty Origin (a real cross-site
// request) — either must be refused before the request reaches the mux.
func TestLocalServerRejectsWrongHost(t *testing.T) {
	h, _ := testServer(t)
	req := loopbackReq(http.MethodGet, "/wechat/status")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong host status = %d, want 403", rec.Code)
	}
}

func TestLocalServerRejectsNonEmptyOrigin(t *testing.T) {
	h, _ := testServer(t)
	req := loopbackReq(http.MethodGet, "/wechat/status")
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-empty Origin status = %d, want 403", rec.Code)
	}
}

func TestLocalServerAllowsCorrectHostWithoutOrigin(t *testing.T) {
	h, _ := testServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/mcp-config"))
	if rec.Code != http.StatusOK {
		t.Fatalf("correct host, no origin: status = %d, want 200", rec.Code)
	}
}

// mcpToolText calls a WeChat MCP tool on h the way Claude Code does.
func mcpToolText(t *testing.T, h http.Handler, cfg *config.Config, method string, params map[string]any) string {
	t.Helper()
	tok, err := plugin.Sign(plugin.TokenClaims{UserID: "u1", PluginID: "wechat.mcp", Permissions: []string{"wechat.read"},
		ExpiresAt: time.Now().Add(time.Hour).Unix()}, pluginSecret(cfg))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req := loopbackReq(http.MethodPost, "/mcp")
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String()
}

func statusOf(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
	var got map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("/wechat/status = %d %s", rec.Code, rec.Body)
	}
	return got
}

// WeChat starts after the loopback server and may first wait for macOS to
// let the node read WeChat's folder. Meanwhile status and MCP say so; the
// rest of the node does not wait.
func TestLocalServerBeforeWechatHasStarted(t *testing.T) {
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	h := newLocalServer(cfg, mcp.Media{}, &wechatHolder{}, nil, nil).Handler
	if got := statusOf(t, h); got["starting"] != true || got["enabled"] != true {
		t.Fatalf("status before start = %v, want enabled and starting", got)
	}
	reply := mcpToolText(t, h, cfg, "tools/call", map[string]any{"name": "get_messages", "arguments": map[string]any{"chat": "老王"}})
	if !strings.Contains(reply, "正在启动") {
		t.Fatalf("MCP before start = %s, want it to say WeChat is starting", reply)
	}
}

func TestLocalServerPicksUpWechatOnceStarted(t *testing.T) {
	store, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	syncer := wechat.NewSyncer(store, &wechat.Account{WxID: "wxid_x", DBStorageDir: t.TempDir()}, t.TempDir())
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	holder := &wechatHolder{}
	h := newLocalServer(cfg, mcp.Media{}, holder, nil, nil).Handler
	holder.set(&wechatRuntime{store: store, syncer: syncer})

	if got := statusOf(t, h); got["starting"] == true || got["snapshot_at"] == nil {
		t.Fatalf("status after start = %v, want the full status", got)
	}
	if list := mcpToolText(t, h, cfg, "tools/list", nil); !strings.Contains(list, "get_messages") {
		t.Fatalf("tools/list after start = %s, want the WeChat tools", list)
	}
}

func TestLocalServerReportsWechatThatFailedToStart(t *testing.T) {
	cfg := &config.Config{PairingSecret: "secret", UserID: "u1"}
	holder := &wechatHolder{}
	holder.set(nil) // no WeChat data found, or the store would not open
	got := statusOf(t, newLocalServer(cfg, mcp.Media{}, holder, nil, nil).Handler)
	if errs, _ := got["errors"].([]any); got["starting"] == true || len(errs) == 0 {
		t.Fatalf("status after a failed start = %v, want an error and not starting", got)
	}
}

// The status says nothing about keys until a sync pass has, then reports the
// key state for the desktop's 重新获取密钥 reminder.
func TestLocalStatusReportsKeyState(t *testing.T) {
	store, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	acct := &wechat.Account{WxID: "wxid_x", DBStorageDir: t.TempDir()}
	syncer := wechat.NewSyncer(store, acct, t.TempDir())
	h := newWechatLocalServer(&config.Config{PairingSecret: "s"}, store, syncer).Handler

	status := func() map[string]any {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, loopbackReq(http.MethodGet, "/wechat/status"))
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if _, ok := status()["keys"]; ok {
		t.Fatalf("keys reported before any sync pass: %v", status()["keys"])
	}
	// An account with no databases yet: the pass fails nothing, so keys are ok.
	if _, err := syncer.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	keys, ok := status()["keys"].(map[string]any)
	if !ok || keys["state"] != "ok" || keys["dbs_failing"] != float64(0) {
		t.Fatalf("keys = %v, want ok with 0 failing", status()["keys"])
	}
	if since, _ := keys["since"].(float64); since <= 0 {
		t.Fatalf("keys.since = %v, want a unix time", keys["since"])
	}
}

func TestKeysPayload(t *testing.T) {
	since := time.Unix(1792300000, 0)
	got := keysPayload(wechat.KeysStatus{State: wechat.KeysBad, Since: since, DBsFailing: 3})
	if got["state"] != "bad" || got["since"] != int64(1792300000) || got["dbs_failing"] != 3 {
		t.Fatalf("keysPayload = %v", got)
	}
}
