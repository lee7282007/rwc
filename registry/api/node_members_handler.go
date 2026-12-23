package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
)

// requireOwner resolves the caller's role on a node and rejects non-owners.
// Returns false when it has already written a response.
func (w *WebHandler) requireOwner(c *gin.Context, nodeID string) bool {
	role, err := w.db.NodeRole(nodeID, c.GetString("user_id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return false
	}
	if role != database.RoleOwner {
		// Same response whether the node is someone else's or doesn't exist, so
		// this can't be used to probe for node ids.
		c.JSON(http.StatusForbidden, gin.H{"error": "not the owner of this node"})
		return false
	}
	return true
}

// ListNodeMembers handles GET /console/api/nodes/:id/members
func (w *WebHandler) ListNodeMembers(c *gin.Context) {
	nodeID := c.Param("id")
	if !w.requireOwner(c, nodeID) {
		return
	}
	members, err := w.db.ListNodeMembers(nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	// Members are accounts; return something a UI can show.
	out := make([]gin.H, 0, len(members))
	for _, m := range members {
		entry := gin.H{"user_id": m.UserID, "role": m.Role, "created_at": m.CreatedAt}
		if u, err := w.db.GetUserByID(m.UserID); err == nil && u != nil {
			entry["nickname"] = u.Nickname
			entry["phone"] = maskPhone(u.Phone)
		}
		out = append(out, entry)
	}
	invites, err := w.db.ListNodeInvites(nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	pending := make([]gin.H, 0, len(invites))
	for _, inv := range invites {
		pending = append(pending, gin.H{
			"phone":      maskPhone(inv.Phone),
			"raw_phone":  inv.Phone,
			"created_at": inv.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"members": out, "invites": pending})
}

// AddNodeMember handles POST /console/api/nodes/:id/members
//
// Invites by phone or email — the owner shouldn't have to know an internal
// account id to share their node.
func (w *WebHandler) AddNodeMember(c *gin.Context) {
	nodeID := c.Param("id")
	if !w.requireOwner(c, nodeID) {
		return
	}

	var req struct {
		Phone string `json:"phone"`
		Email string `json:"email"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	phone, email := strings.TrimSpace(req.Phone), strings.TrimSpace(req.Email)
	if phone == "" && email == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone or email required"})
		return
	}

	var user *database.User
	var err error
	if phone != "" {
		user, err = w.db.FindUserByNormalizedPhone(phone)
	} else {
		user, err = w.db.GetUserByEmail(email)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	// Not registered yet: hold the invitation instead of failing. The owner
	// naturally shares first and tells people to install afterwards, and a
	// refusal here left no trace of the intent.
	if user == nil {
		if phone == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": "该邮箱还没有注册"})
			return
		}
		if err := w.db.InviteNodeMember(nodeID, phone, c.GetString("user_id")); err != nil {
			if errors.Is(err, database.ErrInvalidPhone) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "手机号格式不对"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "invite failed"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"pending": true, "phone": phone})
		return
	}

	if err := w.db.AddNodeMember(nodeID, user.ID, database.RoleMember); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "add member failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"user_id": user.ID, "role": database.RoleMember})
}

// RemoveNodeMember handles DELETE /console/api/nodes/:id/members/:userId
func (w *WebHandler) RemoveNodeMember(c *gin.Context) {
	nodeID := c.Param("id")
	if !w.requireOwner(c, nodeID) {
		return
	}
	if err := w.db.RemoveNodeMember(nodeID, c.Param("userId")); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "remove member failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"removed": true})
}

// maskPhone keeps a member list recognisable without printing full numbers.
func maskPhone(phone string) string {
	if len(phone) < 7 {
		return phone
	}
	return phone[:3] + "****" + phone[len(phone)-4:]
}

// CancelNodeInvite handles DELETE /console/api/nodes/:id/invites/:phone
func (w *WebHandler) CancelNodeInvite(c *gin.Context) {
	nodeID := c.Param("id")
	if !w.requireOwner(c, nodeID) {
		return
	}
	if err := w.db.CancelNodeInvite(nodeID, c.Param("phone")); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "cancel failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"cancelled": c.Param("phone")})
}
