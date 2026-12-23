package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
)

type Handler struct {
	db *database.DB
}

func NewHandler(db *database.DB) *Handler {
	return &Handler{db: db}
}

// Enroll records a node for the authenticated account.
func (h *Handler) Enroll(c *gin.Context) {
	var req struct {
		NodeID        string `json:"node_id"        binding:"required"`
		InstanceID    string `json:"instance_id"`
		NodeType      string `json:"node_type"      binding:"required"`
		NodeName      string `json:"node_name"      binding:"required"`
		Platform      string `json:"platform"       binding:"required"`
		ServicePort   int    `json:"service_port,omitempty"`
		BackupEnabled bool   `json:"backup_enabled,omitempty"`
		PairingSecret string `json:"pairing_secret,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	// Get user info from JWT context
	userID := c.GetString("user_id")
	// For server nodes, instance_id = node_id (they are the instance owner)
	instanceID := req.InstanceID
	if req.NodeType == "server" && instanceID == "" {
		instanceID = req.NodeID
	}

	// Upsert node record with user_id
	node := &database.Node{
		NodeID:        req.NodeID,
		InstanceID:    instanceID,
		NodeType:      req.NodeType,
		NodeName:      req.NodeName,
		Platform:      req.Platform,
		ServicePort:   req.ServicePort,
		BackupEnabled: req.BackupEnabled,
		PairingSecret: req.PairingSecret,
		UserID:        userID,
	}
	if err := h.db.UpsertNode(node); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save node failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// EnrollLegacy records a node without JWT for older desktop builds.
func (h *Handler) EnrollLegacy(c *gin.Context) {
	var req struct {
		NodeID        string `json:"node_id"        binding:"required"`
		InstanceID    string `json:"instance_id"`
		NodeType      string `json:"node_type"      binding:"required"`
		NodeName      string `json:"node_name"      binding:"required"`
		Platform      string `json:"platform"       binding:"required"`
		ServicePort   int    `json:"service_port,omitempty"`
		BackupEnabled bool   `json:"backup_enabled,omitempty"`
		PairingSecret string `json:"pairing_secret,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	instanceID := req.InstanceID
	if req.NodeType == "server" && instanceID == "" {
		instanceID = req.NodeID
	}

	node := &database.Node{
		NodeID:        req.NodeID,
		InstanceID:    instanceID,
		NodeType:      req.NodeType,
		NodeName:      req.NodeName,
		Platform:      req.Platform,
		ServicePort:   req.ServicePort,
		BackupEnabled: req.BackupEnabled,
		PairingSecret: req.PairingSecret,
	}
	if err := h.db.UpsertNode(node); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save node failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ReportIP records the node's reachable application-layer address.
func (h *Handler) ReportIP(c *gin.Context) {
	var req struct {
		NodeID      string `json:"node_id"      binding:"required"`
		NodeAddress string `json:"node_address"`
		LegacyIP    string `json:"tailscale_ip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	nodeAddress := req.NodeAddress
	if nodeAddress == "" {
		nodeAddress = req.LegacyIP
	}
	if nodeAddress == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_address required"})
		return
	}

	if err := h.db.UpdateNodeAddress(req.NodeID, nodeAddress); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Handler) ReportBackupEnabled(c *gin.Context) {
	var req struct {
		NodeID  string `json:"node_id" binding:"required"`
		Enabled bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	if err := h.db.UpdateBackupEnabled(req.NodeID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Discover — returns other nodes in the same instance.
func (h *Handler) Discover(c *gin.Context) {
	instanceID := c.Query("instance_id")
	nodeID := c.Query("node_id")

	if instanceID == "" || nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "instance_id and node_id required"})
		return
	}

	nodes, err := h.db.GetNodesByInstance(instanceID, nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	if nodes == nil {
		nodes = []*database.Node{}
	}

	c.JSON(http.StatusOK, gin.H{"nodes": nodes})
}

// VerifyToken — phone calls this after scanning QR to verify the pairing token
// and discover the server's reachable node address.
func (h *Handler) VerifyToken(c *gin.Context) {
	var req struct {
		InstanceID string `json:"instance_id" binding:"required"`
		Token      string `json:"token"       binding:"required"`
		Timestamp  int64  `json:"timestamp"   binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	// Find the server for this instance
	server, err := h.db.GetServerByInstance(req.InstanceID)
	if err != nil || server == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "instance not found"})
		return
	}

	// Verify HMAC token
	expected := generateToken(server.PairingSecret, req.Timestamp)
	if !hmac.Equal([]byte(expected), []byte(req.Token)) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"valid":          true,
		"node_address":   server.NodeAddress,
		"service_port":   server.ServicePort,
		"backup_enabled": server.BackupEnabled,
	})
}

// Heartbeat — node calls this periodically to update last_seen.
func (h *Handler) Heartbeat(c *gin.Context) {
	var req struct {
		NodeID string `json:"node_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	if err := h.db.UpdateLastSeen(req.NodeID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetServers returns all server nodes belonging to the authenticated user.
func (h *Handler) GetServers(c *gin.Context) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user_id missing from context"})
		return
	}

	nodes, err := h.db.GetServersByUser(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"servers": nodes})
}

// GetNodes returns all nodes belonging to the authenticated user.
func (h *Handler) GetNodes(c *gin.Context) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user_id missing from context"})
		return
	}

	nodes, err := h.db.GetAllNodesByUser(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"nodes": nodes})
}

func generateToken(secret string, window int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d", window)))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}
