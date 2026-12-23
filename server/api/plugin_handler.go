//go:build !lite

package api

import (
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/storage"
)

type PluginHandler struct {
	db    *database.DB
	cfg   *config.Config
	store *storage.Storage
}

func NewPluginHandler(db *database.DB, cfg *config.Config, store *storage.Storage) *PluginHandler {
	return &PluginHandler{db: db, cfg: cfg, store: store}
}

// pluginSecret derives a stable signing key separate from the QR pairing key.
func (h *PluginHandler) pluginSecret() string {
	return h.cfg.PairingSecret + ":plugin"
}

// --- Plugin Management (no auth required — desktop internal calls) ---

func (h *PluginHandler) ListPlugins(c *gin.Context) {
	plugins, err := h.db.ListPlugins()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	if plugins == nil {
		plugins = []*model.Plugin{}
	}
	c.JSON(http.StatusOK, gin.H{"plugins": plugins})
}

func (h *PluginHandler) InstallPlugin(c *gin.Context) {
	var p model.Plugin
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid manifest"})
		return
	}
	if p.ID == "" || p.Entry == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id and entry are required"})
		return
	}
	if p.DataFlow == "" {
		p.DataFlow = "local"
	}
	p.Status = "enabled"
	p.InstalledAt = time.Now()
	if err := h.db.InsertPlugin(&p); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "install failed"})
		return
	}
	c.JSON(http.StatusOK, p)
}

func (h *PluginHandler) SetPluginStatus(c *gin.Context) {
	var req struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Status != "enabled" && req.Status != "disabled") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "status must be enabled or disabled"})
		return
	}
	if err := h.db.UpdatePluginStatus(c.Param("id"), req.Status); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": req.Status})
}

func (h *PluginHandler) UninstallPlugin(c *gin.Context) {
	if err := h.db.DeletePlugin(c.Param("id")); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "delete failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *PluginHandler) IssueToken(c *gin.Context) {
	p, err := h.db.GetPlugin(c.Param("id"))
	if err != nil || p == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
		return
	}
	if p.Status != "enabled" {
		c.JSON(http.StatusForbidden, gin.H{"error": "plugin disabled"})
		return
	}
	claims := plugin.TokenClaims{
		UserID:      h.cfg.UserID,
		PluginID:    p.ID,
		Permissions: p.Permissions,
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}
	tok, err := plugin.Sign(claims, h.pluginSecret())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "token error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"token":      tok,
		"entry_url":  p.Entry,
		"expires_in": 3600,
	})
}

// --- Plugin Auth Middleware ---

func (h *PluginHandler) pluginAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		tok := c.Query("pb_token")
		if tok == "" {
			auth := c.GetHeader("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				tok = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if tok == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "plugin token required"})
			return
		}
		claims, err := plugin.Verify(tok, h.pluginSecret())
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid plugin token"})
			return
		}
		c.Set("plugin_claims", claims)
		c.Next()
	}
}

func pluginClaims(c *gin.Context) *plugin.TokenClaims {
	v, _ := c.Get("plugin_claims")
	claims, _ := v.(*plugin.TokenClaims)
	return claims
}

// --- Plugin SDK: Asset Proxy (requires plugin token) ---

func (h *PluginHandler) GetUser(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"user_id": h.cfg.UserID})
}

func (h *PluginHandler) ListPhotos(c *gin.Context) {
	claims := pluginClaims(c)
	if !plugin.HasPermission(claims, "photos.read") {
		c.JSON(http.StatusForbidden, gin.H{"error": "missing photos.read"})
		return
	}
	// Plugins are installed by the node's owner and act on their behalf.
	photos, err := h.db.ListPhotos("", nil, 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"photos": photos})
}

func (h *PluginHandler) GetPhotoFile(c *gin.Context) {
	claims := pluginClaims(c)
	if !plugin.HasPermission(claims, "photos.read") {
		c.JSON(http.StatusForbidden, gin.H{"error": "missing photos.read"})
		return
	}
	photo, err := h.db.GetPhoto(c.Param("id"))
	if err != nil || photo == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	ext := filepath.Ext(photo.Filename)
	path, err := h.store.OriginalPath(photo.ID, ext)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
		return
	}
	c.File(path)
}

func (h *PluginHandler) ListAlbums(c *gin.Context) {
	claims := pluginClaims(c)
	if !plugin.HasPermission(claims, "albums.read") {
		c.JSON(http.StatusForbidden, gin.H{"error": "missing albums.read"})
		return
	}
	albums, err := h.db.ListAlbums("")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"albums": albums})
}

// --- Plugin SDK: Task Queue ---

func (h *PluginHandler) CreateTask(c *gin.Context) {
	claims := pluginClaims(c)
	var req struct {
		Type        string `json:"type"`
		Params      string `json:"params"`
		CallbackURL string `json:"callback_url"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Type == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "type is required"})
		return
	}
	if req.Params == "" {
		req.Params = "{}"
	}
	t := &model.Task{
		ID:          uuid.New().String(),
		PluginID:    claims.PluginID,
		UserID:      claims.UserID,
		Type:        req.Type,
		Params:      req.Params,
		Status:      "queued",
		Progress:    0,
		CallbackURL: req.CallbackURL,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	if err := h.db.InsertTask(t); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create task failed"})
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *PluginHandler) GetTaskStatus(c *gin.Context) {
	claims := pluginClaims(c)
	t, err := h.db.GetTask(c.Param("id"))
	if err != nil || t == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	if t.PluginID != claims.PluginID {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *PluginHandler) UpdateTask(c *gin.Context) {
	claims := pluginClaims(c)
	var req struct {
		Status    string `json:"status"`
		Progress  int    `json:"progress"`
		ResultURL string `json:"result_url"`
		Error     string `json:"error"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	t, err := h.db.GetTask(c.Param("id"))
	if err != nil || t == nil || t.PluginID != claims.PluginID {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	if err := h.db.UpdateTask(t.ID, req.Status, req.Progress, req.ResultURL, req.Error); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// --- Plugin SDK: Credits (Phase 1 stub) ---

func (h *PluginHandler) SpendCredits(c *gin.Context) {
	var req struct {
		TaskID      string  `json:"task_id"`
		Amount      float64 `json:"amount"`
		Description string  `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Amount <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "amount must be > 0"})
		return
	}
	// Phase 1 stub: credits system not yet implemented
	c.JSON(http.StatusOK, gin.H{"ok": true, "remaining_balance": 9999})
}
