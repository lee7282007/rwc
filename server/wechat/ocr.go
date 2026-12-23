package wechat

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ocrBatch is how many images one run of the recognizer reads.
const ocrBatch = 50

// OCRWorker reads the text and scene labels in WeChat images, newest first,
// so AI tools can find images by what they show.
type OCRWorker struct {
	store    *Store
	dataDir  string
	analyzer ImageAnalyzer
}

func NewOCRWorker(store *Store, dataDir string, analyzer ImageAnalyzer) *OCRWorker {
	return &OCRWorker{store: store, dataDir: dataDir, analyzer: analyzer}
}

// RunOnce reads one batch of images and reports how many it finished (read,
// or failed and counted). It never runs while the media volume is unplugged.
func (w *OCRWorker) RunOnce(ctx context.Context) (int, error) {
	if info, err := os.Stat(w.dataDir); err != nil || !info.IsDir() {
		return 0, ErrMediaVolumeUnavailable
	}
	items, err := w.store.PendingOCR(ocrBatch)
	if err != nil || len(items) == 0 {
		return 0, err
	}
	paths := make([]string, 0, len(items))
	for _, it := range items {
		paths = append(paths, filepath.Join(w.dataDir, "wechat-media", it.RelPath))
	}
	found, err := w.analyzer.Analyze(ctx, paths)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err() // shutting down: leave the batch as it was
		}
		for _, it := range items {
			if ferr := w.store.FailOCR(it.SHA256, err.Error()); ferr != nil {
				return 0, ferr
			}
		}
		return len(items), nil
	}
	for i, it := range items {
		f, ok := found[paths[i]]
		switch {
		case !ok:
			err = w.store.FailOCR(it.SHA256, "识别工具没有返回结果")
		case !f.OK:
			err = w.store.FailOCR(it.SHA256, f.Error)
		default:
			err = w.store.SaveOCR(it.SHA256, strings.Join(f.Text, "\n"), f.Labels)
		}
		if err != nil {
			return i, err
		}
	}
	return len(items), nil
}

// Run keeps reading while images are waiting, then checks again every idle
// interval, until ctx is cancelled.
func (w *OCRWorker) Run(ctx context.Context, idle time.Duration) {
	for {
		n, err := w.RunOnce(ctx)
		if err != nil && !errors.Is(err, ErrMediaVolumeUnavailable) && ctx.Err() == nil {
			log.Printf("wechat: image text recognition: %v", err)
		}
		if n > 0 && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(idle):
		}
	}
}
