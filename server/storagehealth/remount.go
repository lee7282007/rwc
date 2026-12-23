package storagehealth

// Bringing the data drive back after macOS drops it (macOS only).
//
// On macOS 26.7.1 fskitd, which serves the exFAT data drive, gets killed when
// it runs out of mach ports (2026-10-10). The volume then either vanishes
// from /Volumes while its disk stays attached, or stays in the mount table
// with every access failing (EIO, "Permission denied"). Both need a person to
// run diskutil. The Remounter does it instead: it remembers each drive's
// volume UUID while the drive is fine, and when a folder on it turns missing
// or unwritable it asks diskutil whether that volume's disk is still
// attached, forces a stale mount off, mounts the disk and asks the checker to
// look again. It never repairs (no fsck) and never touches the boot volume.

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// FolderLook is one folder's stored state from one check.
type FolderLook struct {
	Dir      string // the folder looked at; "" when there is none
	State    string
	Category string // unwritable only
}

// Looked is what one stored check saw, for Checker.OnLooked.
type Looked struct {
	Data, Secondary FolderLook
}

// Runner runs a command and returns its standard output. Tests replace it so
// they never run diskutil.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

const (
	diskutil = "/usr/sbin/diskutil"

	// RemountSpacing is the least time between two remount tries of a drive.
	RemountSpacing = 2 * time.Minute
	// RemountsPerHour is the most remount tries of a drive in a rolling
	// hour; after that the remounter gives up until the folder is fine again.
	RemountsPerHour = 5
	// DefaultRemountTimeout bounds one diskutil command.
	DefaultRemountTimeout = time.Minute

	volumesDir = "/Volumes/"
)

// Remounter brings a dropped drive back. Its fields are set before Loop
// starts (or, in tests, before the first Observe).
type Remounter struct {
	// Enabled is the auto_remount_drive switch, read at every look; nil = on.
	Enabled func() bool
	// Command runs diskutil; nil means the platform's runner.
	Command Runner
	// ProbeRoot looks at a volume's root (stat and read); nil means
	// probeVolumeRoot.
	ProbeRoot func(mountPoint string) error
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Logf receives every try and its outcome; nil means log.Printf.
	Logf func(format string, args ...any)
	// CheckSoon asks the checker to look again at once after a try.
	CheckSoon func()
	// Timeout bounds one diskutil command; 0 means DefaultRemountTimeout.
	Timeout time.Duration

	mu   sync.Mutex // one Observe at a time; guards vols
	vols map[string]*driveMemo

	pendingMu sync.Mutex
	pending   *Looked
	wake      chan struct{} // cap 1
	wakeOnce  sync.Once
}

// driveMemo is what the remounter knows about the drive at one mount point.
type driveMemo struct {
	uuid     string      // the volume UUID diskutil gave while the drive was fine
	fine     bool        // the last look found a folder on it fine
	lastTry  time.Time   // the last time a bad look asked diskutil about it
	tries    []time.Time // remount tries in the last hour
	gaveUp   bool        // RemountsPerHour reached; until a fine look
	saidGone bool        // "not attached" logged in this bad spell
}

// NewRemounter returns a remounter for this platform, or nil where the node
// cannot remount a drive (everywhere but macOS).
func NewRemounter(enabled func() bool, checkSoon func()) *Remounter {
	if !remountSupported {
		return nil
	}
	return &Remounter{Enabled: enabled, CheckSoon: checkSoon}
}

func (r *Remounter) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Remounter) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (r *Remounter) run(name string, args ...string) ([]byte, error) {
	cmd := r.Command
	if cmd == nil {
		cmd = platformRunner
	}
	if cmd == nil {
		return nil, errors.New("no command runner on this platform")
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultRemountTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return cmd(ctx, name, args...)
}

func (r *Remounter) probeRoot(mountPoint string) error {
	if r.ProbeRoot != nil {
		return r.ProbeRoot(mountPoint)
	}
	return probeVolumeRoot(mountPoint)
}

func (r *Remounter) wakeChan() chan struct{} {
	r.wakeOnce.Do(func() { r.wake = make(chan struct{}, 1) })
	return r.wake
}

// Notify hands a look to Loop without waiting; a look Loop has not taken yet
// is replaced. Safe from any goroutine: the checker calls it after every
// stored check, some of them on an upload's path.
func (r *Remounter) Notify(l Looked) {
	r.pendingMu.Lock()
	r.pending = &l
	r.pendingMu.Unlock()
	select {
	case r.wakeChan() <- struct{}{}:
	default:
	}
}

// Loop runs Observe for the looks Notify hands it, until ctx ends.
func (r *Remounter) Loop(ctx context.Context) {
	wake := r.wakeChan()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		r.pendingMu.Lock()
		l := r.pending
		r.pending = nil
		r.pendingMu.Unlock()
		if l != nil {
			r.Observe(*l)
		}
	}
}

// mountPointOf is the /Volumes/<name> mount point a folder sits on, or false
// for a folder elsewhere.
func mountPointOf(dir string) (string, bool) {
	if !strings.HasPrefix(dir, "/") {
		return "", false
	}
	clean := path.Clean(dir)
	if !strings.HasPrefix(clean, volumesDir) {
		return "", false
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(clean, volumesDir), "/")
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	return volumesDir + name, true
}

// remountable states: the drive dropped out (missing) or its mount went
// stale (unwritable with EIO or permission denied).
func remountable(f FolderLook) bool {
	switch f.State {
	case StateMissing:
		return true
	case StateUnwritable:
		return f.Category == ErrIO || f.Category == ErrPermission
	}
	return false
}

// Observe acts on one stored look: it remembers a fine drive, and tries to
// bring a dropped one back.
func (r *Remounter) Observe(l Looked) {
	if r.Enabled != nil && !r.Enabled() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vols == nil {
		r.vols = map[string]*driveMemo{}
	}
	// One verdict per drive: fine when any folder on it is fine, bad when
	// none is and one is remountable.
	type verdict struct{ fine, bad bool }
	var order []string
	verdicts := map[string]*verdict{}
	for _, f := range []FolderLook{l.Data, l.Secondary} {
		mp, ok := mountPointOf(f.Dir)
		if !ok {
			continue
		}
		v := verdicts[mp]
		if v == nil {
			v = &verdict{}
			verdicts[mp] = v
			order = append(order, mp)
		}
		switch {
		case f.State == StateOK || f.State == StateLowSpace:
			v.fine = true
		case remountable(f):
			v.bad = true
		}
	}
	for _, mp := range order {
		v := verdicts[mp]
		m := r.vols[mp]
		if m == nil {
			m = &driveMemo{}
			r.vols[mp] = m
		}
		switch {
		case v.fine:
			if !m.fine {
				r.learn(mp, m)
			}
			m.fine, m.gaveUp, m.tries, m.saidGone = true, false, nil, false
		case v.bad:
			m.fine = false
			r.try(mp, m)
		default:
			m.fine = false
		}
	}
}

// learn asks diskutil which volume is mounted at mp and remembers its UUID.
// A mount point that is not a volume of its own (the boot volume's link,
// a plain folder) is remembered as nothing, so it is never remounted.
func (r *Remounter) learn(mp string, m *driveMemo) {
	out, err := r.run(diskutil, "info", "-plist", mp)
	info, perr := parseDiskInfo(out)
	switch {
	case err != nil:
		r.logf("storage: remount: cannot identify the drive at %s: %v", mp, err)
		return
	case perr != nil:
		r.logf("storage: remount: cannot identify the drive at %s: %v", mp, perr)
		return
	case info.MountPoint != mp || info.UUID == "":
		m.uuid = ""
		r.logf("storage: remount: %s is not a drive of its own (mounted at %q); never remounted", mp, info.MountPoint)
		return
	}
	if m.uuid != info.UUID {
		r.logf("storage: remount: remembered the drive at %s (%s, %s)", mp, info.Device, info.UUID)
	}
	m.uuid = info.UUID
}

var deviceName = regexp.MustCompile(`^disk[0-9]+(s[0-9]+)*$`)

// try brings the drive at mp back, within the rate limits.
func (r *Remounter) try(mp string, m *driveMemo) {
	if m.uuid == "" || m.gaveUp {
		return
	}
	now := r.now()
	if !m.lastTry.IsZero() && now.Sub(m.lastTry) < RemountSpacing {
		return
	}
	kept := m.tries[:0]
	for _, t := range m.tries {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	m.tries = kept
	if len(m.tries) >= RemountsPerHour {
		m.gaveUp = true
		r.logf("storage: remount: %s still gone after %d tries in an hour; giving up until the drive is back", mp, RemountsPerHour)
		return
	}
	m.lastTry = now

	out, err := r.run(diskutil, "info", "-plist", m.uuid)
	info, perr := parseDiskInfo(out)
	if err != nil || perr != nil || info.Device == "" {
		if !m.saidGone {
			m.saidGone = true
			r.logf("storage: remount: the drive for %s (%s) is not attached; nothing to do", mp, m.uuid)
		}
		return
	}
	if !deviceName.MatchString(info.Device) {
		r.logf("storage: remount: diskutil named the drive for %s %q; not touching it", mp, info.Device)
		return
	}
	dev := "/dev/" + info.Device
	stale := false
	switch info.MountPoint {
	case "":
	case mp:
		perr := r.probeRoot(mp)
		if perr == nil {
			// Mounted and readable: the folder's trouble is its own.
			return
		}
		if !staleRoot(perr) {
			r.logf("storage: remount %s (%s): the volume is mounted but answers %v; not touching it", dev, mp, perr)
			return
		}
		stale = true
	default:
		r.logf("storage: remount %s (%s): the drive is mounted at %s instead; not touching it", dev, mp, info.MountPoint)
		return
	}

	m.tries = append(m.tries, now)
	n := len(m.tries)
	if stale {
		r.logf("storage: remount %s (%s): try %d/%d, the mount is stale; forcing it off", dev, mp, n, RemountsPerHour)
		if out, err := r.run(diskutil, "unmount", "force", dev); err != nil {
			r.logf("storage: remount %s: force unmount failed: %v %s", dev, err, oneLine(out))
		} else {
			r.logf("storage: remount %s: force unmount done", dev)
		}
	} else {
		r.logf("storage: remount %s (%s): try %d/%d, the drive is attached but not mounted", dev, mp, n, RemountsPerHour)
	}
	if out, err := r.run(diskutil, "mount", dev); err != nil {
		r.logf("storage: remount %s: mount failed: %v %s", dev, err, oneLine(out))
	} else {
		r.logf("storage: remount %s: mounted (%s)", dev, oneLine(out))
	}
	if r.CheckSoon != nil {
		r.CheckSoon()
	}
}

// staleRoot reports an error from a volume root that is in the mount table
// but cannot be used: EIO, EPERM or EACCES.
func staleRoot(err error) bool {
	return errors.Is(err, syscall.EIO) || isIO(err) || errors.Is(err, fs.ErrPermission)
}

// probeVolumeRoot stats the volume root and reads one entry of it.
func probeVolumeRoot(mountPoint string) error {
	if _, err := os.Stat(mountPoint); err != nil {
		return err
	}
	f, err := os.Open(mountPoint)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && err != io.EOF {
		return err
	}
	return nil
}

func oneLine(b []byte) string {
	return strings.Join(strings.Fields(string(b)), " ")
}

// diskInfo is what the remounter reads from diskutil info -plist.
type diskInfo struct {
	Device     string // DeviceIdentifier, e.g. disk4s1
	UUID       string // VolumeUUID
	MountPoint string // "" when not mounted
}

// parseDiskInfo reads the top-level DeviceIdentifier, VolumeUUID and
// MountPoint of a diskutil info -plist answer.
func parseDiskInfo(b []byte) (diskInfo, error) {
	var info diskInfo
	dec := xml.NewDecoder(strings.NewReader(string(b)))
	depth := 0 // plist = 1, its dict = 2
	key := ""
	sawDict := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return diskInfo{}, fmt.Errorf("diskutil info: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && t.Name.Local == "dict" {
				sawDict = true
			}
			if depth != 3 {
				continue
			}
			switch t.Name.Local {
			case "key":
				var s string
				if err := dec.DecodeElement(&s, &t); err != nil {
					return diskInfo{}, fmt.Errorf("diskutil info: %w", err)
				}
				depth--
				key = s
				continue
			case "string":
				var s string
				if err := dec.DecodeElement(&s, &t); err != nil {
					return diskInfo{}, fmt.Errorf("diskutil info: %w", err)
				}
				depth--
				switch key {
				case "DeviceIdentifier":
					info.Device = s
				case "VolumeUUID":
					info.UUID = s
				case "MountPoint":
					info.MountPoint = s
				}
			}
			key = ""
		case xml.EndElement:
			depth--
		}
	}
	if !sawDict {
		return diskInfo{}, errors.New("diskutil info: no plist dict")
	}
	return info, nil
}
