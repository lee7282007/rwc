package documents

import (
	"context"
	"log"
	"time"
)

// Upkeep is what the node runs for the 文档区 in the background: every
// Every, documents/ is checked against the rows, WeChat files not listed yet
// are listed, and the trash is emptied of what is older than TrashDays.
type Upkeep struct {
	Store *Store
	// Owner is the account the node's documents belong to.
	Owner func() string
	// Wechat lists the files received in WeChat; nil (or nil result) while
	// the WeChat sync is off.
	Wechat func() ([]WechatFile, error)
	// Usable reports whether the data drive can be read and written now.
	Usable func() bool
	Every  time.Duration
	// First is the wait before the first round, so a starting node is not
	// slowed down.
	First time.Duration
}

// Run does a round now and then until ctx ends.
func (u Upkeep) Run(ctx context.Context) {
	every := u.Every
	if every <= 0 {
		every = 10 * time.Minute
	}
	wait := u.First
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = every
		u.Round()
	}
}

// Round is one round of upkeep.
func (u Upkeep) Round() {
	if u.Usable != nil && !u.Usable() {
		return
	}
	owner := ""
	if u.Owner != nil {
		owner = u.Owner()
	}
	if a, c, g, err := u.Store.Rescan(owner); err != nil {
		log.Printf("documents: rescan: %v", err)
	} else if a+c+g > 0 {
		log.Printf("documents: rescan: %d added, %d changed, %d gone", a, c, g)
	}
	if u.Wechat != nil {
		files, err := u.Wechat()
		if err != nil {
			log.Printf("documents: wechat files: %v", err)
		} else if n, err := u.Store.SyncWechat(owner, files); err != nil {
			log.Printf("documents: list wechat files: %v", err)
		} else if n > 0 {
			log.Printf("documents: %d wechat file(s) listed", n)
		}
	}
	if n, err := u.Store.EmptyTrash(time.Now()); err != nil {
		log.Printf("documents: empty trash: %v", err)
	} else if n > 0 {
		log.Printf("documents: %d document(s) emptied from the trash", n)
	}
}
