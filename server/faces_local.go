//go:build !lite

package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/mcp"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
	"github.com/lee7282007/rwc/server/wechat"
)

// facesRuntime is the running 人物识别: the face index, its worker and its
// snapshot.
type facesRuntime struct {
	svc      *faces.Service
	snapshot *sqlitesnap.Snapshotter
	idx      *faces.Index
	ready    <-chan struct{} // closed when the restore phase is over
	stop     func()
}

// faceRestoreTick is how often the restore phase looks for the data drive (a var so tests can shorten it).
var faceRestoreTick = time.Minute

// faceGroupTick is how often the grouper checks its triggers (a var so tests can shorten it).
var faceGroupTick = time.Minute

// faceCheckRetry is how long a failed Engine.Check waits before it is tried again.
const faceCheckRetry = time.Hour

// faceSnapshotPath is the face index's copy on the data drive: <data>/ai-index/faces_index.db.
func faceSnapshotPath(dataDir string) string {
	return filepath.Join(dataDir, storage.AIIndexDirName, faces.IndexFile)
}

// faceDriveCopies are the face index's copies that deleting it removes: the
// data drive's, and the secondary backup's when one is set.
func faceDriveCopies(cfg *config.Config, store *storage.Storage) []string {
	copies := []string{faceSnapshotPath(cfg.DataDir)}
	if dir, _, _, _ := store.SecondaryStatus(); dir != "" {
		copies = append(copies, filepath.Join(dir, storage.AIIndexDirName, faces.IndexFile))
	}
	return copies
}

// wechatStoreOf is the WeChat store once WeChat has started; the func
// returns nil before then, after a failed start, and on a nil holder.
func wechatStoreOf(h *wechatHolder) func() *wechat.Store {
	return func() *wechat.Store {
		if wc := h.get(); wc != nil {
			return wc.store
		}
		return nil
	}
}

// startFaces opens the face index and starts what the switch and the tools
// allow. It never blocks startup; a failure is logged and returns nil.
func startFaces(ctx context.Context, cfg *config.Config, db *database.DB, store *storage.Storage,
	users *personal.Store, lib *libraryRuntime, wechatStore func() *wechat.Store) *facesRuntime {
	stateDir := cfg.StateDir()
	idx, err := faces.OpenIndex(stateDir)
	if err != nil {
		log.Printf("faces: face index off: %v", err)
		return nil
	}
	if err := idx.ResetFailedFaces(); err != nil {
		log.Printf("faces: reset failed face recognition: %v", err)
	}
	// Temporary helper inputs (contact avatars) live here; clear any left
	// over from a previous run.
	tmpDir := filepath.Join(stateDir, "faces-tmp")
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		log.Printf("faces: %v", err)
	}
	if entries, err := os.ReadDir(tmpDir); err == nil {
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(tmpDir, e.Name()))
		}
	}

	var waiting []string
	var engine faces.Engine
	if bin := vision.Find(); bin == "" {
		waiting = append(waiting, "缺少识别工具 rwc-vision")
	} else if model := vision.FaceModelPath(bin); model == "" {
		waiting = append(waiting, "缺少人脸模型 AuraFace-v1")
	} else {
		engine = faces.VisionEngine{Tool: vision.Tool{Bin: bin}, ModelPath: model}
	}

	runCtx, cancel := context.WithCancel(ctx)
	params, _ := grouping.ParamsFor(faces.ModelAuraFaceV1)
	enabled := cfg.FaceRecognitionEnabled()
	// Task 7: the user's people data, place names and WeChat contacts. An
	// interface is left nil (never a typed nil) when its piece is missing.
	var userStore faces.UserStore
	var pins faces.PinSource
	if users != nil {
		userStore, pins = users, faces.UsersPins{Users: users}
	}
	var places faces.PlaceNamer
	if libSvc := lib.service(); libSvc != nil {
		places = libSvc
	}
	grouper := faces.NewGrouper(faces.GrouperConfig{Index: idx, Library: db, Owner: cfg.UserID, Params: params,
		Space: faces.ModelAuraFaceV1, Home: cfg.HomeLocation, Workers: max(1, runtime.NumCPU()/2), Pins: pins})
	var worker *faces.Worker
	var aw *faces.AvatarWorker // contact avatars (Task 8); nil unless the worker runs
	if enabled && engine != nil {
		worker = faces.NewWorker(idx, db, store, engine)
		worker.SetAssigner(grouper)
		if users != nil {
			aw = faces.NewAvatarWorker(idx, users, engine, cfg.UserID, tmpDir)
		}
	}

	snapshot := sqlitesnap.NewStaged(idx.DB(), cfg.DataDir, faceSnapshotPath(cfg.DataDir), mainDBSnapshotStageDir(stateDir), time.Hour)
	snapCtx, snapCancel := context.WithCancel(runCtx)
	snapDone := make(chan struct{})
	stopSnap := sync.OnceFunc(func() { snapCancel(); <-snapDone })

	info := faces.DefaultInfo
	if engine != nil {
		info = engine.Info()
	}
	svc := faces.NewService(faces.ServiceConfig{
		Index:        idx,
		Library:      db,
		Files:        store,
		Owner:        cfg.UserID,
		Home:         cfg.HomeLocation,
		Info:         info,
		Enabled:      enabled,
		Waiting:      waiting,
		Worker:       worker,
		DriveCopies:  faceDriveCopies(cfg, store),
		StateDir:     stateDir,
		StopSnapshot: stopSnap,
		Grouper:      grouper,
		Avatars:      aw,
		Users:        userStore,
		Places:       places,
		Wechat:       wechatStore,
	})

	// The restore phase (switch on only): an empty index is filled from the
	// drive's copy before anything writes that copy or the index.
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		if enabled {
			restoreFaceIndex(runCtx, idx, cfg.DataDir, faceSnapshotPath(cfg.DataDir), tmpDir, faceRestoreTick)
		}
	}()
	go runFaceSnapshot(snapCtx, snapshot, ready, snapDone)
	if worker != nil {
		go func() {
			select {
			case <-ready:
			case <-runCtx.Done():
				return
			}
			for {
				err := engine.Check(runCtx)
				if err == nil {
					svc.SetEngineBroken(false)
					break
				}
				if runCtx.Err() != nil {
					return
				}
				log.Printf("faces: face recognizer unusable: %v", err)
				svc.SetEngineBroken(true)
				select {
				case <-runCtx.Done():
					return
				case <-time.After(faceCheckRetry):
				}
			}
			go aw.Run(runCtx, faces.AvatarIdle, worker.Backlog)
			worker.Run(runCtx, faces.FaceWorkerIdle) // returns at once after Worker.Stop
		}()
	}
	if enabled {
		backlog := func() int { return 0 }
		if worker != nil {
			backlog = worker.Backlog
		}
		tick := faceGroupTick
		go func() {
			select {
			case <-ready:
			case <-runCtx.Done():
				return
			}
			grouper.Run(runCtx, backlog, tick)
		}()
	}

	switch {
	case !enabled:
		log.Printf("faces: face recognition off (switch)")
	case len(waiting) > 0:
		log.Printf("faces: face recognition waiting (%d reasons)", len(waiting))
	default:
		log.Printf("faces: face recognition on")
	}
	return &facesRuntime{svc: svc, snapshot: snapshot, idx: idx, ready: ready, stop: func() {
		cancel()
		<-ready
		if worker != nil {
			worker.Stop()
		}
		aw.Stop()
		stopSnap()
		idx.Close()
	}}
}

// runFaceSnapshot copies the face index to the data drive (every minute, at
// most hourly) once ready closes, until ctx ends; done closes when it returns.
func runFaceSnapshot(ctx context.Context, snapshot *sqlitesnap.Snapshotter, ready <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	select {
	case <-ready:
	case <-ctx.Done():
		return
	}
	snapshot.Run(ctx, time.Minute)
}

// restoreFaceIndex is the restore phase. It returns at once unless idx.Restorable().
// Otherwise it waits (checking every tick) until volume is a directory, then, when snapshot
// exists, runs idx.RestoreFrom(snapshot, tmpDir) once and returns. It returns when ctx ends.
func restoreFaceIndex(ctx context.Context, idx *faces.Index, volume, snapshot, tmpDir string, tick time.Duration) {
	if ok, err := idx.Restorable(); err != nil || !ok {
		if err != nil {
			log.Printf("faces: restoring the face index from the data drive failed: %v", err)
		}
		return
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for ctx.Err() == nil {
		if info, err := os.Stat(volume); err == nil && info.IsDir() {
			if _, err := os.Stat(snapshot); err != nil {
				return
			}
			restored, err := idx.RestoreFrom(snapshot, tmpDir)
			switch {
			case err != nil:
				log.Printf("faces: restoring the face index from the data drive failed: %v", err)
			case restored:
				log.Printf("faces: restored the face index from the data drive")
			}
			return
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

// Stop is safe on a nil runtime.
func (r *facesRuntime) Stop() {
	if r != nil && r.stop != nil {
		r.stop()
	}
}

// redetect has the face worker read these photos again (see
// faces.Index.Redetect), once the restore phase is over: a restore after it
// would bring back what the photos had. Without a face index it is an error,
// so the caller keeps the photos for a later start.
func (r *facesRuntime) redetect(photoIDs []string) (int, error) {
	if r == nil || r.idx == nil {
		return 0, errors.New("no face index")
	}
	if r.ready != nil {
		<-r.ready
	}
	return r.idx.Redetect(photoIDs)
}

// service is nil on a nil runtime.
func (r *facesRuntime) service() *faces.Service {
	if r == nil {
		return nil
	}
	return r.svc
}

// tools is the people service as the MCP tools see it: a nil interface,
// never a typed nil, when face recognition did not start, so mcp leaves the
// people tools out.
func (r *facesRuntime) tools() mcp.People {
	if svc := r.service(); svc != nil {
		return svc
	}
	return nil
}
