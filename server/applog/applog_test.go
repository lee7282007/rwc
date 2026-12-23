package applog

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRotatingFileRollsOverAndKeepsOnlyTheNewest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "node.log")
	f, err := openRotating(path, 100, 3)
	if err != nil {
		t.Fatalf("openRotating() error = %v", err)
	}
	defer f.Close()

	// 10 lines of ~40 bytes against a 100-byte limit forces several rotations.
	for i := 0; i < 10; i++ {
		fmt.Fprintf(f, "line %02d %s\n", i, strings.Repeat("x", 30))
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("current log missing: %v", err)
	}
	for n := 1; n <= 3; n++ {
		if _, err := os.Stat(fmt.Sprintf("%s.%d", path, n)); err != nil {
			t.Errorf("rotation %d missing: %v", n, err)
		}
	}
	if _, err := os.Stat(path + ".4"); err == nil {
		t.Error("kept more rotations than asked for; old logs must be pruned")
	}

	current, _ := os.ReadFile(path)
	if !strings.Contains(string(current), "line 09") {
		t.Errorf("the newest line should be in the current file, got %q", current)
	}
	if info, _ := os.Stat(path); info.Size() > 100 {
		t.Errorf("current file is %d bytes, over the 100-byte limit", info.Size())
	}
}

// A restart must continue the existing log rather than truncate it — the lines
// written just before a crash are the whole point.
func TestRotatingFileAppendsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.log")
	first, _ := openRotating(path, 1<<20, 3)
	fmt.Fprintln(first, "before restart")
	first.Close()

	second, _ := openRotating(path, 1<<20, 3)
	fmt.Fprintln(second, "after restart")
	second.Close()

	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "before restart") || !strings.Contains(string(got), "after restart") {
		t.Errorf("log lost lines across a reopen: %q", got)
	}
}

func TestRotatingFileIsSafeForConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.log")
	f, _ := openRotating(path, 2000, 5)
	defer f.Close()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				fmt.Fprintf(f, "g%d-%03d\n", g, i)
			}
		}(g)
	}
	wg.Wait()

	// Every line must survive whole: no interleaving inside a line.
	total := 0
	for _, p := range []string{path, path + ".1", path + ".2", path + ".3", path + ".4", path + ".5"} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			if !strings.HasPrefix(line, "g") || len(line) != 6 {
				t.Fatalf("corrupted line %q in %s", line, p)
			}
			total++
		}
	}
	if total == 0 {
		t.Fatal("nothing was written")
	}
}

func TestSetupSendsTheStandardLoggerToDisk(t *testing.T) {
	dir := t.TempDir()
	var console bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })

	closeLogs, err := setup(dir, &console)
	if err != nil {
		t.Fatalf("setup() error = %v", err)
	}
	log.Printf("node started")
	closeLogs()

	onDisk, err := os.ReadFile(filepath.Join(dir, LogFileName))
	if err != nil {
		t.Fatalf("log file not created: %v", err)
	}
	if !strings.Contains(string(onDisk), "node started") {
		t.Errorf("log file = %q, want the logged line", onDisk)
	}
	// The desktop app shows the node's stdout live, so it must keep getting it.
	if !strings.Contains(console.String(), "node started") {
		t.Errorf("console = %q, want the line mirrored", console.String())
	}
}

func TestSetupPreparesTheCrashFile(t *testing.T) {
	dir := t.TempDir()
	prevOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(prevOut) })

	closeLogs, err := setup(dir, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("setup() error = %v", err)
	}
	defer closeLogs()

	if _, err := os.Stat(filepath.Join(dir, CrashFileName)); err != nil {
		t.Errorf("crash file not created up front: %v", err)
	}
}
