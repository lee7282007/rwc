package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/plugin"
	"github.com/lee7282007/rwc/server/wechat"
)

// The rwc MCP on every host answers from the 主节点's data. WeChat,
// the photo library, transcripts, the calendar, contacts, people, the
// timeline, the 备忘录 and the apps all live on the 主节点, so the MCP of a
// host that is not it hands each request on over 主机互联 (MCPForwarder) and
// the 主节点 runs it on its own MCP (MCPRelay):
//
//	POST /api/agents/mcp   JSON-RPC body, X-RWC-MCP-Perms: the asking
//	                       token's permissions → the 主节点 MCP's answer
//
// Only the owner reaches it (the agents group's ownerOnly), as the hosts
// already do for project sync.

// MCPPermissions are what a rwc MCP token carries: what the desktop's
// 复制 MCP 配置 hands out and what each host registers in Claude Code.
var MCPPermissions = []string{"wechat.read", "media.read", "media.organize", "calendar.read", "contacts.read",
	"people.read", "people.write", "memo.read", "memo.write", "apps.read", "apps.write",
	"documents.read", "materials.read", "wiki.read", "wiki.write"}

const (
	mcpPermsHeader = "X-RWC-MCP-Perms"
	// MCPRelayedHeader marks a request the 主节点 runs for another host, so
	// its MCP answers it itself and never hands it on again.
	MCPRelayedHeader = "X-RWC-MCP-Relayed"
	mcpPluginID      = "wechat.mcp"
	mcpMaxBody       = 4 << 20
	// mcpCallTimeout bounds one tool call; some (a transcript, a photo
	// search) take a while on the 主节点.
	mcpCallTimeout = 2 * time.Minute
)

// mcpLocalURL is the 主节点's own MCP; tests point it elsewhere.
var mcpLocalURL = func() string { return fmt.Sprintf("http://127.0.0.1:%d/mcp", wechat.LocalPort) }

// MCPRelay runs another host's MCP request on this host's MCP, with no more
// permissions than the asking token had.
func (h *AgentsHandler) MCPRelay(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, mcpMaxBody))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	perms := grantedMCPPerms(c.GetHeader(mcpPermsHeader))
	if len(perms) == 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "没有任何 MCP 权限"})
		return
	}
	tok, err := plugin.Sign(plugin.TokenClaims{
		UserID:      h.cfg.UserID,
		PluginID:    mcpPluginID,
		Permissions: perms,
		ExpiresAt:   time.Now().Add(10 * time.Minute).Unix(),
	}, h.cfg.PairingSecret+":plugin")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), mcpCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpLocalURL(), bytes.NewReader(body))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(MCPRelayedHeader, "1")
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "主节点的 MCP 没有回应：" + err.Error()})
		return
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	c.Data(resp.StatusCode, ct, out)
}

// grantedMCPPerms is the asking token's permissions that a token may carry.
func grantedMCPPerms(header string) []string {
	allowed := map[string]bool{}
	for _, p := range MCPPermissions {
		allowed[p] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(header, ",") {
		p = strings.TrimSpace(p)
		if allowed[p] && !seen[p] {
			out = append(out, p)
			seen[p] = true
		}
	}
	return out
}

// ErrMCPPrimaryOffline is what a host's MCP says when the 主节点 is on
// 主机互联 but cannot be reached now.
var ErrMCPPrimaryOffline = errors.New("主节点现在连不上：微信、照片、录音、备忘录这些资料都在主节点上，等它在线再试")

// MCPForwarder hands this host's MCP requests to the 主节点. handled is
// false when this host is the 主节点, or when there is none on 主机互联:
// then the request is answered here.
func MCPForwarder(cfg *config.Config) func(ctx context.Context, body []byte, perms []string) (out []byte, handled bool, err error) {
	return mcpForwarder(func() []meshhosts.Host { return (meshhosts.Mesh{}).List() }, meshClient(cfg),
		func() string { return cfg.AccessToken })
}

func mcpForwarder(hosts func() []meshhosts.Host, client *http.Client, token func() string) func(context.Context, []byte, []string) ([]byte, bool, error) {
	return func(ctx context.Context, body []byte, perms []string) ([]byte, bool, error) {
		var primary *meshhosts.Host
		for _, h := range hosts() {
			if h.Role == "primary" {
				h := h
				primary = &h
				break
			}
		}
		switch {
		case primary == nil || primary.Self:
			return nil, false, nil
		case !primary.Online || primary.Port == 0:
			return nil, true, ErrMCPPrimaryOffline
		}
		ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
		defer cancel()
		u := "http://" + net.JoinHostPort(primary.Name, strconv.Itoa(primary.Port)) + "/api/agents/mcp"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
		if err != nil {
			return nil, true, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(mcpPermsHeader, strings.Join(perms, ","))
		if tok := token(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, true, fmt.Errorf("%w（%v）", ErrMCPPrimaryOffline, err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		if err != nil {
			return nil, true, err
		}
		if resp.StatusCode/100 != 2 {
			msg := strings.TrimSpace(string(out))
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return nil, true, fmt.Errorf("主节点 %s 拒绝了这次请求（HTTP %d）：%s", primary.Name, resp.StatusCode, msg)
		}
		return out, true, nil
	}
}
