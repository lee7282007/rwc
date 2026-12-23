package main

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestWaitForStopOnASignal(t *testing.T) {
	signals := make(chan os.Signal, 1)
	signals <- syscall.SIGTERM

	reason, orphaned := waitForStop(signals, nil)

	// The log line the deploy checks look for.
	if reason != "received terminated" || orphaned {
		t.Fatalf("got %q, orphaned %v", reason, orphaned)
	}
}

func TestWaitForStopWhenTheAppIsGone(t *testing.T) {
	gone := make(chan struct{})
	close(gone)

	reason, orphaned := waitForStop(make(chan os.Signal), gone)

	if reason == "" || !orphaned {
		t.Fatalf("got %q, orphaned %v", reason, orphaned)
	}
}

// Run on its own (by hand, headless, or as a service) the node has no app to
// stop with, and must not stop for want of one.
func TestANodeStartedWithoutTheFlagIsNotWatched(t *testing.T) {
	if watchApp([]string{"--no-browser"}) != nil {
		t.Fatal("a node started without --parent-pid is watching an app")
	}
}

func TestANodeStartedByTheAppStopsWithIt(t *testing.T) {
	// The test's parent stands in for the app; it outlives the test.
	gone := watchApp([]string{"--no-browser", "--parent-pid", strconv.Itoa(os.Getppid())})
	if gone == nil {
		t.Fatal("a node started with --parent-pid is not watching the app")
	}
	select {
	case <-gone:
		t.Fatal("reported the app gone while it is running")
	case <-time.After(1500 * time.Millisecond):
	}
}
