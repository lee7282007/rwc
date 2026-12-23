package transcribe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Voice input does not wait behind a long transcription holding the slot.
func TestQuickDoesNotWaitForTheSlot(t *testing.T) {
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
	src := filepath.Join(t.TempDir(), "voice.m4a")
	if err := os.WriteFile(src, []byte("audio"), 0644); err != nil {
		t.Fatal(err)
	}
	slot <- struct{}{}
	defer func() { <-slot }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	text, err := Quick(ctx, tools, src)
	if err != nil || text == "" {
		t.Fatalf("Quick = %q, %v", text, err)
	}

	SetEnabled(false)
	defer SetEnabled(true)
	if _, err := Quick(ctx, tools, src); !errors.Is(err, ErrOff) {
		t.Fatalf("Quick with transcription off = %v", err)
	}
}

func TestChineseGetsFullWidthMarks(t *testing.T) {
	if got := fullWidth("看看行情,然后写进备忘录? ok, fine"); got != "看看行情，然后写进备忘录？ ok, fine" {
		t.Errorf("got %q", got)
	}
}

func TestWordsKeepTheirSpaces(t *testing.T) {
	for _, c := range []struct {
		a, b rune
		want bool
	}{{'d', 'w', true}, {'好', 'o', false}, {'。', '我', false}, {'3', 'G', true}} {
		if got := wordy(c.a) && wordy(c.b); got != c.want {
			t.Errorf("%c|%c spaced = %v", c.a, c.b, got)
		}
	}
}

// TestRealQuick runs voice input on the real whisper. Opt-in:
//
//	RWC_ASR_CLIP=/path/to/voice.m4a go test ./transcribe -run TestRealQuick -v
func TestRealQuick(t *testing.T) {
	clip := os.Getenv("RWC_ASR_CLIP")
	if clip == "" {
		t.Skip("set RWC_ASR_CLIP to run against real whisper")
	}
	cfgDir, _ := os.UserConfigDir()
	models := filepath.Join(cfgDir, "RWC", "models")
	tools, missing := Find(filepath.Join(models, "ggml-large-v3-turbo-q5_0.bin"), filepath.Join(models, "ggml-silero-v5.1.2.bin"))
	if len(missing) > 0 {
		t.Skipf("missing %v", missing)
	}
	start := time.Now()
	text, err := Quick(context.Background(), tools, clip)
	t.Logf("took %s: %q", time.Since(start), text)
	if err != nil || text == "" {
		t.Fatalf("Quick = %q, %v", text, err)
	}
}
