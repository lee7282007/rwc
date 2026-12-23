// Package storagehealth watches the folders the node writes backups to: the
// data folder on the 移动硬盘 and the secondary mirror folder (移动硬盘状态提醒).
//
// On 2026-10-08 macOS remounted the data drive read-only. For hours photo
// backup could not write, the drive snapshots and the mirror failed, and yet
// /api/system/status kept saying the storage was available: the store looked
// at its folders once, at start, and folders that already exist on a
// read-only volume pass that look. The node now looks again every minute and
// right after any failed write, and reports a fixed state (never a path) in
// /api/system/status, /library/status and the upload refusals, so the
// desktop and the phone can say what is wrong and backup resumes by itself
// once the drive is fine.
package storagehealth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// States.
const (
	StateUnknown    = "unknown"
	StateOK         = "ok"
	StateLowSpace   = "low_space"
	StateFull       = "full"
	StateMissing    = "missing"
	StateReadOnly   = "read_only"
	StateUnwritable = "unwritable"
	// StateStuck: a look at the folder did not come back within StuckAfter.
	// On 2026-11-18 the exFAT drive hung in the kernel: every stat of it
	// waited forever, and so did whatever asked the node about it.
	StateStuck = "stuck"
)

// Error categories for unwritable. Only these go out: an errno's text can
// carry a path, and /api/system/status answers without a credential.
const (
	ErrPermission = "permission"
	ErrIO         = "io"
	ErrOther      = "other"
)

const (
	// LowSpaceFloor: low_space below max(LowSpaceFloor, total/100).
	LowSpaceFloor = 2 << 30
	// FullBelow: full below this much free space.
	FullBelow = 1 << 30
	// Hysteresis is the extra free space needed to leave low_space or full,
	// so files written and deleted do not make the state flap.
	Hysteresis = 512 << 20

	DefaultInterval     = time.Minute
	DefaultConfirmDelay = 5 * time.Second
	DefaultStuckAfter   = 5 * time.Second

	probePrefix = ".rwc-probe-"
)

// Volume is what Statfs reports for a folder's file system.
type Volume struct {
	ReadOnly    bool
	Free, Total uint64
}

// Checker keeps the latest look at the data folder and the secondary folder.
type Checker struct {
	// DataDir is the data folder; "" counts as missing.
	DataDir func() string
	// SecondaryDir is the mirror folder; "" when the mirror is off. Nil = off.
	SecondaryDir func() string
	// Statfs reports a folder's volume; nil means the platform's statfs.
	Statfs func(path string) (Volume, error)
	// Probe writes and removes a small file in dir; nil means writeProbe.
	Probe func(dir string) error
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Logf receives one line per change of state; nil means log.Printf.
	Logf func(format string, args ...any)
	// Interval is the time between two looks of Run; 0 means DefaultInterval.
	Interval time.Duration
	// ConfirmDelay is how long the minute tick waits before it looks again,
	// with a probe, at a folder it just found newly blocking (0 →
	// DefaultConfirmDelay). Only the second look is stored.
	ConfirmDelay time.Duration
	// StuckAfter is how long one look at a folder may take before the
	// folder counts as stuck (0 → DefaultStuckAfter).
	StuckAfter time.Duration
	// OnDataOK is called (outside every lock) after a stored check that finds
	// the data folder ok or low_space; main uses it to reattach a store that
	// started without its drive. Must not block for long.
	OnDataOK func()
	// OnLooked is called (outside every lock) after every stored check with
	// what it saw; main hands it to the Remounter. Must not block.
	OnLooked func(Looked)

	kick     chan struct{} // cap 1; made by New, or on first use
	kickOnce sync.Once

	// forcedStarts counts forced (probing) checks begun so far. Incremented
	// under checkMu; read without it when a recheck is asked.
	forcedStarts atomic.Uint64

	checkMu       sync.Mutex // one check at a time; guards the two fields below
	seenData      string     // the data folder the stored result describes
	seenSecondary string     // the secondary folder the stored result describes

	mu   sync.Mutex // guards last
	last model.StorageHealth

	hungMu sync.Mutex      // guards hung
	hung   map[string]bool // folders whose look has not come back yet
}

// New returns a checker for the folders dataDir and secondaryDir name.
func New(dataDir, secondaryDir func() string) *Checker {
	return &Checker{DataDir: dataDir, SecondaryDir: secondaryDir, kick: make(chan struct{}, 1)}
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Checker) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (c *Checker) statfs(path string) (Volume, error) {
	if c.Statfs != nil {
		return c.Statfs(path)
	}
	return platformStatfs(path)
}

func (c *Checker) probe(dir string) error {
	if c.Probe != nil {
		return c.Probe(dir)
	}
	return writeProbe(dir)
}

func (c *Checker) dataDir() string {
	if c.DataDir == nil {
		return ""
	}
	return c.DataDir()
}

func (c *Checker) secondaryDir() string {
	if c.SecondaryDir == nil {
		return ""
	}
	return c.SecondaryDir()
}

func (c *Checker) kickChan() chan struct{} {
	c.kickOnce.Do(func() {
		if c.kick == nil {
			c.kick = make(chan struct{}, 1)
		}
	})
	return c.kick
}

// folderLook is one folder's state from one evaluate.
type folderLook struct {
	state    string
	category string // unwritable only
	vol      Volume
	volOK    bool // statfs succeeded
}

// result is what evaluate saw, before commit stores it.
type result struct {
	data, secondary       folderLook
	dataDir, secondaryDir string
	now                   time.Time
}

// look runs the steps for one folder: there, (its originals/), statfs,
// read-only flag, probe when needed, space.
func (c *Checker) look(d, prev string, force, needOriginals bool) folderLook {
	fromErr := func(err error) folderLook {
		st, cat := ClassifyWriteError(err)
		return folderLook{state: st, category: cat}
	}
	if d == "" {
		return folderLook{state: StateMissing}
	}
	fi, err := os.Stat(d)
	if err != nil {
		return fromErr(err)
	}
	if !fi.IsDir() {
		return folderLook{state: StateMissing}
	}
	if needOriginals {
		fi, err := os.Stat(filepath.Join(d, "originals"))
		if err != nil {
			return fromErr(err)
		}
		if !fi.IsDir() {
			return folderLook{state: StateMissing}
		}
	}
	v, err := c.statfs(d)
	if err != nil {
		return fromErr(err)
	}
	out := folderLook{vol: v, volOK: true}
	if v.ReadOnly {
		out.state = StateReadOnly
		return out
	}
	if force || (prev != StateOK && prev != StateLowSpace) {
		if err := c.probe(d); err != nil {
			out.state, out.category = ClassifyWriteError(err)
			return out
		}
	}
	out.state = spaceState(v, prev)
	return out
}

// lookTimed is look, given StuckAfter to come back. A look that does not
// stays blocked in the kernel; while it is, the folder is stuck at once and
// no second look is started, so hung goroutines never pile up. When it does
// come back, a forced check follows.
func (c *Checker) lookTimed(d, prev string, force, needOriginals bool) folderLook {
	if d == "" {
		return c.look(d, prev, force, needOriginals)
	}
	c.hungMu.Lock()
	if c.hung[d] {
		c.hungMu.Unlock()
		return folderLook{state: StateStuck}
	}
	c.hungMu.Unlock()
	after := c.StuckAfter
	if after <= 0 {
		after = DefaultStuckAfter
	}
	done := make(chan folderLook, 1)
	go func() { done <- c.look(d, prev, force, needOriginals) }()
	timer := time.NewTimer(after)
	defer timer.Stop()
	select {
	case l := <-done:
		return l
	case <-timer.C:
	}
	c.hungMu.Lock()
	if c.hung == nil {
		c.hung = map[string]bool{}
	}
	c.hung[d] = true
	c.hungMu.Unlock()
	go func() {
		<-done
		c.hungMu.Lock()
		delete(c.hung, d)
		c.hungMu.Unlock()
		c.CheckSoon()
	}()
	return folderLook{state: StateStuck}
}

// spaceState is ok, low_space or full for a writable volume, with
// hysteresis on the way out of low_space and full.
func spaceState(v Volume, prev string) string {
	if v.Total == 0 {
		return StateOK
	}
	low := uint64(LowSpaceFloor)
	if pct := v.Total / 100; pct > low {
		low = pct
	}
	switch {
	case v.Free < FullBelow, prev == StateFull && v.Free < FullBelow+Hysteresis:
		return StateFull
	case v.Free < low, (prev == StateLowSpace || prev == StateFull) && v.Free < low+Hysteresis:
		return StateLowSpace
	}
	return StateOK
}

// prevStates are the stored states evaluate and commit compare against: a
// folder other than the one the stored result describes starts over as
// unknown.
func (c *Checker) prevStates(last model.StorageHealth, dataDir, secondaryDir string) (data, secondary string) {
	data, secondary = last.State, last.SecondaryState
	if data == "" || dataDir != c.seenData {
		data = StateUnknown
	}
	if secondary == "" || secondaryDir != c.seenSecondary {
		secondary = StateUnknown
	}
	return data, secondary
}

func (c *Checker) stored() model.StorageHealth {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// evaluate looks at both folders. It logs, stores and calls nothing. Called
// with checkMu held.
func (c *Checker) evaluate(force bool) result {
	r := result{dataDir: c.dataDir(), secondaryDir: c.secondaryDir(), now: c.now()}
	prevData, prevSecondary := c.prevStates(c.stored(), r.dataDir, r.secondaryDir)
	r.data = c.lookTimed(r.dataDir, prevData, force, true)
	if r.secondaryDir != "" {
		r.secondary = c.lookTimed(r.secondaryDir, prevSecondary, force, false)
	}
	return r
}

// commit stores r, logs the folders whose state changed and reports whether
// OnDataOK should run. Called with checkMu held.
func (c *Checker) commit(r result) (model.StorageHealth, bool) {
	last := c.stored()
	prevData, prevSecondary := c.prevStates(last, r.dataDir, r.secondaryDir)
	now := r.now
	st := model.StorageHealth{
		State:          r.data.state,
		CheckedAt:      &now,
		SecondaryState: r.secondary.state,
	}
	if st.State == StateUnwritable {
		st.Error = r.data.category
	}
	if r.data.volOK {
		st.FreeBytes = r.data.vol.Free
	}
	if st.State != prevData {
		st.Since = &now
		c.logf("storage: data folder %s -> %s%s", prevData, st.State, detail(r.data))
	} else {
		st.Since = last.Since
	}
	if r.secondaryDir != "" && r.secondary.state != prevSecondary {
		c.logf("storage: secondary folder %s -> %s%s", prevSecondary, r.secondary.state, detail(r.secondary))
	}
	c.mu.Lock()
	c.last = st
	c.mu.Unlock()
	c.seenData, c.seenSecondary = r.dataDir, r.secondaryDir
	return st, st.State == StateOK || st.State == StateLowSpace
}

// detail is the log line's tail: the category of unwritable, the free space
// of low_space and full.
func detail(l folderLook) string {
	switch l.state {
	case StateUnwritable:
		return " (" + l.category + ")"
	case StateLowSpace, StateFull:
		return fmt.Sprintf(" (%.1f GB free)", float64(l.vol.Free)/(1<<30))
	}
	return ""
}

// runHooks calls OnLooked with r and, when hook, OnDataOK.
func (c *Checker) runHooks(r result, hook bool) {
	if c.OnLooked != nil {
		l := Looked{Data: FolderLook{Dir: r.dataDir, State: r.data.state, Category: r.data.category}}
		if r.secondaryDir != "" {
			l.Secondary = FolderLook{Dir: r.secondaryDir, State: r.secondary.state, Category: r.secondary.category}
		}
		c.OnLooked(l)
	}
	if hook && c.OnDataOK != nil {
		c.OnDataOK()
	}
}

// Check looks at both folders now, stores and returns the result. force
// probes a writable folder even when it was fine at the last look.
func (c *Checker) Check(force bool) model.StorageHealth {
	c.checkMu.Lock()
	if force {
		c.forcedStarts.Add(1)
	}
	r := c.evaluate(force)
	st, hook := c.commit(r)
	c.checkMu.Unlock()
	c.runHooks(r, hook)
	return st
}

// Recheck is a forced check for a caller that just saw a write fail. It
// reuses only a forced check that began after it was asked, which saw
// whatever made the caller ask; a burst of callers costs at most two probes.
func (c *Checker) Recheck() model.StorageHealth {
	asked := c.forcedStarts.Load()
	c.checkMu.Lock()
	if c.forcedStarts.Load() > asked {
		c.checkMu.Unlock()
		return c.Status()
	}
	c.forcedStarts.Add(1)
	r := c.evaluate(true)
	st, hook := c.commit(r)
	c.checkMu.Unlock()
	c.runHooks(r, hook)
	return st
}

// CheckSoon asks Run for a forced check without waiting for it. It never
// blocks, so it is safe from any goroutine, with any lock held.
func (c *Checker) CheckSoon() {
	select {
	case c.kickChan() <- struct{}{}:
	default: // one is already pending
	}
}

// Status is the latest stored check, or unknown before the first one.
func (c *Checker) Status() model.StorageHealth {
	st := c.stored()
	if st.State == "" {
		return model.StorageHealth{State: StateUnknown}
	}
	return st
}

// Run sweeps leftover probe files, checks at once, then every Interval and
// whenever CheckSoon asks, until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	kick := c.kickChan()
	// The sweep is best effort, and a stuck drive would hold its ReadDir
	// forever.
	go c.sweep()
	c.Recheck()
	interval := c.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.tick(ctx)
		case <-kick:
			c.Recheck()
		}
	}
}

// tick is the minute's look. It probes only where the last look found a
// problem, so an idle drive can sleep, and it does not report a folder that
// was fine as blocking on one look alone (one EIO, a drive spinning up after
// sleep): it waits ConfirmDelay and stores only a second, probing look.
func (c *Checker) tick(ctx context.Context) {
	c.checkMu.Lock()
	r := c.evaluate(false)
	last := c.stored()
	fine := func(s string) bool { return s == StateOK || s == StateLowSpace }
	confirm := (r.dataDir == c.seenData && fine(last.State) && Blocking(r.data.state)) ||
		(r.secondaryDir != "" && r.secondaryDir == c.seenSecondary && fine(last.SecondaryState) && Blocking(r.secondary.state))
	if confirm {
		c.checkMu.Unlock()
		delay := c.ConfirmDelay
		if delay <= 0 {
			delay = DefaultConfirmDelay
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		c.Check(true)
		return
	}
	_, hook := c.commit(r)
	c.checkMu.Unlock()
	c.runHooks(r, hook)
}

// sweep removes probe files a node stopped mid-probe left in the data root
// and the secondary root, and the "._" files macOS adds beside them on exFAT.
// Only regular files are removed; errors are ignored.
func (c *Checker) sweep() {
	for _, dir := range []string{c.dataDir(), c.secondaryDir()} {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, probePrefix) && !strings.HasPrefix(name, "._"+probePrefix) {
				continue
			}
			path := filepath.Join(dir, name)
			if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
				_ = os.Remove(path)
			}
		}
	}
}

// Seams for TestWriteProbeIsNoStricterThanAnUpload.
var (
	probeSync   = func(f *os.File) error { return f.Sync() }
	probeRemove = os.Remove
)

// writeProbe writes one byte to a new file in dir and removes it. It is no
// stricter than an upload, which never calls fsync: a Sync the file system
// does not support is ignored, and so is a failed Remove unless it says the
// volume is read-only or failing.
func writeProbe(dir string) error {
	name := filepath.Join(dir, probePrefix+strconv.Itoa(os.Getpid())+"-"+probeSuffix())
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	var first error
	if _, err := f.Write([]byte{0}); err != nil {
		first = err
	}
	if first == nil {
		if err := probeSync(f); err != nil && !isUnsupported(err) {
			first = err
		}
	}
	if err := f.Close(); err != nil && first == nil {
		first = err
	}
	if err := probeRemove(name); err != nil && first == nil &&
		!errors.Is(err, fs.ErrNotExist) && (isReadOnly(err) || isIO(err)) {
		first = err
	}
	return first
}

func probeSuffix() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// ClassifyWriteError maps a failed read or write of a folder to a state, and
// for unwritable to a category.
func ClassifyWriteError(err error) (state, category string) {
	switch {
	case err == nil:
		return StateOK, ""
	case isReadOnly(err):
		return StateReadOnly, ""
	case isNoSpace(err):
		return StateFull, ""
	case errors.Is(err, fs.ErrNotExist), isNotDir(err), isGone(err):
		return StateMissing, ""
	case errors.Is(err, fs.ErrPermission):
		return StateUnwritable, ErrPermission
	case isIO(err):
		return StateUnwritable, ErrIO
	}
	return StateUnwritable, ErrOther
}

// Blocking reports a state in which the folder cannot take a backup.
func Blocking(state string) bool {
	switch state {
	case StateMissing, StateReadOnly, StateUnwritable, StateFull, StateStuck:
		return true
	}
	return false
}

// Usable reports whether a request may touch the data folder now: anything
// but missing or stuck. Request paths ask it before they read the drive, so
// a hung drive answers at once instead of holding the request.
func Usable() bool {
	st := Current().State
	return st != StateMissing && st != StateStuck
}

// WaitingReason is the data drive's line for /library/status "waiting"; ""
// when there is nothing to say.
func WaitingReason(state string) string {
	switch state {
	case StateMissing:
		return "移动硬盘未连接"
	case StateReadOnly:
		return "移动硬盘只读，备份暂停"
	case StateUnwritable:
		return "移动硬盘写不进去，备份暂停"
	case StateFull:
		return "移动硬盘空间已满，备份暂停"
	case StateLowSpace:
		return "移动硬盘空间不足"
	case StateStuck:
		return "移动硬盘没有响应，备份暂停"
	}
	return ""
}

var (
	globalMu sync.RWMutex
	global   *Checker
)

// SetGlobal makes c the checker the package functions use; nil clears it.
func SetGlobal(c *Checker) {
	globalMu.Lock()
	defer globalMu.Unlock()
	global = c
}

func current() *Checker {
	globalMu.RLock()
	defer globalMu.RUnlock()
	return global
}

// Current is the global checker's latest result, or unknown when there is
// none or before its first check.
func Current() model.StorageHealth {
	if c := current(); c != nil {
		return c.Status()
	}
	return model.StorageHealth{State: StateUnknown}
}

// Recheck is the global checker's Recheck, or Current() with no checker.
func Recheck() model.StorageHealth {
	if c := current(); c != nil {
		return c.Recheck()
	}
	return Current()
}

// CheckSoon is the global checker's CheckSoon; a no-op with no checker.
func CheckSoon() {
	if c := current(); c != nil {
		c.CheckSoon()
	}
}

// FreeNow is the free space on the data folder's volume right now: one statfs
// through the checker's Statfs, no write. ok is false with no checker, on a
// statfs error, or when the platform reports no total.
func FreeNow() (free uint64, ok bool) {
	c := current()
	if c == nil {
		return 0, false
	}
	d := c.dataDir()
	if d == "" {
		return 0, false
	}
	v, err := c.statfs(d)
	if err != nil || v.Total == 0 {
		return 0, false
	}
	return v.Free, true
}
