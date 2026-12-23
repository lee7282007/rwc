package transcribe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hasPair(args []string, flag, value string) bool {
	for i, a := range args {
		if a == flag && i+1 < len(args) && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestFFmpegExtractsMono16kPCM(t *testing.T) {
	args := FFmpegArgs("/in.mov", "/out.wav")
	for _, p := range [][2]string{{"-i", "/in.mov"}, {"-ac", "1"}, {"-ar", "16000"}, {"-c:a", "pcm_s16le"}} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("missing %s %s in %v", p[0], p[1], args)
		}
	}
	if args[len(args)-1] != "/out.wav" || !contains(args, "-vn") {
		t.Errorf("args = %v", args)
	}
}

func TestWhisperArgsMandarinWithVADAndJSON(t *testing.T) {
	tools := Tools{Model: "/m/model.bin", VADModel: "/m/vad.bin"}
	args := WhisperArgs(tools, "/tmp/a.wav", "/tmp/out")
	for _, p := range [][2]string{{"-m", "/m/model.bin"}, {"-l", "zh"}, {"-vm", "/m/vad.bin"},
		{"-t", "4"}, {"-of", "/tmp/out"}, {"--prompt", Prompt}, {"-f", "/tmp/a.wav"}} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("missing %s %s in %v", p[0], p[1], args)
		}
	}
	for _, f := range []string{"--vad", "-sns", "-np", "-oj"} {
		if !contains(args, f) {
			t.Errorf("missing %s in %v", f, args)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func writeExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A desktop app started from Finder hands the node a PATH without Homebrew's
// directories, so Find must also look there.
func TestFindFallsBackToHomebrewDirs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	brew := t.TempDir()
	old := searchDirs
	searchDirs = []string{brew}
	t.Cleanup(func() { searchDirs = old })
	writeExe(t, brew, "ffmpeg")
	writeExe(t, brew, "whisper-cli")
	models := t.TempDir()
	model := filepath.Join(models, "m.bin")
	vad := filepath.Join(models, "v.bin")
	os.WriteFile(model, []byte("x"), 0644)
	os.WriteFile(vad, []byte("x"), 0644)

	tools, missing := Find(model, vad)
	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}
	if tools.FFmpeg != filepath.Join(brew, "ffmpeg") || tools.Whisper != filepath.Join(brew, "whisper-cli") ||
		tools.Model != model || tools.VADModel != vad {
		t.Errorf("tools = %+v", tools)
	}
}

func TestFindReportsWhatIsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	old := searchDirs
	searchDirs = []string{t.TempDir()}
	t.Cleanup(func() { searchDirs = old })
	_, missing := Find("/nope/ggml-large.bin", "/nope/ggml-silero.bin")
	got := strings.Join(missing, "、")
	for _, want := range []string{"ffmpeg", "whisper-cli", "ggml-large.bin", "ggml-silero.bin"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q not reported: %s", want, got)
		}
	}
}
