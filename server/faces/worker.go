package faces

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/util"
)

const (
	faceBatch        = 50               // previews per helper run
	faceRetryAfter   = time.Hour        // cool-down between a photo's attempts
	faceRunTimeout   = 10 * time.Minute // one batch run of the helper
	faceRetryTimeout = 2 * time.Minute  // each one-file retry after a batch run failed
	facePreviewGrace = 24 * time.Hour   // a missing preview waits this long after backup, uncharged
	faceExifLimit    = 256 << 10        // bytes of an original read for its lens tag
	FaceWorkerIdle   = 3 * time.Minute  // how long Run waits once nothing is left
)

// Assigner places newly saved faces (the grouper). nil = leave them unassigned.
type Assigner interface{ AssignNew(photoIDs []string) error }

// Worker finds the faces in every library item's 1080 preview, in the
// background, the way the OCR worker reads text.
type Worker struct {
	index        *Index
	photos       library.Photos
	files        library.Files
	engine       Engine
	assign       Assigner
	now          func() time.Time // the clock that spaces out a photo's attempts
	runTimeout   time.Duration    // longest one batch run of the helper may take
	retryTimeout time.Duration    // longest one one-file retry may take

	mu      sync.Mutex
	stopped bool               // Stop was called: Run never starts again
	cancel  context.CancelFunc // cancels the Run in progress; nil before Run
	done    chan struct{}      // closed when that Run returns; nil before Run
	broken  atomic.Bool        // the last pass's runs all failed
	backlog atomic.Int64       // unsettled items seen by the last pass
}

func NewWorker(index *Index, photos library.Photos, files library.Files, engine Engine) *Worker {
	return &Worker{index: index, photos: photos, files: files, engine: engine,
		now: time.Now, runTimeout: faceRunTimeout, retryTimeout: faceRetryTimeout}
}

// SetAssigner hands saved photos to a; call it before Run.
func (w *Worker) SetAssigner(a Assigner) { w.assign = a }

// Broken reports that the last RunOnce ended "failed on every file"; false
// again after a run succeeds.
func (w *Worker) Broken() bool { return w.broken.Load() }

// Backlog is the number of unsettled library items the last RunOnce saw.
func (w *Worker) Backlog() int { return int(w.backlog.Load()) }

// faceJob is one item to read and the preview it is read from.
type faceJob struct {
	id, path string
	isImage  bool   // a photo, whose original may carry the lens tag
	ext      string // the original's extension
}

// usable reports whether the photo files can be read now. Available() is a
// flag set when the data dir is chosen, so it stays true when the external
// drive is unplugged while the node runs; the originals folder is then gone.
func usable(f library.Files) bool {
	if !f.Available() {
		return false
	}
	info, err := os.Stat(f.OriginalsDir())
	return err == nil && info.IsDir()
}

// photoTime is when a photo was taken, else when it was backed up.
func photoTime(p *model.Photo) time.Time {
	if p.TakenAt != nil {
		return *p.TakenAt
	}
	return p.CreatedAt
}

func isVideo(p *model.Photo) bool { return strings.HasPrefix(p.MimeType, "video/") }

// newestFirst orders photos by time, newest first, then by id.
func newestFirst(photos []*model.Photo) {
	sort.SliceStable(photos, func(i, j int) bool {
		ti, tj := photoTime(photos[i]), photoTime(photos[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return photos[i].ID < photos[j].ID
	})
}

// RunOnce reads one batch and reports how many items it finished (read, or
// failed and counted). When the photo files cannot be read, before or during
// the batch, it returns library.ErrStorageUnavailable and charges nothing further.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	if !usable(w.files) {
		return 0, library.ErrStorageUnavailable
	}
	photos, err := w.photos.LibraryPhotos()
	if err != nil {
		return 0, err
	}
	inLibrary := make(map[string]bool, len(photos))
	for _, p := range photos {
		inLibrary[p.ID] = true
	}
	if _, err := w.index.forgetFaces(inLibrary); err != nil {
		return 0, err
	}
	settled, err := w.index.settledFaces(w.engine.Info().Pipeline(), w.now().Add(-faceRetryAfter))
	if err != nil {
		return 0, err
	}
	newestFirst(photos)

	var jobs []faceJob
	finished, backlog := 0, 0
	defer func() { w.backlog.Store(int64(backlog)) }()
	for _, p := range photos {
		if settled[p.ID] {
			continue
		}
		backlog++
		if len(jobs) == faceBatch {
			continue
		}
		// Previews are made later by the thumbnail worker; an item backed
		// up within facePreviewGrace waits for its preview uncharged.
		path := w.files.ThumbnailPath(p.ID, "preview")
		if _, err := os.Stat(path); err != nil {
			if w.now().Sub(p.CreatedAt) < facePreviewGrace {
				continue
			}
			if !usable(w.files) {
				return finished, library.ErrStorageUnavailable
			}
			if err := w.fail(p.ID, "预览图不存在"); err != nil {
				return finished, err
			}
			finished++
			continue
		}
		jobs = append(jobs, faceJob{id: p.ID, path: path, isImage: !isVideo(p), ext: filepath.Ext(p.Filename)})
	}
	if len(jobs) == 0 {
		return finished, nil
	}
	n, err := w.read(ctx, jobs)
	return finished + n, err
}

// fail charges a photo one failed attempt, now by the worker's clock.
func (w *Worker) fail(id, reason string) error {
	return w.index.FailFaces(id, reason, w.now())
}

// detect runs the helper once over the jobs' previews, under timeout. A run
// that works clears Broken.
func (w *Worker) detect(ctx context.Context, jobs []faceJob, timeout time.Duration) (map[string]ImageFaces, error) {
	paths := make([]string, len(jobs))
	for i, j := range jobs {
		paths[i] = j.path
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	found, err := w.engine.Detect(ctx, paths)
	if err == nil {
		w.broken.Store(false)
	}
	return found, err
}

// interrupted says why a failed run must charge nobody: ctx was cancelled,
// or the files went away (the drive was unplugged). nil otherwise.
func (w *Worker) interrupted(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !usable(w.files) {
		return library.ErrStorageUnavailable
	}
	return nil
}

// read runs the helper over the batch and records what it found. When the
// run as a whole fails, each file is tried on its own (each under a shorter
// deadline) so one bad file cannot sink the batch, and only files whose own
// run fails are charged. If every one of those runs fails too, the helper
// itself is broken: nobody is charged and the error is returned, so Run
// waits before trying again. A batch of one file is its own run: its failure
// is charged.
func (w *Worker) read(ctx context.Context, jobs []faceJob) (int, error) {
	found, runErr := w.detect(ctx, jobs, w.runTimeout)
	if runErr == nil {
		return w.record(jobs, found)
	}
	if err := w.interrupted(ctx); err != nil {
		return 0, err
	}
	if len(jobs) == 1 {
		if err := w.fail(jobs[0].id, runErr.Error()); err != nil {
			return 0, err
		}
		return 1, nil
	}
	type failedRun struct {
		job faceJob
		err error
	}
	var failed []failedRun
	finished := 0
	for _, j := range jobs {
		found, err := w.detect(ctx, []faceJob{j}, w.retryTimeout)
		if err != nil {
			if err := w.interrupted(ctx); err != nil {
				return finished, err
			}
			failed = append(failed, failedRun{j, err})
			continue
		}
		n, err := w.record([]faceJob{j}, found)
		finished += n
		if err != nil {
			return finished, err
		}
	}
	if len(failed) == len(jobs) {
		w.broken.Store(true)
		return 0, fmt.Errorf("face recognizer failed on every file: %w", runErr)
	}
	for _, f := range failed {
		if err := w.fail(f.job.id, f.err.Error()); err != nil {
			return finished, err
		}
		finished++
	}
	return finished, nil
}

// record saves the faces found in each preview, reads the front-camera flag
// of images with a face, and charges the files the helper could not read,
// unless the files went away meanwhile: then it charges nobody further and
// returns library.ErrStorageUnavailable. The saved photos go to the Assigner.
func (w *Worker) record(jobs []faceJob, found map[string]ImageFaces) (int, error) {
	info := w.engine.Info()
	var saved []string
	defer func() { w.assignNew(saved) }()
	finished, gone := 0, false
	for _, j := range jobs {
		f, ok := found[j.path]
		if ok && f.OK {
			ids, err := w.index.SaveFaces(j.id, info.Pipeline(), info.Model, f, w.now())
			if err != nil {
				return finished, err
			}
			saved = append(saved, j.id)
			finished++
			if j.isImage && storedAny(ids) {
				w.readFrontCamera(j)
			}
			continue
		}
		if !gone && !usable(w.files) {
			gone = true
		}
		if gone {
			continue
		}
		reason := f.Error
		if !ok || reason == "" {
			reason = "人物识别工具没有返回结果"
		}
		if err := w.fail(j.id, reason); err != nil {
			return finished, err
		}
		finished++
	}
	if gone {
		return finished, library.ErrStorageUnavailable
	}
	return finished, nil
}

// storedAny reports whether SaveFaces stored at least one face.
func storedAny(ids []int64) bool {
	for _, id := range ids {
		if id != 0 {
			return true
		}
	}
	return false
}

// readFrontCamera marks the photo shot with the front camera (EXIF
// LensModel), reading at most faceExifLimit bytes of the original. Without
// the original or a lens tag the flag stays unknown; nothing is charged.
func (w *Worker) readFrontCamera(j faceJob) {
	path, err := w.files.OriginalPath(j.id, j.ext)
	if err != nil {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	lens := util.ExtractExif(io.LimitReader(f, faceExifLimit)).LensModel
	if lens == "" {
		return
	}
	if err := w.index.SetFrontCamera(j.id, strings.Contains(strings.ToLower(lens), "front")); err != nil {
		log.Printf("faces: front camera: %v", err)
	}
}

// assignNew hands saved photos to the Assigner; its errors are logged, never charged.
func (w *Worker) assignNew(saved []string) {
	if w.assign == nil || len(saved) == 0 {
		return
	}
	if err := w.assign.AssignNew(saved); err != nil {
		log.Printf("faces: assign: %v", err)
	}
}

// Run keeps reading while items are waiting, then checks again every idle
// interval, until ctx is cancelled or Stop is called. It runs at most once
// per Worker, and never after Stop.
func (w *Worker) Run(ctx context.Context, idle time.Duration) {
	w.mu.Lock()
	if w.stopped || w.done != nil {
		w.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w.cancel, w.done = cancel, done
	w.mu.Unlock()
	defer close(done)
	defer cancel()
	for {
		n, err := w.RunOnce(ctx)
		if err != nil && !errors.Is(err, library.ErrStorageUnavailable) && ctx.Err() == nil {
			log.Printf("faces: face recognition: %v", err)
		}
		if ctx.Err() != nil {
			return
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

// Stop cancels the batch in flight (the helper is killed; nobody is charged)
// and returns once Run has returned. Run never starts again. Safe if Run
// never started.
func (w *Worker) Stop() {
	w.mu.Lock()
	w.stopped = true
	cancel, done := w.cancel, w.done
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}
