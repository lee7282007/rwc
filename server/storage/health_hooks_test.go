package storage

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// unpluggedDataDir is a data folder whose drive is not there: its parent is
// a regular file, so New cannot create it (as under the root-owned /Volumes).
// plugIn replaces the file with a folder holding rwc/originals.
func unpluggedDataDir(t *testing.T) (dataDir string, plugIn func()) {
	t.Helper()
	drive := filepath.Join(t.TempDir(), "drive")
	if err := os.WriteFile(drive, []byte("placeholder"), 0644); err != nil {
		t.Fatal(err)
	}
	dataDir = filepath.Join(drive, "rwc")
	return dataDir, func() {
		t.Helper()
		if err := os.Remove(drive); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dataDir, "originals"), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

func skipChmod(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not stop writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
}

// readOnlyDir makes dir 0555 until the test ends.
func readOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0755) })
}

// failureCounter connects the mirror's failure report to a counter.
func failureCounter(s *Storage, blocked func() bool) *atomic.Int64 {
	var n atomic.Int64
	s.SetSecondaryHealth(func() { n.Add(1) }, blocked)
	return &n
}

func TestReattachMakesAStoreThatStartedWithoutItsDriveAvailable(t *testing.T) {
	dataDir, plugIn := unpluggedDataDir(t)
	s, err := New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Available() {
		t.Fatal("a store without its drive is available")
	}
	plugIn()
	if !s.Reattach() {
		t.Fatal("Reattach() = false with the drive back")
	}
	if !s.Available() {
		t.Fatal("Available() = false after Reattach")
	}
	for _, size := range []string{"tiny", "thumb", "preview"} {
		if fi, err := os.Stat(filepath.Join(dataDir, "thumbnails", size)); err != nil || !fi.IsDir() {
			t.Errorf("thumbnails/%s not created: %v", size, err)
		}
	}
}

func TestReattachIsANoOpWhenAvailable(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil || !s.Available() {
		t.Fatalf("New = %v, available %v", err, s.Available())
	}
	if err := os.RemoveAll(filepath.Join(dir, "thumbnails")); err != nil {
		t.Fatal(err)
	}
	if !s.Reattach() {
		t.Fatal("Reattach() = false on an available store")
	}
	if _, err := os.Stat(filepath.Join(dir, "thumbnails")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Reattach on an available store touched the folder (stat err = %v)", err)
	}
}

func TestReattachFailsWhileTheFolderCannotBeCreated(t *testing.T) {
	dataDir, _ := unpluggedDataDir(t)
	s, _ := New(dataDir)
	if s.Reattach() {
		t.Fatal("Reattach() = true while the drive is not there")
	}
	if s.Available() {
		t.Fatal("Available() = true while the drive is not there")
	}
}

func TestDataDirIsTheFolderGiven(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	if got := s.DataDir(); got != dir {
		t.Fatalf("DataDir() = %q, want %q", got, dir)
	}
	other := t.TempDir()
	if err := s.UpdateDataDir(other); err != nil {
		t.Fatal(err)
	}
	if got := s.DataDir(); got != other {
		t.Fatalf("DataDir() after UpdateDataDir = %q, want %q", got, other)
	}
	if got := s.OriginalsDir(); got != filepath.Join(other, "originals") {
		t.Fatalf("OriginalsDir() = %q, want it under the new folder", got)
	}
	var zero Storage
	if got := zero.DataDir(); got != "" {
		t.Fatalf("DataDir() of an unset store = %q, want empty", got)
	}
}

func TestUpdateDataDirFailureKeepsTheOldFolder(t *testing.T) {
	a := t.TempDir()
	s, _ := New(a)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDataDir(filepath.Join(blocker, "x")); err == nil {
		t.Fatal("UpdateDataDir under a regular file succeeded")
	}
	if got := s.DataDir(); got != a {
		t.Fatalf("DataDir() = %q after a failed update, want the old %q", got, a)
	}
	if !s.Available() {
		t.Fatal("Available() = false after a failed update; the old folder is still fine")
	}
}

func TestDataDirIsSafeToReadWhileItChanges(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	s, _ := New(a)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			dir := a
			if i%2 == 0 {
				dir = b
			}
			if err := s.UpdateDataDir(dir); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if d := s.DataDir(); d != a && d != b {
				t.Errorf("DataDir() = %q", d)
				return
			}
		}
	}()
	wg.Wait()
}

func TestSaveOriginalNeedsTheOriginalsFolder(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	if err := os.RemoveAll(filepath.Join(dir, "originals")); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	_, err := s.SaveOriginal("id", ".jpg", &at, bytes.NewReader([]byte("x")))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("SaveOriginal without originals/ = %v, want not-exist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "originals")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("SaveOriginal recreated originals/ (stat err = %v)", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "originals"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveOriginal("id", ".jpg", &at, bytes.NewReader([]byte("x"))); err == nil {
		t.Fatal("SaveOriginal with originals a regular file succeeded")
	}
}

func TestStagingDirNeedsTheOriginalsFolder(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	if err := os.RemoveAll(filepath.Join(dir, "originals")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StagingDir(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("StagingDir without originals/ = %v, want not-exist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".uploads")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("StagingDir created .uploads without originals/ (stat err = %v)", err)
	}
}

// original stores one file through SaveOriginal and returns its id.
func original(t *testing.T, s *Storage, id string) {
	t.Helper()
	at := time.Date(2024, 5, 6, 12, 0, 0, 0, time.UTC)
	if _, err := s.SaveOriginal(id, ".jpg", &at, bytes.NewReader([]byte("photo "+id))); err != nil {
		t.Fatal(err)
	}
}

func TestCopyToSecondaryReportsAFailedCopy(t *testing.T) {
	skipChmod(t)
	s, _, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	failures := failureCounter(s, nil)
	original(t, s, "a")
	readOnlyDir(t, sec)
	at := time.Date(2024, 5, 6, 12, 0, 0, 0, time.UTC)
	s.CopyToSecondary("a", ".jpg", &at)
	if n := failures.Load(); n != 1 {
		t.Fatalf("onFailure ran %d times, want 1", n)
	}
}

func TestAFailedRecordingCopyIsReported(t *testing.T) {
	skipChmod(t)
	s, _, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	failures := failureCounter(s, nil)
	src := filepath.Join(t.TempDir(), "rec.part")
	if err := os.WriteFile(src, []byte("audio"), 0644); err != nil {
		t.Fatal(err)
	}
	rel, err := s.PlaceRecording(src, "周会", time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC), 480)
	if err != nil {
		t.Fatal(err)
	}
	readOnlyDir(t, sec)
	s.CopyRecordingToSecondary(rel)
	if n := failures.Load(); n != 1 {
		t.Fatalf("onFailure ran %d times, want 1", n)
	}
	os.Chmod(sec, 0755)
	if !s.idleSyncDue(time.Now()) {
		t.Fatal("a failed recording copy is not caught up")
	}
}

func TestSyncToSecondaryReportsFailuresOncePerPass(t *testing.T) {
	skipChmod(t)
	s, _, sec := mirrorFixture(t)
	failures := failureCounter(s, nil)
	for _, id := range []string{"a", "b", "c"} {
		original(t, s, id)
	}
	readOnlyDir(t, sec)
	s.SyncToSecondary()
	if n := failures.Load(); n != 1 {
		t.Fatalf("onFailure ran %d times for one pass with three failures, want 1", n)
	}
}

func TestSyncToSecondaryWithoutFailuresReportsNothing(t *testing.T) {
	s, _, sec := mirrorFixture(t)
	failures := failureCounter(s, nil)
	original(t, s, "a")
	s.SyncToSecondary()
	if n := failures.Load(); n != 0 {
		t.Fatalf("onFailure ran %d times after a clean pass, want 0", n)
	}
	if !s.secondaryUpToDate(sec) {
		t.Fatal("the pass did not copy")
	}
}

func TestIdleSyncWaitsWhileTheSecondaryIsBlockedAndCatchesUpAfter(t *testing.T) {
	s, data, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	var blocked atomic.Bool
	failureCounter(s, blocked.Load)
	original(t, s, "a")
	now := time.Now()
	s.SyncToSecondary() // the startup sync

	blocked.Store(true)
	// Written while the secondary cannot take it.
	missed := filepath.Join(data, WechatMediaDirName, "ab", "missed.pdf")
	writeAt(t, missed, "missed", now)
	s.QueueCopyToSecondary(missed)
	for i := 0; i < 2; i++ {
		if s.idleSyncDue(now) {
			t.Fatalf("tick %d: a sync is due while the secondary is blocked", i)
		}
		s.mirrorStep(now)
	}
	blocked.Store(false)
	if !s.idleSyncDue(now) {
		t.Fatal("no catch-up once the secondary is writable again")
	}
	s.SyncToSecondary()
	if b, err := os.ReadFile(filepath.Join(sec, WechatMediaDirName, "ab", "missed.pdf")); err != nil || string(b) != "missed" {
		t.Fatalf("the catch-up did not copy what was missed: %q, %v", b, err)
	}
	if s.idleSyncDue(now) {
		t.Fatal("a second catch-up on the next tick (immediate mode)")
	}

	blocked.Store(true)
	s.idleSyncDue(now)
	blocked.Store(false)
	s.SyncToSecondary()
	if s.idleSyncDue(now) {
		t.Fatal("a catch-up after a full sync already caught up")
	}
}

func TestAFailedImmediateCopyIsCaughtUpLater(t *testing.T) {
	skipChmod(t)
	s, _, sec := mirrorFixture(t)
	s.SetSecondaryBackup(sec, true, SecondaryModeImmediate)
	failureCounter(s, nil)
	original(t, s, "a")
	readOnlyDir(t, sec)
	at := time.Date(2024, 5, 6, 12, 0, 0, 0, time.UTC)
	s.CopyToSecondary("a", ".jpg", &at)
	if err := os.Chmod(sec, 0755); err != nil {
		t.Fatal(err)
	}
	if !s.idleSyncDue(time.Now()) {
		t.Fatal("a failed immediate copy is never caught up")
	}
	s.SyncToSecondary()
	if s.idleSyncDue(time.Now()) {
		t.Fatal("a sync is still due after the catch-up copied it")
	}
	if !s.secondaryUpToDate(sec) {
		t.Fatal("the catch-up did not copy the file")
	}
}

func TestAFailedSyncPassPausesAutomaticSyncs(t *testing.T) {
	skipChmod(t)
	s, data, sec := mirrorFixture(t)
	failureCounter(s, nil)
	original(t, s, "a")
	dst := filepath.Join(sec, "originals", "2024", "05")
	readOnlyDir(t, dst)
	now := time.Now()
	setClock(s, &now)

	if !s.idleSyncDue(now) {
		t.Fatal("no sync due for a quiet node that is behind")
	}
	s.SyncToSecondary()
	if s.idleSyncDue(now.Add(time.Minute)) {
		t.Fatal("a sync is due a minute after a pass with a failure")
	}
	if !s.idleSyncDue(now.Add(31 * time.Minute)) {
		t.Fatal("no sync due once the pause is over")
	}

	if err := os.Chmod(dst, 0755); err != nil {
		t.Fatal(err)
	}
	s.SyncToSecondary()
	if s.idleSyncDue(now.Add(time.Minute)) {
		t.Fatal("a sync is due after a clean pass")
	}
	if !s.secondaryUpToDate(sec) {
		t.Fatal("the clean pass did not copy")
	}
	// A copy failing after the clean pass is caught up at once: no pause.
	writeAt(t, filepath.Join(data, "originals", "2024", "05", "b.jpg"), "photo b", time.Now().Add(-time.Hour))
	s.copyMissed.Store(true)
	if !s.idleSyncDue(now.Add(time.Minute)) {
		t.Fatal("a clean pass did not clear the pause")
	}
}

func TestIdleSyncKeepsTheIdleRules(t *testing.T) {
	s, _, sec := mirrorFixture(t)
	original(t, s, "a")
	now := time.Now()
	if !s.idleSyncDue(now) {
		t.Fatal("quiet and behind: no sync due")
	}
	s.lastUploadNanos.Store(now.Add(-10 * time.Second).UnixNano())
	if s.idleSyncDue(now) {
		t.Fatal("an upload 10 s ago: a sync is due")
	}
	s.lastUploadNanos.Store(0)
	s.SyncToSecondary()
	if s.idleSyncDue(now) {
		t.Fatal("up to date: a sync is due")
	}
	original(t, s, "b")
	s.SetSecondaryBackup(sec, false, SecondaryModeIdle)
	if s.idleSyncDue(now) {
		t.Fatal("mirror off: a sync is due")
	}
}
