//go:build !windows

package storagehealth

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The errnos the shared tests use, as this platform reports them.
var (
	errnoAccess  = syscall.EACCES
	errnoIO      = syscall.EIO
	errnoNoSpace = syscall.ENOSPC
)

func skipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
}

func TestCheckClassifiesAFolderItCannotStat(t *testing.T) {
	skipIfRoot(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "rwc")
	if err := os.MkdirAll(filepath.Join(dir, "originals"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0755) })
	c, _ := newTestChecker(dir, newFakeVol(50*gib, 100*gib), &fakeProbe{})
	if st := c.Check(true); st.State != StateUnwritable || st.Error != ErrPermission {
		t.Fatalf("state = %q/%q, want unwritable/permission", st.State, st.Error)
	}
}

func TestCheckSaysReadOnlyWhenTheProbeHitsEROFS(t *testing.T) {
	probe := &fakeProbe{}
	probe.fail(pathErr(syscall.EROFS))
	c, _ := newTestChecker(dataFolder(t), newFakeVol(50*gib, 100*gib), probe)
	if st := c.Check(true); st.State != StateReadOnly || st.Error != "" {
		t.Fatalf("state = %q/%q, want read_only", st.State, st.Error)
	}
}

func TestWriteProbeFailsInAFolderItCannotWrite(t *testing.T) {
	skipIfRoot(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0755) })
	err := writeProbe(dir)
	if err == nil {
		t.Fatal("writeProbe in a 0555 folder: nil, want an error")
	}
	if st, cat := ClassifyWriteError(err); st != StateUnwritable || cat != ErrPermission {
		t.Errorf("ClassifyWriteError(%v) = %s/%s, want unwritable/permission", err, st, cat)
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Fatalf("left behind: %v", got)
	}
}

func TestClassifyWriteError(t *testing.T) {
	for _, tc := range []struct {
		errno         syscall.Errno
		state, detail string
	}{
		{syscall.EROFS, StateReadOnly, ""},
		{syscall.ENOSPC, StateFull, ""},
		{syscall.EDQUOT, StateFull, ""},
		{syscall.ENOENT, StateMissing, ""},
		{syscall.ENOTDIR, StateMissing, ""},
		{syscall.ENXIO, StateMissing, ""},
		{syscall.ENODEV, StateMissing, ""},
		{syscall.EACCES, StateUnwritable, ErrPermission},
		{syscall.EPERM, StateUnwritable, ErrPermission},
		{syscall.EIO, StateUnwritable, ErrIO},
		{syscall.EBUSY, StateUnwritable, ErrOther},
	} {
		err := &fs.PathError{Op: "open", Path: "/x", Err: tc.errno}
		if st, cat := ClassifyWriteError(err); st != tc.state || cat != tc.detail {
			t.Errorf("ClassifyWriteError(%v) = %s/%s, want %s/%s", tc.errno, st, cat, tc.state, tc.detail)
		}
	}
	wrapped := &os.SyscallError{Syscall: "statfs", Err: syscall.EROFS}
	if st, _ := ClassifyWriteError(wrapped); st != StateReadOnly {
		t.Errorf("a SyscallError EROFS = %s, want read_only", st)
	}
}

func TestWriteProbeIsNoStricterThanAnUpload(t *testing.T) {
	origSync, origRemove := probeSync, probeRemove
	t.Cleanup(func() { probeSync, probeRemove = origSync, origRemove })
	for _, tc := range []struct {
		name      string
		syncErr   error
		removeErr error
		want      error
	}{
		{"sync EINVAL", syscall.EINVAL, nil, nil},
		{"sync ENOTSUP", syscall.ENOTSUP, nil, nil},
		{"remove ENOENT", nil, pathErr(syscall.ENOENT), nil},
		{"remove EACCES", nil, pathErr(syscall.EACCES), nil},
		{"remove EROFS", nil, pathErr(syscall.EROFS), syscall.EROFS},
	} {
		dir := t.TempDir()
		probeSync = func(f *os.File) error {
			if tc.syncErr != nil {
				return &fs.PathError{Op: "sync", Path: f.Name(), Err: tc.syncErr}
			}
			return f.Sync()
		}
		probeRemove = func(name string) error {
			os.Remove(name)
			if tc.removeErr != nil {
				return tc.removeErr
			}
			return nil
		}
		err := writeProbe(dir)
		switch {
		case tc.want == nil && err != nil:
			t.Errorf("%s: writeProbe = %v, want nil", tc.name, err)
		case tc.want != nil && !errors.Is(err, tc.want):
			t.Errorf("%s: writeProbe = %v, want %v", tc.name, err, tc.want)
		}
	}
}
