// Package pluginhost runs rwc's built-in plugins: everything that is
// not backup (远程桌面, 调度助手, 电脑上的 AI, 人物识别, 时间线 …), each of
// which the owner can switch off in 设置 › 插件 without restarting the node.
//
// The design (rwc 核心与插件分层, 2026-11-18): the core backs up and
// restores, and never depends on a plugin. A plugin reaches the core only
// through Core, mounts its routes under /api/x/<id>/, and a plugin that
// panics or fails to start marks only itself failed: the node and every
// backup keep running. Switched off, a plugin is not started and its routes
// answer 404 plugin_off.
//
// Third-party plugins are never built in; they run as external processes
// or pages (package plugin, package apps).
package pluginhost

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Plugin is one built-in plugin.
type Plugin interface {
	// ID names it in routes and settings: "rustdesk", "dispatch" …
	ID() string
	Manifest() Manifest
	// Routes mounts its routes on g, which is /api/x/<id>. They are mounted
	// once, at start, whether it is on or not; the host answers for it
	// while it is off. "enabled" is the host's own.
	Routes(g *gin.RouterGroup)
	// Start brings it up. Work that lasts runs on goroutines tied to ctx,
	// which ends when it is switched off or the node stops.
	Start(ctx context.Context, core Core) error
	// Stop takes it down; ctx bounds how long it may take.
	Stop(ctx context.Context) error
	// Health is how it is doing while it runs.
	Health() Health
}

// LegacyRouter is a plugin that also answers at the addresses it had
// before it was one, so the apps that call them need not change.
// LegacyRoutes gets the /api group; the host guards those routes as it
// does the plugin's own.
type LegacyRouter interface {
	LegacyRoutes(api *gin.RouterGroup)
}

// Manifest describes a plugin to the owner.
type Manifest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"` // see the design's 权限 table
	DefaultOn   bool     `json:"default_on"`
	Platforms   []string `json:"platforms,omitempty"` // GOOS values; empty = all
}

// Health is a plugin's word on itself.
type Health struct {
	Status string `json:"status"` // ok, degraded, failed
	Detail string `json:"detail,omitempty"`
}

// Core is all of the core a plugin is given: no database handle, no data
// folder path. It grows as plugins move here and need more, always as
// narrow calls (see the design's 核心公开给插件的接口).
type Core interface {
	Logf(format string, args ...any)
	// StorageState is the data drive's state: ok, missing, stuck …
	StorageState() string
	// DataDir is the plugin's own folder on this computer's disk, made on
	// first use.
	DataDir(id string) (string, error)
	// StateDir is the node's state folder, for a plugin whose files were
	// there before it was one (远程桌面's RustDesk password).
	StateDir() string
	// AccessToken is the account's login, for calls to its other hosts.
	AccessToken() string
	// LocalOnly admits only the desktop app on this computer; OwnerOnly
	// also admits the owner's own credential.
	LocalOnly() gin.HandlerFunc
	OwnerOnly() gin.HandlerFunc
}

// Settings keeps the switches.
type Settings interface {
	PluginEnabled(id string, def bool) bool
	SetPluginEnabled(id string, on bool)
	Save() error
}

// States of a plugin in the host.
const (
	StateOff         = "off"
	StateStarting    = "starting"
	StateRunning     = "running"
	StateFailed      = "failed"
	StateUnsupported = "unsupported"
)

// StopTimeout bounds one Stop.
var StopTimeout = 15 * time.Second

type entry struct {
	p      Plugin
	man    Manifest
	state  string
	reason string
	cancel context.CancelFunc
	gen    int // bumped on every start and stop, so a late start is dropped
}

// Host holds the built-in plugins.
type Host struct {
	settings Settings
	core     Core
	goos     string

	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	sources []Source
}

// New is a host whose switches live in settings.
func New(settings Settings, core Core) *Host {
	return &Host{settings: settings, core: core, goos: runtime.GOOS, entries: map[string]*entry{}}
}

// Register adds p. Call it before Mount and Start.
func (h *Host) Register(p Plugin) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := p.ID()
	if _, dup := h.entries[id]; dup {
		panic("pluginhost: two plugins named " + id)
	}
	e := &entry{p: p, man: p.Manifest(), state: StateOff}
	if !supported(e.man, h.goos) {
		e.state = StateUnsupported
	}
	h.entries[id] = e
	h.order = append(h.order, id)
}

func supported(m Manifest, goos string) bool {
	if len(m.Platforms) == 0 {
		return true
	}
	for _, p := range m.Platforms {
		if p == goos {
			return true
		}
	}
	return false
}

func (h *Host) logf(format string, args ...any) {
	if h.core != nil {
		h.core.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Mount puts the list, the switches and every plugin's routes on api.
// local guards the switches: only the desktop app on this computer turns a
// plugin on or off.
func (h *Host) Mount(api *gin.RouterGroup, local gin.HandlerFunc) {
	// The list says what this computer runs and how each is doing: the
	// desktop app on it only, like the switches.
	api.GET("/x", local, h.list)
	h.mu.Lock()
	ids := append([]string(nil), h.order...)
	h.mu.Unlock()
	for _, id := range ids {
		id := id
		api.PUT("/x/"+id+"/enabled", local, func(c *gin.Context) { h.putEnabled(c, id) })
		g := api.Group("/x/"+id, h.gate(id), h.guard(id))
		p := h.entries[id].p
		p.Routes(g)
		if lr, ok := p.(LegacyRouter); ok {
			lr.LegacyRoutes(api.Group("", h.gate(id), h.guard(id)))
		}
	}
}

// StartAll starts every plugin that is on, each on its own goroutine: a
// slow one does not hold the node's start.
func (h *Host) StartAll() {
	h.mu.Lock()
	var on []string
	for _, id := range h.order {
		e := h.entries[id]
		if e.state != StateUnsupported && h.settings.PluginEnabled(id, e.man.DefaultOn) {
			on = append(on, id)
		}
	}
	h.mu.Unlock()
	for _, id := range on {
		go h.start(id)
	}
}

// StopAll stops every running plugin, for the node's shutdown.
func (h *Host) StopAll() {
	h.mu.Lock()
	ids := append([]string(nil), h.order...)
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) { defer wg.Done(); h.stop(id, StateOff, "") }(id)
	}
	wg.Wait()
}

func (h *Host) start(id string) {
	h.mu.Lock()
	e := h.entries[id]
	if e == nil || e.state == StateRunning || e.state == StateStarting || e.state == StateUnsupported {
		h.mu.Unlock()
		return
	}
	e.gen++
	gen := e.gen
	ctx, cancel := context.WithCancel(context.Background())
	e.state, e.reason, e.cancel = StateStarting, "", cancel
	h.mu.Unlock()

	err := safely(func() error { return e.p.Start(ctx, h.core) })

	h.mu.Lock()
	defer h.mu.Unlock()
	if e.gen != gen { // switched off while starting
		return
	}
	if err != nil {
		cancel()
		e.state, e.reason, e.cancel = StateFailed, "启动失败："+err.Error(), nil
		h.logf("plugin %s: start: %v", id, err)
		return
	}
	e.state = StateRunning
	h.logf("plugin %s: running", id)
}

// stop takes id down and leaves it in state with reason.
func (h *Host) stop(id, state, reason string) {
	h.mu.Lock()
	e := h.entries[id]
	if e == nil || e.state == StateUnsupported {
		h.mu.Unlock()
		return
	}
	was := e.state
	e.gen++
	cancel := e.cancel
	e.state, e.reason, e.cancel = state, reason, nil
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if was != StateRunning && was != StateStarting {
		return
	}
	ctx, done := context.WithTimeout(context.Background(), StopTimeout)
	defer done()
	if err := safely(func() error { return e.p.Stop(ctx) }); err != nil {
		h.logf("plugin %s: stop: %v", id, err)
	}
}

// safely runs f, turning a panic into an error.
func safely(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("出错退出：%v", r)
		}
	}()
	return f()
}

// gate answers for a plugin that is not running.
func (h *Host) gate(id string) gin.HandlerFunc {
	return func(c *gin.Context) {
		h.mu.Lock()
		e := h.entries[id]
		state, reason, name := e.state, e.reason, e.man.Name
		h.mu.Unlock()
		switch state {
		case StateRunning:
			c.Next()
		case StateFailed:
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "插件「" + name + "」出错停了：" + reason, "code": "plugin_failed"})
		case StateStarting:
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "插件「" + name + "」正在启动", "code": "plugin_starting"})
		default:
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "插件「" + name + "」没有打开：到电脑上 rwc 的「设置 › 插件」里打开", "code": "plugin_off"})
		}
	}
}

// guard keeps a panic in a plugin's handler inside the plugin: it answers
// 500 and marks the plugin failed, which also stops it.
func (h *Host) guard(id string) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				h.logf("plugin %s: panic in %s %s: %v", id, c.Request.Method, c.Request.URL.Path, r)
				if !c.Writer.Written() {
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "插件出错了，已经停下", "code": "plugin_failed"})
				}
				go h.stop(id, StateFailed, fmt.Sprintf("出错退出：%v", r))
			}
		}()
		c.Next()
	}
}

// Info is one plugin as the desktop lists it.
type Info struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // KindBuiltin, KindProcess or KindWeb
	Manifest
	Version string `json:"version,omitempty"`
	Enabled bool   `json:"enabled"`
	// Switchable: PUT /api/x/<id>/enabled works on it (built-in ones only).
	Switchable bool    `json:"switchable"`
	State      string  `json:"state"`
	Reason     string  `json:"reason,omitempty"`
	Health     *Health `json:"health,omitempty"`
}

// List is every plugin, in the order they were registered.
func (h *Host) List() []Info {
	h.mu.Lock()
	out := make([]Info, 0, len(h.order))
	var running []int
	for _, id := range h.order {
		e := h.entries[id]
		out = append(out, Info{
			ID:         id,
			Kind:       KindBuiltin,
			Manifest:   e.man,
			Enabled:    e.state != StateUnsupported && h.settings.PluginEnabled(id, e.man.DefaultOn),
			Switchable: e.state != StateUnsupported,
			State:      e.state,
			Reason:     e.reason,
		})
		if e.state == StateRunning {
			running = append(running, len(out)-1)
		}
	}
	h.mu.Unlock()
	for _, i := range running {
		p := h.entries[out[i].ID].p
		var hl Health
		if err := safely(func() error { hl = p.Health(); return nil }); err != nil {
			hl = Health{Status: "failed", Detail: err.Error()}
		}
		out[i].Health = &hl
	}
	h.mu.Lock()
	sources := append([]Source(nil), h.sources...)
	h.mu.Unlock()
	for _, s := range sources {
		var more []Info
		if err := safely(func() error { more = s.List(); return nil }); err != nil {
			h.core.Logf("plugins: a plugin source failed: %v", err)
			continue
		}
		out = append(out, more...)
	}
	return out
}

// AddSource lists another kind of plugin after the built-in ones.
func (h *Host) AddSource(s Source) {
	h.mu.Lock()
	h.sources = append(h.sources, s)
	h.mu.Unlock()
}

// SetEnabled switches id on or off, saves the switch, and starts or stops it.
func (h *Host) SetEnabled(id string, on bool) error {
	h.mu.Lock()
	e := h.entries[id]
	h.mu.Unlock()
	if e == nil {
		return fmt.Errorf("没有插件 %s", id)
	}
	if e.state == StateUnsupported {
		return fmt.Errorf("插件「%s」不能在这台电脑上用", e.man.Name)
	}
	h.settings.SetPluginEnabled(id, on)
	if err := h.settings.Save(); err != nil {
		return err
	}
	if on {
		go h.start(id)
	} else {
		h.stop(id, StateOff, "")
	}
	return nil
}

func (h *Host) list(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"plugins": h.List()})
}

func (h *Host) putEnabled(c *gin.Context, id string) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "要写 enabled"})
		return
	}
	if err := h.SetEnabled(id, *req.Enabled); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	for _, i := range h.List() {
		if i.ID == id {
			c.JSON(http.StatusOK, i)
			return
		}
	}
}

// IDs is every registered plugin's id, sorted, for tests and logs.
func (h *Host) IDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := append([]string(nil), h.order...)
	sort.Strings(ids)
	return ids
}

var (
	globalMu sync.RWMutex
	global   *Host
)

// SetGlobal makes h the node's host; nil clears it.
func SetGlobal(h *Host) {
	globalMu.Lock()
	global = h
	globalMu.Unlock()
}

// Global is the node's host, nil when there is none (a headless server).
func Global() *Host {
	globalMu.RLock()
	defer globalMu.RUnlock()
	return global
}
