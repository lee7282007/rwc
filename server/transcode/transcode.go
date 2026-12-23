// Package transcode makes remote video playback viable.
//
// The library stores originals untouched, which is right for backup but wrong
// for streaming: a 3.8 GB phone video over the relay (measured at ~0.5 MB/s)
// cannot play smoothly, and its moov atom often sits at the end of the file so
// a player must fetch the whole thing before it can start.
//
// So each video also gets a playback rendition: 720p H.264/AAC at roughly
// 2 Mbps with the index moved to the front. Originals are never modified.
package transcode

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Shape of a playback rendition. 720p/2 Mbps fits inside the measured relay
// bandwidth with headroom, and H.264 + AAC in MP4 plays everywhere.
const (
	maxHeight    = 720
	videoBitrate = "2M"
	audioBitrate = "128k"
	// One at a time: this runs on the user's own machine, alongside their work.
	workers = 1
)

type Job struct {
	PhotoID      string
	OriginalPath string
}

type Worker struct {
	dir     string
	queue   chan Job
	onDone  func(photoID string)
	ffmpeg  string
	started sync.Once
}

// NewWorker returns nil when no encoder is available, so callers degrade to
// serving originals rather than failing.
func NewWorker(dataDir string, queueSize int, onDone func(string)) *Worker {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		log.Printf("transcode: ffmpeg not found; remote video will stream originals")
		return nil
	}
	dir := filepath.Join(dataDir, "playback")
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Printf("transcode: cannot create %s: %v", dir, err)
		return nil
	}
	return &Worker{dir: dir, queue: make(chan Job, queueSize), onDone: onDone, ffmpeg: path}
}

// Path is where a photo's rendition lives, whether or not it exists yet.
func (w *Worker) Path(photoID string) string {
	return filepath.Join(w.dir, photoID+".mp4")
}

// Ready reports whether a usable rendition is on disk.
func (w *Worker) Ready(photoID string) bool {
	info, err := os.Stat(w.Path(photoID))
	return err == nil && info.Size() > 0
}

func (w *Worker) Start() {
	w.started.Do(func() {
		for i := 0; i < workers; i++ {
			go func() {
				for job := range w.queue {
					if err := w.run(job); err != nil {
						log.Printf("transcode: %s failed: %v", job.PhotoID, err)
					} else if w.onDone != nil {
						w.onDone(job.PhotoID)
					}
				}
			}()
		}
	})
}

// Enqueue submits a job without blocking, dropping it when the queue is full.
// Use this from request handlers, where waiting would stall the response.
func (w *Worker) Enqueue(job Job) {
	select {
	case w.queue <- job:
	default:
	}
}

// EnqueueWait blocks until the job is accepted.
//
// The backfill has thousands of videos to get through and must not lose them:
// with a plain Enqueue everything past the queue's capacity was silently
// dropped, so a library only advanced by one queue-length per restart.
func (w *Worker) EnqueueWait(job Job) {
	w.queue <- job
}

func (w *Worker) QueueLen() int { return len(w.queue) }

func (w *Worker) run(job Job) error {
	if w.Ready(job.PhotoID) {
		return nil
	}
	if _, err := os.Stat(job.OriginalPath); err != nil {
		return fmt.Errorf("source missing: %w", err)
	}

	out := w.Path(job.PhotoID)
	tmp := out + ".tmp.mp4"
	defer os.Remove(tmp)

	// Bound it so one pathological file can't wedge the queue forever.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()

	cmd := exec.CommandContext(ctx, w.ffmpeg, BuildArgs(job.OriginalPath, tmp)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		msg := string(output)
		if len(msg) > 500 {
			msg = msg[len(msg)-500:] // the tail holds the actual error
		}
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(msg))
	}

	if info, err := os.Stat(tmp); err != nil || info.Size() == 0 {
		return fmt.Errorf("produced no output")
	}
	// Rename last: a half-written file must never look ready.
	return os.Rename(tmp, out)
}

// BuildArgs exposes the encoding choices so they can be asserted in tests.
func BuildArgs(src, dst string) []string {
	return []string{
		"-nostdin", "-y",
		"-i", src,
		// Scale down only — never upscale something already small.
		"-vf", fmt.Sprintf("scale=-2:'min(%d,ih)'", maxHeight),
		// Hardware encoder on Apple silicon, so this stays out of the way of
		// whatever else the machine is doing.
		"-c:v", "h264_videotoolbox",
		"-b:v", videoBitrate,
		"-c:a", "aac",
		"-b:a", audioBitrate,
		// Without this the index sits at the end and a player must fetch the
		// whole video before it can start — the very thing that makes remote
		// playback unusable.
		"-movflags", "+faststart",
		dst,
	}
}

// Remove deletes a rendition, for when its photo is deleted.
func (w *Worker) Remove(photoID string) { os.Remove(w.Path(photoID)) }
