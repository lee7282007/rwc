package transcode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func argsFor(t *testing.T) []string {
	t.Helper()
	return BuildArgs("/in.mov", "/out.mp4")
}

func hasFlag(args []string, flag, value string) bool {
	for i, a := range args {
		if a == flag && i+1 < len(args) && args[i+1] == value {
			return true
		}
	}
	return false
}

// Without faststart the index lands at the end of the file and a player has to
// download the whole video before it can begin — which is the entire problem
// this package exists to solve.
func TestEncodingPutsTheIndexUpFront(t *testing.T) {
	if !hasFlag(argsFor(t), "-movflags", "+faststart") {
		t.Error("missing -movflags +faststart")
	}
}

func TestEncodingTargetsWidelyPlayableCodecs(t *testing.T) {
	args := argsFor(t)
	if !hasFlag(args, "-c:v", "h264_videotoolbox") {
		t.Error("video codec is not H.264")
	}
	if !hasFlag(args, "-c:a", "aac") {
		t.Error("audio codec is not AAC")
	}
}

// Upscaling a small clip would cost space and quality for nothing.
func TestScaleOnlyReducesHeight(t *testing.T) {
	args := argsFor(t)
	var vf string
	for i, a := range args {
		if a == "-vf" && i+1 < len(args) {
			vf = args[i+1]
		}
	}
	if !strings.Contains(vf, "min(") {
		t.Errorf("scale filter %q should clamp with min(), not force a height", vf)
	}
}

func TestBitrateFitsRelayBandwidth(t *testing.T) {
	// The relay measured ~0.5 MB/s ≈ 4 Mbps; the rendition must sit well under
	// that or remote playback still stalls.
	if !hasFlag(argsFor(t), "-b:v", "2M") {
		t.Error("video bitrate is not the expected 2M")
	}
}

func TestReadyRejectsMissingAndEmpty(t *testing.T) {
	dir := t.TempDir()
	w := &Worker{dir: dir}

	if w.Ready("nope") {
		t.Error("Ready reported a rendition that does not exist")
	}

	// A zero-byte file is what a crashed encode leaves behind; it must not be
	// served as if it were a video.
	empty := filepath.Join(dir, "empty.mp4")
	if err := os.WriteFile(empty, nil, 0644); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}
	if w.Ready("empty") {
		t.Error("Ready accepted a zero-byte rendition")
	}

	good := filepath.Join(dir, "good.mp4")
	if err := os.WriteFile(good, []byte("data"), 0644); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}
	if !w.Ready("good") {
		t.Error("Ready rejected a real rendition")
	}
}

func TestRunFailsWhenSourceMissing(t *testing.T) {
	w := &Worker{dir: t.TempDir(), ffmpeg: "/bin/false"}
	err := w.run(Job{PhotoID: "p1", OriginalPath: "/does/not/exist.mov"})
	if err == nil {
		t.Error("run succeeded with a missing source")
	}
}

// A failed encode must leave nothing behind that Ready would accept.
func TestFailedEncodeLeavesNoRendition(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mov")
	os.WriteFile(src, []byte("not really a video"), 0644)

	w := &Worker{dir: dir, ffmpeg: "/bin/false"} // always exits non-zero
	if err := w.run(Job{PhotoID: "p1", OriginalPath: src}); err == nil {
		t.Fatal("run succeeded with a failing encoder")
	}
	if w.Ready("p1") {
		t.Error("a failed encode left a rendition behind")
	}
}

func TestEnqueueDropsWhenFull(t *testing.T) {
	w := &Worker{dir: t.TempDir(), queue: make(chan Job, 1)}
	w.Enqueue(Job{PhotoID: "a"})
	w.Enqueue(Job{PhotoID: "b"}) // must not block
	if w.QueueLen() != 1 {
		t.Errorf("QueueLen = %d, want 1", w.QueueLen())
	}
}

// The backfill must not lose work: dropping past the queue capacity meant a
// library only advanced by one queue-length per restart.
func TestEnqueueWaitDoesNotDrop(t *testing.T) {
	w := &Worker{dir: t.TempDir(), queue: make(chan Job, 2)}

	done := make(chan struct{})
	go func() {
		for i := 0; i < 5; i++ {
			w.EnqueueWait(Job{PhotoID: "p"})
		}
		close(done)
	}()

	// Drain as a worker would; all five must arrive.
	got := 0
	for got < 5 {
		<-w.queue
		got++
	}
	<-done
	if got != 5 {
		t.Errorf("received %d jobs, want 5", got)
	}
}
