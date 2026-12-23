package transcribe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

// TestRealWhisper runs the real ffmpeg + whisper-cli on a sample video. Opt-in:
//
//	RWC_ASR_SAMPLE=/path/to/video.mp4 RWC_ASR_EXPECT=溯源 go test ./transcribe -run TestRealWhisper -v
func TestRealWhisper(t *testing.T) {
	sample := os.Getenv("RWC_ASR_SAMPLE")
	if sample == "" {
		t.Skip("set RWC_ASR_SAMPLE to run against real whisper")
	}
	cfgDir, _ := os.UserConfigDir()
	models := filepath.Join(cfgDir, "RWC", "models")
	tools, missing := Find(filepath.Join(models, "ggml-large-v3-turbo-q5_0.bin"), filepath.Join(models, "ggml-silero-v5.1.2.bin"))
	if len(missing) > 0 {
		t.Skipf("missing %v", missing)
	}
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	storeDir := t.TempDir()
	store, _ := storage.New(storeDir)
	dir := filepath.Join(storeDir, "originals", "2026", "09")
	os.MkdirAll(dir, 0755)
	ext := filepath.Ext(sample)
	if err := os.Symlink(sample, filepath.Join(dir, "sample"+ext)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	db.CreatePhoto(&model.Photo{ID: "sample", Filename: "sample" + ext, MimeType: "video/mp4", Size: 1,
		Checksum: "s", DeviceID: "d", TakenAt: &now})

	w := NewWorker(db, store, tools, 1)
	start := time.Now()
	if err := w.run(Job{Kind: model.TranscriptVideo, ID: "sample"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, _ := db.GetTranscript(model.TranscriptVideo, "sample")
	t.Logf("status=%s segments=%d audio=%dms took=%s\n%s", got.Status, len(got.Segments), got.DurationMs, time.Since(start), got.Text)
	if want := os.Getenv("RWC_ASR_EXPECT"); want != "" && !strings.Contains(got.Text, want) {
		t.Errorf("transcript lacks %q", want)
	}
}
