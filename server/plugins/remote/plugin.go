// Package remote is the 远程桌面与终端 plugin: RustDesk, set up by rwc,
// to see and work another host of the account, and the phone's terminal
// on any host of 主机互联. It is the first plugin moved out of the core
// (rwc 核心与插件分层, step 2, 2026-11-18).
//
// Its routes are under /api/x/remote/, and at the addresses the desktop
// and the phone have always used (/api/mesh/rustdesk…, /api/mesh/desktop,
// /api/terminal/ws), so neither has to change. Switched off, 主机互联 stops
// offering this computer's RustDesk port, nobody's screen is opened from
// here, and every one of those routes answers plugin_off.
package remote

import (
	"context"
	"net/http"
	"path/filepath"
	"runtime"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/mesh"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/plugins/remote/rustdesk"
)

// Plugin is 远程桌面与终端.
type Plugin struct {
	core pluginhost.Core
}

// New is the plugin, reaching the core through core.
func New(core pluginhost.Core) *Plugin { return &Plugin{core: core} }

func (p *Plugin) ID() string { return "remote" }

func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Name:        "远程桌面与终端",
		Description: "像 ToDesk 一样，用 RustDesk 看到并操作账号里的其他电脑；手机上也能打开它们的终端",
		Permissions: []string{"mesh:dial", "mesh:expose", "exec", "admin", "network:github.com"},
		DefaultOn:   true,
	}
}

// local and owner guard a route: the desktop app on this computer; that or
// the owner's own credential.
func (p *Plugin) local(c *gin.Context) { p.core.LocalOnly()(c) }
func (p *Plugin) owner(c *gin.Context) { p.core.OwnerOnly()(c) }

func (p *Plugin) Routes(g *gin.RouterGroup) { p.mount(g, "/rustdesk", "/desktop", "/terminal/ws") }

// LegacyRoutes are the addresses from before it was a plugin.
func (p *Plugin) LegacyRoutes(api *gin.RouterGroup) {
	p.mount(api, "/mesh/rustdesk", "/mesh/desktop", "/terminal/ws")
}

func (p *Plugin) mount(g *gin.RouterGroup, rd, desktop, terminal string) {
	h := &rustdeskHandler{p: p}
	g.GET(rd, p.local, h.Status)
	g.POST(rd, p.local, h.Setup)
	g.GET(rd+"/password", p.owner, h.Password)
	g.GET(rd+"/package/:name", p.owner, h.Package)
	g.GET(desktop, p.local, p.desktop)
	g.POST(desktop, p.local, p.openDesktop)
	g.GET(terminal, p.owner, NewTerminalHandler().Connect)
}

// PeerRoutes is the part another host needs to open this computer's screen:
// the password and the installer files, owner only. A server with the AI
// off serves just these (no terminal, no setup).
func (p *Plugin) PeerRoutes(api *gin.RouterGroup) {
	h := &rustdeskHandler{p: p}
	api.GET("/mesh/rustdesk/password", p.owner, h.Password)
	api.GET("/mesh/rustdesk/package/:name", p.owner, h.Package)
}

// Start lets 主机互联 offer this computer's RustDesk port again, when the
// owner allows it.
func (p *Plugin) Start(context.Context, pluginhost.Core) error {
	mesh.SetDesktopAvailable(true)
	return nil
}

// Stop withdraws the port. RustDesk itself stays installed: switching the
// plugin back on needs no administrator prompt.
func (p *Plugin) Stop(context.Context) error {
	mesh.SetDesktopAvailable(false)
	return nil
}

func (p *Plugin) Health() pluginhost.Health {
	st := p.installer().Status()
	switch {
	case !st.Installed:
		return pluginhost.Health{Status: "ok", Detail: "这台电脑还没装 RustDesk"}
	case st.Serving && !st.Listening:
		return pluginhost.Health{Status: "degraded", Detail: "RustDesk 装好了，但没有在运行"}
	case st.Serving:
		return pluginhost.Health{Status: "ok", Detail: "RustDesk " + st.Version + " 在运行"}
	}
	return pluginhost.Health{Status: "ok", Detail: "RustDesk " + st.Version + " 已装好"}
}

// installer is RustDesk on this computer. Its folder stays where it was
// before the plugin (<state>/rustdesk): the password the other hosts
// connect with lives there.
func (p *Plugin) installer() *rustdesk.Installer {
	return Installer(p.core.StateDir(), MeshRustDeskPeers(p.core.AccessToken))
}

// Installer is RustDesk on this computer, its release files fetched from
// the other hosts through peers when they have them. `rwc-server
// mesh desktop setup` uses it too.
func Installer(stateDir string, peers RustDeskPeers) *rustdesk.Installer {
	return &rustdesk.Installer{
		Dir:     filepath.Join(stateDir, "rustdesk"),
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Fetch:   peers.fetch,
		Bundled: rustdesk.BundledApp(runtime.GOOS),
		Run:     rustdesk.Elevated(runtime.GOOS),
		Logf:    logf,
	}
}

func meshManager(c *gin.Context) *mesh.Manager {
	g := mesh.Global()
	if g == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "主机互联还没准备好", "code": "not_ready"})
	}
	return g
}
