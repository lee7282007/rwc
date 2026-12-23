// Package vision runs rwc-vision, the macOS helper built from
// server/cmd/rwc-vision: text recognition and scene labels (Vision) and
// place names for GPS positions (CoreLocation).
package vision

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Label is a scene label with the recognizer's confidence.
type Label struct {
	ID         string  `json:"id"`
	Confidence float64 `json:"confidence"`
}

// Findings is what was read from one image.
type Findings struct {
	OK     bool
	Error  string
	Text   []string
	Labels []Label
}

// Analyzer reads the text and scene labels in images, keyed by path.
type Analyzer interface {
	Analyze(ctx context.Context, paths []string) (map[string]Findings, error)
}

// Tool runs the rwc-vision helper.
type Tool struct {
	Bin string
}

// Find looks for rwc-vision next to the running server, then on PATH,
// and returns "" when it is absent.
func Find() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "rwc-vision")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("rwc-vision"); err == nil {
		return p
	}
	return ""
}

// command runs the helper with args under nice where available.
func (t Tool) command(ctx context.Context, args ...string) *exec.Cmd {
	if nice, err := exec.LookPath("nice"); err == nil && runtime.GOOS != "windows" {
		return exec.CommandContext(ctx, nice, append([]string{"-n", "10", t.Bin}, args...)...)
	}
	return exec.CommandContext(ctx, t.Bin, args...)
}

// run executes the helper and returns its stdout, one JSON object per line.
func (t Tool) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := t.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := []rune(strings.TrimSpace(stderr.String()))
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return nil, fmt.Errorf("rwc-vision: %w: %s", err, string(msg))
	}
	return out, nil
}

// eachLine calls fn with every non-empty output line.
func eachLine(out []byte, fn func([]byte)) error {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) > 0 {
			fn(sc.Bytes())
		}
	}
	return sc.Err()
}

// Analyze runs the helper once over paths and parses its output. Lines that
// are not JSON results are ignored.
func (t Tool) Analyze(ctx context.Context, paths []string) (map[string]Findings, error) {
	out, err := t.run(ctx, paths...)
	if err != nil {
		return nil, err
	}
	found := map[string]Findings{}
	err = eachLine(out, func(line []byte) {
		var r struct {
			Path   string   `json:"path"`
			OK     bool     `json:"ok"`
			Error  string   `json:"error"`
			Text   []string `json:"text"`
			Labels []Label  `json:"labels"`
		}
		if json.Unmarshal(line, &r) != nil || r.Path == "" {
			return
		}
		found[r.Path] = Findings{OK: r.OK, Error: r.Error, Text: r.Text, Labels: r.Labels}
	})
	return found, err
}
