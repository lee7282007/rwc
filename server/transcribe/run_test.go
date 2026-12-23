package transcribe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Library and WeChat transcription share one slot: while it is taken, a
// transcription waits instead of starting a second whisper.
func TestTranscribeWaitsForTheSharedSlot(t *testing.T) {
	slot <- struct{}{}
	defer func() { <-slot }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Transcribe(ctx, Tools{}, "", "/nonexistent"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Transcribe with the slot taken = %v, want it to wait until the deadline", err)
	}
}

func TestTranscribeReturnsCleanedSegments(t *testing.T) {
	bin := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tools := Tools{FFmpeg: write("ffmpeg", ffmpegOK), Whisper: write("whisper-cli", whisperWriting(speechJSON)),
		Model: filepath.Join(bin, "m.bin"), VADModel: filepath.Join(bin, "v.bin")}
	src := filepath.Join(t.TempDir(), "voice.wav")
	if err := os.WriteFile(src, []byte("audio"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := Transcribe(context.Background(), tools, "", src)
	if err != nil || out.Status != model.TranscriptDone || len(out.Segments) == 0 || out.DurationMs <= 0 {
		t.Fatalf("Transcribe = %+v, %v", out, err)
	}

	noAudio := tools
	noAudio.FFmpeg = write("ffmpeg-silent", ffmpegNoAudio)
	if out, err := Transcribe(context.Background(), noAudio, "", src); err != nil || out.Status != model.TranscriptNoAudio {
		t.Fatalf("Transcribe without audio = %+v, %v; want no_audio", out, err)
	}
}
