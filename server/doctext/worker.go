package doctext

import (
	"context"
	"log"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// Worker reads the text of documents still waiting for it, a few at a time,
// while 文档检索 is on and the data drive is usable.
type Worker struct {
	DB *database.DB
	// Abs is where a document's file is on disk.
	Abs func(relPath string) (string, error)
	// Usable reports whether the data drive can be read now.
	Usable func() bool
	// Idle is the pause when nothing is waiting.
	Idle time.Duration
}

const batch = 10

// Run reads until ctx ends.
func (w Worker) Run(ctx context.Context) {
	idle := w.Idle
	if idle <= 0 {
		idle = 30 * time.Second
	}
	for {
		n := 0
		if Enabled() && (w.Usable == nil || w.Usable()) {
			n = w.Once(ctx)
		}
		wait := idle
		if n == batch {
			wait = 200 * time.Millisecond // more waiting: keep going, gently
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Once reads up to one batch and reports how many it took.
func (w Worker) Once(ctx context.Context) int {
	docs, err := w.DB.DocumentsNeedingText(batch)
	if err != nil {
		log.Printf("doctext: list: %v", err)
		return 0
	}
	for _, d := range docs {
		if ctx.Err() != nil {
			return 0
		}
		text, status := "", model.DocTextFailed
		abs, err := w.Abs(d.RelPath)
		if err == nil {
			text, status, err = Extract(ctx, abs, d.Ext)
		}
		if err != nil && status == model.DocTextFailed {
			log.Printf("doctext: #%d %s: %v", d.ID, d.Name, err)
		}
		if err := w.DB.SetDocumentText(d.ID, text, status); err != nil {
			log.Printf("doctext: save #%d: %v", d.ID, err)
			return 0
		}
	}
	return len(docs)
}
