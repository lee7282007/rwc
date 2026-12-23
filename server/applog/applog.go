// Package applog gives the storage node a log that outlives the process.
//
// The node used to log only to stdout, which the desktop app keeps in memory.
// When the node stopped — twice in one week — the lines that would have said
// why went with it. Writing to disk under the state directory means the next
// stop leaves a record, including a Go runtime crash, which bypasses the
// standard logger entirely.
package applog

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"

	"github.com/gin-gonic/gin"
)

const (
	LogFileName   = "rwc-server.log"
	CrashFileName = "rwc-server-crash.log"

	// Roughly a few weeks of normal operation. Access logs are deliberately not
	// written here: a single scroll through the grid would drown everything else.
	maxFileBytes = 5 << 20
	keepFiles    = 5
)

// Setup mirrors the standard logger to a rotating file in dir and routes Go
// runtime crash output to a crash file beside it. The returned function closes
// both; call it on shutdown.
func Setup(dir string) (func(), error) {
	return setup(dir, os.Stdout)
}

func setup(dir string, console io.Writer) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	logFile, err := openRotating(filepath.Join(dir, LogFileName), maxFileBytes, keepFiles)
	if err != nil {
		return nil, err
	}
	both := io.MultiWriter(console, logFile)
	log.SetOutput(both)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	// Errors gin recovers from (a handler panic) matter; its access log doesn't.
	gin.DefaultErrorWriter = io.MultiWriter(os.Stderr, logFile)

	crash, err := os.OpenFile(filepath.Join(dir, CrashFileName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		logFile.Close()
		return nil, fmt.Errorf("open crash file: %w", err)
	}
	// A fatal runtime error prints to stderr and exits without touching the
	// standard logger. This is the only way to keep that output.
	if err := debug.SetCrashOutput(crash, debug.CrashOptions{}); err != nil {
		log.Printf("applog: crash output not captured: %v", err)
	}

	return func() {
		log.SetOutput(console)
		gin.DefaultErrorWriter = os.Stderr
		logFile.Close()
		crash.Close()
	}, nil
}

// rotatingFile appends to path and, once it passes maxBytes, shifts it to
// path.1, path.1 to path.2 and so on, keeping at most keep old files.
type rotatingFile struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	keep     int
	file     *os.File
	size     int64
}

func openRotating(path string, maxBytes int64, keep int) (*rotatingFile, error) {
	r := &rotatingFile{path: path, maxBytes: maxBytes, keep: keep}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("stat log file: %w", err)
	}
	r.file, r.size = f, info.Size()
	return nil
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.size > 0 && r.size+int64(len(p)) > r.maxBytes {
		if err := r.rotate(); err != nil {
			// Keep logging into the oversized file rather than lose the line.
			fmt.Fprintf(os.Stderr, "applog: rotate failed: %v\n", err)
		}
	}
	n, err := r.file.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingFile) rotate() error {
	if err := r.file.Close(); err != nil {
		return err
	}
	os.Remove(fmt.Sprintf("%s.%d", r.path, r.keep))
	for i := r.keep - 1; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", r.path, i), fmt.Sprintf("%s.%d", r.path, i+1))
	}
	if err := os.Rename(r.path, r.path+".1"); err != nil && !os.IsNotExist(err) {
		// Reopen what we have so writes keep working.
		_ = r.open()
		return err
	}
	return r.open()
}

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.file.Close()
}

// Dir is where the node's logs live for a given state directory.
func Dir(stateDir string) string { return filepath.Join(stateDir, "logs") }
