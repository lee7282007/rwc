// Package ai is the 电脑上的 AI plugin (rwc 核心与插件分层, step 4,
// 2026-11-19): the Claude Code conversations on this computer, which the
// phone and the desktop start and steer; the 项目名册; each computer's
// Claude login and quota; moving a conversation to another host when the
// quota runs out.
//
// It keeps its own database in its plugin folder on this computer's disk.
// On its first start the conversations and settings are copied there from
// the node's rwc.db, which keeps its copy. Switched off, Claude Code
// processes it started are stopped and /api/agents answers plugin_off.
package ai

import (
	"context"
	"errors"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/pluginhost"
)

// Routes is the /api/agents API (api.AgentsRoutes): mounted once, handed
// each manager the plugin starts.
type Routes interface {
	Mount(api *gin.RouterGroup)
	Attach(m *agents.Manager)
}

// Store is the plugin's database.
type Store interface {
	agents.Store
	Close() error
}

// Options wire the plugin to the node.
type Options struct {
	Routes Routes
	// Open opens the plugin's database in dir, its plugin folder.
	Open func(dir string) (Store, error)
	// New starts the manager on it; agents.New with the real computer when nil.
	New func(agents.Store) *agents.Manager
}

// Plugin is 电脑上的 AI.
type Plugin struct {
	o  Options
	mu sync.Mutex
	m  *agents.Manager
	db Store
}

// New is the plugin; nothing runs until the host starts it.
func New(o Options) *Plugin {
	if o.New == nil {
		o.New = func(s agents.Store) *agents.Manager {
			return agents.New(s, agents.Options{Checkpoints: true, AutoTitle: true})
		}
	}
	return &Plugin{o: o}
}

func (p *Plugin) ID() string { return "agents" }

func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Name:        "电脑上的 AI",
		Description: "在手机和桌面端开、接着聊这台电脑上的 Claude Code，管项目名册和各台电脑的 Claude 额度；额度用完换一台电脑接着做",
		Permissions: []string{"exec", "read:documents", "mesh:dial"},
		DefaultOn:   true,
	}
}

func (p *Plugin) Routes(*gin.RouterGroup) {}

// LegacyRoutes are /api/agents, where the phone and the other hosts look.
func (p *Plugin) LegacyRoutes(api *gin.RouterGroup) {
	if p.o.Routes != nil {
		p.o.Routes.Mount(api)
	}
}

func (p *Plugin) Start(_ context.Context, core pluginhost.Core) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m != nil {
		return nil
	}
	if p.o.Open == nil || p.o.Routes == nil {
		return errors.New("没有接好")
	}
	dir, err := core.DataDir(p.ID())
	if err != nil {
		return err
	}
	db, err := p.o.Open(dir)
	if err != nil {
		return err
	}
	m := p.o.New(db)
	p.o.Routes.Attach(m)
	p.m, p.db = m, db
	return nil
}

// Stop stops the Claude Code processes it started and closes its database.
// The routes keep the stopped manager: the host answers for them while off.
func (p *Plugin) Stop(context.Context) error {
	p.mu.Lock()
	m, db := p.m, p.db
	p.m, p.db = nil, nil
	p.mu.Unlock()
	if m != nil {
		m.Close()
	}
	if db != nil {
		return db.Close()
	}
	return nil
}

func (p *Plugin) Health() pluginhost.Health { return pluginhost.Health{Status: "ok"} }
