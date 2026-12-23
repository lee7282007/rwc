package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/meshhosts"
)

// Takeover carries on a conversation another host could not finish: its
// Claude quota ran out (see agents.Mover).
func (h *AgentsHandler) Takeover(c *gin.Context) {
	var req agents.TakeoverRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.mgr().Takeover(req)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, t)
}

// hostMover hands a conversation to the host with the most Claude quota
// left among those that can take its project.
type hostMover struct {
	h      *AgentsHandler
	client *http.Client
	token  func() string
	// hosts lists the account's hosts (default: 主机互联).
	hosts func() []meshhosts.Host
}

type moveCandidate struct {
	name, url, folder string
	left              float64 // -1 when not known
}

func (mv *hostMover) Move(ctx context.Context, req agents.MoveRequest) (string, string, error) {
	root, folders, err := mv.h.folders()
	if err != nil {
		return "", "", err
	}
	project := ""
	for name, dir := range folders {
		if inside(root, dir) && samePath(dir, req.Cwd) {
			project = name
		}
	}
	if project == "" {
		return "", "", errors.New("这个对话不在项目文件夹里，别的节点上没有它的文件")
	}
	hosts := mv.hosts
	if hosts == nil {
		hosts = (meshhosts.Mesh{}).List
	}
	self := meshSelfName()
	var cands []moveCandidate
	var why []string
	for _, host := range hosts() {
		if host.Self {
			self = host.Name
			continue
		}
		if req.Host != "" && !sameHostName(host.Name, req.Host) {
			continue
		}
		if !host.Online || host.Port == 0 {
			why = append(why, host.Name+" 不在线")
			continue
		}
		c := moveCandidate{name: host.Name, url: "http://" + net.JoinHostPort(host.Name, strconv.Itoa(host.Port)), left: -1}
		if reason := mv.check(ctx, &c, project); reason != "" {
			why = append(why, host.Name+" "+reason)
			continue
		}
		// Moving before the quota runs out is only worth it to a host with
		// plenty left; one whose quota rwc has not heard of is not
		// known to have it.
		if req.MinLeft > 0 && c.left < req.MinLeft {
			if c.left < 0 {
				why = append(why, host.Name+" 还不知道限额")
			} else {
				why = append(why, fmt.Sprintf("%s 的限额只剩 %d%%", host.Name, int(c.left*100)))
			}
			continue
		}
		cands = append(cands, c)
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].left > cands[j].left })
	for _, c := range cands {
		var t struct {
			ID string `json:"id"`
		}
		err := mv.call(ctx, http.MethodPost, c.url+"/api/agents/takeover", agents.TakeoverRequest{
			CommandID:  "move:" + req.Thread + ":" + req.Session,
			Cwd:        c.folder,
			Session:    req.Session,
			Transcript: string(req.Transcript),
			From:       self,
			FromCwd:    req.Cwd,
			Mode:       req.Mode,
			Model:      req.Model,
			Effort:     req.Effort,
			Title:      req.Title,
			Picked:     req.Host != "",
			Used:       req.Used,
		}, &t)
		if err == nil && t.ID != "" {
			return c.name, t.ID, nil
		}
		why = append(why, fmt.Sprintf("%s 没接成：%v", c.name, err))
	}
	if len(why) == 0 {
		if req.Host != "" {
			return "", "", fmt.Errorf("主机互联里没有 %s", req.Host)
		}
		return "", "", errors.New("没有别的节点")
	}
	return "", "", errors.New(strings.Join(why, "；"))
}

// sameHostName: "linux-desktop.pb" and "linux-desktop" are one host.
func sameHostName(a, b string) bool {
	trim := func(s string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".pb") }
	return trim(a) == trim(b)
}

// check reads what host c says about itself; "" when it can take the
// project, else why not.
func (mv *hostMover) check(ctx context.Context, c *moveCandidate, project string) string {
	var snap struct {
		Host agents.HostInfo `json:"host"`
	}
	if err := mv.call(ctx, http.MethodGet, c.url+"/api/agents", nil, &snap); err != nil {
		return "读不到：" + err.Error()
	}
	h := snap.Host
	claude := false
	for _, p := range h.Providers {
		if p.ID == agents.ProviderClaude && p.Available {
			claude = true
		}
	}
	switch {
	case !claude:
		return "没有 Claude Code"
	case !h.OperateEnabled:
		return "没打开「允许手机控制 AI」"
	case !h.ProjectSync:
		return "的 rwc 还不会同步项目"
	}
	if h.Quota != nil {
		if h.Quota.Left <= 0.01 {
			return "的限额也用完了"
		}
		c.left = h.Quota.Left
	}
	var f struct {
		Folders map[string]string `json:"folders"`
	}
	if err := mv.call(ctx, http.MethodGet, c.url+"/api/agents/project-folders", nil, &f); err != nil {
		return "读不到项目文件夹：" + err.Error()
	}
	if c.folder = f.Folders[project]; c.folder == "" {
		return "还没有这个项目的文件夹"
	}
	return ""
}

func (mv *hostMover) call(ctx context.Context, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := mv.token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := mv.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(data, out)
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || runtime.GOOS != "linux" && strings.EqualFold(a, b)
}
