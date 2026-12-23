package transcribe

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/lee7282007/rwc/server/model"
)

// slot lets one transcription run at a time across the node: the library
// queue and WeChat transcription share it, so two whispers never compete for
// the machine.
var slot = make(chan struct{}, 1)

// Outcome is one finished transcription.
type Outcome struct {
	Status     string // model.TranscriptDone, TranscriptNoSpeech or TranscriptNoAudio
	Segments   []model.TranscriptSegment
	DurationMs int64
}

// Transcribe extracts src's audio with ffmpeg and transcribes it with whisper,
// holding the node-wide slot, and waiting for it while it is taken. niceBin,
// when set, runs both tools at low priority. Only stderr is ever captured:
// whisper prints the spoken text on stdout.
func Transcribe(ctx context.Context, t Tools, niceBin, src string) (Outcome, error) {
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return Outcome{}, ctx.Err()
	}
	defer func() { <-slot }()
	return run(ctx, t, niceBin, src)
}

// run is a transcription, slot or not.
func run(ctx context.Context, t Tools, niceBin, src string) (Outcome, error) {
	tmp, err := os.MkdirTemp("", "rwc-asr-")
	if err != nil {
		return Outcome{}, err
	}
	defer os.RemoveAll(tmp)

	wav := filepath.Join(tmp, "audio.wav")
	if errOut, err := runCapturingStderr(toolCommand(ctx, niceBin, t.FFmpeg, FFmpegArgs(src, wav)...)); err != nil {
		if strings.Contains(string(errOut), "does not contain any stream") {
			return Outcome{Status: model.TranscriptNoAudio}, nil
		}
		return Outcome{}, commandError(err, errOut)
	}
	prefix := filepath.Join(tmp, "out")
	if errOut, err := runCapturingStderr(toolCommand(ctx, niceBin, t.Whisper, WhisperArgs(t, wav, prefix)...)); err != nil {
		return Outcome{}, commandError(err, errOut)
	}
	raw, err := os.ReadFile(prefix + ".json")
	if err != nil {
		return Outcome{}, fmt.Errorf("whisper wrote no result: %w", err)
	}
	segs, err := ParseWhisperJSON(raw)
	if err != nil {
		return Outcome{}, err
	}
	out := Outcome{Status: model.TranscriptDone, Segments: Clean(segs), DurationMs: wavDurationMs(wav)}
	if len(out.Segments) == 0 {
		out.Status = model.TranscriptNoSpeech
	}
	return out, nil
}

// NiceBin returns the path of "nice", or "" where it is unavailable.
func NiceBin() string {
	p, _ := exec.LookPath("nice")
	return p
}

// toolCommand runs bin under niceBin when that is set.
func toolCommand(ctx context.Context, niceBin, bin string, args ...string) *exec.Cmd {
	if niceBin != "" && runtime.GOOS != "windows" {
		return exec.CommandContext(ctx, niceBin, append([]string{"-n", "10", bin}, args...)...)
	}
	return exec.CommandContext(ctx, bin, args...)
}
