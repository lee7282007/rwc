package parentwatch

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestFromArgs(t *testing.T) {
	cases := []struct {
		args []string
		pid  int
		ok   bool
	}{
		{nil, 0, false},
		{[]string{"--no-browser"}, 0, false},
		{[]string{"--no-browser", "--parent-pid", "4242"}, 4242, true},
		{[]string{"--parent-pid=4242", "--no-browser"}, 4242, true},
		{[]string{"--parent-pid"}, 0, false},
		{[]string{"--parent-pid", "--no-browser"}, 0, false},
		{[]string{"--parent-pid", "app"}, 0, false},
		{[]string{"--parent-pid=0"}, 0, false},
		{[]string{"--parent-pid", "-7"}, 0, false},
	}
	for _, c := range cases {
		pid, ok := FromArgs(c.args)
		if pid != c.pid || ok != c.ok {
			t.Errorf("FromArgs(%q) = %d, %v; want %d, %v", c.args, pid, ok, c.pid, c.ok)
		}
	}
}

// The test binary's own parent (go test) outlives the test.
func TestGoneStaysOpenWhileTheParentLives(t *testing.T) {
	gone := Gone(os.Getppid(), 10*time.Millisecond)
	select {
	case <-gone:
		t.Fatal("reported the parent gone while it is running")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestGoneClosesForAProcessThatDoesNotExist(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	// Reaped, so the pid names no process (barring a reuse within the test).
	select {
	case <-Gone(cmd.Process.Pid, 10*time.Millisecond):
	case <-time.After(3 * time.Second):
		t.Fatal("a process that has exited was not reported gone")
	}
}

// The case the node is for: the app that started it quits or is killed, and
// the node, now an orphan, has to notice by itself. A middle process stands in
// for the app: it starts a watcher on itself, waits until it is watching, and
// exits without waiting for it.
func TestGoneClosesWhenTheParentExits(t *testing.T) {
	dir := t.TempDir()
	middle := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	middle.Env = append(os.Environ(), "PARENTWATCH_ROLE=middle", "PARENTWATCH_DIR="+dir)
	out, err := middle.CombinedOutput()
	if err != nil {
		t.Fatalf("middle process: %v\n%s", err, out)
	}

	result := filepath.Join(dir, "result")
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(result)
		if err == nil && len(b) > 0 {
			if got := string(b); got != "gone after the parent exited" {
				t.Fatalf("watcher: %s", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the watcher did not notice its parent exit within 5 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestHelperProcess is not a test: it is the middle and watcher processes of
// TestGoneClosesWhenTheParentExits.
func TestHelperProcess(t *testing.T) {
	dir := os.Getenv("PARENTWATCH_DIR")
	switch os.Getenv("PARENTWATCH_ROLE") {
	case "middle":
		watcher := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		watcher.Env = append(os.Environ(), "PARENTWATCH_ROLE=watcher",
			"PARENTWATCH_PARENT="+strconv.Itoa(os.Getpid()))
		if err := watcher.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		watching := filepath.Join(dir, "watching")
		for i := 0; i < 250; i++ {
			if _, err := os.Stat(watching); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Long enough for a few polls that must all still see the parent.
		time.Sleep(200 * time.Millisecond)
		if err := os.WriteFile(filepath.Join(dir, "exiting"), nil, 0o644); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	case "watcher":
		pid, _ := strconv.Atoi(os.Getenv("PARENTWATCH_PARENT"))
		gone := Gone(pid, 20*time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, "watching"), nil, 0o644)
		result := "still waiting after 10 s"
		select {
		case <-gone:
			result = "gone after the parent exited"
			if _, err := os.Stat(filepath.Join(dir, "exiting")); err != nil {
				result = "gone while the parent was still running"
			}
		case <-time.After(10 * time.Second):
		}
		_ = os.WriteFile(filepath.Join(dir, "result"), []byte(result), 0o644)
		os.Exit(0)
	}
}
