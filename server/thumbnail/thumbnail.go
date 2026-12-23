package thumbnail

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

type Tier struct {
	Name    string
	MaxSize int
	Quality int
}

var Tiers = []Tier{
	{Name: "tiny", MaxSize: 64, Quality: 60},
	{Name: "thumb", MaxSize: 256, Quality: 80},
	{Name: "preview", MaxSize: 1080, Quality: 85},
}

type Job struct {
	PhotoID      string
	OriginalPath string
	// Done, when set, is called on the worker goroutine once the job is
	// over: with nil after every tier is on disk and AfterProcess has run,
	// else with the error (and AfterProcess does not run).
	Done func(error)
}

type Worker struct {
	store *storage.Storage
	db    *database.DB
	queue chan Job
	// AfterProcess, when set, runs on the worker goroutine once a photo's
	// thumbnails are on disk — the point at which its burst signature can be
	// computed from the tiny tier.
	AfterProcess func(photoID string)
	// pending holds the photos queued by EnqueueMissing and not yet done, so
	// the same gap asked for again (every scroll past it) is queued once.
	pending sync.Map
}

func NewWorker(store *storage.Storage, db *database.DB, queueSize int) *Worker {
	return &Worker{
		store: store,
		db:    db,
		queue: make(chan Job, queueSize),
	}
}

// Enqueue submits a job without blocking, dropping it if the queue is full.
// Suitable for the live upload path, where dropping is recoverable: the item is
// picked up by the startup backfill.
func (w *Worker) Enqueue(job Job) {
	select {
	case w.queue <- job:
	default:
		log.Printf("thumbnail queue full, dropping job for %s", job.PhotoID)
	}
}

// EnqueueWait submits a job, blocking until there is room. Bulk producers
// (backfill, folder import) must use this: they can generate far more jobs than
// the queue holds, and a non-blocking send would silently drop most of them,
// leaving thousands of items with no thumbnail and nothing to retry them.
func (w *Worker) EnqueueWait(job Job) {
	w.queue <- job
}

// EnqueueMissing queues a photo whose thumbnail turned out to be missing
// when someone asked for it, unless it is queued already. It never blocks:
// a full queue drops it, and the next request for it queues it again.
func (w *Worker) EnqueueMissing(job Job) {
	if _, queued := w.pending.LoadOrStore(job.PhotoID, true); queued {
		return
	}
	select {
	case w.queue <- job:
	default:
		w.pending.Delete(job.PhotoID)
	}
}

func (w *Worker) QueueLen() int {
	return len(w.queue)
}

func (w *Worker) Start() {
	go func() {
		for job := range w.queue {
			err := w.process(job)
			w.pending.Delete(job.PhotoID)
			if err != nil {
				log.Printf("thumbnail error for %s: %v", job.PhotoID, err)
			} else if w.AfterProcess != nil {
				w.AfterProcess(job.PhotoID)
			}
			if job.Done != nil {
				job.Done(err)
			}
		}
	}()
}

func (w *Worker) process(job Job) error {
	src, err := Load(job.OriginalPath)
	if err != nil {
		return err
	}

	for _, tier := range Tiers {
		resized := imaging.Fit(src, tier.MaxSize, tier.MaxSize, imaging.Lanczos)

		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: tier.Quality}); err != nil {
			return fmt.Errorf("encode %s: %w", tier.Name, err)
		}

		if _, err := w.store.SaveThumbnail(job.PhotoID, tier.Name, buf.Bytes()); err != nil {
			return fmt.Errorf("save %s: %w", tier.Name, err)
		}
	}

	return w.db.SetThumbReady(job.PhotoID)
}

// decodeOriented decodes an image and applies its EXIF orientation tag. A phone
// shooting in portrait stores landscape pixels plus a "rotate 90" tag, and the
// standard library decoder ignores that tag — which lays every portrait photo
// on its side. `sips` passes the tag through to its JPEG output rather than
// baking the rotation into pixels, so the HEIC path needs this too.
func decodeOriented(r io.Reader) (image.Image, error) {
	return imaging.Decode(r, imaging.AutoOrientation(true))
}

// Load decodes the still image used to build every thumbnail tier.
// Images decode directly (with a macOS `sips` fallback for HEIC); videos have
// their first frame extracted via macOS Quick Look (`qlmanage`).
func Load(path string) (image.Image, error) {
	if isVideoPath(path) {
		return decodeWithQuickLook(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open original: %w", err)
	}
	src, decErr := decodeOriented(f)
	f.Close()
	if decErr == nil {
		return src, nil
	}

	// iPhone originals are often HEIC, which Go cannot decode natively; on
	// macOS nodes convert via the system `sips` tool instead.
	src, sipsErr := decodeWithSips(path)
	if sipsErr == nil {
		return src, nil
	}

	// Some large HEIC files make sips emit a truncated JPEG that fails to
	// decode; Quick Look renders a valid (downscaled) frame for those.
	src, qlErr := decodeWithQuickLook(path)
	if qlErr == nil {
		return src, nil
	}
	return nil, fmt.Errorf("decode image: %v; sips: %v; quicklook: %v", decErr, sipsErr, qlErr)
}

func isVideoPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mov", ".mp4", ".m4v", ".3gp", ".3gpp", ".avi", ".mkv", ".webm", ".hevc":
		return true
	}
	return false
}

// quickLookTimeout ends a Quick Look that hangs, as it does on some broken or
// unsupported files.
const quickLookTimeout = time.Minute

// decodeWithQuickLook renders a still frame from any Quick Look-supported file
// (video first frame, or a HEIC/RAW image) via the macOS `qlmanage` CLI. Used
// both for video posters and as an image fallback when sips mangles the output.
// On other platforms there is no server-side Quick Look support.
func decodeWithQuickLook(path string) (image.Image, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("unsupported (no qlmanage on %s)", runtime.GOOS)
	}
	tmpDir, err := os.MkdirTemp("", "rwc-poster-")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// qlmanage renders the first frame to <tmpDir>/<basename>.png. It can print
	// warnings to stderr yet still succeed, so trust the produced file rather
	// than the exit code.
	ctx, cancel := context.WithTimeout(context.Background(), quickLookTimeout)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "qlmanage", "-t", "-s", "1080", "-o", tmpDir, path).CombinedOutput()
	matches, _ := filepath.Glob(filepath.Join(tmpDir, "*.png"))
	if len(matches) == 0 {
		return nil, fmt.Errorf("qlmanage produced no thumbnail: %s", bytes.TrimSpace(out))
	}
	f, err := os.Open(matches[0])
	if err != nil {
		return nil, fmt.Errorf("open poster: %w", err)
	}
	defer f.Close()
	img, err := decodeOriented(f)
	if err != nil {
		return nil, fmt.Errorf("decode poster: %w", err)
	}
	return img, nil
}

// decodeWithSips converts image formats Go cannot decode natively (HEIC/HEIF
// originals from iPhones) to JPEG using the macOS `sips` tool, then decodes
// the result. On other platforms it reports the format as unsupported.
func decodeWithSips(path string) (image.Image, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("unsupported image format (no sips on %s)", runtime.GOOS)
	}
	tmp, err := os.CreateTemp("", "rwc-thumb-*.jpg")
	if err != nil {
		return nil, fmt.Errorf("create temp: %w", err)
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	if out, err := exec.Command("sips", "-s", "format", "jpeg", path, "--out", tmpPath).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sips convert: %v (%s)", err, bytes.TrimSpace(out))
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("open converted: %w", err)
	}
	defer f.Close()
	img, err := decodeOriented(f)
	if err != nil {
		return nil, fmt.Errorf("decode converted: %w", err)
	}
	return img, nil
}
