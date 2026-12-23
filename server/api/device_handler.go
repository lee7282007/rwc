//go:build !lite

package api

import (
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/registry"
)

type DeviceHandler struct {
	db     *database.DB
	userID string
	// This node's registry id, used to ask whether an account is a member of
	// it. Empty on an unbound node, where nothing is checked at all.
	nodeID     string
	registryRC *registry.Client
}

func NewDeviceHandler(db *database.DB, registryURL, userID, nodeID string) *DeviceHandler {
	return &DeviceHandler{
		db:         db,
		userID:     userID,
		nodeID:     nodeID,
		registryRC: registry.NewClient(registryURL),
	}
}

func (h *DeviceHandler) Register(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
		DeviceID string `json:"device_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	// If server is bound to an account, Bearer token is required and must match.
	verifiedUserID := h.userID
	if h.userID != "" {
		authHeader := c.GetHeader("Authorization")
		if !strings.HasPrefix(authHeader, "Bearer ") {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authorization required"})
			return
		}
		token := strings.TrimPrefix(authHeader, "Bearer ")
		me, err := h.registryRC.GetMe(token)
		if err != nil {
			log.Printf("DeviceHandler.Register: registry GetMe failed: %v", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "registry unavailable"})
			return
		}
		// The owner is always in. Anyone else has to be a member of this node,
		// which is the registry's answer to give — it is where the owner shares
		// the node from. Without this another user's phone could never
		// register, and so could never back anything up.
		if me.ID != h.userID && !h.isNodeMember(token) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "该账户没有这台存储节点的权限"})
			return
		}
		verifiedUserID = me.ID
	}

	// Prefer the client-owned stable id (IDFV-seeded). CreateDevice upserts
	// on it, so re-registering the same physical device updates its one row
	// instead of spawning a duplicate. Fall back to a generated id for older
	// clients that don't send one.
	deviceID := req.DeviceID
	if deviceID == "" {
		deviceID = uuid.New().String()
	}
	device := &model.Device{
		ID:       deviceID,
		Name:     req.Name,
		Platform: req.Platform,
	}

	if err := h.db.CreateDevice(device); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "register failed"})
		return
	}

	// Issue a long-lived credential for this device now that its account is
	// proved. Background uploads use it instead of the account token: a
	// suspended app cannot refresh an expiring token, and this one is verified
	// against the node's own database, so uploads survive a registry outage too.
	resp := gin.H{
		"id":       device.ID,
		"name":     device.Name,
		"platform": device.Platform,
	}
	if verifiedUserID != "" {
		token, err := h.db.IssueDeviceCredential(device.ID, verifiedUserID)
		if err != nil {
			log.Printf("DeviceHandler.Register: issue credential failed: %v", err)
		} else {
			resp["device_token"] = token
		}
		// A second user on the node is when the 全员相册 first makes sense.
		if verifiedUserID != h.userID {
			syncNodeUsersSoon()
			if _, err := h.db.EnsureAllUsersAlbum(h.userID); err != nil {
				log.Printf("DeviceHandler.Register: all-users album: %v", err)
			}
		}
	}
	c.JSON(http.StatusCreated, resp)
}

func (h *DeviceHandler) Get(c *gin.Context) {
	id := c.Param("id")
	if !h.mayManage(c, id) {
		return
	}
	device, err := h.db.GetDevice(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	if device == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "device not found"})
		return
	}
	c.JSON(http.StatusOK, device)
}

func (h *DeviceHandler) Delete(c *gin.Context) {
	id := c.Param("id")
	if !h.mayManage(c, id) {
		return
	}
	// Removing a device must also stop anything still holding its credential.
	if err := h.db.RevokeDeviceCredentials(id); err != nil {
		log.Printf("DeviceHandler.Delete: revoke credentials failed: %v", err)
	}
	if err := h.db.DeleteDevice(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "delete failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}

func (h *DeviceHandler) Heartbeat(c *gin.Context) {
	id := c.Param("id")
	if err := h.db.UpdateDeviceLastSync(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "heartbeat failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *DeviceHandler) List(c *gin.Context) {
	devices, err := h.db.ListDevices()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	if scope := photoScope(c, h.userID); scope != "" {
		own := []*model.Device{}
		for _, d := range devices {
			if ok, err := h.db.DeviceBelongsTo(d.ID, scope); err == nil && ok {
				own = append(own, d)
			}
		}
		devices = own
	}
	if devices == nil {
		devices = []*model.Device{}
	}
	c.JSON(http.StatusOK, gin.H{"devices": devices})
}

// mayManage lets a user at their own devices only, answering the request
// itself when they are not: deleting a device ends its backups.
func (h *DeviceHandler) mayManage(c *gin.Context, deviceID string) bool {
	scope := photoScope(c, h.userID)
	if scope == "" {
		return true
	}
	if ok, err := h.db.DeviceBelongsTo(deviceID, scope); err == nil && ok {
		return true
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "device not found"})
	return false
}

// isNodeMember asks the registry whether this token's account has been given
// access to this node.
//
// Anything other than a clear yes is a no: an unreachable registry must not
// hand out access. That is safe to be strict about because it only gates
// registration, which happens once per device and can be retried — unlike the
// photo requests that follow, which have their own offline grace.
func (h *DeviceHandler) isNodeMember(token string) bool {
	if h.nodeID == "" {
		return false
	}
	nodes, err := h.registryRC.UserNodeIDs(token)
	if err != nil {
		log.Printf("DeviceHandler.Register: membership lookup failed: %v", err)
		return false
	}
	return nodes[h.nodeID]
}
