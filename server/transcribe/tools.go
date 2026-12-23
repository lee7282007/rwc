// Package transcribe turns the speech in backed-up videos and recordings into
// text, locally, with whisper.cpp, so AI tools can find what was said.
package transcribe

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Prompt nudges whisper toward Mandarin written in simplified characters.
const Prompt = "以下是普通话的句子。"

// Tools are the executables and models a transcription needs.
type Tools struct {
	FFmpeg   string
	Whisper  string
	Model    string
	VADModel string
}

// searchDirs are checked after PATH: a desktop app started from Finder gives
// the node a PATH without Homebrew's directories.
var searchDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// Find locates everything a transcription needs. The second value names, in
// Chinese, whatever is missing; transcription stays off unless it is empty.
func Find(model, vad string) (Tools, []string) {
	t := Tools{FFmpeg: LookTool("ffmpeg"), Whisper: LookTool("whisper-cli"), Model: model, VADModel: vad}
	var missing []string
	if t.FFmpeg == "" {
		missing = append(missing, "ffmpeg")
	}
	if t.Whisper == "" {
		missing = append(missing, "whisper-cli")
	}
	if !isFile(model) {
		missing = append(missing, "模型 "+filepath.Base(model))
	}
	if !isFile(vad) {
		missing = append(missing, "静音检测模型 "+filepath.Base(vad))
	}
	return t, missing
}

// LookTool finds an executable on PATH or in searchDirs; "" when absent.
func LookTool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range searchDirs {
		if p := filepath.Join(dir, name); isFile(p) {
			return p
		}
	}
	return ""
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// FFmpegArgs extracts the audio track as the 16 kHz mono PCM whisper expects.
func FFmpegArgs(src, wav string) []string {
	return []string{"-nostdin", "-y", "-v", "error", "-i", src,
		"-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wav}
}

// WhisperArgs transcribes wav as Mandarin and writes <prefix>.json.
//
// --vad skips silence, where whisper otherwise invents text; -sns suppresses
// non-speech tokens. Flags checked against whisper-cpp 1.9.1's --help.
func WhisperArgs(t Tools, wav, prefix string) []string {
	return []string{
		"-m", t.Model, "-l", "zh",
		"--vad", "-vm", t.VADModel,
		"-sns", "-t", "4", "-np",
		"-oj", "-of", prefix,
		"--prompt", Prompt,
		"-f", wav,
	}
}
