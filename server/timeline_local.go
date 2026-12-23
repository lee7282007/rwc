//go:build !lite

package main

import (
	"context"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/timeline"
)

// The 人物 page's WeChat suggestions read the timeline through
// faces.TimelineFacts (contract §6.7.10); timeline never imports faces.
var _ faces.TimelineFacts = (*timeline.Service)(nil)

// timelineRuntime is the running 时间线: its index, the runner and the snapshot.
type timelineRuntime struct {
	idx      *timeline.Index
	svc      *timeline.Service
	runner   *timeline.Runner
	snapshot *sqlitesnap.Snapshotter
	// deleted is set once the face index is deleted in this process (D11).
	deleted *atomic.Bool
	stop    func()
}

// timelineSnapshotInterval: the index is copied to the data drive at most
// every 10 minutes, and only when it changed (spec §3.5), except right after
// 人物识别 is turned off (PeopleOff → Soon).
const timelineSnapshotInterval = 10 * time.Minute

// timelineSnapshotPath is <data>/ai-index/timeline_index.db.
func timelineSnapshotPath(dataDir string) string {
	return filepath.Join(dataDir, storage.AIIndexDirName, timeline.IndexFile)
}

// startTimeline opens the index and starts the runner and the snapshot. It
// never blocks startup; a failure is logged ("timeline: index off: %v") and returns nil.
func startTimeline(ctx context.Context, cfg *config.Config, db *database.DB, users *personal.Store,
	lib *libraryRuntime, faceRT facesSource, wc *wechatHolder) *timelineRuntime {
	idx, err := timeline.Open(cfg.StateDir())
	if err != nil {
		log.Printf("timeline: index off: %v", err)
		return nil
	}
	// Interfaces are left nil (never a typed nil) when their piece is missing.
	c := timeline.Config{Index: idx, Owner: cfg.UserID, Home: cfg.HomeLocation, DB: db, Users: users,
		Wechat: timelineWechat(cfg, wc)}
	deleted := &atomic.Bool{}
	// 人物识别 is read at each call: it is a plugin, switched while the
	// timeline runs.
	if faceRT != nil {
		c.People = facesPeople{src: faceRT, deleted: deleted}
	}
	c.Places, c.Text = timelineLibrary(lib)
	b := timeline.NewBuilder(c)
	snapshot := sqlitesnap.NewStaged(idx.DB(), cfg.DataDir, timelineSnapshotPath(cfg.DataDir),
		mainDBSnapshotStageDir(cfg.StateDir()), timelineSnapshotInterval)
	runner := timelineLoop{Runner: timeline.NewRunner(b, c, snapshot.Soon), done: make(chan struct{})}
	c.Kick = runner.ZoneMaybeChanged
	svc := timeline.NewService(c)

	// What changes the photo side (D10), and 人物识别 turned off (D11).
	db.SetOnLibraryChange(runner.PhotosChanged)
	if users != nil {
		users.AddOnPeopleChange(runner.PhotosChanged)
		users.SetOnEventsChange(runner.PhotosChanged)
	}
	if fs := facesNow(faceRT).service(); fs != nil {
		fs.SetOnIndexDeleted(func() {
			deleted.Store(true)
			runner.PeopleOff()
		})
	}

	ctx, cancel := context.WithCancel(ctx)
	snapDone := make(chan struct{})
	// 人物 ↔ 微信 suggestions read the timeline's facts (photos sent in
	// chats, private chat days and totals) once its first build is ready.
	if fs := facesNow(faceRT).service(); fs != nil {
		fs.SetTimeline(svc)
	}
	go runner.Run(ctx)
	go func() {
		defer close(snapDone)
		snapshot.Run(ctx, time.Minute)
	}()
	log.Printf("timeline: on")
	return &timelineRuntime{idx: idx, svc: svc, runner: runner.Runner, snapshot: snapshot, deleted: deleted, stop: sync.OnceFunc(func() {
		cancel()
		<-runner.done
		<-snapDone
		idx.Close()
	})}
}

// timelineLoop is the Runner with a done channel that closes when Run
// returns, so Stop closes the index only after the Runner let go of it.
type timelineLoop struct {
	*timeline.Runner
	done chan struct{}
}

func (l timelineLoop) Run(ctx context.Context) {
	defer close(l.done)
	l.Runner.Run(ctx)
}

// Stop is safe on a nil runtime and more than once: it stops the runner (a
// build stops between months and resumes at the next start) and the
// snapshot, then closes the index.
func (r *timelineRuntime) Stop() {
	if r != nil && r.stop != nil {
		r.stop()
	}
}

// service is nil on a nil runtime.
func (r *timelineRuntime) service() *timeline.Service {
	if r == nil {
		return nil
	}
	return r.svc
}

// tools is the timeline as MCP and /library/status see it: a nil interface,
// never a typed nil, when the timeline did not start.
func (r *timelineRuntime) tools() mcp.Timeline {
	if svc := r.service(); svc != nil {
		return svc
	}
	return nil
}

// facesPeople adapts the faces service (D11): src's of the moment, or svc.
type facesPeople struct {
	src     facesSource
	svc     *faces.Service
	deleted *atomic.Bool
}

func (p facesPeople) service() *faces.Service {
	if p.src != nil {
		return facesNow(p.src).service()
	}
	return p.svc
}

func (p facesPeople) NamedPeopleByPhoto(owner string) (map[string][]string, error) {
	svc := p.service()
	if svc == nil {
		return nil, nil
	}
	return svc.NamedPeopleByPhoto(owner)
}

// PeopleProgress: Available while a faces service is up, its index was not
// deleted in this process, and the switch is on or a grouping is kept (an
// index left readable with the switch off, D11). Off with no grouping is a
// deleted index after the restart that follows DeleteIndex (the switch is
// saved off), or a switch turned off before the first grouping finished:
// nobody can be named and nothing is in progress. Enabled, Ready (a first
// grouping ran), Done and Total come from its Status.
func (p facesPeople) PeopleProgress() timeline.PeopleProgress {
	svc := p.service()
	if svc == nil || (p.deleted != nil && p.deleted.Load()) {
		return timeline.PeopleProgress{}
	}
	st := svc.Status()
	if !st.Enabled && !st.Clustered {
		return timeline.PeopleProgress{}
	}
	return timeline.PeopleProgress{Available: true, Enabled: st.Enabled, Ready: st.Clustered, Done: st.Done, Total: st.Total}
}

// timelineWechat reads the WeChat holder at each call: On = its plugin is
// on, Starting = h.starting(), Store = h.get()'s store (nil-safe),
// LastRunAt = its syncer's Status().LastRunAt. A nil holder gives On false.
func timelineWechat(_ *config.Config, h *wechatHolder) func() timeline.WechatState {
	return func() timeline.WechatState {
		if h == nil {
			return timeline.WechatState{}
		}
		st := timeline.WechatState{On: h.enabled(), Starting: h.starting()}
		if wc := h.get(); wc != nil {
			st.Store = wc.store
			if wc.syncer != nil {
				st.LastRunAt = wc.syncer.Status().LastRunAt
			}
		}
		return st
	}
}

// withTimelineStatus adds "timeline" (timeline.Status) to a /library/status payload; t nil leaves it out.
func withTimelineStatus(payload map[string]any, t mcp.Timeline) map[string]any {
	if t != nil {
		payload["timeline"] = t.Status()
	}
	return payload
}

// timelineLibrary is the photo library as the timeline reads it: place
// names and picture text. Without a library runtime both are nil
// interfaces, never a typed nil (contract §6.8).
func timelineLibrary(lib *libraryRuntime) (timeline.PlaceSource, timeline.TextSource) {
	ls := lib.service()
	if ls == nil {
		return nil, nil
	}
	return ls, ls
}
