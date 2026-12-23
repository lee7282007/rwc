package api

import (
	"errors"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/mesh"
)

// 主机互联 on this node:
//
//	GET  /api/mesh/status      owner: this host's name, address and peers
//	PUT  /api/mesh/settings    desktop app: {enabled, ssh, ports, desktop}
//	GET  /api/mesh/ssh-config  desktop app: is `ssh xxx.pb` set up here
//	POST /api/mesh/ssh-config  desktop app: {install: bool}
//	GET  /api/mesh/join?code=  desktop app: which server asks with this code
//	POST /api/mesh/join        desktop app: {code, approve}
//	POST /api/mesh/primary     desktop app: {node_id} becomes the 主节点
//
// 远程桌面 itself (/api/mesh/desktop, /api/mesh/rustdesk…) is the
// 远程桌面与终端 plugin's (server/plugins/remote).
//
// Changing what this computer opens to the other hosts, and letting a
// server into the account's network, is only done from this computer's
// own rwc, never from a phone.
type MeshHandler struct {
	cfg *config.Config
}

func registerMeshRoutes(api *gin.RouterGroup, cfg *config.Config) {
	h := &MeshHandler{cfg: cfg}
	g := api.Group("/mesh")
	g.GET("/status", h.owner, h.Status)
	local := g.Group("", h.localOnly)
	local.PUT("/settings", h.Settings)
	local.GET("/ssh-config", h.SSHConfig)
	local.POST("/ssh-config", h.InstallSSHConfig)
	local.GET("/join", h.LookupJoin)
	local.POST("/join", h.AnswerJoin)
	local.POST("/primary", h.SetPrimary)
}

// LocalOnly admits only the desktop app on this computer: the built-in
// plugins' switches, and their routes that change this computer.
func LocalOnly(cfg *config.Config) gin.HandlerFunc { return (&MeshHandler{cfg: cfg}).localOnly }

// OwnerOnly admits the desktop app on this computer and the node owner's
// own credential.
func OwnerOnly(cfg *config.Config) gin.HandlerFunc { return (&AgentsHandler{cfg: cfg}).ownerOnly }

// SetPrimary handles POST /api/mesh/primary {node_id}: which host is the
// account's 主节点 (main backup, databases, analysis). node_id "" means
// this one.
func (h *MeshHandler) SetPrimary(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	var req struct {
		NodeID string `json:"node_id"`
	}
	_ = c.ShouldBindJSON(&req)
	if err := g.SetPrimary(c.Request.Context(), req.NodeID); err != nil {
		h.joinError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *MeshHandler) joinError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, mesh.ErrNoSuchJoin):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "not_found"})
	case errors.Is(err, mesh.ErrUnauthorized):
		c.JSON(http.StatusConflict, gin.H{"error": "先登录 rwc 账号", "code": "not_signed_in"})
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": "连不上中继服务器：" + err.Error(), "code": "offline"})
	}
}

func (h *MeshHandler) LookupJoin(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	j, err := g.LookupJoin(c.Request.Context(), c.Query("code"))
	if err != nil {
		h.joinError(c, err)
		return
	}
	c.JSON(http.StatusOK, j)
}

func (h *MeshHandler) AnswerJoin(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	var req struct {
		Code    string `json:"code"`
		Approve bool   `json:"approve"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Code == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "code required", "code": "bad_request"})
		return
	}
	if err := g.AnswerJoin(c.Request.Context(), req.Code, req.Approve); err != nil {
		h.joinError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *MeshHandler) owner(c *gin.Context) {
	(&AgentsHandler{cfg: h.cfg}).ownerOnly(c)
}

func (h *MeshHandler) localOnly(c *gin.Context) {
	if !isLocalApp(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "只能在这台电脑上的 rwc 里修改", "code": "local_only"})
		return
	}
	c.Next()
}

func (h *MeshHandler) manager(c *gin.Context) *mesh.Manager {
	g := mesh.Global()
	if g == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "主机互联还没准备好", "code": "not_ready"})
	}
	return g
}

func (h *MeshHandler) Status(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	c.JSON(http.StatusOK, g.Status())
}

func (h *MeshHandler) Settings(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	// What the request leaves out stays as it is, so an older desktop
	// app does not switch off what it does not know about.
	s := g.Settings()
	if err := c.ShouldBindJSON(&s); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "bad_request"})
		return
	}
	if s.Enabled && h.cfg.AccessToken == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "先登录 rwc 账号，才能打开主机互联", "code": "not_signed_in"})
		return
	}
	if err := g.Update(s); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
		return
	}
	c.JSON(http.StatusOK, g.Status())
}

func (h *MeshHandler) sshBlock(g *mesh.Manager) (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	return home, mesh.SSHConfigBlock(exe, g.SocketPath(), g.KnownHostsPath()), nil
}

func (h *MeshHandler) SSHConfig(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	home, block, err := h.sshBlock(g)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"installed": mesh.SSHConfigInstalled(home), "block": block})
}

func (h *MeshHandler) InstallSSHConfig(c *gin.Context) {
	g := h.manager(c)
	if g == nil {
		return
	}
	var req struct {
		Install bool `json:"install"`
	}
	_ = c.ShouldBindJSON(&req)
	home, block, err := h.sshBlock(g)
	if err == nil {
		if req.Install {
			err = mesh.InstallSSHConfig(home, block)
		} else {
			err = mesh.RemoveSSHConfig(home)
		}
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"installed": mesh.SSHConfigInstalled(home)})
}
