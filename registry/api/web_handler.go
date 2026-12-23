package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
	"github.com/lee7282007/rwc/registry/sms"
)

const consoleCookie = "pb_session"

type WebHandler struct {
	db          *database.DB
	sms         sms.Sender
	jwtSecret   string
	consoleHTML []byte
}

func NewWebHandler(db *database.DB, smsSender sms.Sender, jwtSecret string, consoleHTML []byte) *WebHandler {
	return &WebHandler{db: db, sms: smsSender, jwtSecret: jwtSecret, consoleHTML: consoleHTML}
}

// ServeConsole serves the console HTML for GET /console and GET /console/login.
func (w *WebHandler) ServeConsole(c *gin.Context) {
	c.Data(http.StatusOK, "text/html; charset=utf-8", w.consoleHTML)
}

// ConsoleAuth is middleware that validates the pb_session cookie.
func (w *WebHandler) ConsoleAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, err := c.Cookie(consoleCookie)
		if err != nil || cookie == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "not authenticated"})
			return
		}
		claims, err := ValidateAccessToken(w.jwtSecret, cookie)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session expired"})
			return
		}
		c.Set("user_id", claims.UserID)
		c.Set("network_user", claims.NetworkUser)
		c.Next()
	}
}

// SendCode handles POST /console/api/send-code
func (w *WebHandler) SendCode(c *gin.Context) {
	sendLoginCode(c, w.db, w.sms)
}

// Login handles POST /console/api/login
func (w *WebHandler) Login(c *gin.Context) {
	var req struct {
		Phone string `json:"phone" binding:"required"`
		Code  string `json:"code"  binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone and code required"})
		return
	}
	valid, err := w.db.VerifySMSCode(req.Phone, req.Code)
	if err != nil || !valid {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired code"})
		return
	}
	user, err := w.db.GetUserByPhone(req.Phone)
	if err != nil || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "account not found"})
		return
	}
	token, err := generateConsoleToken(w.jwtSecret, user.ID, user.NetworkUser)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "generate token failed"})
		return
	}
	c.SetCookie(consoleCookie, token, 86400, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{
		"id":       user.ID,
		"phone":    user.Phone,
		"email":    user.Email,
		"nickname": user.Nickname,
	})
}

// Logout handles POST /console/api/logout
func (w *WebHandler) Logout(c *gin.Context) {
	c.SetCookie(consoleCookie, "", -1, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Me handles GET /console/api/me
func (w *WebHandler) Me(c *gin.Context) {
	userID := c.GetString("user_id")
	user, err := w.db.GetUserByID(userID)
	if err != nil || user == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id":       user.ID,
		"phone":    user.Phone,
		"email":    user.Email,
		"nickname": user.Nickname,
	})
}

// UpdateMe handles PUT /console/api/me
func (w *WebHandler) UpdateMe(c *gin.Context) {
	var req struct {
		Nickname string `json:"nickname"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	userID := c.GetString("user_id")
	if err := w.db.UpdateUserNickname(userID, strings.TrimSpace(req.Nickname)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ListNodes handles GET /console/api/nodes
func (w *WebHandler) ListNodes(c *gin.Context) {
	userID := c.GetString("user_id")
	nodes, err := w.db.GetAllNodesByUser(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "query failed"})
		return
	}
	c.JSON(http.StatusOK, nodes)
}

// RenameNode handles PUT /console/api/nodes/:id
func (w *WebHandler) RenameNode(c *gin.Context) {
	nodeID := c.Param("id")
	var req struct {
		NodeName string `json:"node_name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_name required"})
		return
	}
	userID := c.GetString("user_id")
	node, err := w.db.GetNodeByID(nodeID)
	if err != nil || node == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "node not found"})
		return
	}
	if node.UserID != userID {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}
	if err := w.db.UpdateNodeName(nodeID, strings.TrimSpace(req.NodeName)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DeleteNode handles DELETE /console/api/nodes/:id
func (w *WebHandler) DeleteNode(c *gin.Context) {
	nodeID := c.Param("id")
	userID := c.GetString("user_id")
	node, err := w.db.GetNodeByID(nodeID)
	if err != nil || node == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "node not found"})
		return
	}
	if node.UserID != userID {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}
	if err := w.db.DeleteNode(nodeID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "delete failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// generateConsoleToken creates a 24-hour JWT for the web console session.
func generateConsoleToken(secret, userID, networkUser string) (string, error) {
	now := time.Now().Unix()
	claims := JWTClaims{
		UserID:      userID,
		NetworkUser: networkUser,
		Exp:         now + 86400,
		Iat:         now,
	}
	header := base64url(mustJSON(map[string]string{"alg": "HS256", "typ": "JWT"}))
	payload := base64url(mustJSON(claims))
	sig := sign(secret, header+"."+payload)
	return header + "." + payload + "." + sig, nil
}
