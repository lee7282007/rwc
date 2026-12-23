package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// A new conversation in a project of its own:
//
//	POST /api/agents/project-new  {title} → {project, folder}: on the 主节点, a
//	                                new project in the project root (in the
//	                                backup folder), added to the 项目名册
//	POST /api/agents/project-pull → {root, folders}: pulls the 项目名册 from
//	                                the 主节点 now, so a project made a moment
//	                                ago has its folder here
//
// The desktop's 新对话 makes the project on the 主节点 and then has the host
// the conversation runs on pull, instead of waiting up to 10 minutes for the
// regular pull.

// PullProjectsNow is the regular 项目名册 pull, run once now; the node sets
// it when it starts the pull (startClaudeSync). Nil: nothing pulls here.
var PullProjectsNow func(ctx context.Context) error

// selfRole is this host's role on 主机互联: "primary", "secondary", or ""
// when it is not on it.
var selfRole = func() string {
	for _, h := range (meshhosts.Mesh{}).List() {
		if h.Self {
			return h.Role
		}
	}
	return ""
}

// newProjectName is the folder name of a project made at t; taken lists
// the names already in use.
func newProjectName(t time.Time, taken func(string) bool) string {
	base := "chat-" + t.Format("20060102-1504")
	name := base
	for i := 2; taken(name); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// projectTitle is the start of the first message, for the project list
// until Claude's summary comes (or if it never does): 10 characters of
// Chinese, like the summary, or 24 of anything else.
func projectTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if agents.HasHan(s) {
		if t, cut := agents.CutTitle(s, agents.MaxHanTitle); cut {
			return t + "…"
		}
		return s
	}
	const max = 24
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}

func (h *AgentsHandler) NewProject(c *gin.Context) {
	var body struct {
		Title string `json:"title"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对", "code": "bad_request"})
		return
	}
	if role := selfRole(); role != "" && role != "primary" {
		c.JSON(http.StatusConflict, gin.H{"error": "新项目只能建在主节点上", "code": "not_primary"})
		return
	}
	root, _, err := h.folders()
	if err != nil {
		h.fail(c, err)
		return
	}
	if root == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "这台电脑还没设备份文件夹，没有地方放项目", "code": "no_root"})
		return
	}
	store := h.projects()
	reg, err := store.Load()
	if err != nil {
		h.fail(c, err)
		return
	}
	known := map[string]bool{}
	for _, p := range reg.Projects {
		known[p.Name] = true
	}
	name := newProjectName(time.Now(), func(n string) bool {
		if known[n] {
			return true
		}
		_, err := os.Lstat(filepath.Join(root, n))
		return err == nil
	})
	folder := filepath.Join(root, name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		h.fail(c, err)
		return
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		h.fail(c, err)
		return
	}
	p := sharedcfg.Project{Name: name, Title: projectTitle(body.Title)}
	if err := store.Put(p); err != nil {
		_ = os.Remove(folder)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"project": p, "folder": folder})
}

func (h *AgentsHandler) PullProjects(c *gin.Context) {
	if pull := PullProjectsNow; pull != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), time.Minute)
		defer cancel()
		if err := pull(ctx); err != nil && !errors.Is(err, sharedcfg.ErrNoPrimary) {
			c.JSON(http.StatusBadGateway, gin.H{"error": "从主节点同步项目名册失败：" + err.Error(), "code": "pull_failed"})
			return
		}
	}
	h.ProjectFolders(c)
}

// SummarizeTitle names a new conversation after its first message:
//
//	POST /api/agents/project-title {text} → {title}
//
// Run on the host the conversation went to (the one with the most Claude
// quota left), with its own Claude Code; the desktop then puts the title in
// the 项目名册 on the 主节点.
func (h *AgentsHandler) SummarizeTitle(c *gin.Context) {
	var body struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有可以概括的内容", "code": "bad_request"})
		return
	}
	title, err := h.mgr().SummarizeTitle(c.Request.Context(), body.Text)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "code": "no_title"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"title": title})
}
