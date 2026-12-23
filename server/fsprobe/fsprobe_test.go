package fsprobe

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestALookThatHangsGivesUpAndIsNotRepeated(t *testing.T) {
	old := Timeout
	Timeout = 30 * time.Millisecond
	t.Cleanup(func() { Timeout = old })
	release := make(chan struct{})
	var calls atomic.Int64
	hang := func(string) (int, error) {
		calls.Add(1)
		<-release
		return 1, nil
	}
	begin := time.Now()
	if _, err := within("/Volumes/Stuck", hang); !errors.Is(err, ErrStuck) {
		t.Fatalf("got %v, want ErrStuck", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("took %v", d)
	}
	// Still blocked: answered at once, nothing new started.
	begin = time.Now()
	if _, err := within("/Volumes/Stuck", hang); !errors.Is(err, ErrStuck) || calls.Load() != 1 {
		t.Fatalf("got %v with %d calls, want ErrStuck with 1", err, calls.Load())
	}
	if d := time.Since(begin); d > 10*time.Millisecond {
		t.Fatalf("the second look waited %v", d)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		if v, err := within("/Volumes/Stuck", func(string) (int, error) { return 2, nil }); err == nil && v == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the path stayed stuck after the look came back")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestIsDir(t *testing.T) {
	if !IsDir(t.TempDir()) {
		t.Fatal("a temp dir is a folder")
	}
	if IsDir(t.TempDir() + "/nope") {
		t.Fatal("a missing path is not")
	}
}
