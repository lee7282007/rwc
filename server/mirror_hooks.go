//go:build !lite

package main

import (
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/sqlitesnap"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/wechat"
)

// connectMirror makes the secondary backup copy what changed instead of
// walking every tree: each database snapshot put in place on the data drive
// (main database, WeChat store, library and face indexes, timeline) and each
// WeChat media file written there is queued for the mirror's worker, which
// copies just that file. The nightly full sync (idle mode) reads its window
// in the home time zone. Call before any snapshotter or WeChat import starts.
func connectMirror(cfg *config.Config, store *storage.Storage) {
	store.SetHomeLocation(cfg.HomeLocation)
	sqlitesnap.SetWrittenHook(store.QueueCopyToSecondary)
	wechat.SetMediaWrittenHook(store.QueueCopyToSecondary)
}
