package transcribe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

// Job names one video or recording to transcribe.
type Job = model.TranscribeJob

const (
	// MaxAttempts bounds automatic retries of an item that keeps failing. A
	// request from an AI tool is not bound by it.
	MaxAttempts = 3
	// jobTimeout keeps one pathological file from wedging the queue.
	jobTimeout = 2 * time.Hour
	// A 16 kHz mono 16-bit WAV: bytes per second, and header size.
	wavBytesPerSec = 16000 * 2
	wavHeader      = 44
	// staleTempDirGlob matches WAVs a previous, killed-mid-job node left behind.
	staleTempDirGlob = "rwc-asr-*"
)

// errStorageUnavailable means a job's source could not be resolved because
// the data drive itself is gone — never mounted, or unplugged mid-run — not
// because the media itself is missing. It must never burn a retry attempt.
var errStorageUnavailable = errors.New("transcribe: data dir unavailable")

// Worker transcribes one item at a time, in the background.
type Worker struct {
	db    *database.DB
	store *storage.Storage
	tools Tools
	queue chan Job
	// lowPriority runs the tools under nice so backup and thumbnails keep the
	// machine's attention.
	lowPriority bool
	// niceBin is the resolved "nice" executable, or "" when it is unavailable
	// (e.g. missing from PATH); command then runs the tool directly rather
	// than failing every job over a "nice" that doesn't exist.
	niceBin string
	// backfillPoll is how often Backfill looks again while it waits for
	// room in the queue or for the drive.
	backfillPoll time.Duration
	started      sync.Once
	// backfilling: one backfill at a time, however often the plugin is
	// switched on.
	backfilling atomic.Bool
}

// NewWorker does not check tools; call Find first and only build a worker
// when nothing is missing.
func NewWorker(db *database.DB, store *storage.Storage, tools Tools, queueSize int) *Worker {
	niceBin, err := exec.LookPath("nice")
	if err != nil {
		log.Printf("transcribe: nice not found; running at normal priority")
	}
	return &Worker{db: db, store: store, tools: tools, queue: make(chan Job, queueSize),
		lowPriority: true, niceBin: niceBin, backfillPoll: 5 * time.Second}
}

func (w *Worker) Start() {
	w.started.Do(func() {
		cleanupStaleTempDirs()
		go func() {
			for job := range w.queue {
				if !Enabled() {
					continue // the next backfill finds it again
				}
				if err := w.run(job); err != nil {
					log.Printf("transcribe: %s %s failed: %v", job.Kind, job.ID, err)
				}
			}
		}()
	})
}

// cleanupStaleTempDirs removes rwc-asr-* directories a previous run left
// behind — a node killed mid-job leaves ~115 MB of WAVs uncleaned. Runs
// synchronously before the queue starts taking jobs. A dir younger than
// jobTimeout is left alone: it may belong to another node's job still in
// flight, whose writes keep bumping its ModTime.
func cleanupStaleTempDirs() {
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), staleTempDirGlob))
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-jobTimeout)
	for _, dir := range matches {
		info, err := os.Stat(dir)
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("transcribe: remove stale temp dir %s: %v", dir, err)
		}
	}
}

// Enqueue submits a job without blocking and reports whether it was accepted.
// Request handlers use it; a dropped job is picked up by the next backfill.
func (w *Worker) Enqueue(job Job) bool {
	if !Enabled() {
		return false
	}
	select {
	case w.queue <- job:
		return true
	default:
		return false
	}
}

func (w *Worker) QueueLen() int { return len(w.queue) }

// Backfill queues every video and recording not yet transcribed, newest
// first. Run it in its own goroutine: it takes hours on a large library. It
// leaves a fifth of the queue free so new uploads and recordings (Enqueue,
// which never waits) still get in, and it waits while the drive is gone
// rather than feed jobs that would all fail at once.
func (w *Worker) Backfill(_ time.Time) {
	if !w.backfilling.CompareAndSwap(false, true) {
		return
	}
	defer w.backfilling.Store(false)
	if !w.store.Available() {
		log.Printf("transcribe: data dir unavailable, backfill skipped")
		return
	}
	jobs, err := w.db.ListTranscribePending(time.Time{}, MaxAttempts)
	if err != nil {
		log.Printf("transcribe: backfill query: %v", err)
		return
	}
	if len(jobs) > 0 {
		log.Printf("transcribe: queuing %d videos and recordings not yet transcribed", len(jobs))
	}
	limit := w.backfillLimit()
	for _, j := range jobs {
		for !w.backfillMayAdd(limit) || !w.Enqueue(j) {
			if !Enabled() {
				return // switched off: switching on backfills again
			}
			time.Sleep(w.backfillPoll)
		}
	}
}

// backfillLimit is how full the backfill may make the queue: all but a fifth
// of it (at least one slot) is left to live jobs.
func (w *Worker) backfillLimit() int {
	reserve := cap(w.queue) / 5
	if reserve < 1 {
		reserve = 1
	}
	if limit := cap(w.queue) - reserve; limit > 0 {
		return limit
	}
	return 1
}

// backfillMayAdd reports whether the backfill may add a job now: the queue
// is below limit and the originals folder is there (the same check as
// sourcePath's).
func (w *Worker) backfillMayAdd(limit int) bool {
	if w.QueueLen() >= limit {
		return false
	}
	_, err := os.Stat(w.store.OriginalsDir())
	return !errors.Is(err, os.ErrNotExist)
}

func (w *Worker) run(job Job) error {
	if t, err := w.db.GetTranscript(job.Kind, job.ID); err != nil {
		return err
	} else if t != nil && t.Status != model.TranscriptFailed {
		return nil
	}
	src, found, err := w.sourcePath(job)
	if err != nil {
		if errors.Is(err, errStorageUnavailable) {
			// The drive is gone, not the media — don't burn a retry attempt.
			return err
		}
		return w.fail(job, err)
	}
	if !found {
		return nil // deleted while queued
	}

	ctx, cancel := context.WithTimeout(switchContext(), jobTimeout)
	defer cancel()
	out, err := Transcribe(ctx, w.tools, w.nice(), src)
	if err != nil && !Enabled() {
		return err // switched off mid-job: not a failed attempt
	}
	if err != nil {
		return w.fail(job, err)
	}
	return w.save(job, out.Status, out.Segments, out.DurationMs)
}

// nice is the nice binary to run the tools under, or "" for normal priority.
func (w *Worker) nice() string {
	if w.lowPriority {
		return w.niceBin
	}
	return ""
}

// sourcePath resolves the file at run time, so a moved data dir or a renamed
// recording is followed. found is false when the media no longer exists.
// It returns errStorageUnavailable (never found=false) when the drive itself
// is unreachable — either Available() already says so, or the originals/
// recordings root is simply gone (unplugged while the node kept running).
func (w *Worker) sourcePath(job Job) (path string, found bool, err error) {
	if !w.store.Available() {
		return "", false, errStorageUnavailable
	}
	switch job.Kind {
	case model.TranscriptVideo:
		p, err := w.db.GetPhoto(job.ID)
		if err != nil || p == nil {
			return "", false, err
		}
		if _, statErr := os.Stat(w.store.OriginalsDir()); errors.Is(statErr, os.ErrNotExist) {
			return "", false, errStorageUnavailable
		}
		path, err := w.store.OriginalPath(p.ID, filepath.Ext(p.Filename))
		if err != nil {
			return "", false, fmt.Errorf("original missing: %w", err)
		}
		return path, true, nil
	case model.TranscriptRecording:
		r, err := w.db.GetRecording(job.ID)
		if err != nil || r == nil {
			return "", false, err
		}
		if _, statErr := os.Stat(w.store.RecordingsDir()); errors.Is(statErr, os.ErrNotExist) {
			return "", false, errStorageUnavailable
		}
		path := w.store.RecordingPath(r.RelPath)
		if _, err := os.Stat(path); err != nil {
			return "", false, fmt.Errorf("recording missing: %w", err)
		}
		return path, true, nil
	}
	return "", false, fmt.Errorf("unknown kind %q", job.Kind)
}

func (w *Worker) command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	return toolCommand(ctx, w.nice(), bin, args...)
}

// runCapturingStderr runs cmd and returns only what it wrote to stderr. Stdout
// is never captured: whisper prints the spoken text there, and it must not
// end up in a log line or the error column.
func runCapturingStderr(cmd *exec.Cmd) ([]byte, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A non-nil, non-*os.File Stdout makes Go plumb it through a pipe rather
	// than /dev/null, so the child gets SIGPIPE and exits when this process
	// dies instead of running forever with nowhere for its output to go.
	cmd.Stdout = io.Discard
	err := cmd.Run()
	return stderr.Bytes(), err
}

func (w *Worker) save(job Job, status string, segs []model.TranscriptSegment, durationMs int64) error {
	lines := make([]string, len(segs))
	for i, s := range segs {
		lines[i] = s.Text
	}
	return w.db.SaveTranscript(&model.Transcript{
		Kind: job.Kind, MediaID: job.ID, Status: status,
		Text: strings.Join(lines, "\n"), Segments: segs,
		Model: filepath.Base(w.tools.Model), DurationMs: durationMs,
	})
}

func (w *Worker) fail(job Job, cause error) error {
	if err := w.db.RecordTranscriptFailure(job.Kind, job.ID, cause.Error()); err != nil {
		log.Printf("transcribe: record failure for %s %s: %v", job.Kind, job.ID, err)
	}
	return cause
}

// commandError keeps the tail of a tool's stderr output, which holds the
// actual error (stdout is never captured — see runCapturingStderr).
func commandError(err error, out []byte) error {
	msg := []rune(strings.TrimSpace(string(out)))
	if len(msg) > 500 {
		msg = msg[len(msg)-500:]
	}
	return fmt.Errorf("%w: %s", err, string(msg))
}

func wavDurationMs(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= wavHeader {
		return 0
	}
	return (info.Size() - wavHeader) * 1000 / wavBytesPerSec
}
