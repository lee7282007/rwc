//go:build !lite

package main

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/doctext"
	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
)

// The 文档区 (rwc 文档区与 LLM Wiki 设计, 2026-12-08): the core keeps the
// files and lists the ones received in WeChat; the 文档检索 plugin reads
// their text.

// newDocumentStore is the node's one documents.Store: the API, the upkeep
// and the plugin share it, so their moves of files never cross.
func newDocumentStore(db *database.DB, store *storage.Storage) *documents.Store {
	return &documents.Store{DB: db, DataDir: store.DataDir, Mirror: store.QueueCopyToSecondary}
}

// startDocumentUpkeep runs the 文档区's upkeep until ctx ends: documents/
// checked against the rows, WeChat files listed, the trash emptied.
func startDocumentUpkeep(ctx context.Context, cfg *config.Config, docs *documents.Store, wc *wechatHolder) {
	u := documents.Upkeep{
		Store:  docs,
		Owner:  func() string { return cfg.UserID },
		Usable: storagehealth.Usable,
		First:  time.Minute,
		Every:  10 * time.Minute,
		Wechat: func() ([]documents.WechatFile, error) { return wechatFiles(docs, wc) },
	}
	go u.Run(ctx)
}

// wechatFiles is every file received in WeChat, with its path under the data
// folder; nil while WeChat is off or starting.
func wechatFiles(docs *documents.Store, wc *wechatHolder) ([]documents.WechatFile, error) {
	rt := wc.get()
	if rt == nil || rt.store == nil {
		return nil, nil
	}
	files, err := rt.store.FileMessages()
	if err != nil {
		return nil, err
	}
	data := docs.DataDir()
	out := make([]documents.WechatFile, 0, len(files))
	for _, f := range files {
		rel, err := filepath.Rel(filepath.Join(data, "wechat-media"), filepath.Join(rt.mediaRoot, filepath.FromSlash(f.RelPath)))
		if err != nil || strings.HasPrefix(rel, "..") {
			continue // WeChat media kept outside the data folder: not the 文档区's to list
		}
		out = append(out, documents.WechatFile{SHA256: f.SHA256, RelPath: filepath.ToSlash(rel), Name: f.Name, Size: f.Size,
			ChatID: f.ChatID, ChatName: f.ChatName, SentAt: f.SentAt})
	}
	return out, nil
}

// docsearchHooks start and stop 文档检索's reader.
func docsearchHooks(db *database.DB, docs *documents.Store) pluginhost.Hooks {
	var mu sync.Mutex
	var cancel context.CancelFunc
	return pluginhost.Hooks{
		Start: func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			doctext.SetEnabled(true)
			if cancel == nil {
				ctx, c := context.WithCancel(context.Background())
				cancel = c
				go doctext.Worker{DB: db, Abs: docs.Abs, Usable: storagehealth.Usable}.Run(ctx)
			}
			return nil
		},
		Stop: func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			doctext.SetEnabled(false)
			if cancel != nil {
				cancel()
				cancel = nil
			}
			return nil
		},
		Health: func() pluginhost.Health { return pluginhost.Health{Status: "ok"} },
	}
}
