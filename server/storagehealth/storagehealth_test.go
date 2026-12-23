package storagehealth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

const gib = uint64(1) << 30
const mib = uint64(1) << 20

// dataFolder is a data folder with its originals/ in a fresh temp dir.
func dataFolder(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "rwc")
	if err := os.MkdirAll(filepath.Join(d, "originals"), 0755); err != nil {
		t.Fatal(err)
	}
	return d
}

// unplugged is a data folder that is not there: its parent is a regular
// file, as an unplugged drive under the root-owned /Volumes behaves.
func unplugged(t *testing.T) string {
	t.Helper()
	drive := filepath.Join(t.TempDir(), "drive")
	if err := os.WriteFile(drive, []byte("placeholder"), 0644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(drive, "rwc")
}

// logSink collects the checker's log lines.
type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (l *logSink) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logSink) got() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// fakeVol is a volume a test can change between checks.
type fakeVol struct {
	readOnly atomic.Bool
	free     atomic.Uint64
	total    atomic.Uint64
	failOnce atomic.Pointer[error]
	calls    atomic.Int64
}

func newFakeVol(free, total uint64) *fakeVol {
	v := &fakeVol{}
	v.free.Store(free)
	v.total.Store(total)
	return v
}

func (v *fakeVol) statfs(string) (Volume, error) {
	v.calls.Add(1)
	if p := v.failOnce.Swap(nil); p != nil {
		return Volume{}, *p
	}
	return Volume{ReadOnly: v.readOnly.Load(), Free: v.free.Load(), Total: v.total.Load()}, nil
}

// fakeProbe counts probes and fails with err while it is set.
type fakeProbe struct {
	err   atomic.Pointer[error]
	calls atomic.Int64
}

func (p *fakeProbe) probe(string) error {
	p.calls.Add(1)
	if e := p.err.Load(); e != nil {
		return *e
	}
	return nil
}

func (p *fakeProbe) fail(err error) {
	if err == nil {
		p.err.Store(nil)
		return
	}
	p.err.Store(&err)
}

// stepClock moves a second forward on every read, so each check has its own
// time.
func stepClock() func() time.Time {
	var n atomic.Int64
	base := time.Date(2026, 10, 8, 23, 37, 0, 0, time.UTC)
	return func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) }
}

func newTestChecker(dir string, vol *fakeVol, probe *fakeProbe) (*Checker, *logSink) {
	logs := &logSink{}
	c := New(func() string { return dir }, nil)
	c.Statfs = vol.statfs
	c.Probe = probe.probe
	c.Now = stepClock()
	c.Logf = logs.logf
	return c, logs
}

func pathErr(errno syscall.Errno) error {
	return &fs.PathError{Op: "open", Path: "/x/.rwc-probe", Err: errno}
}

func listing(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestCheckSaysOKForAWritableFolder(t *testing.T) {
	dir := dataFolder(t)
	before := listing(t, dir)
	vol := newFakeVol(50*gib, 100*gib)
	c := New(func() string { return dir }, nil)
	c.Statfs = vol.statfs
	c.Logf = func(string, ...any) {}

	st := c.Check(true)
	if st.State != StateOK {
		t.Fatalf("state = %q (%q), want ok", st.State, st.Error)
	}
	if st.FreeBytes != 50*gib {
		t.Errorf("free_bytes = %d, want %d", st.FreeBytes, 50*gib)
	}
	if st.Since == nil || st.CheckedAt == nil || !st.Since.Equal(*st.CheckedAt) {
		t.Errorf("since = %v, checked_at = %v; want both set and equal on the first check", st.Since, st.CheckedAt)
	}
	if got := listing(t, dir); strings.Join(got, ",") != strings.Join(before, ",") {
		t.Errorf("folder after the check = %v, want %v (the probe must leave nothing)", got, before)
	}
}

func TestCheckSaysMissingWhenTheFolderIsGone(t *testing.T) {
	for name, dir := range map[string]string{
		"under a placeholder file": unplugged(t),
		"does not exist":           filepath.Join(t.TempDir(), "nope", "rwc"),
		"empty":                    "",
	} {
		t.Run(name, func(t *testing.T) {
			probe := &fakeProbe{}
			c, _ := newTestChecker(dir, newFakeVol(50*gib, 100*gib), probe)
			if st := c.Check(true); st.State != StateMissing {
				t.Fatalf("state = %q, want missing", st.State)
			}
			if n := probe.calls.Load(); n != 0 {
				t.Errorf("probe ran %d times, want 0", n)
			}
		})
	}
}

func TestCheckSaysMissingWhenOriginalsIsGone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rwc")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	c, _ := newTestChecker(dir, newFakeVol(50*gib, 100*gib), &fakeProbe{})
	if st := c.Check(true); st.State != StateMissing {
		t.Fatalf("no originals: state = %q, want missing", st.State)
	}
	if err := os.WriteFile(filepath.Join(dir, "originals"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if st := c.Check(true); st.State != StateMissing {
		t.Fatalf("originals a file: state = %q, want missing", st.State)
	}
}

func TestCheckSaysReadOnlyFromTheVolumeFlag(t *testing.T) {
	vol := newFakeVol(50*gib, 100*gib)
	vol.readOnly.Store(true)
	probe := &fakeProbe{}
	c, _ := newTestChecker(dataFolder(t), vol, probe)
	st := c.Check(true)
	if st.State != StateReadOnly {
		t.Fatalf("state = %q, want read_only", st.State)
	}
	if st.Error != "" {
		t.Errorf("error = %q on read_only, want none", st.Error)
	}
	if st.FreeBytes != 50*gib {
		t.Errorf("free_bytes = %d, want the volume's free space", st.FreeBytes)
	}
	if n := probe.calls.Load(); n != 0 {
		t.Errorf("probe ran %d times on a read-only volume, want 0", n)
	}
}

func TestCheckSaysUnwritableWithACategory(t *testing.T) {
	dir := dataFolder(t)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{pathErr(errnoAccess), ErrPermission},
		{pathErr(errnoIO), ErrIO},
		{errors.New("x"), ErrOther},
	} {
		probe := &fakeProbe{}
		probe.fail(tc.err)
		c, _ := newTestChecker(dir, newFakeVol(50*gib, 100*gib), probe)
		st := c.Check(true)
		if st.State != StateUnwritable || st.Error != tc.want {
			t.Errorf("probe %v: state = %q/%q, want unwritable/%s", tc.err, st.State, st.Error, tc.want)
		}
		b, _ := json.Marshal(st)
		if strings.Contains(string(b), dir) || strings.Contains(string(b), "rwc-probe") {
			t.Errorf("status JSON carries a path: %s", b)
		}
	}
}

func TestSpaceStates(t *testing.T) {
	const tib = 1 << 40
	for _, tc := range []struct {
		name        string
		free, total uint64
		probeErr    error
		want        string
	}{
		{"100 GiB, 1.9 free", 19 * gib / 10, 100 * gib, nil, StateLowSpace},
		{"100 GiB, 0.9 free", 9 * gib / 10, 100 * gib, nil, StateFull},
		{"100 GiB, 3 free", 3 * gib, 100 * gib, nil, StateOK},
		{"4.5 TiB, 40 GiB free", 40 * gib, 45 * tib / 10, nil, StateLowSpace},
		{"4.5 TiB, 60 GiB free", 60 * gib, 45 * tib / 10, nil, StateOK},
		{"probe ENOSPC", 50 * gib, 100 * gib, pathErr(errnoNoSpace), StateFull},
		{"no total", 0, 0, nil, StateOK},
	} {
		probe := &fakeProbe{}
		probe.fail(tc.probeErr)
		c, _ := newTestChecker(dataFolder(t), newFakeVol(tc.free, tc.total), probe)
		if st := c.Check(true); st.State != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.name, st.State, tc.want)
		}
	}
}

func TestSpaceStatesHaveHysteresis(t *testing.T) {
	const T = LowSpaceFloor // total 100 GiB: 1 % is below the floor
	vol := newFakeVol(T-mib, 100*gib)
	c, _ := newTestChecker(dataFolder(t), vol, &fakeProbe{})
	step := func(free uint64, want string) {
		t.Helper()
		vol.free.Store(free)
		if st := c.Check(false); st.State != want {
			t.Fatalf("free %d MiB: state = %q, want %q", free/mib, st.State, want)
		}
	}
	step(T-mib, StateLowSpace)
	step(T+100*mib, StateLowSpace)
	step(T+600*mib, StateOK)

	step(gib/2, StateFull)
	step(FullBelow+100*mib, StateFull)
	step(FullBelow+600*mib, StateLowSpace)
}

func TestProbeRunsOnlyWhenNeeded(t *testing.T) {
	dirA, dirB := dataFolder(t), dataFolder(t)
	var cur atomic.Pointer[string]
	cur.Store(&dirA)
	vol := newFakeVol(50*gib, 100*gib)
	probe := &fakeProbe{}
	logs := &logSink{}
	c := New(func() string { return *cur.Load() }, nil)
	c.Statfs, c.Probe, c.Now, c.Logf = vol.statfs, probe.probe, stepClock(), logs.logf
	want := func(n int64, what string) {
		t.Helper()
		if got := probe.calls.Load(); got != n {
			t.Fatalf("%s: %d probes, want %d", what, got, n)
		}
	}

	c.Recheck()
	want(1, "first Recheck")
	c.Check(false)
	want(1, "Check(false) while ok")
	vol.free.Store(gib + gib/2)
	if st := c.Check(false); st.State != StateLowSpace {
		t.Fatalf("state = %q, want low_space", st.State)
	}
	c.Check(false)
	want(1, "Check(false) while low_space")

	vol.free.Store(50 * gib)
	probe.fail(pathErr(errnoAccess))
	c.Check(true)
	want(2, "Check(true)")
	c.Check(false)
	c.Check(false)
	want(4, "Check(false) while unwritable")

	vol.readOnly.Store(true)
	if st := c.Check(false); st.State != StateReadOnly {
		t.Fatalf("state = %q, want read_only", st.State)
	}
	want(4, "read_only")
	vol.readOnly.Store(false)
	probe.fail(nil)
	if st := c.Check(false); st.State != StateOK {
		t.Fatalf("state = %q, want ok", st.State)
	}
	want(5, "leaving read_only")
	c.Check(false)
	want(5, "ok again")

	before := c.Status()
	cur.Store(&dirB)
	st := c.Check(false)
	want(6, "a changed data folder")
	if st.State != StateOK {
		t.Fatalf("state = %q, want ok", st.State)
	}
	if st.Since == nil || before.Since == nil || !st.Since.After(*before.Since) || !st.Since.Equal(*st.CheckedAt) {
		t.Errorf("since = %v (was %v), want the changed folder's check %v", st.Since, before.Since, st.CheckedAt)
	}
	lines := logs.got()
	if last := lines[len(lines)-1]; last != "storage: data folder unknown -> ok" {
		t.Errorf("last log line = %q, want the changed folder logged from unknown", last)
	}
}

func TestAChangedFolderGetsNoHysteresis(t *testing.T) {
	dirA, dirB := dataFolder(t), dataFolder(t)
	var cur atomic.Pointer[string]
	cur.Store(&dirA)
	c := New(func() string { return *cur.Load() }, nil)
	c.Statfs = func(p string) (Volume, error) {
		if p == dirA {
			return Volume{Free: LowSpaceFloor - mib, Total: 100 * gib}, nil
		}
		return Volume{Free: LowSpaceFloor + 100*mib, Total: 100 * gib}, nil
	}
	c.Probe = func(string) error { return nil }
	c.Logf = func(string, ...any) {}
	if st := c.Check(true); st.State != StateLowSpace {
		t.Fatalf("old folder: state = %q, want low_space", st.State)
	}
	cur.Store(&dirB)
	if st := c.Check(false); st.State != StateOK {
		t.Fatalf("new folder: state = %q, want ok (no hysteresis from the old folder)", st.State)
	}
}

func TestRecheckAfterAFailureAlwaysLooksAgain(t *testing.T) {
	vol := newFakeVol(50*gib, 100*gib)
	probe := &fakeProbe{}
	c, _ := newTestChecker(dataFolder(t), vol, probe)
	c.Recheck()
	c.Recheck()
	if n := probe.calls.Load(); n != 2 {
		t.Fatalf("two Rechecks probed %d times, want 2", n)
	}
	c.Check(true)
	vol.readOnly.Store(true)
	if st := c.Recheck(); st.State != StateReadOnly {
		t.Fatalf("Recheck after the volume turned read-only = %q, want read_only", st.State)
	}
}

func TestRecheckCoalescesConcurrentCallers(t *testing.T) {
	inside, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	c, _ := newTestChecker(dataFolder(t), newFakeVol(50*gib, 100*gib), &fakeProbe{})
	c.Probe = func(string) error {
		if calls.Add(1) == 1 {
			close(inside)
			<-release
		}
		return nil
	}
	results := make(chan model.StorageHealth, 6)
	go func() { results <- c.Recheck() }()
	<-inside
	for i := 0; i < 5; i++ {
		go func() { results <- c.Recheck() }()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	var states []string
	for i := 0; i < 6; i++ {
		select {
		case st := <-results:
			states = append(states, st.State)
		case <-time.After(5 * time.Second):
			t.Fatal("a Recheck did not return")
		}
	}
	for _, s := range states {
		if s != StateOK {
			t.Fatalf("states = %v, want all ok", states)
		}
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("probe ran %d times for six concurrent Rechecks, want 2", n)
	}
}

func TestATickConfirmsANewProblemBeforeReportingIt(t *testing.T) {
	vol := newFakeVol(50*gib, 100*gib)
	probe := &fakeProbe{}
	c, logs := newTestChecker(dataFolder(t), vol, probe)
	c.ConfirmDelay = 10 * time.Millisecond
	ctx := context.Background()
	c.Check(true)
	start := len(logs.got())

	eio := error(pathErr(errnoIO))
	vol.failOnce.Store(&eio)
	before := c.Status()
	c.tick(ctx)
	st := c.Status()
	if st.State != StateOK {
		t.Fatalf("after one EIO: state = %q, want ok (the confirming look found it fine)", st.State)
	}
	if !st.CheckedAt.After(*before.CheckedAt) {
		t.Errorf("checked_at = %v, want later than %v (the confirming look is stored)", st.CheckedAt, before.CheckedAt)
	}
	if got := logs.got()[start:]; len(got) != 0 {
		t.Errorf("log lines after a false alarm: %v", got)
	}

	vol.readOnly.Store(true)
	probes := probe.calls.Load()
	c.tick(ctx)
	if st := c.Status(); st.State != StateReadOnly {
		t.Fatalf("state = %q, want read_only", st.State)
	}
	if got := logs.got()[start:]; len(got) != 1 || got[0] != "storage: data folder ok -> read_only" {
		t.Errorf("log lines = %q, want exactly the ok -> read_only line", got)
	}
	if n := probe.calls.Load(); n != probes {
		t.Errorf("the confirming check probed %d times, want 0 (read-only needs no probe)", n-probes)
	}

	c.ConfirmDelay = time.Hour
	done := make(chan struct{})
	go func() { c.tick(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a tick from read_only that still finds read_only waited")
	}

	vol.readOnly.Store(false)
	c.Check(true)
	vol.free.Store(gib + gib/2)
	done = make(chan struct{})
	go func() { c.tick(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a tick from ok that finds low_space waited")
	}
	if st := c.Status(); st.State != StateLowSpace {
		t.Fatalf("state = %q, want low_space", st.State)
	}
}

func TestLogsOnlyWhenTheStateChanges(t *testing.T) {
	dir := dataFolder(t)
	vol := newFakeVol(50*gib, 100*gib)
	c, logs := newTestChecker(dir, vol, &fakeProbe{})
	for _, ro := range []bool{false, false, true, true, false} {
		vol.readOnly.Store(ro)
		c.Check(true)
	}
	want := []string{
		"storage: data folder unknown -> ok",
		"storage: data folder ok -> read_only",
		"storage: data folder read_only -> ok",
	}
	got := logs.got()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("log lines = %q, want %q", got, want)
	}
	for _, l := range got {
		if strings.Contains(l, dir) {
			t.Errorf("log line names the folder: %q", l)
		}
	}
}

func TestLowSpaceLogNamesTheFreeSpace(t *testing.T) {
	c, logs := newTestChecker(dataFolder(t), newFakeVol(gib+gib/2, 100*gib), &fakeProbe{})
	c.Check(true)
	got := logs.got()
	if len(got) != 1 || got[0] != "storage: data folder unknown -> low_space (1.5 GB free)" {
		t.Fatalf("log lines = %q", got)
	}
}

func TestUnwritableLogNamesTheCategory(t *testing.T) {
	probe := &fakeProbe{}
	probe.fail(pathErr(errnoIO))
	c, logs := newTestChecker(dataFolder(t), newFakeVol(50*gib, 100*gib), probe)
	c.Check(true)
	if got := logs.got(); len(got) != 1 || got[0] != "storage: data folder unknown -> unwritable (io)" {
		t.Fatalf("log lines = %q", got)
	}
}

func TestSecondaryStateIsSeparate(t *testing.T) {
	data, sec := dataFolder(t), t.TempDir()
	var secDir atomic.Pointer[string]
	secDir.Store(&sec)
	logs := &logSink{}
	c := New(func() string { return data }, func() string { return *secDir.Load() })
	c.Statfs = func(p string) (Volume, error) {
		return Volume{ReadOnly: p == sec, Free: 50 * gib, Total: 100 * gib}, nil
	}
	c.Probe = func(string) error { return nil }
	c.Logf = logs.logf

	st := c.Check(true)
	if st.State != StateOK || st.SecondaryState != StateReadOnly {
		t.Fatalf("state = %q, secondary = %q; want ok and read_only", st.State, st.SecondaryState)
	}
	found := false
	for _, l := range logs.got() {
		if l == "storage: secondary folder unknown -> read_only" {
			found = true
		}
	}
	if !found {
		t.Errorf("log lines = %q, want the secondary line", logs.got())
	}

	empty := ""
	secDir.Store(&empty)
	st = c.Check(true)
	if st.SecondaryState != "" {
		t.Fatalf("secondary off: secondary_state = %q, want empty", st.SecondaryState)
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "secondary_state") {
		t.Errorf("JSON with the mirror off carries secondary_state: %s", b)
	}

	// A secondary folder needs no originals/ of its own; one that is not
	// there is missing.
	gone := filepath.Join(t.TempDir(), "nope")
	secDir.Store(&gone)
	if st := c.Check(true); st.SecondaryState != StateMissing || st.State != StateOK {
		t.Fatalf("secondary gone: state = %q, secondary = %q; want ok and missing", st.State, st.SecondaryState)
	}
	fresh := t.TempDir()
	secDir.Store(&fresh)
	if st := c.Check(true); st.SecondaryState != StateOK {
		t.Fatalf("an empty secondary folder: secondary = %q, want ok", st.SecondaryState)
	}
}

func TestSecondaryNilIsOff(t *testing.T) {
	c, logs := newTestChecker(dataFolder(t), newFakeVol(50*gib, 100*gib), &fakeProbe{})
	if st := c.Check(true); st.SecondaryState != "" {
		t.Fatalf("secondary = %q with no SecondaryDir, want empty", st.SecondaryState)
	}
	for _, l := range logs.got() {
		if strings.Contains(l, "secondary") {
			t.Errorf("logged %q for a mirror that is off", l)
		}
	}
}

func TestOnDataOKRunsOnlyWhenTheDataFolderIsWritable(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(dir *string, vol *fakeVol, probe *fakeProbe)
		runs bool
	}{
		{"ok", func(*string, *fakeVol, *fakeProbe) {}, true},
		{"low_space", func(_ *string, v *fakeVol, _ *fakeProbe) { v.free.Store(gib + gib/2) }, true},
		{"read_only", func(_ *string, v *fakeVol, _ *fakeProbe) { v.readOnly.Store(true) }, false},
		{"missing", func(d *string, _ *fakeVol, _ *fakeProbe) { *d = filepath.Join(*d, "nope") }, false},
		{"unwritable", func(_ *string, _ *fakeVol, p *fakeProbe) { p.fail(pathErr(errnoIO)) }, false},
		{"full", func(_ *string, v *fakeVol, _ *fakeProbe) { v.free.Store(gib / 2) }, false},
	} {
		dir := dataFolder(t)
		vol, probe := newFakeVol(50*gib, 100*gib), &fakeProbe{}
		tc.set(&dir, vol, probe)
		c, _ := newTestChecker(dir, vol, probe)
		var hook atomic.Int64
		c.OnDataOK = func() { hook.Add(1) }
		st := c.Check(true)
		if st.State != tc.name {
			t.Fatalf("%s: state = %q", tc.name, st.State)
		}
		if ran := hook.Load() == 1; ran != tc.runs {
			t.Errorf("%s: OnDataOK ran %d times, want runs=%v", tc.name, hook.Load(), tc.runs)
		}
	}
}

// waitFor polls cond for up to 2 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestCheckSoonWakesRun(t *testing.T) {
	probe := &fakeProbe{}
	dir := dataFolder(t)
	c := New(func() string { return dir }, nil)
	c.Statfs = newFakeVol(50*gib, 100*gib).statfs
	c.Probe = probe.probe
	c.Logf = func(string, ...any) {}
	c.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-stopped })

	waitFor(t, "the first check", func() bool { return probe.calls.Load() >= 1 })
	n := probe.calls.Load()
	c.CheckSoon()
	waitFor(t, "a check after CheckSoon", func() bool { return probe.calls.Load() > n })
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestRunSweepsLeftoverProbeFiles(t *testing.T) {
	dir := dataFolder(t)
	for _, f := range []string{".rwc-probe-1-ab", "._.rwc-probe-1-ab", ".keep"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, ".rwc-probe-dir"), 0755); err != nil {
		t.Fatal(err)
	}
	probe := &fakeProbe{}
	c := New(func() string { return dir }, nil)
	c.Statfs = newFakeVol(50*gib, 100*gib).statfs
	c.Probe = probe.probe
	c.Logf = func(string, ...any) {}
	c.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-stopped })
	waitFor(t, "the first check", func() bool { return probe.calls.Load() >= 1 })

	got := strings.Join(listing(t, dir), ",")
	if want := ".keep,.rwc-probe-dir,originals"; got != want {
		t.Fatalf("folder after the sweep = %s, want %s", got, want)
	}
}

func TestWriteProbeLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	if err := writeProbe(dir); err != nil {
		t.Fatalf("writeProbe: %v", err)
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Fatalf("left behind: %v", got)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = writeProbe(dir) }()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent probe %d: %v", i, err)
		}
	}
	if got := listing(t, dir); len(got) != 0 {
		t.Fatalf("left behind after two probes: %v", got)
	}
}

func TestPlatformStatfsReadsATempFolder(t *testing.T) {
	v, err := platformStatfs(t.TempDir())
	if err != nil {
		t.Fatalf("platformStatfs: %v", err)
	}
	if !supportsStatfs {
		t.Skip("no statfs on this platform")
	}
	if v.Total == 0 || v.Free == 0 || v.ReadOnly {
		t.Fatalf("volume = %+v, want a writable volume with space", v)
	}
}

func TestFreeNow(t *testing.T) {
	t.Cleanup(func() { SetGlobal(nil) })
	SetGlobal(nil)
	if _, ok := FreeNow(); ok {
		t.Fatal("FreeNow with no checker: ok, want not ok")
	}
	dir := dataFolder(t)
	c := New(func() string { return dir }, nil)
	c.Statfs = func(string) (Volume, error) { return Volume{Free: 7 * gib, Total: 100 * gib}, nil }
	SetGlobal(c)
	if free, ok := FreeNow(); !ok || free != 7*gib {
		t.Fatalf("FreeNow = %d, %v; want %d, true", free, ok, 7*gib)
	}
	c.Statfs = func(string) (Volume, error) { return Volume{}, pathErr(errnoIO) }
	if _, ok := FreeNow(); ok {
		t.Fatal("FreeNow on a statfs error: ok, want not ok")
	}
	c.Statfs = func(string) (Volume, error) { return Volume{Free: 7 * gib}, nil }
	if _, ok := FreeNow(); ok {
		t.Fatal("FreeNow with no total: ok, want not ok")
	}
}

func TestGlobalsWithoutAChecker(t *testing.T) {
	SetGlobal(nil)
	if st := Current(); st.State != StateUnknown {
		t.Fatalf("Current() = %q, want unknown", st.State)
	}
	if st := Recheck(); st.State != StateUnknown {
		t.Fatalf("Recheck() = %q, want unknown", st.State)
	}
	CheckSoon()
}

func TestCurrentIsUnknownBeforeTheFirstCheck(t *testing.T) {
	t.Cleanup(func() { SetGlobal(nil) })
	c, _ := newTestChecker(dataFolder(t), newFakeVol(50*gib, 100*gib), &fakeProbe{})
	SetGlobal(c)
	if st := Current(); st.State != StateUnknown || st.Since != nil || st.CheckedAt != nil {
		t.Fatalf("Current() before any check = %+v, want a bare unknown", st)
	}
	c.Check(true)
	if st := Current(); st.State != StateOK {
		t.Fatalf("Current() after a check = %q, want ok", st.State)
	}
	if st := Recheck(); st.State != StateOK {
		t.Fatalf("Recheck() = %q, want ok", st.State)
	}
}

func TestBlockingAndWaitingReason(t *testing.T) {
	for state, want := range map[string]bool{
		StateUnknown: false, StateOK: false, StateLowSpace: false, StateFull: true,
		StateMissing: true, StateReadOnly: true, StateUnwritable: true, "": false, "bogus": false,
	} {
		if got := Blocking(state); got != want {
			t.Errorf("Blocking(%q) = %v, want %v", state, got, want)
		}
	}
	for state, want := range map[string]string{
		StateMissing:    "移动硬盘未连接",
		StateReadOnly:   "移动硬盘只读，备份暂停",
		StateUnwritable: "移动硬盘写不进去，备份暂停",
		StateFull:       "移动硬盘空间已满，备份暂停",
		StateLowSpace:   "移动硬盘空间不足",
		StateOK:         "",
		StateUnknown:    "",
		"":              "",
	} {
		if got := WaitingReason(state); got != want {
			t.Errorf("WaitingReason(%q) = %q, want %q", state, got, want)
		}
	}
}
