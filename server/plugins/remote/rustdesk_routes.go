package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/meshhosts"
	"github.com/lee7282007/rwc/server/plugins/remote/rustdesk"
)

// RustDesk for 远程桌面 (see package rustdesk), under /api/x/remote and at
// the addresses before the plugin (/api/mesh/rustdesk…):
//
//	GET  …/rustdesk                desktop app: is it here, set up, running
//	POST …/rustdesk                desktop app: {serve} install, and set up for the other hosts
//	GET  …/rustdesk/password       owner: what the other hosts connect here with
//	GET  …/rustdesk/package/:name  owner: a release file, for another host to install from
//	GET  …/desktop                 desktop app: this computer's side of 远程桌面
//	POST …/desktop                 desktop app: {host} offers its screen on 127.0.0.1
//
// password and package are how the account's other hosts reach this one
// through 主机互联, with the account's token.

var logf = log.Printf

// RustDeskPeers is how this host reaches the others' rwc.
type RustDeskPeers struct {
	Dial  func(ctx context.Context, host string, port int) (net.Conn, error)
	Hosts func() []meshhosts.Host
	Token func() string
}

// MeshRustDeskPeers reaches them from inside the node, with the account's
// login token.
func MeshRustDeskPeers(token func() string) RustDeskPeers {
	return RustDeskPeers{
		Dial:  meshhosts.Dial,
		Hosts: meshhosts.Mesh{}.List,
		Token: token,
	}
}

func (p RustDeskPeers) client() *http.Client {
	return &http.Client{Transport: meshhosts.Transport(p.Dial)}
}

func (p RustDeskPeers) get(ctx context.Context, h meshhosts.Host, path string) (*http.Response, error) {
	port := h.Port
	if port == 0 {
		port = meshhosts.DefaultServicePort
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(h.Name, strconv.Itoa(port))+path, nil)
	if err != nil {
		return nil, err
	}
	if t := p.Token(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&e)
		if e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// fetch gets a release file from another host that has it, the 主节点
// first: it is the one most likely to.
func (p RustDeskPeers) fetch(ctx context.Context, name string) (io.ReadCloser, error) {
	hosts := []meshhosts.Host{}
	for _, h := range p.Hosts() {
		if !h.Self && h.Online {
			hosts = append(hosts, h)
		}
	}
	sort.SliceStable(hosts, func(i, j int) bool { return hosts[i].Role == "primary" && hosts[j].Role != "primary" })
	if len(hosts) == 0 {
		return nil, errors.New("没有在线的其他主机")
	}
	var last error
	for _, h := range hosts {
		resp, err := p.get(ctx, h, "/api/mesh/rustdesk/package/"+name)
		if err == nil {
			return resp.Body, nil
		}
		last = fmt.Errorf("%s: %w", h.Name, err)
	}
	return nil, last
}

// password asks a host for what to connect to its RustDesk with.
func (p RustDeskPeers) password(ctx context.Context, host string) (string, error) {
	hosts := p.Hosts()
	h, err := meshhosts.FindHost(hosts, host)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := p.get(ctx, h, "/api/mesh/rustdesk/password")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var r struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&r); err != nil {
		return "", err
	}
	if r.Password == "" {
		return "", errors.New("那台电脑的远程桌面组件还没设置好")
	}
	return r.Password, nil
}

type rustdeskHandler struct {
	p *Plugin
}

// Status handles GET …/rustdesk.
func (h *rustdeskHandler) Status(c *gin.Context) {
	c.JSON(http.StatusOK, h.p.installer().Status())
}

// Setup handles POST …/rustdesk {serve}. It waits for the owner to answer
// the system's administrator prompt, so it can take minutes.
func (h *rustdeskHandler) Setup(c *gin.Context) {
	var req struct {
		Serve bool `json:"serve"`
	}
	_ = c.ShouldBindJSON(&req)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Minute)
	defer cancel()
	in := h.p.installer()
	err := in.Setup(ctx, req.Serve)
	switch {
	case err == nil:
		c.JSON(http.StatusOK, in.Status())
	case errors.Is(err, rustdesk.ErrDeclined):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "declined"})
	default:
		logf("rustdesk: setup: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "setup_failed"})
	}
}

// Password handles GET …/rustdesk/password, for another host of the
// account about to connect here. Only while 远程桌面 is allowed.
func (h *rustdeskHandler) Password(c *gin.Context) {
	if !desktopAllowed() {
		c.JSON(http.StatusConflict, gin.H{"error": mesh.ErrDesktopNotAllowed.Error(), "code": "not_allowed"})
		return
	}
	pw := h.p.installer().Password()
	if pw == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "那台电脑的远程桌面组件还没设置好", "code": "not_set_up"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"password": pw})
}

func desktopAllowed() bool {
	g := mesh.Global()
	return g != nil && g.Settings().Desktop
}

// Package handles GET …/rustdesk/package/:name.
func (h *rustdeskHandler) Package(c *gin.Context) {
	path := h.p.installer().PackagePath(c.Param("name"))
	if path == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "这台主机没有这个安装包", "code": "not_found"})
		return
	}
	c.FileAttachment(path, c.Param("name"))
}

// desktop handles GET …/desktop: may the other hosts see this computer's
// screen, and is RustDesk running for them.
func (p *Plugin) desktop(c *gin.Context) {
	g := meshManager(c)
	if g == nil {
		return
	}
	c.JSON(http.StatusOK, g.Desktop())
}

// openDesktop handles POST …/desktop {host}: another host's RustDesk on a
// 127.0.0.1 port of this computer, with the password rwc set on it
// there and RustDesk here to open it with.
func (p *Plugin) openDesktop(c *gin.Context) {
	g := meshManager(c)
	if g == nil {
		return
	}
	var req struct {
		Host string `json:"host"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Host == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "bad_request"})
		return
	}
	s, err := g.OpenDesktop(c.Request.Context(), req.Host)
	if err == nil {
		if st := p.installer().Status(); st.Installed {
			s.Viewer = st.Path
		}
		var pw string
		pw, err = MeshRustDeskPeers(p.core.AccessToken).password(c.Request.Context(), s.Host)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "拿不到那台电脑的远程桌面密码：" + err.Error(), "code": "no_password"})
			return
		}
		s.Password = pw
	}
	switch {
	case err == nil:
		c.JSON(http.StatusOK, s)
	case errors.Is(err, mesh.ErrNoSuchHost):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "not_found"})
	case errors.Is(err, mesh.ErrDesktopNotAllowed):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "not_allowed"})
	case errors.Is(err, mesh.ErrDesktopOff):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "desktop_off"})
	case errors.Is(err, mesh.ErrOff), errors.Is(err, mesh.ErrDesktopOffline):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "offline"})
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "code": "unreachable"})
	}
}
