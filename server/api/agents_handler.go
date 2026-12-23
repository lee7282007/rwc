package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/fsprobe"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// AgentsHandler serves 电脑上的 AI: the conversations the AI tools on this
// computer have, and the commands that start and steer them.
//
//	GET  /api/agents                       ?since=v&wait=s → {host, threads, version}
//	GET  /api/agents/projects              → {projects}
//	GET  /api/agents/hosts                 → {hosts}: the account's hosts, for the phone's 项目
//	POST /api/agents/threads               {command_id, cwd, text, mode?, model?, files?} → thread
//	GET  /api/agents/threads/:id           ?after=seq&pv=v&wait=s → {thread, events, partial}
//	POST /api/agents/threads/:id/messages  {command_id, text, files?} → thread; files are
//	                                       [{name, data (base64)}], pictures shown to the model
//	GET  /api/agents/threads/:id/files/:name → a file sent in the conversation
//	GET  /api/agents/threads/:id/commands → {commands}: the slash commands its Claude Code offers
//	GET  /api/agents/threads/:id/paths    ?q= → {paths}: its project's files and folders, for @ in the box
//	POST /api/agents/threads/:id/interrupt → thread
//	POST /api/agents/threads/:id/requests/:rid {allow, message, always?} → thread
//	PUT  /api/agents/threads/:id/title     {title} → thread (no phone control needed: it runs nothing)
//	PUT  /api/agents/threads/:id/mode      {mode} → thread
//	POST /api/agents/threads/:id/stop      → thread
//	GET  /api/agents/threads/:id/checkpoints → {checkpoints}: one per turn, and the start
//	GET  /api/agents/threads/:id/checkpoints/:cp/diff ?against=current → {cp, files, foreign}:
//	                                       what that turn changed, or what going back to it would
//	POST /api/agents/threads/:id/rewind    {command_id, cp, files, conversation} → thread
//	POST /api/agents/threads/:id/rewind/:seq/undo {command_id} → thread
//	PUT  /api/agents/settings              {operate_enabled} — only from this computer
//	GET  /api/agents/sessions              → {sessions}: Claude Code conversations started outside rwc
//	GET  /api/agents/sessions/:sid         ?since=size&wait=s → {session, events}
//	POST /api/agents/sessions/:sid/continue {force} → thread that resumes it here
//	GET  /api/agents/claude-shared         → {exists, content, sha256}: this computer's
//	                                         ~/.claude/CLAUDE.shared.md, which the other hosts pull
//	GET  /api/agents/project-registry      → {projects}: the 项目名册 with each project's memory
//	GET  /api/agents/project-folders       → {root, folders}: project name → its folder on this computer
//	PUT  /api/agents/project-registry/:name {title, code, notes} → project
//	PUT  /api/agents/project-registry/:name/memory/:file {content}
//	DELETE /api/agents/project-registry/:name/memory/:file
//	POST /api/agents/project-new           {title} → {project, folder}: on the 主节点, a new
//	                                         project in its project root (see project_new.go)
//	POST /api/agents/project-pull          → {root, folders}: pulls the 项目名册 from the 主节点 now
//	POST /api/agents/project-title         {text} → {title}: a short title for a new conversation, from this host's Claude (see project_new.go)
//	POST /api/agents/dictate               multipart audio → {text}: voice input, this node's whisper (see dictate.go)
//	GET  /api/agents/claude-login          → {has_token, label, created_at, expires_at, pending}: the
//	                                         Claude account rwc's conversations here run on
//	POST /api/agents/claude-login/start    → {id, url}: the link to sign in at
//	POST /api/agents/claude-login/finish   {id, code, label} → the account, now logged in
//	POST /api/agents/claude-login/cancel   {id}
//	DELETE /api/agents/claude-login        → back to Claude Code's own login
//	POST /api/agents/quota/refresh         → {host}: asks Claude Code for the account's quota now
//	POST /api/agents/project-prepare       {cwd} → {note}: pulls a project folder from the 主节点 now
//	POST /api/agents/memory-sync           {cwd, event: start|stop} → {note}: Claude Code's hooks on
//	                                         this computer, for conversations opened outside rwc
//	POST /api/agents/takeover              {command_id, cwd, session_id, transcript, from, ...} → thread:
//	                                         carries on a conversation whose host ran out of quota
//	/api/agents/project-sync/:name/...     the 主节点 lending its projects (see project_sync.go)
//
// Starting and steering a tool runs commands as the owner on this computer,
// so these routes accept only the owner's own credential (or the desktop app
// on this computer), whatever the node's general auth enforcement is set to;
// and the commands need phone control to have been turned on here.
type AgentsHandler struct {
	m *agents.Manager
	// live is the plugin's manager on a desktop node (AgentsRoutes), when m is nil.
	live *liveManager
	cfg  *config.Config
	// On a server (rwc-server mesh run): the home of the account
	// Claude Code runs as, and where its project folders are.
	home, projectRoot string
}

const maxAgentWait = 25 * time.Second

func registerAgentRoutes(api *gin.RouterGroup, h *AgentsHandler) {
	g := api.Group("/agents", h.ownerOnly, h.needManager)
	g.GET("", h.List)
	g.GET("/projects", h.Projects)
	g.GET("/hosts", h.Hosts)
	g.GET("/threads/:id", h.Get)
	g.GET("/threads/:id/files/:name", h.File)
	g.GET("/threads/:id/commands", h.Commands)
	g.GET("/threads/:id/paths", h.Paths)
	g.GET("/threads/:id/checkpoints", h.Checkpoints)
	g.GET("/threads/:id/checkpoints/:cp/diff", h.CheckpointDiff)
	g.PUT("/settings", h.Settings)
	g.PUT("/threads/:id/title", h.Rename)
	g.PUT("/threads/:id/archived", h.Archive)
	g.DELETE("/threads/:id", h.Delete)
	g.GET("/sessions", h.Sessions)
	g.GET("/sessions/:sid", h.Session)
	g.GET("/claude-shared", h.ClaudeShared)
	g.GET("/project-registry", h.ProjectRegistry)
	g.GET("/project-folders", h.ProjectFolders)
	g.PUT("/project-registry/:name", h.PutProject)
	g.PUT("/project-registry/:name/memory/:file", h.PutProjectMemory)
	g.DELETE("/project-registry/:name/memory/:file", h.DeleteProjectMemory)
	g.POST("/project-new", h.NewProject)
	g.POST("/project-pull", h.PullProjects)
	g.POST("/project-title", h.SummarizeTitle)
	g.POST("/dictate", h.Dictate)
	g.GET("/claude-login", h.ClaudeLogin)
	// Each host logs in its own Claude Code: only from the rwc on it.
	g.POST("/claude-login/start", h.loginHere, h.StartClaudeLogin)
	g.POST("/claude-login/finish", h.loginHere, h.FinishClaudeLogin)
	g.POST("/claude-login/cancel", h.loginHere, h.CancelClaudeLogin)
	g.DELETE("/claude-login", h.loginHere, h.ClaudeLogout)
	g.POST("/quota/refresh", h.RefreshQuota)
	g.POST("/memory-sync", h.MemorySync)
	g.POST("/mcp", h.MCPRelay)
	h.registerProjectSync(g)
	// The 主节点's copy of every host's conversations (convstore.go).
	g.POST("/store/push", h.StorePush)
	g.GET("/store/acks", h.StoreAcks)
	g.GET("/store", h.StoreList)
	g.GET("/store/:host/:id", h.StoreView)
	g.POST("/store/:host/:id/move", h.StoreMove)
	// The 主节点's copy of every host's ~/.claude/projects (claude_records.go).
	g.GET("/claude-records/manifest", h.ClaudeRecordsManifest)
	g.POST("/claude-records/put", h.ClaudeRecordsPut)

	op := g.Group("", h.operate)
	op.POST("/project-prepare", h.PrepareProject)
	op.POST("/takeover", h.Takeover)
	op.POST("/sessions/:sid/continue", h.Continue)
	op.POST("/threads", h.Create)
	op.POST("/threads/:id/messages", h.Send)
	op.POST("/threads/:id/interrupt", h.Interrupt)
	op.POST("/threads/:id/requests/:rid", h.Respond)
	op.PUT("/threads/:id/mode", h.Mode)
	op.PUT("/threads/:id/model", h.Model)
	op.PUT("/threads/:id/effort", h.Effort)
	op.POST("/threads/:id/move", h.Move)
	op.POST("/threads/:id/stop", h.Stop)
	op.POST("/threads/:id/rewind", h.Rewind)
	op.POST("/threads/:id/rewind/:seq/undo", h.UndoRewind)
}

func isLocalApp(c *gin.Context) bool {
	status, _ := c.Get(authStatusKey)
	return status == AuthLocal
}

// ownerOnly admits the desktop app on this computer and the node owner's
// verified credential. Another user's account, or no credential at all,
// is refused — even on the home network.
func (h *AgentsHandler) ownerOnly(c *gin.Context) {
	if isLocalApp(c) {
		c.Next()
		return
	}
	status, _ := c.Get(authStatusKey)
	switch status {
	case AuthDevice, AuthValid, AuthGrace:
	default:
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "需要先登录", "code": "unauthorized"})
		return
	}
	owner := ""
	if h.cfg != nil {
		owner = h.cfg.UserID
	}
	if owner == "" || authUserID(c) != owner {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "只有这台电脑的主人能用它上面的 AI", "code": "not_owner"})
		return
	}
	c.Next()
}

// operate refuses commands until phone control is on at this computer.
func (h *AgentsHandler) operate(c *gin.Context) {
	if !isLocalApp(c) && !h.mgr().OperateEnabled() {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "这台电脑还没允许手机控制 AI：请在这台电脑的 rwc 里打开「允许手机控制 AI」",
			"code":  "operate_disabled",
		})
		return
	}
	c.Next()
}

func (h *AgentsHandler) fail(c *gin.Context, err error) {
	var br *agents.BadRequest
	var lf *agents.LoginFailed
	switch {
	case errors.Is(err, agents.ErrNoLogin):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "no_login"})
	case errors.As(err, &lf):
		c.JSON(http.StatusBadGateway, gin.H{"error": lf.Msg, "code": "login_failed"})
	case errors.Is(err, agents.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这个对话", "code": "not_found"})
	case errors.Is(err, agents.ErrSessionNotFound), errors.Is(err, agents.ErrFileNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "not_found"})
	case errors.Is(err, agents.ErrActiveElsewhere):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "active_elsewhere"})
	case errors.As(err, &br):
		c.JSON(http.StatusBadRequest, gin.H{"error": br.Msg, "code": "bad_request"})
	case errors.Is(err, agents.ErrNotLive):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "not_live"})
	case errors.Is(err, agents.ErrNoSuchRequest):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "no_such_request"})
	case errors.Is(err, agents.ErrProviderMissing):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error(), "code": "provider_missing"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "internal"})
	}
}

func waitParam(c *gin.Context) time.Duration {
	s, err := strconv.Atoi(c.Query("wait"))
	if err != nil || s <= 0 {
		return 0
	}
	d := time.Duration(s) * time.Second
	if d > maxAgentWait {
		d = maxAgentWait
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

func (h *AgentsHandler) List(c *gin.Context) {
	threads, version, err := h.mgr().WaitList(c.Request.Context(), int64Param(c, "since", -1), waitParam(c))
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"host": h.mgr().Host(), "threads": threads, "version": version})
}

func (h *AgentsHandler) Projects(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"projects": h.mgr().Projects()})
}

func (h *AgentsHandler) Get(c *gin.Context) {
	v, err := h.mgr().Wait(c.Request.Context(), c.Param("id"), int64Param(c, "after", 0), int64Param(c, "pv", -1), waitParam(c))
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (h *AgentsHandler) Create(c *gin.Context) {
	var req agents.CreateRequest
	if !bindMessage(c, &req) {
		return
	}
	req.Origin = "phone"
	if isLocalApp(c) {
		req.Origin = "desktop"
	}
	t, err := h.mgr().Create(req)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) Send(c *gin.Context) {
	var body struct {
		CommandID string        `json:"command_id"`
		Text      string        `json:"text"`
		Files     []agents.File `json:"files"`
	}
	if !bindMessage(c, &body) {
		return
	}
	t, err := h.mgr().Send(c.Param("id"), body.CommandID, body.Text, body.Files...)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// bindMessage reads a message with its files into v; false when it has
// answered the request itself.
func bindMessage(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, agents.MaxMessageBody)
	err := c.ShouldBindJSON(v)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "带的文件太大了", "code": "bad_request"})
	case err != nil:
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
	}
	return err == nil
}

// File serves a file sent in a conversation, for the app to show.
func (h *AgentsHandler) File(c *gin.Context) {
	path, err := h.mgr().ThreadFile(c.Param("id"), c.Param("name"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=86400")
	// Whatever was sent is shown as data, never run as a page of the node.
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "sandbox")
	c.File(path)
}

func (h *AgentsHandler) Interrupt(c *gin.Context) {
	t, err := h.mgr().Interrupt(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) Respond(c *gin.Context) {
	var d agents.Decision
	if err := c.ShouldBindJSON(&d); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().Respond(c.Param("id"), c.Param("rid"), d)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) Mode(c *gin.Context) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().SetMode(c.Param("id"), body.Mode)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// Model: PUT /threads/:id/model {model} → the thread ("" is the default).
func (h *AgentsHandler) Model(c *gin.Context) {
	var body struct {
		Model string `json:"model"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().SetModel(c.Param("id"), body.Model)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// Effort: PUT /threads/:id/effort {effort} → the thread ("" is the default).
func (h *AgentsHandler) Effort(c *gin.Context) {
	var body struct {
		Effort string `json:"effort"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().SetEffort(c.Param("id"), body.Effort)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// Move: POST /threads/:id/move {host} → 202; the conversation goes on on
// host, and says where (a moved_to notice).
func (h *AgentsHandler) Move(c *gin.Context) {
	var body struct {
		Host string `json:"host"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	if err := h.mgr().MoveTo(c.Param("id"), body.Host); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"moving": body.Host})
}

func (h *AgentsHandler) Rename(c *gin.Context) {
	var body struct {
		Title string `json:"title"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().Rename(c.Param("id"), body.Title)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// Delete: DELETE /threads/:id → {deleted}.
func (h *AgentsHandler) Delete(c *gin.Context) {
	if err := h.mgr().Delete(c.Param("id")); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": c.Param("id")})
}

// Archive: PUT /threads/:id/archived {archived} → the thread.
func (h *AgentsHandler) Archive(c *gin.Context) {
	var body struct {
		Archived *bool `json:"archived"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Archived == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().Archive(c.Param("id"), *body.Archived)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) Stop(c *gin.Context) {
	if err := h.mgr().Stop(c.Param("id")); err != nil {
		h.fail(c, err)
		return
	}
	t, err := h.mgr().Thread(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) Checkpoints(c *gin.Context) {
	list, err := h.mgr().Checkpoints(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"checkpoints": list})
}

func (h *AgentsHandler) CheckpointDiff(c *gin.Context) {
	cp, err := strconv.Atoi(c.Param("cp"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "检查点编号不对", "code": "bad_request"})
		return
	}
	d, err := h.mgr().CheckpointDiff(c.Param("id"), cp, c.Query("against") == "current")
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, d)
}

func (h *AgentsHandler) Rewind(c *gin.Context) {
	var req agents.RewindRequest
	// Without a command id a retry would rewind twice.
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.CommandID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().Rewind(c.Param("id"), req)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) UndoRewind(c *gin.Context) {
	seq, err := strconv.ParseInt(c.Param("seq"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有这次退回", "code": "bad_request"})
		return
	}
	var body struct {
		CommandID string `json:"command_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.CommandID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	t, err := h.mgr().UndoRewind(c.Param("id"), seq, body.CommandID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) Sessions(c *gin.Context) {
	ss, err := h.mgr().Sessions()
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"sessions": ss})
}

func (h *AgentsHandler) Session(c *gin.Context) {
	v, err := h.mgr().Session(c.Request.Context(), c.Param("sid"), int64Param(c, "since", -1), waitParam(c))
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// ClaudeShared serves the owner's shared Claude Code settings. The other
// hosts of the account pull them from the 主节点 (see package sharedcfg).
func (h *AgentsHandler) ClaudeShared(c *gin.Context) {
	home, err := os.UserHomeDir()
	if err != nil {
		h.fail(c, err)
		return
	}
	sh, err := sharedcfg.Read(home)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, sh)
}

// projects is this computer's copy of the 项目名册. Only the 主节点's is
// pulled by the other hosts (see package sharedcfg).
func (h *AgentsHandler) projects() *sharedcfg.Store {
	return sharedcfg.OpenStore(filepath.Join(h.cfg.StateDir(), "projects"))
}

func (h *AgentsHandler) ProjectRegistry(c *gin.Context) {
	reg, err := h.projects().Load()
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, reg)
}

// ProjectFolders says where this computer keeps each project: the folders
// under its project root (projects_dir, or projects/ in the backup folder)
// and, on the 主节点, the
// code folders the 项目名册 places on this host.
func (h *AgentsHandler) ProjectFolders(c *gin.Context) {
	root, folders, err := h.folders()
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"root": root, "folders": folders})
}

// folders is ProjectFolders' answer.
func (h *AgentsHandler) folders() (string, map[string]string, error) {
	root, folders := h.projectRoot, map[string]string{}
	listed := map[string]bool{} // found in the project root
	if root == "" {
		root = h.cfg.ProjectRoot()
	}
	if root != "" {
		if ents, err := fsprobe.ReadDir(root); err == nil {
			for _, e := range ents {
				path := filepath.Join(root, e.Name())
				// A symlink to a folder counts: on the Windows PC
				// projects\rwc points at C:\project\rwc.
				isDir := e.IsDir() || e.Type()&os.ModeSymlink != 0 && fsprobe.IsDir(path)
				if isDir && sharedcfg.ValidProjectName(e.Name()) {
					folders[e.Name()] = path
					listed[e.Name()] = true
				}
			}
		}
	}
	if self := meshSelfName(); self != "" {
		reg, err := h.projects().Load()
		if err != nil {
			return "", nil, err
		}
		home := h.home
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		for _, p := range reg.Projects {
			for _, loc := range p.Code {
				if !strings.EqualFold(sharedcfg.CodeHost(loc.Host), self) {
					continue
				}
				path := loc.Path
				if home != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
					path = filepath.Join(home, strings.TrimPrefix(path, "~"))
				}
				if fsprobe.IsDir(path) {
					// The 项目名册 names the folder: the folder's own name
					// in the project root (backup, for rwc) goes.
					for name, dir := range folders {
						if listed[name] && sameFolder(dir, path) {
							delete(folders, name)
						}
					}
					folders[p.Name] = path
				}
				break
			}
		}
	}
	return root, folders, nil
}

// sameFolder reports whether a and b are one folder, through symlinks too.
func sameFolder(a, b string) bool {
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Clean(r)
		}
		return filepath.Clean(p)
	}
	return real(a) == real(b)
}

// meshSelfName is this computer's name on 主机互联 (xxx.pb), "" when off.
var meshSelfName = func() string {
	if g := mesh.Global(); g != nil {
		if m := g.Mesh(); m != nil {
			return m.Status().Name
		}
	}
	return ""
}

func (h *AgentsHandler) PutProject(c *gin.Context) {
	var p sharedcfg.Project
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	p.Name = c.Param("name")
	if err := h.projects().Put(p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	p.Memory = nil
	c.JSON(http.StatusOK, p)
}

func (h *AgentsHandler) PutProjectMemory(c *gin.Context) {
	var body struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	err := h.projects().PutMemory(c.Param("name"), c.Param("file"), []byte(body.Content))
	h.projectWrite(c, err)
}

func (h *AgentsHandler) DeleteProjectMemory(c *gin.Context) {
	h.projectWrite(c, h.projects().DeleteMemory(c.Param("name"), c.Param("file")))
}

func (h *AgentsHandler) projectWrite(c *gin.Context, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, sharedcfg.ErrUnknownProject):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	}
}

// Continue carries a session on here. It starts nothing yet: the first
// message sent to the thread resumes the session.
func (h *AgentsHandler) Continue(c *gin.Context) {
	var body struct {
		Force bool `json:"force"`
	}
	_ = c.ShouldBindJSON(&body)
	t, err := h.mgr().Continue(c.Param("sid"), body.Force)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

func (h *AgentsHandler) ClaudeLogin(c *gin.Context) {
	c.JSON(http.StatusOK, h.mgr().Login())
}

func (h *AgentsHandler) StartClaudeLogin(c *gin.Context) {
	p, err := h.mgr().StartLogin(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func (h *AgentsHandler) FinishClaudeLogin(c *gin.Context) {
	var body struct {
		ID    string `json:"id"`
		Code  string `json:"code"`
		Label string `json:"label"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	info, err := h.mgr().FinishLogin(c.Request.Context(), body.ID, body.Code, body.Label)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, info)
}

func (h *AgentsHandler) CancelClaudeLogin(c *gin.Context) {
	var body struct {
		ID string `json:"id"`
	}
	_ = c.ShouldBindJSON(&body)
	h.mgr().CancelLogin(body.ID)
	c.JSON(http.StatusOK, h.mgr().Login())
}

func (h *AgentsHandler) ClaudeLogout(c *gin.Context) {
	if err := h.mgr().Logout(); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, h.mgr().Login())
}

// Settings turns phone control on or off. Only the desktop app on this
// computer may: a phone that could turn it on would make the switch moot.
func (h *AgentsHandler) Settings(c *gin.Context) {
	if !isLocalApp(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "这个开关只能在这台电脑上改", "code": "local_only"})
		return
	}
	var body struct {
		OperateEnabled *bool `json:"operate_enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.OperateEnabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	if err := h.mgr().SetOperateEnabled(*body.OperateEnabled); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"host": h.mgr().Host()})
}

// RefreshQuota probes Claude Code for the quota at once, for the refresh
// button beside it; the answer carries the host with it either way.
func (h *AgentsHandler) RefreshQuota(c *gin.Context) {
	// Logged out: say so (host.login) without asking the account.
	if !h.mgr().CheckCLILogin(c.Request.Context()) {
		c.JSON(http.StatusOK, gin.H{"host": h.mgr().Host()})
		return
	}
	if _, err := h.mgr().ProbeQuota(c.Request.Context()); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "host": h.mgr().Host()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"host": h.mgr().Host()})
}

// Commands lists the slash commands the conversation's Claude Code offers.
func (h *AgentsHandler) Commands(c *gin.Context) {
	cmds, err := h.mgr().Commands(c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"commands": cmds})
}

// Paths lists the files and folders of the conversation's project that
// match q, for @ in the box.
func (h *AgentsHandler) Paths(c *gin.Context) {
	paths, err := h.mgr().ProjectFiles(c.Request.Context(), c.Param("id"), c.Query("q"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"paths": paths})
}
