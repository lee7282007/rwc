package api

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
)

// P2PHandler relays opaque WebRTC signaling blobs between a paired phone
// and its storage node. In-memory only: signaling is transient (TTL 60s)
// and a registry restart merely aborts in-flight dial attempts, which the
// clients retry.
type P2PHandler struct {
	db *database.DB

	mu      sync.Mutex
	offers  map[string][]p2pOffer // node_id -> pending offers
	answers map[string]p2pAnswer  // session_id -> answer
}

type p2pOffer struct {
	SessionID string
	Payload   string
	expires   time.Time
}

type p2pAnswer struct {
	Payload string
	expires time.Time
}

const p2pTTL = 60 * time.Second

func NewP2PHandler(db *database.DB) *P2PHandler {
	return &P2PHandler{
		db:      db,
		offers:  map[string][]p2pOffer{},
		answers: map[string]p2pAnswer{},
	}
}

// SendOffer (phone, JWT): queue an offer for the node, if it belongs to
// the calling user (or the legacy shared user).
func (p *P2PHandler) SendOffer(c *gin.Context) {
	var req struct {
		NodeID    string `json:"node_id" binding:"required"`
		SessionID string `json:"session_id" binding:"required"`
		Payload   string `json:"payload" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	node, err := p.db.GetNode(req.NodeID)
	if err != nil || node == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "unknown node"})
		return
	}
	userID := c.GetString("user_id")
	if node.UserID != userID && node.UserID != "rwc" {
		c.JSON(http.StatusForbidden, gin.H{"error": "node not paired with user"})
		return
	}

	p.mu.Lock()
	p.gcLocked()
	p.offers[req.NodeID] = append(p.offers[req.NodeID], p2pOffer{
		SessionID: req.SessionID,
		Payload:   req.Payload,
		expires:   time.Now().Add(p2pTTL),
	})
	p.mu.Unlock()
	c.JSON(http.StatusAccepted, gin.H{"ok": true})
}

// NodePoll (node, X-App-Key): long-poll for the next pending offer.
func (p *P2PHandler) NodePoll(c *gin.Context) {
	nodeID := c.Query("node_id")
	if nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_id required"})
		return
	}
	deadline := time.Now().Add(waitDuration(c, 25*time.Second))
	for {
		p.mu.Lock()
		p.gcLocked()
		queue := p.offers[nodeID]
		if len(queue) > 0 {
			offer := queue[0]
			p.offers[nodeID] = queue[1:]
			p.mu.Unlock()
			c.JSON(http.StatusOK, gin.H{
				"session_id": offer.SessionID,
				"payload":    offer.Payload,
			})
			return
		}
		p.mu.Unlock()
		if time.Now().After(deadline) {
			c.Status(http.StatusNoContent)
			return
		}
		select {
		case <-c.Request.Context().Done():
			c.Status(http.StatusNoContent)
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// NodeAnswer (node, X-App-Key): post the answer for a session.
func (p *P2PHandler) NodeAnswer(c *gin.Context) {
	var req struct {
		SessionID string `json:"session_id" binding:"required"`
		Payload   string `json:"payload" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	p.mu.Lock()
	p.gcLocked()
	p.answers[req.SessionID] = p2pAnswer{
		Payload: req.Payload,
		expires: time.Now().Add(p2pTTL),
	}
	p.mu.Unlock()
	c.JSON(http.StatusAccepted, gin.H{"ok": true})
}

// PollAnswer (phone, JWT): long-poll for the node's answer.
func (p *P2PHandler) PollAnswer(c *gin.Context) {
	sessionID := c.Query("session_id")
	if sessionID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "session_id required"})
		return
	}
	deadline := time.Now().Add(waitDuration(c, 25*time.Second))
	for {
		p.mu.Lock()
		p.gcLocked()
		ans, ok := p.answers[sessionID]
		if ok {
			delete(p.answers, sessionID)
		}
		p.mu.Unlock()
		if ok {
			c.JSON(http.StatusOK, gin.H{"payload": ans.Payload})
			return
		}
		if time.Now().After(deadline) {
			c.Status(http.StatusNoContent)
			return
		}
		select {
		case <-c.Request.Context().Done():
			c.Status(http.StatusNoContent)
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func waitDuration(c *gin.Context, max time.Duration) time.Duration {
	ms, err := strconv.Atoi(c.Query("wait_ms"))
	if err != nil || ms < 0 {
		return max
	}
	d := time.Duration(ms) * time.Millisecond
	if d > max {
		return max
	}
	return d
}

// gcLocked drops expired entries. Callers hold p.mu.
func (p *P2PHandler) gcLocked() {
	now := time.Now()
	for nodeID, queue := range p.offers {
		kept := queue[:0]
		for _, o := range queue {
			if o.expires.After(now) {
				kept = append(kept, o)
			}
		}
		if len(kept) == 0 {
			delete(p.offers, nodeID)
		} else {
			p.offers[nodeID] = kept
		}
	}
	for id, a := range p.answers {
		if !a.expires.After(now) {
			delete(p.answers, id)
		}
	}
}
