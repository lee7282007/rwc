package api

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/projsync"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// Every host works on the 主节点's copy of a project (package projsync):
// before a turn it borrows the project and pulls, after the turn it pushes
// back. The 主节点 lends only the projects kept under its project root.
//
//	GET  /api/agents/project-sync/:name/manifest → {entries}
//	POST /api/agents/project-sync/:name/fetch    {paths} → tar
//	POST /api/agents/project-sync/:name/push     ?holder=host, tar → {applied, conflicts}
//	POST /api/agents/project-sync/:name/lease    {holder, ttl_s}; 409 {error, holder} while another host has it
//	POST /api/agents/project-sync/:name/release  {holder}
//	GET  /api/agents/project-sync/:name/memory   → {files}

// projectLeases says which host is working on which project, when this
// host is the 主节点.
var projectLeases = projsync.NewLeases()

func (h *AgentsHandler) registerProjectSync(g *gin.RouterGroup) {
	s := g.Group("/project-sync/:name")
	s.GET("/manifest", h.syncManifest)
	s.POST("/fetch", h.syncFetch)
	s.POST("/push", h.syncPush)
	s.POST("/lease", h.syncLease)
	s.POST("/release", h.syncRelease)
	s.GET("/memory", h.syncMemory)
	if h.m != nil {
		h.hook(h.m)
	}
}

// syncFolder is the project's folder here, when it is one this host lends:
// inside the project root, which the rwc repository is not until it is
// moved there.
func (h *AgentsHandler) syncFolder(c *gin.Context) (string, bool) {
	name := c.Param("name")
	if !sharedcfg.ValidProjectName(name) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "项目名不对"})
		return "", false
	}
	root, folders, err := h.folders()
	if err != nil {
		h.fail(c, err)
		return "", false
	}
	dir, ok := folders[name]
	if !ok || !inside(root, dir) {
		c.JSON(http.StatusNotFound, gin.H{"error": projsync.ErrNoProject.Error()})
		return "", false
	}
	return dir, true
}

// inside reports whether dir is in root, and not root itself.
func inside(root, dir string) bool {
	if root == "" {
		return false
	}
	if lexicallyUnder(root, dir) {
		return true
	}
	// Reached through a symlink: ~/Documents/project/backup, in the
	// 项目名册, is the 8T's projects/backup.
	r, err1 := filepath.EvalSymlinks(root)
	d, err2 := filepath.EvalSymlinks(dir)
	return err1 == nil && err2 == nil && lexicallyUnder(r, d)
}

func lexicallyUnder(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (h *AgentsHandler) syncManifest(c *gin.Context) {
	dir, ok := h.syncFolder(c)
	if !ok {
		return
	}
	es, err := projsync.Manifest(dir)
	if err != nil {
		h.fail(c, err)
		return
	}
	if es == nil {
		es = []projsync.Entry{}
	}
	c.JSON(http.StatusOK, gin.H{"entries": es})
}

func (h *AgentsHandler) syncFetch(c *gin.Context) {
	dir, ok := h.syncFolder(c)
	if !ok {
		return
	}
	var body struct {
		Paths []string `json:"paths"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.Header("Content-Type", "application/x-tar")
	c.Status(http.StatusOK)
	if err := projsync.WriteTar(c.Writer, dir, body.Paths); err != nil {
		// Too late for an answer: the host sees the stream cut short.
		log.Printf("project-sync: sending %s: %v", c.Param("name"), err)
	}
}

func (h *AgentsHandler) syncPush(c *gin.Context) {
	dir, ok := h.syncFolder(c)
	if !ok {
		return
	}
	holder := c.Query("holder")
	if cur := projectLeases.Holder(c.Param("name")); cur != "" && cur != holder {
		c.JSON(http.StatusConflict, gin.H{"error": cur + " 正在改这个项目", "holder": cur})
		return
	}
	res, err := projsync.ApplyPush(dir, c.Request.Body, holder, time.Now())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *AgentsHandler) syncLease(c *gin.Context) {
	var body struct {
		Holder string `json:"holder"`
		TTL    int    `json:"ttl_s"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Holder == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "要写明是哪台主机"})
		return
	}
	ttl := time.Duration(body.TTL) * time.Second
	if ttl < time.Minute || ttl > 30*time.Minute {
		ttl = projsync.LeaseTTL
	}
	err := projectLeases.Take(c.Param("name"), body.Holder, ttl)
	var held *projsync.HeldError
	if errors.As(err, &held) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "holder": held.Holder})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *AgentsHandler) syncRelease(c *gin.Context) {
	var body struct {
		Holder string `json:"holder"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	projectLeases.Release(c.Param("name"), body.Holder)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *AgentsHandler) syncMemory(c *gin.Context) {
	reg, err := h.projects().Load()
	if err != nil {
		h.fail(c, err)
		return
	}
	files := map[string]string{}
	for _, p := range reg.Projects {
		if p.Name == c.Param("name") {
			files = p.Memory
		}
	}
	c.JSON(http.StatusOK, gin.H{"files": files})
}

// PrepareProject pulls a project's folder here from the 主节点 before a
// conversation starts in it.
func (h *AgentsHandler) PrepareProject(c *gin.Context) {
	var body struct {
		Cwd string `json:"cwd"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !filepath.IsAbs(body.Cwd) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "项目目录要写完整路径"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Hour)
	defer cancel()
	note, err := h.mgr().PrepareProject(ctx, body.Cwd)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"note": note})
}

// MemorySync is Claude Code's hooks on this computer (rwc-server claude
// hook), for conversations opened outside rwc: event "start" brings the
// project's memory as the session opens, "stop" pushes back what a turn
// wrote. Only this computer itself may call it.
func (h *AgentsHandler) MemorySync(c *gin.Context) {
	if !isLocalApp(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "只有这台电脑自己能同步它的会话记忆", "code": "local_only"})
		return
	}
	var body struct {
		Cwd   string `json:"cwd"`
		Event string `json:"event"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !filepath.IsAbs(body.Cwd) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "项目目录要写完整路径"})
		return
	}
	if body.Event != "start" && body.Event != "stop" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "event 只能是 start 或 stop"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	defer cancel()
	note, err := h.mgr().SyncDirectSession(ctx, body.Cwd, body.Event == "start")
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"note": note})
}

// nodeSync is this host's part in keeping projects the same everywhere.
func (h *AgentsHandler) nodeSync() *projsync.Node {
	return &projsync.Node{
		Primary: syncPrimary(h.cfg),
		Leases:  projectLeases,
		Store:   h.projects,
		Self:    meshSelfName,
		// Only folders in the project root: the rwc repository stays
		// out until it is moved there.
		Folders: func() map[string]string {
			root, all, err := h.folders()
			if err != nil {
				log.Printf("project-sync: %v", err)
			}
			f := map[string]string{}
			for name, dir := range all {
				if inside(root, dir) {
					f[name] = dir
				}
			}
			return f
		},
		ClaudeProjects: h.mgr().ClaudeProjects(),
		Logf:           log.Printf,
	}
}

// syncPrimary finds the 主节点 on 主机互联. With no 主机互联, or no 主节点
// on it, this host's folders are the only copy: it counts as the 主节点.
func syncPrimary(cfg *config.Config) func() (projsync.Remote, bool, bool) {
	token := func() string { return cfg.AccessToken }
	client := meshClient(cfg)
	return func() (projsync.Remote, bool, bool) {
		for _, host := range (meshhosts.Mesh{}).List() {
			if host.Role != "primary" {
				continue
			}
			switch {
			case host.Self:
				return nil, true, true
			case !host.Online || host.Port == 0:
				return nil, false, false
			}
			return &projsync.HTTPRemote{
				URL:    "http://" + net.JoinHostPort(host.Name, strconv.Itoa(host.Port)),
				Client: client,
				Token:  token(),
			}, false, true
		}
		return nil, true, true
	}
}

// meshClient reaches the other hosts' rwc through 主机互联. No overall
// timeout: a first pull of a big project takes long; each call has its own
// deadline.
func meshClient(cfg *config.Config) *http.Client {
	return &http.Client{Transport: meshhosts.Transport(meshhosts.Dial)}
}
