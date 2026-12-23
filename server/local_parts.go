//go:build !lite

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcribe"
	"github.com/lee7282007/rwc/server/wechat"
)

// localParts are 人物识别, 微信聊天记录, 时间线 and the MCP server: each a
// plugin since 核心与插件分层 step 5 (2026-11-20), started and stopped while
// the node runs. Their engines stay in the core packages for now; the
// plugins get their life from here (pluginhost.Hooks). The 人物 page, the
// MCP tools and the timeline find them through here at each request, so a
// part switched off or on is seen at once.
type localParts struct {
	cfg         *config.Config
	db          *database.DB
	store       *storage.Storage
	users       *personal.Store
	lib         *libraryRuntime
	transcriber *transcribe.Worker

	mu     sync.Mutex // 人物识别 and 时间线, which are linked to each other
	faces  facesHolder
	tl     atomic.Pointer[timelineRuntime]
	wmu    sync.Mutex
	wechat *wechatHolder
	// docs is the 文档区, for 文档检索 (set by main; nil in tests).
	docs *documents.Store
}

func newLocalParts(cfg *config.Config, db *database.DB, store *storage.Storage, users *personal.Store, transcriber *transcribe.Worker) *localParts {
	h := &wechatHolder{}
	h.off.Store(true) // until its plugin starts
	h.done.Store(true)
	return &localParts{cfg: cfg, db: db, store: store, users: users, transcriber: transcriber, wechat: h}
}

// facesSource is the 人物识别 runtime as its readers see it: a holder that
// the plugin swaps, or (in tests) one runtime.
type facesSource interface {
	get() *facesRuntime
}

// get makes a runtime its own source; nil-safe.
func (r *facesRuntime) get() *facesRuntime { return r }

// facesHolder is the 人物识别 runtime of the moment, nil while none runs.
type facesHolder struct{ p atomic.Pointer[facesRuntime] }

func (h *facesHolder) get() *facesRuntime {
	if h == nil {
		return nil
	}
	return h.p.Load()
}

// facesNow is src's runtime, nil when src is nil or none runs.
func facesNow(src facesSource) *facesRuntime {
	if src == nil {
		return nil
	}
	return src.get()
}

// people and timelineTools answer the MCP tools at request time.
func (p *localParts) people() mcp.People          { return p.faces.get().tools() }
func (p *localParts) timelineTools() mcp.Timeline { return p.tl.Load().tools() }

// timelineOf is the timeline an MCP Media answers with now.
func timelineOf(m mcp.Media) mcp.Timeline {
	if m.TimelineNow != nil {
		return m.TimelineNow()
	}
	return m.Timeline
}

// --- 人物识别

// restartFaces opens 人物识别 again as its switch now says: on, it
// recognizes; off, what it found stays readable and nothing new is looked
// at (D11).
func (p *localParts) restartFaces() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.faces.p.Swap(nil).Stop()
	p.faces.p.Store(startFaces(context.Background(), p.cfg, p.db, p.store, p.users, p.lib, wechatStoreOf(p.wechat)))
	p.linkLocked()
}

func (p *localParts) stopFaces() {
	p.mu.Lock()
	defer p.mu.Unlock()
	rt := p.faces.p.Swap(nil)
	p.linkLocked()
	rt.Stop()
}

func (p *localParts) facesHooks() pluginhost.Hooks {
	return pluginhost.Hooks{
		Start: func(context.Context) error {
			if svc := p.faces.get().service(); svc != nil && svc.Status().Enabled {
				return nil // opened on at the node's start
			}
			p.restartFaces()
			return nil
		},
		Stop: func(context.Context) error {
			if p.cfg.FaceRecognitionEnabled() {
				// Still switched on: the node is stopping.
				p.stopFaces()
				return nil
			}
			p.restartFaces()
			return nil
		},
		Health: func() pluginhost.Health {
			svc := p.faces.get().service()
			if svc == nil {
				return pluginhost.Health{Status: "degraded", Detail: "人脸索引打不开，详见节点日志"}
			}
			st := svc.Status()
			switch {
			case len(st.Waiting) > 0:
				return pluginhost.Health{Status: "degraded", Detail: strings.Join(st.Waiting, "；")}
			case st.Total > 0:
				return pluginhost.Health{Status: "ok", Detail: fmt.Sprintf("看过 %d / %d 张照片", st.Done, st.Total)}
			}
			return pluginhost.Health{Status: "ok", Detail: "在运行"}
		},
	}
}

// --- 时间线

func (p *localParts) startTimeline() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tl.Load() != nil {
		return nil
	}
	rt := startTimeline(context.Background(), p.cfg, p.db, p.users, p.lib, &p.faces, p.wechat)
	if rt == nil {
		return errors.New("时间线索引打不开，详见节点日志")
	}
	p.tl.Store(rt)
	p.linkLocked()
	return nil
}

func (p *localParts) stopTimeline() {
	p.mu.Lock()
	defer p.mu.Unlock()
	rt := p.tl.Swap(nil)
	if rt == nil {
		return
	}
	p.linkLocked()
	p.db.SetOnLibraryChange(nil)
	if p.users != nil {
		p.users.SetOnEventsChange(nil)
	}
	rt.Stop()
}

// linkLocked ties 人物识别 to the timeline when both run: its WeChat
// suggestions read the timeline, and a deleted face index tells the
// timeline. Either may have started again since.
func (p *localParts) linkLocked() {
	fs := p.faces.get().service()
	if fs == nil {
		return
	}
	rt := p.tl.Load()
	if rt == nil {
		fs.SetTimeline(nil)
		fs.SetOnIndexDeleted(nil)
		return
	}
	fs.SetTimeline(rt.svc)
	fs.SetOnIndexDeleted(func() {
		rt.deleted.Store(true)
		rt.runner.PeopleOff()
	})
}

func (p *localParts) timelineHooks() pluginhost.Hooks {
	return pluginhost.Hooks{
		Start: func(context.Context) error { return p.startTimeline() },
		Stop:  func(context.Context) error { p.stopTimeline(); return nil },
		Health: func() pluginhost.Health {
			if p.tl.Load() == nil {
				return pluginhost.Health{Status: "degraded", Detail: "时间线索引打不开，详见节点日志"}
			}
			return pluginhost.Health{Status: "ok", Detail: "在运行"}
		},
	}
}

// --- 微信聊天记录

// startWechat starts WeChat on its own goroutine: reading WeChat's folder
// may first wait for the owner to allow it in a macOS prompt.
func (p *localParts) startWechat() {
	h := p.wechat
	p.wmu.Lock()
	if !h.off.Load() {
		p.wmu.Unlock()
		return // running or starting
	}
	gen := h.gen.Add(1)
	h.done.Store(false)
	h.off.Store(false)
	p.wmu.Unlock()
	go func() {
		wc := startWechat(context.Background(), p.cfg, libraryQueueLen(p.transcriber))
		p.wmu.Lock()
		defer p.wmu.Unlock()
		if h.gen.Load() != gen || h.off.Load() {
			wc.Stop() // switched off while it started
			return
		}
		h.set(wc)
	}()
}

func (p *localParts) stopWechat() {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	h := p.wechat
	h.gen.Add(1)
	h.off.Store(true)
	h.wc.Swap(nil).Stop()
	h.done.Store(true)
}

func (p *localParts) wechatHooks() pluginhost.Hooks {
	return pluginhost.Hooks{
		Start: func(context.Context) error { p.startWechat(); return nil },
		Stop:  func(context.Context) error { p.stopWechat(); return nil },
		Health: func() pluginhost.Health {
			switch {
			case p.wechat.starting():
				return pluginhost.Health{Status: "ok", Detail: "正在启动：电脑上如果弹出系统授权框，请点「允许」"}
			case p.wechat.get() == nil:
				return pluginhost.Health{Status: "degraded", Detail: "没找到这台电脑的微信数据，或者打不开，详见节点日志"}
			}
			return pluginhost.Health{Status: "ok", Detail: "在运行"}
		},
	}
}

// --- AI 工具接口（MCP）

// mcpOff is the MCP plugin switched off: /mcp then answers 503.
var mcpOff atomic.Bool

func (p *localParts) mcpHooks() pluginhost.Hooks {
	return pluginhost.Hooks{
		Start: func(context.Context) error { mcpOff.Store(false); return nil },
		Stop:  func(context.Context) error { mcpOff.Store(true); return nil },
		Health: func() pluginhost.Health {
			return pluginhost.Health{Status: "ok", Detail: fmt.Sprintf("AI 工具连 127.0.0.1:%d/mcp", wechat.LocalPort)}
		},
	}
}

// mcpGate answers for the MCP server while its plugin is off.
func mcpGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mcpOff.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{
				"code": -32000, "message": "rwc 的「AI 工具接口（MCP）」插件关着：在桌面端「设置 › 插件」里打开"}})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- 人物 page routes

// peopleRoutes serves the 人物 page from whichever 人物识别 runtime runs
// now, and 404 while none does (as before, when the routes were left out).
type peopleRoutes struct {
	src facesSource
	mu  sync.Mutex
	rt  *facesRuntime
	mux *http.ServeMux
}

func addPeopleRoutesFor(mux *http.ServeMux, src facesSource) {
	pr := &peopleRoutes{src: src}
	mux.Handle("/people", pr)
	mux.Handle("/people/", pr)
	mux.Handle("/faces/", pr)
}

func (pr *peopleRoutes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt := facesNow(pr.src)
	if rt.service() == nil {
		http.NotFound(w, r)
		return
	}
	pr.mu.Lock()
	if pr.rt != rt {
		pr.rt, pr.mux = rt, http.NewServeMux()
		addPeopleRoutes(pr.mux, rt)
	}
	m := pr.mux
	pr.mu.Unlock()
	m.ServeHTTP(w, r)
}

// stopAll takes every part down, for the node's shutdown; safe twice.
func (p *localParts) stopAll() {
	p.stopWechat()
	p.stopTimeline()
	p.stopFaces()
}

// seedSwitch gives a plugin that was a setting before (人物识别, 微信) that
// setting as its switch, the first time.
func seedSwitch(cfg *config.Config, id string, on bool) {
	if _, ok := cfg.Plugins[id]; ok {
		return
	}
	cfg.SetPluginEnabled(id, on)
	log.Printf("plugins: %s switch from the old setting: %v", id, on)
}
