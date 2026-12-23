package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
)

func newP2PRouter(t *testing.T) (*gin.Engine, *database.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	p := NewP2PHandler(db)
	r := gin.New()
	// 测试里用假 JWT 中间件注入 user_id
	phone := r.Group("/api", func(c *gin.Context) { c.Set("user_id", "user-1"); c.Next() })
	phone.POST("/p2p/offer", p.SendOffer)
	phone.GET("/p2p/answer", p.PollAnswer)
	r.GET("/api/p2p/node/poll", p.NodePoll)
	r.POST("/api/p2p/node/answer", p.NodeAnswer)
	return r, db
}

func seedNode(t *testing.T, db *database.DB, userID string) {
	t.Helper()
	if err := db.UpsertNode(&database.Node{
		NodeID: "node-1", InstanceID: "node-1", NodeType: "server",
		NodeName: "mac", Platform: "darwin", UserID: userID,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
}

func doP2P(r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestP2PSignalRoundTrip(t *testing.T) {
	r, db := newP2PRouter(t)
	seedNode(t, db, "user-1")

	// 手机发 offer
	w := doP2P(r, "POST", "/api/p2p/offer",
		map[string]string{"node_id": "node-1", "session_id": "s1", "payload": "OFFER-SDP"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("offer status=%d body=%s", w.Code, w.Body.String())
	}

	// 节点领取
	w = doP2P(r, "GET", "/api/p2p/node/poll?node_id=node-1&wait_ms=10", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("poll status=%d", w.Code)
	}
	var got struct {
		SessionID string `json:"session_id"`
		Payload   string `json:"payload"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.Payload != "OFFER-SDP" || got.SessionID != "s1" {
		t.Fatalf("poll got %+v", got)
	}

	// 再领应为空
	w = doP2P(r, "GET", "/api/p2p/node/poll?node_id=node-1&wait_ms=10", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("second poll status=%d", w.Code)
	}

	// 节点回 answer,手机取走
	w = doP2P(r, "POST", "/api/p2p/node/answer",
		map[string]string{"session_id": "s1", "payload": "ANSWER-SDP"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("answer status=%d", w.Code)
	}
	w = doP2P(r, "GET", "/api/p2p/answer?session_id=s1&wait_ms=10", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("answer poll status=%d", w.Code)
	}
	var ans struct {
		Payload string `json:"payload"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ans)
	if ans.Payload != "ANSWER-SDP" {
		t.Fatalf("answer payload=%q", ans.Payload)
	}
}

func TestP2POfferRejectedForForeignNode(t *testing.T) {
	r, db := newP2PRouter(t)
	seedNode(t, db, "someone-else")

	w := doP2P(r, "POST", "/api/p2p/offer",
		map[string]string{"node_id": "node-1", "session_id": "s1", "payload": "x"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d, want 403", w.Code)
	}
}
