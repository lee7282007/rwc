package thumbnail

import (
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// newTestWorker is a started worker over a fresh data dir and database.
func newTestWorker(t *testing.T) (*Worker, *storage.Storage, *database.DB) {
	t.Helper()
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewWorker(store, db, 8), store, db
}

// imageSize is a JPEG file's pixel size.
func imageSize(t *testing.T, path string) (int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", filepath.Base(path), err)
	}
	defer f.Close()
	cfg, err := jpeg.DecodeConfig(f)
	if err != nil {
		t.Fatalf("decode %s: %v", filepath.Base(path), err)
	}
	return cfg.Width, cfg.Height
}

// A job's Done hears how it ended: nil once every tier is on disk and
// AfterProcess has run, the error when the original cannot be read (and
// then AfterProcess does not run).
func TestWorkerReportsEachJobDone(t *testing.T) {
	w, store, _ := newTestWorker(t)
	var mu sync.Mutex
	var after []string
	w.AfterProcess = func(id string) {
		mu.Lock()
		after = append(after, id)
		mu.Unlock()
	}
	w.Start()

	src := filepath.Join(t.TempDir(), "p.jpg")
	writeJPEGWithOrientation(t, src, 40, 20, 6)
	type outcome struct {
		err      error
		tiers    int
		afterRan bool
	}
	got := make(chan outcome, 2)
	report := func(id string) func(error) {
		return func(err error) {
			o := outcome{err: err}
			for _, tier := range Tiers {
				if _, statErr := os.Stat(store.ThumbnailPath(id, tier.Name)); statErr == nil {
					o.tiers++
				}
			}
			mu.Lock()
			for _, a := range after {
				o.afterRan = o.afterRan || a == id
			}
			mu.Unlock()
			got <- o
		}
	}
	w.EnqueueWait(Job{PhotoID: "p", OriginalPath: src, Done: report("p")})
	w.EnqueueWait(Job{PhotoID: "q", OriginalPath: filepath.Join(t.TempDir(), "missing.jpg"), Done: report("q")})

	wait := func() outcome {
		select {
		case o := <-got:
			return o
		case <-time.After(10 * time.Second):
			t.Fatal("Done was not called within 10s")
		}
		return outcome{}
	}
	if o := wait(); o.err != nil || o.tiers != len(Tiers) || !o.afterRan {
		t.Errorf("good job: Done(%v) with %d tier(s) on disk, AfterProcess ran %v; want nil, all, true", o.err, o.tiers, o.afterRan)
	}
	if o := wait(); o.err == nil || o.afterRan {
		t.Errorf("bad job: Done(%v), AfterProcess ran %v; want an error and no AfterProcess", o.err, o.afterRan)
	}
	if w, h := imageSize(t, store.ThumbnailPath("p", "preview")); w != 20 || h != 40 {
		t.Errorf("preview = %dx%d, want 20x40 (upright)", w, h)
	}
}
