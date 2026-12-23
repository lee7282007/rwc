//go:build !lite

package main

import (
	"context"
	"log"
	"path/filepath"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
)

// libraryRuntime is the running AI index of the photo library.
type libraryRuntime struct {
	svc         *library.Service
	snapshot    *sqlitesnap.Snapshotter
	visionReady bool
	stop        func()
}

// startLibrary opens the AI index and starts its workers: text and labels,
// place names, and the index snapshot. It never blocks startup; a failure is
// logged and returns nil, and photo backup runs as before.
func startLibrary(ctx context.Context, cfg *config.Config, db *database.DB, store *storage.Storage) *libraryRuntime {
	idx, err := library.OpenIndex(cfg.StateDir())
	if err != nil {
		log.Printf("library: AI index off: %v", err)
		return nil
	}
	if err := idx.ResetFailedPlaces(); err != nil {
		log.Printf("library: reset failed places: %v", err)
	}
	if err := idx.ResetFailedAnalysis(); err != nil {
		log.Printf("library: reset failed photo text recognition: %v", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	rt := &libraryRuntime{
		svc:  library.NewService(idx, db, store, cfg.UserID),
		stop: func() { cancel(); idx.Close() },
	}
	if bin := vision.Find(); bin != "" {
		tool := vision.Tool{Bin: bin}
		go library.NewOCRWorker(idx, db, store, tool).Run(runCtx, 3*time.Minute)
		go library.NewGeocodeWorker(idx, db, tool).Run(runCtx, 10*time.Minute)
		rt.visionReady = true
	} else {
		log.Printf("library: text recognition and place names off: rwc-vision not found")
	}
	// Copied through the index's read-only snapshot connection, so the
	// VACUUM INTO onto the data drive never holds the index's one working
	// connection; idx.Close (stop) closes it.
	rt.snapshot = sqlitesnap.NewWithReader(idx.DB(), idx.SnapshotDB(), cfg.DataDir,
		filepath.Join(cfg.DataDir, storage.AIIndexDirName, "library_index.db"), 10*time.Minute)
	go rt.snapshot.Run(runCtx, time.Minute)
	log.Printf("library: AI index on")
	return rt
}

// Stop is safe on a nil runtime.
func (r *libraryRuntime) Stop() {
	if r != nil && r.stop != nil {
		r.stop()
	}
}

// service is nil on a nil runtime, so MCP leaves the photo tools out.
func (r *libraryRuntime) service() *library.Service {
	if r == nil {
		return nil
	}
	return r.svc
}

// status is /library/status: the index's progress and what it waits on.
func (r *libraryRuntime) status() map[string]any {
	if r == nil {
		return map[string]any{"ready": false, "waiting": []string{"照片索引未启动，详见节点日志"}}
	}
	payload := map[string]any{"ready": true}
	if st, err := r.svc.Status(); err == nil {
		payload["ocr"], payload["places"], payload["transcripts"] = st.OCR, st.Places, st.Transcripts
	} else {
		log.Printf("library: status: %v", err)
	}
	waiting := []string{}
	if !r.visionReady {
		waiting = append(waiting, "缺少识别工具 rwc-vision")
	}
	if !r.svc.Available() {
		waiting = append(waiting, "移动硬盘未连接")
	}
	payload["waiting"] = waiting
	var at int64
	if r.snapshot != nil {
		if t := r.snapshot.LastAt(); !t.IsZero() {
			at = t.Unix()
		}
	}
	payload["snapshot_at"] = at
	return payload
}
