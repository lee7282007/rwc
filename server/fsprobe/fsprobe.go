// Package fsprobe looks at folders a request may not be able to wait for.
//
// On 2026-11-18 an exFAT drive hung in the kernel: every stat of a path on
// it waited forever, and the 项目 page waited with it, then said it could
// not read this computer's rwc at all. A look here gives up after a
// few seconds, and while a look at a path is still blocked, the next look at
// it gives up at once instead of leaving one more goroutine behind.
package fsprobe

import (
	"errors"
	"os"
	"sync"
	"time"
)

// Timeout is how long one look may take.
var Timeout = 2 * time.Second

// ErrStuck: the look did not come back within Timeout.
var ErrStuck = errors.New("the drive is not responding")

var (
	mu   sync.Mutex
	hung = map[string]bool{}
)

// within runs f on path, giving it Timeout. While an earlier look at path is
// still blocked, it does not run f again.
func within[T any](path string, f func(string) (T, error)) (T, error) {
	var zero T
	mu.Lock()
	if hung[path] {
		mu.Unlock()
		return zero, ErrStuck
	}
	mu.Unlock()
	type res struct {
		v   T
		err error
	}
	done := make(chan res, 1)
	go func() {
		v, err := f(path)
		done <- res{v, err}
	}()
	timer := time.NewTimer(Timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.v, r.err
	case <-timer.C:
	}
	mu.Lock()
	hung[path] = true
	mu.Unlock()
	go func() {
		<-done
		mu.Lock()
		delete(hung, path)
		mu.Unlock()
	}()
	return zero, ErrStuck
}

// Stat is os.Stat, given Timeout.
func Stat(path string) (os.FileInfo, error) { return within(path, os.Stat) }

// ReadDir is os.ReadDir, given Timeout.
func ReadDir(path string) ([]os.DirEntry, error) { return within(path, os.ReadDir) }

// IsDir reports whether path is a folder that answered within Timeout.
func IsDir(path string) bool {
	st, err := Stat(path)
	return err == nil && st.IsDir()
}
