package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/wechat"
)

const testSecret = "test-secret:plugin"

func newTestStore(t *testing.T) *wechat.Store {
	t.Helper()
	s, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	s.UpsertContacts([]wechat.Contact{{WxID: "wxid_friend", Remark: "老王", Nick: "小王"}})
	s.UpsertChats([]wechat.Chat{{ID: "wxid_friend", DisplayName: "老王", LastAt: time.Unix(1700000200, 0)}})
	s.InsertMessages([]wechat.Message{
		{ChatID: "wxid_friend", LocalID: 1, Kind: "text", Text: "明天的报价 8500", SentAt: time.Unix(1700000100, 0)},
		{ChatID: "wxid_friend", LocalID: 2, Kind: "text", Text: "好的", SentAt: time.Unix(1700000200, 0)},
	})
	return s
}

func validToken(t *testing.T) string {
	t.Helper()
	tok, err := plugin.Sign(plugin.TokenClaims{
		UserID:      "u1",
		PluginID:    pluginID,
		Permissions: []string{permission},
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}, testSecret)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	return tok
}

// do sends a JSON-RPC request from a loopback address with a valid token unless
// overridden.
func do(t *testing.T, h http.Handler, method string, params any, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+validToken(t))
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeResult(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body %q)", err, rec.Body.String())
	}
	res, _ := resp["result"].(map[string]any)
	return res
}

func TestToolsList(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)
	rec := do(t, h, "tools/list", nil)
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	res := decodeResult(t, rec)
	tools, _ := res["tools"].([]any)
	if len(tools) != 6 {
		t.Fatalf("tools = %d, want 6", len(tools))
	}
}

func TestSearchMessagesCall(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)
	rec := do(t, h, "tools/call", map[string]any{
		"name":      "search_messages",
		"arguments": map[string]any{"keyword": "报价"},
	})
	res := decodeResult(t, rec)
	if res["isError"] == true {
		t.Fatalf("unexpected tool error: %v", res)
	}
	content, _ := res["content"].([]any)
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	if !strings.Contains(text, "8500") {
		t.Fatalf("search text = %q, want it to contain 8500", text)
	}
}

func TestGetMessagesByName(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)
	rec := do(t, h, "tools/call", map[string]any{
		"name":      "get_messages",
		"arguments": map[string]any{"chat": "老王"},
	})
	res := decodeResult(t, rec)
	content, _ := res["content"].([]any)
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	if !strings.Contains(text, "明天的报价") {
		t.Fatalf("get_messages text = %q", text)
	}
}

func TestGetMessageMediaReturnsManagedPathWithoutSourcePath(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertMediaAsset(wechat.MediaAsset{SHA256: "abc", RelPath: "ab/abc.mp4", MIME: "video/mp4", Kind: "video", Size: 12}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMessageMedia("wxid_friend", 1, "abc", "stable_id"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	h := wechatHandler(s, root)
	text := wechatText(t, h, "get_messages", map[string]any{"chat": "老王"})
	if !strings.Contains(text, "视频：") || !strings.Contains(text, filepath.Join(root, "ab/abc.mp4")) {
		t.Fatalf("get_messages = %q", text)
	}
	text = wechatText(t, h, "get_message_media", map[string]any{"chat": "老王", "local_id": 1})
	if !strings.Contains(text, filepath.Join(root, "ab/abc.mp4")) || strings.Contains(text, "source_path") {
		t.Fatalf("get_message_media = %q", text)
	}
}

func TestRejectNonLoopback(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)
	rec := do(t, h, "tools/list", nil, func(r *http.Request) {
		r.RemoteAddr = "192.168.1.50:40000"
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("code = %d, want 403", rec.Code)
	}
}

func TestRejectMissingToken(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)
	rec := do(t, h, "tools/list", nil, func(r *http.Request) {
		r.Header.Del("Authorization")
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", rec.Code)
	}
}

func TestRejectWrongPermission(t *testing.T) {
	h := Handler(newTestStore(t), testSecret)
	badTok, _ := plugin.Sign(plugin.TokenClaims{
		PluginID:    pluginID,
		Permissions: []string{"photos.read"},
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}, testSecret)
	rec := do(t, h, "tools/list", nil, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+badTok)
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", rec.Code)
	}
}

func TestGetMessagesCapAt500(t *testing.T) {
	s := newTestStore(t)
	// Insert well over 500 messages in one chat.
	var msgs []wechat.Message
	for i := 3; i < 700; i++ {
		msgs = append(msgs, wechat.Message{ChatID: "wxid_friend", LocalID: int64(i), Kind: "text", Text: "x", SentAt: time.Unix(int64(1700000200+i), 0)})
	}
	s.InsertMessages(msgs)
	h := Handler(s, testSecret)
	rec := do(t, h, "tools/call", map[string]any{
		"name":      "get_messages",
		"arguments": map[string]any{"chat": "wxid_friend"},
	})
	res := decodeResult(t, rec)
	content, _ := res["content"].([]any)
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	messages := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "[") {
			messages++
		}
	}
	if messages > 500 || !strings.Contains(text, "after_local_id=") {
		t.Fatalf("get_messages returned %d messages, want <= 500 and a paging hint", messages)
	}
}
