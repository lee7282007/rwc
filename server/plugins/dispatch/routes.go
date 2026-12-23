package dispatch

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/mesh"
)

// 调度助手's routes, the phone's conversation with the model that hands
// work to the AI on the account's hosts, under /api/x/dispatch and at the
// address before the plugin (/api/dispatch):
//
//	GET  …                         ?after=seq&v=version&wait=s → {messages, tasks, version, thinking, ready, primary, primary_name}
//	POST …/messages                {command_id, text} → {message}
//	POST …/tasks/:id/requests/:rid {allow, message} → {task}
//	GET  …/settings                → settings (the key only as a hint)
//	PUT  …/settings                {provider?, api_key?, base_url?, model?, task_mode?, no_confirm?} — only from this computer
//
// Like 电脑上的 AI, it is the node owner's only. /api/dispatch/hosts/…, the
// way to another host's AI, is the core's (api/host_proxy.go): the 项目
// page uses it too.

// maxWait caps a long poll, as /api/agents does.
const maxWait = 25 * time.Second

func (p *Plugin) mount(g *gin.RouterGroup) {
	owner := func(c *gin.Context) { p.core.OwnerOnly()(c) }
	local := func(c *gin.Context) { p.core.LocalOnly()(c) }
	g = g.Group("", owner, available)
	g.GET("", p.get)
	g.POST("/messages", p.post)
	g.POST("/tasks/:id/requests/:rid", p.respond)
	g.GET("/settings", p.settings)
	g.POST("/push-token", p.pushToken)
	// The key is the owner's money, and a phone that could set it could
	// also read where it goes: only the desktop app on this computer.
	g.PUT("/settings", local, p.updateSettings)
}

func available(c *gin.Context) {
	if Global() == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "这台电脑上没有运行调度助手", "code": "unavailable"})
		return
	}
	c.Next()
}

func (p *Plugin) get(c *gin.Context) {
	n := Global()
	snap, err := n.D.Wait(c.Request.Context(), int64Param(c, "after", 0), int64Param(c, "v", -1), waitParam(c))
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "internal"})
		return
	}
	isPrimary, primaryName, selfName := meshRoles()
	c.JSON(http.StatusOK, gin.H{
		"messages":     snap.Messages,
		"tasks":        snap.Tasks,
		"version":      snap.Version,
		"thinking":     snap.Thinking,
		"ready":        n.Settings.Get().Ready(),
		"primary":      isPrimary,
		"primary_name": primaryName,
		"self_name":    selfName,
		"push":         n.Push.Status(),
	})
}

// meshRoles says whether this computer is the account's 主节点 and, if
// not, which one is: the phone points the owner there.
func meshRoles() (isPrimary bool, primaryName, selfName string) {
	g := mesh.Global()
	if g == nil {
		return true, "", ""
	}
	st := g.Status()
	if st.State != "running" {
		return true, "", st.Name
	}
	if st.Role == "primary" {
		return true, st.Name, st.Name
	}
	for _, p := range st.Peers {
		if p.Role == "primary" {
			return false, p.Name, st.Name
		}
	}
	return true, "", st.Name
}

func (p *Plugin) post(c *gin.Context) {
	var body struct {
		CommandID string `json:"command_id"`
		Text      string `json:"text"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	m, err := Global().D.Post(body.CommandID, body.Text)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": m})
}

func (p *Plugin) respond(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这个任务", "code": "not_found"})
		return
	}
	var body struct {
		Allow   bool   `json:"allow"`
		Message string `json:"message"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := Global().D.Respond(c.Request.Context(), id, c.Param("rid"), body.Allow, body.Message)
	if err != nil {
		var he *HostError
		switch {
		case errors.Is(err, ErrNoTask):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "not_found"})
		case errors.As(err, &he):
			c.JSON(http.StatusConflict, gin.H{"error": he.Msg, "code": he.Code})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "internal"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"task": t})
}

func (p *Plugin) settings(c *gin.Context) {
	c.JSON(http.StatusOK, Global().Settings.Get().View())
}

func (p *Plugin) updateSettings(c *gin.Context) {
	var change SettingsChange
	if err := c.ShouldBindJSON(&change); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	s, err := Global().Settings.Update(change)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
		return
	}
	c.JSON(http.StatusOK, s.View())
}

func waitParam(c *gin.Context) time.Duration {
	s, err := strconv.Atoi(c.Query("wait"))
	if err != nil || s <= 0 {
		return 0
	}
	d := time.Duration(s) * time.Second
	if d > maxWait {
		d = maxWait
	}
	return d
}

func int64Param(c *gin.Context, name string, def int64) int64 {
	v, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil {
		return def
	}
	return v
}

// pushToken is a phone asking to be told while its app is closed.
func (p *Plugin) pushToken(c *gin.Context) {
	var body struct {
		Token    string `json:"token"`
		Env      string `json:"env"`
		DeviceID string `json:"device_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	n := Global()
	if err := n.Push.Register(PushDevice{Token: body.Token, Env: body.Env, DeviceID: body.DeviceID}); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "bad_request"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"push": n.Push.Status()})
}
