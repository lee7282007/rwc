package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestFilesSentInAConversationAreServedBack(t *testing.T) {
	r, _ := newAgentsNode(t, "owner-1")
	w := agentReq(t, r, localApp, http.MethodPost, "/api/agents/threads", map[string]any{
		"command_id": "c1", "cwd": t.TempDir(), "text": "看看",
		// encoding/json sends []byte as base64, as the app does.
		"files": []map[string]any{{"name": "页面.html", "data": []byte("<script>alert(1)</script>")}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var th map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &th)
	base := "/api/agents/threads/" + th["id"].(string) + "/files/"

	if w := agentReq(t, r, nobody, http.MethodGet, base+"页面.html", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d", w.Code)
	}
	w = agentReq(t, r, bearer, http.MethodGet, base+"页面.html", nil)
	if w.Code != http.StatusOK || w.Body.String() != "<script>alert(1)</script>" {
		t.Fatalf("file: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("a sent page would run as the node's: %v", w.Header())
	}
	if w := agentReq(t, r, bearer, http.MethodGet, base+"nope.txt", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing file: %d", w.Code)
	}
	if w := agentReq(t, r, bearer, http.MethodGet, base+"..%2F..%2Fx", nil); w.Code != http.StatusNotFound {
		t.Fatalf("outside the conversation: %d", w.Code)
	}
}
