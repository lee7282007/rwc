package library

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/vision"
)

// ErrStorageUnavailable means the data dir (often an external drive) is not
// available, so no photo can be read.
var ErrStorageUnavailable = errors.New("library: storage unavailable")

// ocrBatch is how many images one run of the recognizer reads.
const ocrBatch = 50

// ocrRetryAfter spaces out a photo's attempts: one that failed is not tried
// again for an hour, so a bad spell cannot use up all three at once.
const ocrRetryAfter = time.Hour

// ocrRunTimeout bounds one run of the recognizer; a run that overruns fails
// as a whole, like a crash.
const ocrRunTimeout = 30 * time.Minute

// ocrRetryTimeout bounds each one-file run after a batch run failed.
const ocrRetryTimeout = 2 * time.Minute

// previewGrace is how long after backup a video may wait for its preview,
// which the thumbnail worker makes, before a missing one is charged.
const previewGrace = 24 * time.Hour

// Photos supplies the library from the node's main database.
type Photos interface {
	LibraryPhotos() ([]*model.Photo, error)
}

// Files finds a photo's files; *storage.Storage implements it.
type Files interface {
	OriginalPath(id, ext string) (string, error)
	ThumbnailPath(id, size string) string
	OriginalsDir() string
	Available() bool
}

// usable reports whether the photo files can be read now. Available() is a
// flag set when the data dir is chosen, so it stays true when the external
// drive is unplugged while the node runs; the originals folder is then gone.
func usable(f Files) bool {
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

// newestFirst orders photos by time, newest first, then by id, the larger
// first: the photo timeline's order (database.timelineOrder) and faces'
// newerFirst, so a search_photos page and a timeline page agree.
func newestFirst(photos []*model.Photo) {
	sort.SliceStable(photos, func(i, j int) bool {
		ti, tj := photoTime(photos[i]), photoTime(photos[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return photos[i].ID > photos[j].ID
	})
}

// OCRWorker reads the text and scene labels in every photo and video.
type OCRWorker struct {
	index        *Index
	photos       Photos
	files        Files
	analyzer     vision.Analyzer
	now          func() time.Time // the clock that spaces out a photo's attempts
	runTimeout   time.Duration    // longest one batch run of the recognizer may take
	retryTimeout time.Duration    // longest one one-file retry may take
}

func NewOCRWorker(index *Index, photos Photos, files Files, analyzer vision.Analyzer) *OCRWorker {
	return &OCRWorker{index: index, photos: photos, files: files, analyzer: analyzer,
		now: time.Now, runTimeout: ocrRunTimeout, retryTimeout: ocrRetryTimeout}
}

// ocrJob is one photo to read and the file it is read from.
type ocrJob struct {
	id, path, source string
}

// RunOnce reads one batch and reports how many it finished (read, or failed
// and counted). When the photo files cannot be read, before or during the
// batch, it returns ErrStorageUnavailable and charges nothing further.
func (w *OCRWorker) RunOnce(ctx context.Context) (int, error) {
	if !usable(w.files) {
		return 0, ErrStorageUnavailable
	}
	photos, err := w.photos.LibraryPhotos()
	if err != nil {
		return 0, err
	}
	inLibrary := make(map[string]bool, len(photos))
	for _, p := range photos {
		inLibrary[p.ID] = true
	}
	if err := w.index.forgetAnalysis(inLibrary); err != nil {
		return 0, err
	}
	settled, err := w.index.settledAnalysis(w.now().Add(-ocrRetryAfter))
	if err != nil {
		return 0, err
	}
	newestFirst(photos)

	var jobs []ocrJob
	finished := 0
	for _, p := range photos {
		if len(jobs) == ocrBatch {
			break
		}
		if settled[p.ID] {
			continue
		}
		if isVideo(p) {
			// The 1080 preview is made later by the thumbnail worker; a video
			// backed up within previewGrace waits for it uncharged.
			preview := w.files.ThumbnailPath(p.ID, "preview")
			if _, err := os.Stat(preview); err != nil {
				if w.now().Sub(p.CreatedAt) < previewGrace {
					continue
				}
				if !usable(w.files) {
					return finished, ErrStorageUnavailable
				}
				if err := w.fail(p.ID, "预览图不存在"); err != nil {
					return finished, err
				}
				finished++
				continue
			}
			jobs = append(jobs, ocrJob{p.ID, preview, "preview"})
			continue
		}
		path, err := w.files.OriginalPath(p.ID, filepath.Ext(p.Filename))
		if err != nil {
			if !usable(w.files) {
				return finished, ErrStorageUnavailable
			}
			if err := w.fail(p.ID, "原图不见了"); err != nil {
				return finished, err
			}
			finished++
			continue
		}
		jobs = append(jobs, ocrJob{p.ID, path, "original"})
	}
	if len(jobs) == 0 {
		return finished, nil
	}
	n, err := w.read(ctx, jobs)
	return finished + n, err
}

// fail charges a photo one failed attempt, now by the worker's clock.
func (w *OCRWorker) fail(id, reason string) error {
	return w.index.FailAnalysis(id, reason, w.now())
}

// analyze runs the recognizer once over the jobs' files, under timeout.
func (w *OCRWorker) analyze(ctx context.Context, jobs []ocrJob, timeout time.Duration) (map[string]vision.Findings, error) {
	paths := make([]string, len(jobs))
	for i, j := range jobs {
		paths[i] = j.path
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return w.analyzer.Analyze(ctx, paths)
}

// interrupted says why a failed run must charge nobody: ctx was cancelled,
// or the files went away (the drive was unplugged). nil otherwise.
func (w *OCRWorker) interrupted(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !usable(w.files) {
		return ErrStorageUnavailable
	}
	return nil
}

// read runs the recognizer over the batch and records what it found. When
// the run as a whole fails, each file is tried on its own (each under a
// shorter deadline) so one bad file cannot sink the batch, and only files
// whose own run fails are charged. If every one of those runs fails too, the
// recognizer itself is broken: nobody is charged and the error is returned,
// so Run waits before trying again. A batch of one file is its own run: its
// failure is charged.
func (w *OCRWorker) read(ctx context.Context, jobs []ocrJob) (int, error) {
	found, runErr := w.analyze(ctx, jobs, w.runTimeout)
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
		job ocrJob
		err error
	}
	var failed []failedRun
	finished := 0
	for _, j := range jobs {
		found, err := w.analyze(ctx, []ocrJob{j}, w.retryTimeout)
		if err != nil {
			if err := w.interrupted(ctx); err != nil {
				return finished, err
			}
			failed = append(failed, failedRun{j, err})
			continue
		}
		n, err := w.record([]ocrJob{j}, found)
		finished += n
		if err != nil {
			return finished, err
		}
	}
	if len(failed) == len(jobs) {
		return 0, fmt.Errorf("photo text recognizer failed on every file: %w", runErr)
	}
	for _, f := range failed {
		if err := w.fail(f.job.id, f.err.Error()); err != nil {
			return finished, err
		}
		finished++
	}
	return finished, nil
}

// record saves what the recognizer found in each file and charges the files
// it could not read, unless the files went away meanwhile: then it charges
// nobody further and returns ErrStorageUnavailable.
func (w *OCRWorker) record(jobs []ocrJob, found map[string]vision.Findings) (int, error) {
	finished, gone := 0, false
	for _, j := range jobs {
		f, ok := found[j.path]
		if ok && f.OK {
			if err := w.index.SaveAnalysis(j.id, Analysis{Text: strings.Join(f.Text, "\n"), Labels: f.Labels, Source: j.source}); err != nil {
				return finished, err
			}
			finished++
			continue
		}
		if !gone && !usable(w.files) {
			gone = true
		}
		if gone {
			continue
		}
		reason := f.Error
		if !ok {
			reason = "识别工具没有返回结果"
		}
		if err := w.fail(j.id, reason); err != nil {
			return finished, err
		}
		finished++
	}
	if gone {
		return finished, ErrStorageUnavailable
	}
	return finished, nil
}

// Run keeps reading while photos are waiting, then checks again every idle
// interval, until ctx is cancelled.
func (w *OCRWorker) Run(ctx context.Context, idle time.Duration) {
	for {
		n, err := w.RunOnce(ctx)
		if err != nil && !errors.Is(err, ErrStorageUnavailable) && ctx.Err() == nil {
			log.Printf("library: photo text recognition: %v", err)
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
