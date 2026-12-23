package transcribe

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

const ffmpegOK = `#!/bin/sh
for last in "$@"; do :; done
head -c 32044 /dev/zero > "$last"
`

const ffmpegNoAudio = `#!/bin/sh
echo "[out#0/wav @ 0x1] Output file does not contain any stream" >&2
exit 234
`

func whisperWriting(json string) string {
	return `#!/bin/sh
while [ $# -gt 0 ]; do
  if [ "$1" = "-of" ]; then out="$2"; fi
  shift
done
cat > "$out.json" <<'JSON'
` + json + `
JSON
`
}

const whisperFails = `#!/bin/sh
echo "failed to load model" >&2
exit 3
`

type fixture struct {
	w        *Worker
	db       *database.DB
	store    *storage.Storage
	storeDir string
	dbDir    string
}

func newFixture(t *testing.T, ffmpeg, whisper string) *fixture {
	t.Helper()
	bin := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dbDir := t.TempDir()
	db, err := database.Open(dbDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	storeDir := t.TempDir()
	store, err := storage.New(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	tools := Tools{FFmpeg: write("ffmpeg", ffmpeg), Whisper: write("whisper-cli", whisper),
		Model: filepath.Join(bin, "ggml-test.bin"), VADModel: filepath.Join(bin, "vad.bin")}
	return &fixture{w: NewWorker(db, store, tools, 10), db: db, store: store, storeDir: storeDir, dbDir: dbDir}
}

func (f *fixture) addVideo(t *testing.T, id string) {
	t.Helper()
	dir := filepath.Join(f.storeDir, "originals", "2026", "09")
	os.MkdirAll(dir, 0755)
	if err := os.WriteFile(filepath.Join(dir, id+".mov"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := f.db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".mov", MimeType: "video/quicktime",
		Size: 5, Checksum: id, DeviceID: "d1", TakenAt: &now}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) result(t *testing.T, kind, id string) *model.Transcript {
	t.Helper()
	got, err := f.db.GetTranscript(kind, id)
	if err != nil || got == nil {
		t.Fatalf("GetTranscript(%s,%s) = %v, %v", kind, id, got, err)
	}
	return got
}

const speechJSON = `{"transcription":[
 {"offsets":{"from":0,"to":1500},"text":" 大家好。"},
 {"offsets":{"from":1500,"to":2000},"text":"[音乐]"},
 {"offsets":{"from":2000,"to":4000},"text":"今天讲溯源。"}]}`

func TestRunStoresCleanedTranscript(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	f.addVideo(t, "v1")
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "v1"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	got := f.result(t, model.TranscriptVideo, "v1")
	if got.Status != model.TranscriptDone || got.Text != "大家好。\n今天讲溯源。" || len(got.Segments) != 2 {
		t.Errorf("transcript = %+v", got)
	}
	if got.Model != "ggml-test.bin" || got.DurationMs != 1000 {
		t.Errorf("model/duration = %q/%d", got.Model, got.DurationMs)
	}
}

func TestRunMarksVideoWithoutAudio(t *testing.T) {
	f := newFixture(t, ffmpegNoAudio, whisperFails)
	f.addVideo(t, "silent")
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "silent"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := f.result(t, model.TranscriptVideo, "silent"); got.Status != model.TranscriptNoAudio {
		t.Errorf("status = %q, want no_audio", got.Status)
	}
}

func TestRunMarksNoSpeechWhenOnlyNoiseRemains(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(`{"transcription":[{"offsets":{"from":0,"to":900},"text":"(掌声)"}]}`))
	f.addVideo(t, "clap")
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "clap"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := f.result(t, model.TranscriptVideo, "clap"); got.Status != model.TranscriptNoSpeech || got.Text != "" {
		t.Errorf("transcript = %+v", got)
	}
}

func TestRunRecordsFailureWithToolOutput(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperFails)
	f.addVideo(t, "bad")
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "bad"}); err == nil {
		t.Fatal("run succeeded with a failing whisper")
	}
	got := f.result(t, model.TranscriptVideo, "bad")
	if got.Status != model.TranscriptFailed || got.Attempts != 1 || !strings.Contains(got.Error, "failed to load model") {
		t.Errorf("transcript = %+v", got)
	}
}

func TestRunTranscribesRecordingByCurrentPath(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	rel := "2026/2026-09-28 1000 周会.m4a"
	os.MkdirAll(filepath.Dir(f.store.RecordingPath(rel)), 0755)
	os.WriteFile(f.store.RecordingPath(rel), []byte("audio"), 0644)
	f.db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: rel, Size: 5,
		RecordedAt: time.Now(), Checksum: "c", DeviceID: "d1"})
	if err := f.w.run(Job{Kind: model.TranscriptRecording, ID: "r1"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := f.result(t, model.TranscriptRecording, "r1"); got.Status != model.TranscriptDone {
		t.Errorf("status = %q", got.Status)
	}
}

// A photo deleted while its job waited in the queue is simply skipped.
func TestRunSkipsDeletedMedia(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "gone"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, _ := f.db.GetTranscript(model.TranscriptVideo, "gone"); got != nil {
		t.Errorf("wrote a transcript for missing media: %+v", got)
	}
}

// A finished item is never redone, whoever queues it again.
func TestRunKeepsExistingResult(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperFails)
	f.addVideo(t, "v1")
	f.db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone, Text: "旧"})
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "v1"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := f.result(t, model.TranscriptVideo, "v1"); got.Text != "旧" {
		t.Errorf("existing result overwritten: %+v", got)
	}
}

func TestEnqueueReportsFullQueue(t *testing.T) {
	w := &Worker{queue: make(chan Job, 1)}
	if !w.Enqueue(Job{Kind: "video", ID: "a"}) {
		t.Error("first Enqueue rejected")
	}
	if w.Enqueue(Job{Kind: "video", ID: "b"}) {
		t.Error("Enqueue accepted past capacity")
	}
	if w.QueueLen() != 1 {
		t.Errorf("QueueLen = %d", w.QueueLen())
	}
}

// The drive going away mid-run must not look like the media is missing: no
// failure recorded, no attempt burned.
func TestRunDoesNotBurnRetryWhenStorageUnavailable(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	f.addVideo(t, "v1")
	if err := os.RemoveAll(f.storeDir); err != nil {
		t.Fatal(err)
	}
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "v1"}); err == nil {
		t.Fatal("run succeeded with the data dir gone")
	}
	if got, _ := f.db.GetTranscript(model.TranscriptVideo, "v1"); got != nil {
		t.Errorf("recorded a failed attempt for a missing drive: %+v", got)
	}
}

func TestBackfillSkippedWhenStorageUnavailable(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// A store whose root cannot be created at all: unavailable from the start.
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	store, err := storage.New(filepath.Join(blocked, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if store.Available() {
		t.Fatal("expected an unavailable store for this test")
	}
	w := NewWorker(db, store, Tools{}, 10)
	w.Backfill(time.Now())
	if w.QueueLen() != 0 {
		t.Errorf("QueueLen = %d, want 0 when the storage is unavailable", w.QueueLen())
	}
}

const whisperLeaksStdout = `#!/bin/sh
echo "SECRET-SPEECH"
echo "boom" >&2
exit 1
`

// whisper prints the transcript to stdout; that must never end up in a log or
// the error column. Only stderr (the actual error) may be captured.
func TestRunNeverCapturesWhisperStdout(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperLeaksStdout)
	f.addVideo(t, "v1")
	if err := f.w.run(Job{Kind: model.TranscriptVideo, ID: "v1"}); err == nil {
		t.Fatal("run succeeded with a failing whisper")
	}
	got := f.result(t, model.TranscriptVideo, "v1")
	if !strings.Contains(got.Error, "boom") {
		t.Errorf("error = %q, want it to contain stderr's %q", got.Error, "boom")
	}
	if strings.Contains(got.Error, "SECRET-SPEECH") {
		t.Errorf("error leaked whisper's stdout (the spoken text): %q", got.Error)
	}
}

// When "nice" is not on the worker (LookPath failed at construction), tools
// still run instead of the job failing outright.
func TestCommandRunsDirectlyWhenNiceUnavailable(t *testing.T) {
	w := &Worker{lowPriority: true} // niceBin left "" — simulates nice missing
	cmd := w.command(context.Background(), "/bin/echo", "hi")
	if filepath.Base(cmd.Path) != "echo" {
		t.Errorf("cmd.Path = %q, want the tool run directly without nice", cmd.Path)
	}
}

// A node killed mid-job leaves a large WAV behind under a rwc-asr-*
// temp dir; Start must sweep those before it begins taking jobs. A dir that
// is still fresh — such as one belonging to a second node's in-flight job —
// must survive the sweep.
func TestStartRemovesStaleTempDirs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	stale, err := os.MkdirTemp(tmp, "rwc-asr-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "audio.wav"), []byte("leftover"), 0644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-jobTimeout - time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	fresh, err := os.MkdirTemp(tmp, "rwc-asr-")
	if err != nil {
		t.Fatal(err)
	}

	w := &Worker{queue: make(chan Job, 1)}
	w.Start()

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale temp dir %s still exists after Start", stale)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh temp dir %s should have survived the sweep: %v", fresh, err)
	}
}

func TestBackfillQueuesPendingItems(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	f.addVideo(t, "v1")
	f.addVideo(t, "v2")
	f.db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v2", Status: model.TranscriptDone})
	f.w.Backfill(time.Now())
	if f.w.QueueLen() != 1 {
		t.Fatalf("QueueLen = %d, want 1", f.w.QueueLen())
	}
	if j := <-f.w.queue; j.ID != "v1" || j.Kind != model.TranscriptVideo {
		t.Errorf("queued %+v", j)
	}
}

// The startup backfill reaches all history, not only the last 30 days.
func TestBackfillQueuesOldVideosToo(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	f.addVideo(t, "recent")
	old := time.Now().AddDate(-2, 0, 0)
	dir := filepath.Join(f.storeDir, "originals", "2024", "09")
	os.MkdirAll(dir, 0755)
	if err := os.WriteFile(filepath.Join(dir, "old.mov"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := f.db.CreatePhoto(&model.Photo{ID: "old", Filename: "old.mov", MimeType: "video/quicktime",
		Size: 5, Checksum: "old", DeviceID: "d1", TakenAt: &old}); err != nil {
		t.Fatal(err)
	}
	// Backdate created_at so the test discriminates from a 30-day cutoff.
	conn, err := sql.Open("sqlite", filepath.Join(f.dbDir, "rwc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`UPDATE photos SET created_at = ? WHERE id = 'old'`, old.UTC().Format("2006-01-02 15:04:05")); err != nil {
		t.Fatal(err)
	}
	f.w.Backfill(time.Now())
	if f.w.QueueLen() != 2 {
		t.Fatalf("QueueLen = %d, want both the recent and the two-year-old video", f.w.QueueLen())
	}
	if j := <-f.w.queue; j.ID != "recent" {
		t.Errorf("first queued = %s, want the newest first", j.ID)
	}
}

// waitFor polls cond for up to five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// The all-history backfill keeps a fifth of the queue free (queue 10: at
// most 8 from the backfill), so a live upload's non-blocking Enqueue still
// gets in; as the queue drains the backfill feeds the rest.
func TestBackfillLeavesRoomForLiveUploads(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	f.w.backfillPoll = time.Millisecond
	for i := 0; i < 20; i++ {
		f.addVideo(t, fmt.Sprintf("v%02d", i))
	}
	done := make(chan struct{})
	go func() { f.w.Backfill(time.Now()); close(done) }()
	waitFor(t, "the backfill to fill the queue", func() bool { return f.w.QueueLen() >= 8 })
	time.Sleep(30 * time.Millisecond) // many polls
	if n := f.w.QueueLen(); n != 8 {
		t.Fatalf("queue holds %d while backfilling, want 8 (two slots kept free)", n)
	}
	if !f.w.Enqueue(Job{Kind: model.TranscriptVideo, ID: "live"}) {
		t.Fatal("a live upload was refused while backfilling")
	}
	got := map[string]bool{}
	timeout := time.After(5 * time.Second)
	for len(got) < 21 {
		select {
		case j := <-f.w.queue:
			got[j.ID] = true
			if n := f.w.QueueLen(); n > 8 {
				t.Fatalf("queue holds %d while backfilling, want at most 8", n)
			}
		case <-timeout:
			t.Fatalf("delivered %d of 21 jobs", len(got))
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Backfill did not finish after the queue drained")
	}
	for i := 0; i < 20; i++ {
		if id := fmt.Sprintf("v%02d", i); !got[id] {
			t.Errorf("%s never queued", id)
		}
	}
	if !got["live"] {
		t.Error("the live upload was lost")
	}
}

// With the originals folder gone (drive unplugged while the node runs) the
// backfill queues nothing, since every job would fail at once; it resumes
// when the drive is back.
func TestBackfillWaitsForTheDrive(t *testing.T) {
	f := newFixture(t, ffmpegOK, whisperWriting(speechJSON))
	f.w.backfillPoll = time.Millisecond
	f.addVideo(t, "v1")
	f.addVideo(t, "v2")
	originals := f.store.OriginalsDir()
	if err := os.Rename(originals, originals+".unplugged"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { f.w.Backfill(time.Now()); close(done) }()
	time.Sleep(30 * time.Millisecond)
	if n := f.w.QueueLen(); n != 0 {
		t.Fatalf("backfill queued %d with the drive gone, want 0", n)
	}
	if err := os.Rename(originals+".unplugged", originals); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Backfill did not resume when the drive came back")
	}
	if n := f.w.QueueLen(); n != 2 {
		t.Fatalf("queued %d after the drive came back, want 2", n)
	}
}
