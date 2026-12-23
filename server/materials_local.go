//go:build !lite

package main

import (
	"context"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/materials"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/storagehealth"
)

// newMaterialStore is the node's one materials.Store: the API, the upkeep and
// the AI tools share it, so their moves of files never cross.
func newMaterialStore(cfg *config.Config, db *database.DB, store *storage.Storage) *materials.Store {
	return &materials.Store{DB: db, DataDir: store.DataDir, NodeOwner: func() string { return cfg.UserID },
		Mirror: store.QueueCopyToSecondary, Usable: storagehealth.Usable, Wake: make(chan struct{}, 1)}
}

// startMaterialUpkeep runs the 素材区's upkeep until ctx ends.
func startMaterialUpkeep(ctx context.Context, cfg *config.Config, s *materials.Store, m *materials.Media) {
	go materials.Upkeep{Store: s, Media: m, Owner: func() string { return cfg.UserID },
		First: time.Minute, Every: 10 * time.Minute}.Run(ctx)
}
