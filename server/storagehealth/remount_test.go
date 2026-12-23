package storagehealth

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	testMount = "/Volumes/My Passport"
	testUUID  = "0E239BC6-F960-3107-89CF-1C97F78BB46B"
)

var testData = testMount + "/rwc"

// infoPlist is what diskutil info -plist prints, trimmed to the keys the
// remounter reads plus a nested dict and array it must step over.
func infoPlist(dev, uuid, mountPoint string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Bootable</key>
	<false/>
	<key>DeviceIdentifier</key>
	<string>` + dev + `</string>
	<key>FilesystemType</key>
	<string>exfat</string>
	<key>MountPoint</key>
	<string>` + mountPoint + `</string>
	<key>Nested</key>
	<dict>
		<key>VolumeUUID</key>
		<string>NOT-THIS-ONE</string>
		<key>MountPoint</key>
		<string>/elsewhere</string>
	</dict>
	<key>Partitions</key>
	<array>
		<string>x</string>
	</array>
	<key>VolumeName</key>
	<string>My Passport</string>
	<key>VolumeUUID</key>
	<string>` + uuid + `</string>
</dict>
</plist>
`
}

// fakeRunner answers commands from a table and records every call. A
// command with no answer fails like diskutil does for an unknown disk.
type fakeRunner struct {
	mu      sync.Mutex
	answers map[string]string
	fail    map[string]error
	calls   []string
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{answers: map[string]string{}, fail: map[string]error{}}
}

func (r *fakeRunner) set(cmd, out string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers[cmd] = out
	delete(r.fail, cmd)
}

func (r *fakeRunner) failWith(cmd string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail[cmd] = err
	delete(r.answers, cmd)
}

func (r *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, cmd)
	if err, ok := r.fail[cmd]; ok {
		return nil, err
	}
	if out, ok := r.answers[cmd]; ok {
		return []byte(out), nil
	}
	return nil, fmt.Errorf("Could not find disk")
}

func (r *fakeRunner) took() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.calls...)
	r.calls = nil
	return out
}

// testClock is a clock a test moves by hand.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type remountRig struct {
	r       *Remounter
	run     *fakeRunner
	clock   *testClock
	logs    *logSink
	rootErr error // what probing the volume root answers
	enabled bool
	soon    int
}

func newRemountRig() *remountRig {
	rig := &remountRig{
		run:     newFakeRunner(),
		clock:   &testClock{t: time.Date(2026, 10, 10, 3, 0, 0, 0, time.UTC)},
		logs:    &logSink{},
		enabled: true,
	}
	rig.r = &Remounter{
		Enabled:   func() bool { return rig.enabled },
		Command:   rig.run.run,
		ProbeRoot: func(string) error { return rig.rootErr },
		Now:       rig.clock.now,
		Logf:      rig.logs.logf,
		CheckSoon: func() { rig.soon++ },
	}
	// The healthy drive, as diskutil describes it by mount point.
	rig.run.set(diskutil+" info -plist "+testMount, infoPlist("disk4s1", testUUID, testMount))
	return rig
}

func looked(dir, state, category string) Looked {
	return Looked{Data: FolderLook{Dir: dir, State: state, Category: category}}
}

const (
	cmdInfoMount = diskutil + " info -plist " + testMount
	cmdInfoUUID  = diskutil + " info -plist " + testUUID
	cmdUnmount   = diskutil + " unmount force /dev/disk4s1"
	cmdMount     = diskutil + " mount /dev/disk4s1"
)

func TestRemounter(t *testing.T) {
	for _, tc := range []struct {
		name string
		// setup runs after the healthy look and before the bad one.
		setup    func(rig *remountRig)
		dir      string
		bad      Looked
		want     []string // commands for the bad look
		wantSoon int
	}{
		{
			name: "missing and attached: mount",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
			},
			bad:      looked(testData, StateMissing, ""),
			want:     []string{cmdInfoUUID, cmdMount},
			wantSoon: 1,
		},
		{
			name: "missing, attached under a new device number: mount that one",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk5s1", testUUID, ""))
			},
			bad:      looked(testData, StateMissing, ""),
			want:     []string{cmdInfoUUID, diskutil + " mount /dev/disk5s1"},
			wantSoon: 1,
		},
		{
			name: "stale (EIO): force unmount, then mount",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, testMount))
				rig.rootErr = &fs.PathError{Op: "open", Path: testMount, Err: syscall.EIO}
			},
			bad:      looked(testData, StateUnwritable, ErrIO),
			want:     []string{cmdInfoUUID, cmdUnmount, cmdMount},
			wantSoon: 1,
		},
		{
			name: "stale (permission denied): force unmount, then mount",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, testMount))
				rig.rootErr = &fs.PathError{Op: "open", Path: testMount, Err: syscall.EACCES}
			},
			bad:      looked(testData, StateUnwritable, ErrPermission),
			want:     []string{cmdInfoUUID, cmdUnmount, cmdMount},
			wantSoon: 1,
		},
		{
			name: "stale, the force unmount fails: mount is still tried",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, testMount))
				rig.run.failWith(cmdUnmount, errors.New("exit status 1"))
				rig.rootErr = syscall.EIO
			},
			bad:      looked(testData, StateUnwritable, ErrIO),
			want:     []string{cmdInfoUUID, cmdUnmount, cmdMount},
			wantSoon: 1,
		},
		{
			name:  "not attached: nothing",
			setup: func(rig *remountRig) {},
			bad:   looked(testData, StateMissing, ""),
			want:  []string{cmdInfoUUID},
		},
		{
			name: "mounted and readable: the folder's own problem, nothing",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, testMount))
			},
			bad:  looked(testData, StateUnwritable, ErrPermission),
			want: []string{cmdInfoUUID},
		},
		{
			name: "mounted somewhere else: nothing",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, testMount+" 1"))
			},
			bad:  looked(testData, StateMissing, ""),
			want: []string{cmdInfoUUID},
		},
		{
			name: "switch off: nothing",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
				rig.enabled = false
			},
			bad: looked(testData, StateMissing, ""),
		},
		{
			name: "read_only and full are not for a remount",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
			},
			bad: looked(testData, StateReadOnly, ""),
		},
		{
			name: "secondary folder on the drive: mount",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
			},
			bad: Looked{
				Data:      FolderLook{Dir: "/Users/alice/rwc", State: StateOK},
				Secondary: FolderLook{Dir: testMount + "/mirror", State: StateMissing},
			},
			want:     []string{cmdInfoUUID, cmdMount},
			wantSoon: 1,
		},
		{
			name: "data and secondary on the same drive: one mount",
			setup: func(rig *remountRig) {
				rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
			},
			bad: Looked{
				Data:      FolderLook{Dir: testData, State: StateMissing},
				Secondary: FolderLook{Dir: testMount + "/mirror", State: StateMissing},
			},
			want:     []string{cmdInfoUUID, cmdMount},
			wantSoon: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newRemountRig()
			ok := looked(testData, StateOK, "")
			if tc.bad.Secondary.Dir != "" {
				ok.Secondary = FolderLook{Dir: tc.bad.Secondary.Dir, State: StateOK}
				ok.Data.Dir = tc.bad.Data.Dir
			}
			rig.r.Observe(ok)
			if got := rig.run.took(); len(got) != 1 || got[0] != cmdInfoMount {
				t.Fatalf("healthy look ran %q, want one %q", got, cmdInfoMount)
			}
			tc.setup(rig)
			rig.r.Observe(tc.bad)
			if got := rig.run.took(); strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Errorf("bad look ran\n  %q\nwant\n  %q", got, tc.want)
			}
			if rig.soon != tc.wantSoon {
				t.Errorf("CheckSoon called %d times, want %d", rig.soon, tc.wantSoon)
			}
		})
	}
}

func TestRemounterDoesNothingOutsideVolumes(t *testing.T) {
	for _, dir := range []string{
		"/Users/alice/rwc",
		"/Volumes",
		"/Volumes/",
		"/Volumes/../Users/x",
		"/private/Volumes/My Passport/rwc",
		"Volumes/My Passport/rwc",
		"",
	} {
		rig := newRemountRig()
		rig.run.set(diskutil+" info -plist /Volumes/../Users/x", infoPlist("disk3s1", testUUID, "/"))
		rig.r.Observe(looked(dir, StateOK, ""))
		rig.r.Observe(looked(dir, StateMissing, ""))
		rig.r.Observe(looked(dir, StateUnwritable, ErrIO))
		if got := rig.run.took(); len(got) != 0 {
			t.Errorf("%q: ran %q, want nothing", dir, got)
		}
	}
}

func TestRemounterNeverTouchesTheBootVolume(t *testing.T) {
	// /Volumes/Macintosh HD is a link to /: diskutil says its mount point
	// is /, so the remounter never takes it for a drive of its own.
	rig := newRemountRig()
	boot := "/Volumes/Macintosh HD"
	rig.run.set(diskutil+" info -plist "+boot, infoPlist("disk3s1s1", "BOOT-UUID", "/"))
	rig.run.set(diskutil+" info -plist BOOT-UUID", infoPlist("disk3s1s1", "BOOT-UUID", ""))
	rig.r.Observe(looked(boot+"/Users/alice/rwc", StateOK, ""))
	rig.run.took()
	rig.r.Observe(looked(boot+"/Users/alice/rwc", StateMissing, ""))
	if got := rig.run.took(); len(got) != 0 {
		t.Fatalf("ran %q for the boot volume, want nothing", got)
	}
}

func TestRemounterNeedsAHealthyLookFirst(t *testing.T) {
	rig := newRemountRig()
	rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
	rig.r.Observe(looked(testData, StateMissing, ""))
	if got := rig.run.took(); len(got) != 0 {
		t.Fatalf("ran %q without ever having seen the drive, want nothing", got)
	}
}

func TestRemounterSwitchOffDoesNotEvenLookAtTheDrive(t *testing.T) {
	rig := newRemountRig()
	rig.enabled = false
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.r.Observe(looked(testData, StateMissing, ""))
	if got := rig.run.took(); len(got) != 0 {
		t.Fatalf("ran %q with the switch off, want nothing", got)
	}
}

func TestRemounterLearnsTheDriveAgainAfterTrouble(t *testing.T) {
	rig := newRemountRig()
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.r.Observe(looked(testData, StateOK, ""))
	if got := rig.run.took(); len(got) != 1 {
		t.Fatalf("two healthy looks ran %q, want one diskutil info", got)
	}
	// Unplugged, then another drive with the same name comes back.
	rig.r.Observe(looked(testData, StateMissing, ""))
	rig.run.took()
	rig.run.set(cmdInfoMount, infoPlist("disk6s1", "OTHER-UUID", testMount))
	rig.r.Observe(looked(testData, StateOK, ""))
	if got := rig.run.took(); len(got) != 1 || got[0] != cmdInfoMount {
		t.Fatalf("first healthy look after trouble ran %q, want %q", got, cmdInfoMount)
	}
	rig.run.set(diskutil+" info -plist OTHER-UUID", infoPlist("disk6s1", "OTHER-UUID", ""))
	rig.clock.add(time.Hour)
	rig.r.Observe(looked(testData, StateMissing, ""))
	want := []string{diskutil + " info -plist OTHER-UUID", diskutil + " mount /dev/disk6s1"}
	if got := rig.run.took(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

// mountsIn counts the mount commands among cmds.
func mountsIn(cmds []string) int {
	n := 0
	for _, c := range cmds {
		if strings.HasPrefix(c, diskutil+" mount ") {
			n++
		}
	}
	return n
}

func TestRemounterRateLimits(t *testing.T) {
	rig := newRemountRig()
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.run.took()
	// Attached, not mounted, and every mount fails: the drive stays missing.
	rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
	rig.run.failWith(cmdMount, errors.New("exit status 1"))
	bad := looked(testData, StateMissing, "")

	// The checker looks every minute. Tries at 0, 2, 4, 6, 8 minutes; none
	// in between.
	var tries []int
	for minute := 0; minute <= 70; minute++ {
		rig.r.Observe(bad)
		if mountsIn(rig.run.took()) > 0 {
			tries = append(tries, minute)
		}
		rig.clock.add(time.Minute)
	}
	if fmt.Sprint(tries) != "[0 2 4 6 8]" {
		t.Fatalf("tried at minutes %v, want [0 2 4 6 8] and then giving up", tries)
	}
	if rig.soon != 5 {
		t.Errorf("CheckSoon called %d times, want once per try", rig.soon)
	}
	gaveUp := 0
	for _, l := range rig.logs.got() {
		if strings.Contains(l, "giving up") {
			gaveUp++
		}
	}
	if gaveUp != 1 {
		t.Errorf("logged giving up %d times, want once: %q", gaveUp, rig.logs.got())
	}

	// Still given up two hours later, until the folder is ok again.
	rig.clock.add(2 * time.Hour)
	rig.r.Observe(bad)
	if got := rig.run.took(); len(got) != 0 {
		t.Fatalf("ran %q after giving up, want nothing", got)
	}
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.run.took()
	rig.clock.add(time.Minute)
	rig.r.Observe(bad)
	if got := rig.run.took(); mountsIn(got) != 1 {
		t.Fatalf("after the folder was ok again ran %q, want a mount", got)
	}
}

func TestRemounterRollingHour(t *testing.T) {
	rig := newRemountRig()
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.run.took()
	rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
	bad := looked(testData, StateMissing, "")
	// Each try works, and the drive drops again a while later; the folder
	// is never seen ok in between (as when the drop comes before the next
	// look). Tries at 0, 20, 40, 50, 55; at 61 the one at 0 has left the
	// hour, so a sixth try runs; at 63 there are five in the hour again.
	var tries []int
	for _, minute := range []int{0, 20, 40, 50, 55, 61, 63} {
		rig.clock.add(time.Duration(minute)*time.Minute - rig.clock.now().Sub(time.Date(2026, 10, 10, 3, 0, 0, 0, time.UTC)))
		rig.r.Observe(bad)
		if mountsIn(rig.run.took()) > 0 {
			tries = append(tries, minute)
		}
	}
	if fmt.Sprint(tries) != "[0 20 40 50 55 61]" {
		t.Fatalf("tried at minutes %v, want [0 20 40 50 55 61]", tries)
	}
}

func TestRemounterLogsEveryTryAndItsOutcome(t *testing.T) {
	rig := newRemountRig()
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, testMount))
	rig.rootErr = syscall.EIO
	rig.r.Observe(looked(testData, StateUnwritable, ErrIO))
	var remountLines []string
	for _, l := range rig.logs.got() {
		if strings.HasPrefix(l, "storage: remount /dev/disk4s1") {
			remountLines = append(remountLines, l)
		}
	}
	// The try, the unmount's outcome, the mount's outcome.
	if len(remountLines) < 3 {
		t.Fatalf("remount log lines = %q, want the try and both outcomes", remountLines)
	}
}

func TestParseDiskInfo(t *testing.T) {
	got, err := parseDiskInfo([]byte(infoPlist("disk4s1", testUUID, testMount)))
	if err != nil {
		t.Fatal(err)
	}
	want := diskInfo{Device: "disk4s1", UUID: testUUID, MountPoint: testMount}
	if got != want {
		t.Fatalf("parsed %+v, want %+v", got, want)
	}
	if _, err := parseDiskInfo([]byte("Could not find disk: x")); err == nil {
		t.Fatal("parsed garbage without an error")
	}
}

func TestRemounterRefusesAStrangeDeviceName(t *testing.T) {
	rig := newRemountRig()
	rig.r.Observe(looked(testData, StateOK, ""))
	rig.run.took()
	rig.run.set(cmdInfoUUID, infoPlist("-rf /", testUUID, ""))
	rig.r.Observe(looked(testData, StateMissing, ""))
	if got := rig.run.took(); mountsIn(got) != 0 {
		t.Fatalf("ran %q for a strange device name, want no mount", got)
	}
}

func TestRemounterNotifyRunsInTheBackground(t *testing.T) {
	rig := newRemountRig()
	rig.run.set(cmdInfoUUID, infoPlist("disk4s1", testUUID, ""))
	done := make(chan struct{})
	soon := make(chan struct{}, 4)
	rig.r.CheckSoon = func() { soon <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	go func() { defer close(done); rig.r.Loop(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	rig.r.Notify(looked(testData, StateOK, ""))
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := rig.logs.got(); len(got) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the healthy look was never handled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	rig.r.Notify(looked(testData, StateMissing, ""))
	select {
	case <-soon:
	case <-time.After(2 * time.Second):
		t.Fatal("the missing look never led to a mount and a recheck")
	}
}

func TestCheckerReportsEachStoredLook(t *testing.T) {
	dir := dataFolder(t)
	sec := t.TempDir()
	var got []Looked
	c := New(func() string { return dir }, func() string { return sec })
	c.Statfs = newFakeVol(50*gib, 100*gib).statfs
	c.Probe = (&fakeProbe{}).probe
	c.Logf = func(string, ...any) {}
	c.OnLooked = func(l Looked) { got = append(got, l) }
	c.Check(true)
	probe := &fakeProbe{}
	probe.fail(pathErr(errnoIO))
	c.Probe = probe.probe
	c.Recheck()
	if len(got) != 2 {
		t.Fatalf("OnLooked called %d times, want 2", len(got))
	}
	if got[0].Data != (FolderLook{Dir: dir, State: StateOK}) || got[0].Secondary != (FolderLook{Dir: sec, State: StateOK}) {
		t.Errorf("first look = %+v, want both ok", got[0])
	}
	if got[1].Data != (FolderLook{Dir: dir, State: StateUnwritable, Category: ErrIO}) {
		t.Errorf("second look = %+v, want data unwritable/io", got[1])
	}
}
