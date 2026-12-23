package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// fakeForward records what it was handed and answers as told.
type fakeForward struct {
	calls   []string
	perms   []string
	out     []byte
	handled bool
	err     error
}

func (f *fakeForward) forward(_ context.Context, body []byte, perms []string) ([]byte, bool, error) {
	var req rpcRequest
	_ = json.Unmarshal(body, &req)
	f.calls = append(f.calls, req.Method+" "+string(req.Params))
	f.perms = perms
	return f.out, f.handled, f.err
}

func TestForwardToolCallGoesToPrimary(t *testing.T) {
	f := &fakeForward{handled: true, out: []byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"主节点的聊天"}],"isError":false}}`)}
	// No WeChat here: answered locally this would say 微信同步未开启.
	h := NewHandler(Deps{Secret: testSecret, Forward: f.forward})
	rec := do(t, h, "tools/call", map[string]any{"name": "list_chats", "arguments": map[string]any{}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "主节点的聊天") {
		t.Fatalf("code %d body %s", rec.Code, rec.Body.String())
	}
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "tools/call") {
		t.Fatalf("forwarded %v", f.calls)
	}
	if strings.Join(f.perms, ",") != permission {
		t.Fatalf("perms handed on = %v, want only the token's", f.perms)
	}
}

func TestForwardToolsList(t *testing.T) {
	f := &fakeForward{handled: true, out: []byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"list_chats"}]}}`)}
	h := NewHandler(Deps{Secret: testSecret, Forward: f.forward})
	rec := do(t, h, "tools/list", nil)
	if !strings.Contains(rec.Body.String(), "list_chats") {
		t.Fatalf("body %s", rec.Body.String())
	}
}

func TestForwardKeepsLocalToolsAndHandshake(t *testing.T) {
	f := &fakeForward{handled: true, out: []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)}
	h := NewHandler(Deps{Secret: testSecret, Forward: f.forward})
	do(t, h, "initialize", map[string]any{})
	do(t, h, "tools/call", map[string]any{"name": "list_hosts", "arguments": map[string]any{}})
	if len(f.calls) != 0 {
		t.Fatalf("forwarded %v; initialize and list_hosts are this host's", f.calls)
	}
}

func TestForwardNeverForRelayedRequest(t *testing.T) {
	f := &fakeForward{handled: true, out: []byte(`{}`)}
	h := NewHandler(Deps{Wechat: newTestStore(t), Secret: testSecret, Forward: f.forward})
	rec := do(t, h, "tools/call", map[string]any{"name": "list_chats", "arguments": map[string]any{}},
		func(r *http.Request) { r.Header.Set(RelayedHeader, "1") })
	if len(f.calls) != 0 {
		t.Fatalf("a relayed request was handed on again: %v", f.calls)
	}
	if !strings.Contains(rec.Body.String(), "老王") {
		t.Fatalf("not answered locally: %s", rec.Body.String())
	}
}

func TestForwardNotHandledAnswersHere(t *testing.T) {
	f := &fakeForward{handled: false}
	h := NewHandler(Deps{Wechat: newTestStore(t), Secret: testSecret, Forward: f.forward})
	rec := do(t, h, "tools/call", map[string]any{"name": "list_chats", "arguments": map[string]any{}})
	if !strings.Contains(rec.Body.String(), "老王") {
		t.Fatalf("the 主节点 itself must answer locally: %s", rec.Body.String())
	}
}

func TestForwardPrimaryOffline(t *testing.T) {
	f := &fakeForward{handled: true, err: errors.New("主节点现在连不上")}
	h := NewHandler(Deps{Wechat: newTestStore(t), Secret: testSecret, Forward: f.forward})
	rec := do(t, h, "tools/call", map[string]any{"name": "list_chats", "arguments": map[string]any{}})
	res := decodeResult(t, rec)
	if res["isError"] != true || !strings.Contains(rec.Body.String(), "主节点现在连不上") {
		t.Fatalf("body %s", rec.Body.String())
	}
	// Listing the tools still works, from here.
	rec = do(t, h, "tools/list", nil)
	if !strings.Contains(rec.Body.String(), "list_chats") {
		t.Fatalf("tools/list fell over with the 主节点 away: %s", rec.Body.String())
	}
}

func TestForwardStillNeedsToken(t *testing.T) {
	f := &fakeForward{handled: true, out: []byte(`{}`)}
	h := NewHandler(Deps{Secret: testSecret, Forward: f.forward})
	rec := do(t, h, "tools/call", map[string]any{"name": "list_chats"},
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") })
	if rec.Code != http.StatusUnauthorized || len(f.calls) != 0 {
		t.Fatalf("code %d, forwarded %v", rec.Code, f.calls)
	}
}
