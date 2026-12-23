package storage

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// SecondaryModeImmediate copies each upload to the secondary dir right away;
// SecondaryModeIdle defers copying until uploads quiet down (no USB contention
// with active backups).
const (
	SecondaryModeImmediate = "immediate"
	SecondaryModeIdle      = "idle"
)

// FailedSyncPause is how long the idle worker waits before another automatic
// full sync after a pass in which some file could not be copied, so one file
// that can never be copied no longer walks the whole tree every few minutes.
const FailedSyncPause = 30 * time.Minute

// secondaryIdleAfter: in idle mode the mirror copies once uploads have been
// quiet this long.
const secondaryIdleAfter = 60 * time.Second

// secondaryWorkerTick is how often the mirror worker looks at its queue and
// at whether a full sync is due. A look walks nothing.
const secondaryWorkerTick = 20 * time.Second

// The nightly full sync (idle mode) runs once a day, in this window of the
// home time zone's hours: [nightlySyncFrom, nightlySyncUntil).
const (
	nightlySyncFrom  = 2
	nightlySyncUntil = 5
)

// maxPendingCopies bounds the mirror's copy queue; past it the queue falls
// back to one full sync (a var so tests can shrink it).
var maxPendingCopies = 100000

// errSourceChanged: the file changed or was replaced while the mirror copied
// it, so the copy was discarded.
var errSourceChanged = errors.New("source changed while it was copied")

type Storage struct {
	// dataDir is read by the drive check's goroutine while a config change
	// may set it, hence atomic.
	dataDir          atomic.Pointer[string]
	available        atomic.Bool
	secondaryDir     string
	secondaryEnabled bool
	secondaryMode    string
	// secondaryTrees is what the mirror keeps (SetSecondaryTrees); nil = the
	// default, mirroredTrees. projectsDir is the project root the projects
	// choice copies (SetProjectsDir). Both guarded by secondaryMu.
	secondaryTrees []string
	projectsDir    string
	// secondaryOnFailure and secondaryBlocked connect the mirror to the
	// drive check (SetSecondaryHealth); guarded by secondaryMu.
	secondaryOnFailure func()
	secondaryBlocked   func() bool
	secondaryMu        sync.RWMutex
	lastUploadNanos    atomic.Int64 // wall-clock of the last upload, for idle detection
	syncing            bool         // true while full sync is running
	syncingMu          sync.RWMutex
	// catchUp is set while the secondary folder cannot take writes, so the
	// worker syncs in full once it can again.
	catchUp atomic.Bool
	// copyMissed is set by a failed copy or a failed full pass (any
	// goroutine), so the worker makes it up with a full sync.
	copyMissed atomic.Bool
	// syncRetryAfter (unix nanos; 0 = none) holds off automatic full syncs
	// after a pass in which some file could not be copied.
	syncRetryAfter atomic.Int64
	// lastFullSync (unix nanos) is when the last full pass started; 0 = none
	// yet for the current secondary folder, so the worker runs one (startup).
	lastFullSync atomic.Int64
	// now is the mirror's clock; nil = time.Now (tests set it).
	now func() time.Time
	// homeLoc gives the home time zone the night window is read in.
	homeLoc atomic.Pointer[func() *time.Location]
	// copyMu makes the mirror copy one file at a time, so two copies of one
	// file never share its temporary.
	copyMu sync.Mutex
	// pending holds the files waiting for the worker to copy them (absolute
	// paths under the data folder); wake tells the worker there are some.
	pendingMu sync.Mutex
	pending   map[string]struct{}
	wake      chan struct{}
	// prunedSecondary is the secondary dir a sync has already checked for the
	// plaintext copies older nodes mirrored; only syncs (one at a time) touch
	// it.
	prunedSecondary string
}

// Available reports whether the storage root is usable (drive present/writable).
// It is safe to call from multiple goroutines concurrently.
func (s *Storage) Available() bool { return s.available.Load() }

// DataDir is the data folder the store writes to.
func (s *Storage) DataDir() string {
	if p := s.dataDir.Load(); p != nil {
		return *p
	}
	return ""
}

// UpdateDataDir changes the data directory and ensures subdirectories exist.
// When the new folder cannot be set up it returns the error and changes
// nothing: the store keeps its old folder and its availability.
func (s *Storage) UpdateDataDir(dataDir string) error {
	if err := s.ensureDirs(dataDir); err != nil {
		return err
	}
	s.dataDir.Store(&dataDir)
	s.available.Store(true)
	return nil
}

// Reattach makes a store that started without its drive usable once the
// drive is back (移动硬盘状态提醒): it creates the subfolders and reports
// whether the store is available. True at once when it already is.
func (s *Storage) Reattach() bool {
	if s.available.Load() {
		return true
	}
	if err := s.ensureDirs(s.DataDir()); err != nil {
		return false
	}
	s.available.Store(true)
	log.Printf("storage: data folder is back; uploads enabled")
	return true
}

func New(dataDir string) (*Storage, error) {
	s := &Storage{wake: make(chan struct{}, 1)}
	s.dataDir.Store(&dataDir)
	if err := s.ensureDirs(dataDir); err != nil {
		log.Printf("storage: data_dir %q unavailable: %v", dataDir, err)
		s.available.Store(false)
		return s, nil
	}
	s.available.Store(true)
	return s, nil
}

// ensureDirs creates the originals/thumbnails subdirectories under dataDir.
func (s *Storage) ensureDirs(dataDir string) error {
	dirs := []string{
		filepath.Join(dataDir, "originals"),
		filepath.Join(dataDir, "thumbnails", "tiny"),
		filepath.Join(dataDir, "thumbnails", "thumb"),
		filepath.Join(dataDir, "thumbnails", "preview"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("create dir %s: %w", d, err)
		}
	}
	return nil
}

// StagingPath is where partial resumable uploads are staged. Unlike
// StagingDir it never creates the folder, so a caller that only looks (the
// staging janitor) cannot recreate it on the boot disk under the empty mount
// point of an unplugged drive.
func (s *Storage) StagingPath() string {
	return filepath.Join(s.DataDir(), ".uploads")
}

// needOriginals fails unless the data folder's originals/ is there. On
// Linux a drive's mount point stays behind as an empty folder after an
// unplug; creating folders there would put backups on the boot disk.
func (s *Storage) needOriginals() error {
	dir := s.OriginalsDir()
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &fs.PathError{Op: "stat", Path: dir, Err: syscall.ENOTDIR}
	}
	return nil
}

// StagingDir returns the directory used to stage partial resumable uploads,
// creating it if needed. The data folder's originals/ must be there.
func (s *Storage) StagingDir() (string, error) {
	if err := s.needOriginals(); err != nil {
		return "", err
	}
	dir := s.StagingPath()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create staging dir %s: %w", dir, err)
	}
	return dir, nil
}

// SaveOriginal stores the original file organized by year/month. The data
// folder's originals/ must be there.
func (s *Storage) SaveOriginal(id string, ext string, takenAt *time.Time, r io.Reader) (string, error) {
	t := time.Now()
	if takenAt != nil {
		t = *takenAt
	}
	if err := s.needOriginals(); err != nil {
		return "", err
	}
	dir := filepath.Join(s.DataDir(), "originals", fmt.Sprintf("%d", t.Year()), fmt.Sprintf("%02d", t.Month()))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}

	filename := id + ext
	path := filepath.Join(dir, filename)
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	if _, err := io.Copy(f, r); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// OriginalsDir is the absolute folder holding every original, organized by
// year/month. Exposed so callers (transcribe) can tell "the drive was
// unplugged mid-run" apart from "this one file is missing": filepath.Glob in
// OriginalPath returns no matches either way.
func (s *Storage) OriginalsDir() string {
	return filepath.Join(s.DataDir(), "originals")
}

// OriginalPath returns the stored path for a photo. It searches year/month dirs.
func (s *Storage) OriginalPath(id string, ext string) (string, error) {
	pattern := filepath.Join(s.DataDir(), "originals", "*", "*", id+ext)
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("original not found: %s", id)
	}
	return matches[0], nil
}

func (s *Storage) SaveThumbnail(id string, size string, data []byte) (string, error) {
	path := filepath.Join(s.DataDir(), "thumbnails", size, id+".jpg")
	return path, os.WriteFile(path, data, 0644)
}

func (s *Storage) ThumbnailPath(id string, size string) string {
	return filepath.Join(s.DataDir(), "thumbnails", size, id+".jpg")
}

func (s *Storage) DeleteAll(id string, ext string) {
	if path, err := s.OriginalPath(id, ext); err == nil {
		os.Remove(path)
	}
	for _, size := range []string{"tiny", "thumb", "preview"} {
		os.Remove(s.ThumbnailPath(id, size))
	}
	// Also delete from secondary backup
	s.DeleteFromSecondary(id, ext)
}

// SetSecondaryBackup configures the secondary backup directory, enabled state,
// and mode ("immediate" or "idle"; empty defaults to immediate).
func (s *Storage) SetSecondaryBackup(dir string, enabled bool, mode string) {
	if mode != SecondaryModeIdle {
		mode = SecondaryModeImmediate
	}
	s.secondaryMu.Lock()
	defer s.secondaryMu.Unlock()
	if dir != s.secondaryDir || (enabled && !s.secondaryEnabled) {
		// A folder the mirror has not synced in full: the worker does.
		s.lastFullSync.Store(0)
	}
	s.secondaryDir = dir
	s.secondaryEnabled = enabled
	s.secondaryMode = mode
}

// SetHomeLocation gives the home time zone the nightly full sync's window is
// read in (main: cfg.HomeLocation). Unset, it is time.Local.
func (s *Storage) SetHomeLocation(loc func() *time.Location) {
	if loc == nil {
		s.homeLoc.Store(nil)
		return
	}
	s.homeLoc.Store(&loc)
}

func (s *Storage) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Storage) home() *time.Location {
	if fn := s.homeLoc.Load(); fn != nil {
		if loc := (*fn)(); loc != nil {
			return loc
		}
	}
	return time.Local
}

// SetSecondaryHealth connects the mirror to the drive check: onFailure runs
// after a failed write to the secondary folder (at most once per
// CopyToSecondary call and once per full sync); blocked reports whether the
// secondary folder cannot take writes now. Either may be nil.
func (s *Storage) SetSecondaryHealth(onFailure func(), blocked func() bool) {
	s.secondaryMu.Lock()
	defer s.secondaryMu.Unlock()
	s.secondaryOnFailure = onFailure
	s.secondaryBlocked = blocked
}

// secondaryFailed records a failed write to the secondary folder: the idle
// worker makes it up later, and the drive check looks again.
func (s *Storage) secondaryFailed() {
	s.copyMissed.Store(true)
	s.reportSecondaryFailure()
}

func (s *Storage) reportSecondaryFailure() {
	s.secondaryMu.RLock()
	onFailure := s.secondaryOnFailure
	s.secondaryMu.RUnlock()
	if onFailure != nil {
		onFailure()
	}
}

// noteUploadActivity records that an upload just happened, so the idle worker
// knows to hold off on the deferred secondary sync.
func (s *Storage) noteUploadActivity() {
	s.lastUploadNanos.Store(s.clock().UnixNano())
}

// uploadsQuiet reports whether no upload came in for secondaryIdleAfter.
func (s *Storage) uploadsQuiet(now time.Time) bool {
	last := s.lastUploadNanos.Load()
	return last == 0 || now.Sub(time.Unix(0, last)) >= secondaryIdleAfter
}

// StartSecondaryIdleWorker runs the mirror's worker: every
// secondaryWorkerTick, and at once when a copy is queued, it copies the
// queued files (in idle mode only once uploads are quiet) and runs a full
// sync when one is due (idleSyncDue). It never walks the trees just to look.
// Call once at startup.
func (s *Storage) StartSecondaryIdleWorker() {
	go func() {
		t := time.NewTicker(secondaryWorkerTick)
		defer t.Stop()
		for {
			select {
			case <-t.C:
			case <-s.wake:
			}
			s.mirrorStep(s.clock())
		}
	}()
}

// mirrorStep is one turn of the worker: a full sync when one is due, then
// the queued copies.
func (s *Storage) mirrorStep(now time.Time) {
	if s.idleSyncDue(now) {
		s.SyncToSecondary() // idempotent: copies missing, skips existing
	}
	s.drainPending(now)
}

// idleSyncDue is the worker's decision, once per turn, whether to run a full
// sync now. A full sync runs only: for a secondary folder not yet synced in
// full (startup, a new folder, the mirror turned on); after the folder could
// not be written (catch-up); after a failed copy or pass (once the pass's
// pause is over); and in idle mode once a night, inside the night window of
// the home time zone. In idle mode the first and the nightly one wait for
// uploads to be quiet. Only the worker's goroutine calls it (and tests).
func (s *Storage) idleSyncDue(now time.Time) bool {
	s.secondaryMu.RLock()
	enabled, mode, dir, blocked := s.secondaryEnabled, s.secondaryMode, s.secondaryDir, s.secondaryBlocked
	s.secondaryMu.RUnlock()
	if !enabled || dir == "" {
		return false
	}
	if blocked != nil && blocked() {
		// No walk of the tree while the folder cannot be written; catch up
		// once it can.
		s.catchUp.Store(true)
		return false
	}
	s.syncingMu.RLock()
	busy := s.syncing
	s.syncingMu.RUnlock()
	if busy {
		return false
	}
	if s.catchUp.Load() {
		log.Printf("[secondary-backup] secondary folder writable again, catching up")
		return true
	}
	if after := s.syncRetryAfter.Load(); after != 0 && now.UnixNano() < after {
		return false
	}
	if s.copyMissed.Load() {
		log.Printf("[secondary-backup] a copy failed earlier, catching up")
		return true
	}
	quiet := mode != SecondaryModeIdle || s.uploadsQuiet(now)
	last := s.lastFullSync.Load()
	if last == 0 {
		if !quiet {
			return false
		}
		log.Printf("[secondary-backup] first full sync of %s", dir)
		return true
	}
	// Idle mode makes up its deferred copies with a nightly pass; project
	// folders are never queued file by file, so they need one in both modes.
	if (mode != SecondaryModeIdle && !s.mirrorsProjects()) || !quiet {
		return false
	}
	home := now.In(s.home())
	if home.Hour() < nightlySyncFrom || home.Hour() >= nightlySyncUntil {
		return false
	}
	windowStart := time.Date(home.Year(), home.Month(), home.Day(), nightlySyncFrom, 0, 0, 0, home.Location())
	if last >= windowStart.UnixNano() {
		return false // tonight's pass already ran
	}
	log.Printf("[secondary-backup] nightly full sync")
	return true
}

// QueueCopyToSecondary asks the worker to copy one file under a mirrored
// tree of the data folder (a snapshot just put in place, a new WeChat media
// file, an upload in idle mode). It never blocks and never copies itself:
// sqlitesnap's and wechat's written hooks call it. A no-op while the mirror
// is off and for any other path.
func (s *Storage) QueueCopyToSecondary(absPath string) {
	s.enqueue(absPath, true)
}

// enqueue adds absPath to the queue; wake also wakes the worker (a retry
// from the worker itself waits for the next tick).
func (s *Storage) enqueue(absPath string, wake bool) {
	s.secondaryMu.RLock()
	enabled, dir := s.secondaryEnabled, s.secondaryDir
	s.secondaryMu.RUnlock()
	if !enabled || dir == "" {
		return
	}
	if _, ok := s.mirrorRel(absPath); !ok {
		return
	}
	s.pendingMu.Lock()
	if s.pending == nil {
		s.pending = make(map[string]struct{})
	}
	if _, queued := s.pending[absPath]; !queued && len(s.pending) >= maxPendingCopies {
		s.pendingMu.Unlock()
		s.copyMissed.Store(true) // too much at once: one full sync instead
		return
	}
	s.pending[absPath] = struct{}{}
	s.pendingMu.Unlock()
	if wake {
		select {
		case s.wake <- struct{}{}:
		default: // a wake-up is already pending
		}
	}
}

// pendingCopies is how many files wait in the queue.
func (s *Storage) pendingCopies() int {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	return len(s.pending)
}

// drainPending copies the queued files: at once in immediate mode, in idle
// mode while uploads are quiet. While the folder cannot take writes they
// wait (the catch-up sync covers them); with the mirror off they are dropped.
func (s *Storage) drainPending(now time.Time) {
	s.secondaryMu.RLock()
	enabled, mode, dir, blocked := s.secondaryEnabled, s.secondaryMode, s.secondaryDir, s.secondaryBlocked
	s.secondaryMu.RUnlock()
	s.pendingMu.Lock()
	if len(s.pending) == 0 {
		s.pendingMu.Unlock()
		return
	}
	if !enabled || dir == "" {
		s.pending = nil
		s.pendingMu.Unlock()
		return
	}
	s.pendingMu.Unlock()
	if blocked != nil && blocked() {
		s.catchUp.Store(true)
		return
	}
	idle := mode == SecondaryModeIdle
	if idle && !s.uploadsQuiet(now) {
		return
	}
	s.pendingMu.Lock()
	batch := s.pending
	s.pending = nil
	s.pendingMu.Unlock()
	for path := range batch {
		if idle && !s.uploadsQuiet(s.clock()) {
			s.enqueue(path, false) // an upload came in: the rest waits
			continue
		}
		s.CopyFileToSecondary(path)
	}
}

// mirrorRel is absPath relative to the data folder when it is a file the
// mirror keeps: under one of mirroredTrees, with no hidden part.
func (s *Storage) mirrorRel(absPath string) (string, bool) {
	rel, err := filepath.Rel(s.DataDir(), absPath)
	if err != nil {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 {
		return "", false
	}
	mirrored := false
	for _, tree := range s.mirroredDataTrees() {
		if parts[0] == tree {
			mirrored = true
			break
		}
	}
	if !mirrored {
		return "", false
	}
	for _, part := range parts {
		if part == ".." || isHiddenTemp(part) {
			return "", false
		}
	}
	return rel, true
}

// CopyFileToSecondary copies one file under a mirrored tree of the data
// folder to the same relative path in the secondary folder, unless the copy
// there is already current. A no-op while the mirror is off, for any other
// path, and for a file that is gone; while the secondary folder cannot take
// writes the catch-up sync covers it. A file that changed while it was
// copied is queued again; any other failure is reported like a failed upload
// copy, so a full sync makes it up.
func (s *Storage) CopyFileToSecondary(absPath string) {
	s.secondaryMu.RLock()
	dir, enabled, blocked := s.secondaryDir, s.secondaryEnabled, s.secondaryBlocked
	s.secondaryMu.RUnlock()
	if !enabled || dir == "" {
		return
	}
	rel, ok := s.mirrorRel(absPath)
	if !ok {
		return
	}
	if blocked != nil && blocked() {
		s.catchUp.Store(true)
		return
	}
	srcInfo, err := os.Stat(absPath)
	if err != nil || !srcInfo.Mode().IsRegular() {
		return
	}
	dst := filepath.Join(dir, rel)
	if dstInfo, err := os.Stat(dst); !needsMirror(srcInfo, dstInfo, err) {
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		log.Printf("[secondary-backup] mkdir failed %s: %v", filepath.Dir(dst), err)
		s.secondaryFailed()
		return
	}
	if err := s.copyToMirror(absPath, dst); err != nil {
		s.mirrorCopyFailed(absPath, rel, err)
	}
}

// copyToMirror copies src to dst, one copy at a time.
func (s *Storage) copyToMirror(src, dst string) error {
	s.copyMu.Lock()
	defer s.copyMu.Unlock()
	return copyFile(src, dst)
}

// mirrorCopyFailed handles a failed copy of src: one whose source changed
// meanwhile is queued again for the next tick; any other failure is
// reported, so a full sync makes it up and the drive check looks again.
func (s *Storage) mirrorCopyFailed(src, rel string, err error) {
	if errors.Is(err, errSourceChanged) {
		log.Printf("[secondary-backup] %s changed while it was copied; copying it again later", rel)
		s.enqueue(src, false)
		return
	}
	log.Printf("[secondary-backup] copy failed %s: %v", rel, err)
	s.secondaryFailed()
}

// secondaryUpToDate reports whether every mirrored file already has a current
// copy in the secondary dir. It walks every tree, so the worker never calls
// it (tests check a sync's result with it).
func (s *Storage) secondaryUpToDate(dir string) bool {
	upToDate := true
	for _, tree := range s.mirroredDataTrees() {
		srcDir := filepath.Join(s.DataDir(), tree)
		filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
			if skip, walkErr := skipUnmirrored(srcDir, path, info, err); skip {
				return walkErr
			}
			rel, err := filepath.Rel(srcDir, path)
			if err != nil {
				return nil
			}
			dstInfo, err := os.Stat(filepath.Join(dir, tree, rel))
			if needsMirror(info, dstInfo, err) {
				upToDate = false
				return filepath.SkipAll
			}
			return nil
		})
		if !upToDate {
			break
		}
	}
	return upToDate
}

// WechatMediaDirName holds WeChat media copies and the chat store's snapshot
// under the data dir.
const WechatMediaDirName = "wechat-media"

// AIIndexDirName holds the snapshot of the photo library's AI index under the
// data dir.
const AIIndexDirName = "ai-index"

// DatabasesDirName holds the snapshot of the node's main database under the
// data dir.
const DatabasesDirName = "databases"

// mirroredTrees are the folders under the data dir the secondary backup keeps
// a copy of: photo and video originals, meeting recordings, WeChat media with
// the chat store's snapshot, the photo library's AI index snapshot, and the
// main database snapshot.
var mirroredTrees = []string{"originals", RecordingsDirName, WechatMediaDirName, AIIndexDirName, DatabasesDirName,
	DocumentsDirName, DocumentVersionsDirName}

// DocumentsDirName and DocumentVersionsDirName hold the 文档区: the current
// versions by folder and name, and the older ones (package documents).
const (
	DocumentsDirName        = "documents"
	DocumentVersionsDirName = "document-versions"
)

// MaterialsDirName holds the 素材区 (package materials). It is large and
// mostly made up of downloads, so it is mirrored only when chosen: it is not
// one of mirroredTrees.
const MaterialsDirName = "materials"

// needsMirror reports whether src must be copied over dst: dst is missing,
// differs in size, or is older than src. A database snapshot is rewritten in
// place, often at the same size, so size alone would miss it.
func needsMirror(src, dst os.FileInfo, dstErr error) bool {
	return dstErr != nil || dst.Size() != src.Size() || src.ModTime().After(dst.ModTime())
}

// isHiddenTemp reports a file still being written (".media-*",
// ".wechat.db.tmp") or a working folder (".voice-tmp"); the mirror neither
// copies it, nor anything inside it, nor waits for it.
func isHiddenTemp(name string) bool {
	return strings.HasPrefix(name, ".")
}

// skipUnmirrored is the part of a filepath.Walk callback over the source tree
// srcDir that both mirror walks share. It reports whether path is not to be
// mirrored, and then what the callback returns: filepath.SkipDir for a hidden
// folder below srcDir, so none of its files are copied or waited for although
// their own names are not hidden; nil for anything else not mirrored (a walk
// error, a folder, a hidden file).
func skipUnmirrored(srcDir, path string, info os.FileInfo, err error) (bool, error) {
	if err != nil {
		return true, nil
	}
	if info.IsDir() {
		if path != srcDir && isHiddenTemp(info.Name()) {
			return true, filepath.SkipDir
		}
		return true, nil
	}
	return isHiddenTemp(info.Name()), nil
}

// legacyVoiceTmpDirName is the folder below wechat-media where older nodes
// decrypted WeChat's voice database while exporting voices.
const legacyVoiceTmpDirName = ".voice-tmp"

// legacyVoiceTmpEntry matches what the old voice export left in .voice-tmp:
// its plaintext copies ("media-123.plain"), their SQLite sidecars, the decrypt
// hook's staged ".enc", the AppleDouble "._" files macOS adds on exFAT, and
// the mirror's own partial copies of any of them ("<name>.tmp").
var legacyVoiceTmpEntry = regexp.MustCompile(`^(\._)?media-\d+\.plain(\.enc|-wal|-shm|-journal)?(\.tmp)?$`)

// pruneSecondary removes, once per process and secondary dir, the plaintext
// copies older nodes mirrored into dir (see removeLegacyVoiceTmp). The mirror
// skips hidden folders now, so once dir has been checked it cannot gain a new
// one, and later syncs do not look again.
func (s *Storage) pruneSecondary(dir string) {
	if s.prunedSecondary == dir {
		return
	}
	if s.removeLegacyVoiceTmp(dir) {
		s.prunedSecondary = dir
	}
}

// removeLegacyVoiceTmp removes <dir>/wechat-media/.voice-tmp from the
// secondary backup dir. Older nodes decrypted WeChat's voice database into
// <data>/wechat-media/.voice-tmp, the mirror copied that folder, and the
// mirror never deletes, so the plaintext copies stayed. Nothing else is
// removed, in particular no other hidden folder at any depth: a user, a tool
// or a NAS may have put it there. Nor is this one, unless it is a real folder
// (not a symlink) that holds only regular files the old export made
// (legacyVoiceTmpEntry) or Finder's .DS_Store, and lies neither in nor around
// the data folder. That is compared by identity, so another spelling of the
// data folder (letter case on a case-insensitive volume, a symlink, a
// firmlink) counts. Only counts and sizes are logged. It reports whether dir
// is checked for good; it is not while the secondary or the data folder is
// missing or unreadable, or a removal failed, so a later sync tries again.
func (s *Storage) removeLegacyVoiceTmp(dir string) (done bool) {
	if _, err := os.Stat(dir); err != nil {
		return false // not there (its drive unplugged) or unreadable: check later
	}
	target := filepath.Join(dir, WechatMediaDirName, legacyVoiceTmpDirName)
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	if !info.IsDir() {
		log.Printf("[secondary-backup] not removing %s: not a folder", target)
		return true
	}
	overlap, err := overlaps(target, s.DataDir())
	if err != nil {
		log.Printf("[secondary-backup] not removing %s yet: cannot compare it with the data folder: %v", target, err)
		return false
	}
	if overlap {
		log.Printf("[secondary-backup] not removing %s: it overlaps the data folder", target)
		return true
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return false
	}
	unexpected, files := 0, 0
	var bytes int64
	for _, e := range entries {
		if !e.Type().IsRegular() || (e.Name() != ".DS_Store" && !legacyVoiceTmpEntry.MatchString(e.Name())) {
			unexpected++
			continue
		}
		if fi, err := e.Info(); err == nil {
			files++
			bytes += fi.Size()
		}
	}
	if unexpected > 0 {
		log.Printf("[secondary-backup] not removing %s: %d of its %d entries are not the old voice export's", target, unexpected, len(entries))
		return true
	}
	if err := os.RemoveAll(target); err != nil {
		log.Printf("[secondary-backup] removing %s failed: %v", target, err)
		return false
	}
	log.Printf("[secondary-backup] removed stale %s: %d files, %d bytes", target, files, bytes)
	return true
}

// overlaps reports whether the folders a and b are the same folder or one
// lies inside the other. It compares folders by identity (os.SameFile), not by
// spelling: on a case-insensitive file system …/data and …/Data are one
// folder, and filepath.EvalSymlinks keeps the letter case it is given.
func overlaps(a, b string) (bool, error) {
	realA, infoA, err := resolveDir(a)
	if err != nil {
		return false, err
	}
	realB, infoB, err := resolveDir(b)
	if err != nil {
		return false, err
	}
	if in, err := sameOrInside(realA, infoB); in || err != nil {
		return in, err
	}
	return sameOrInside(realB, infoA)
}

// resolveDir returns path made absolute with every symlink resolved, so its
// lexical parents are its real parents, and what it is.
func resolveDir(path string) (string, os.FileInfo, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, err
	}
	return resolved, info, nil
}

// sameOrInside reports whether path (resolved by resolveDir) is the folder
// dir or lies inside it, comparing each of path and its parents with dir by
// identity.
func sameOrInside(path string, dir os.FileInfo) (bool, error) {
	for {
		info, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, dir) {
			return true, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}
		path = parent
	}
}

// SecondaryStatus returns the current secondary backup state.
func (s *Storage) SecondaryStatus() (dir string, enabled bool, syncing bool, mode string) {
	s.secondaryMu.RLock()
	d, e, m := s.secondaryDir, s.secondaryEnabled, s.secondaryMode
	s.secondaryMu.RUnlock()
	s.syncingMu.RLock()
	sy := s.syncing
	s.syncingMu.RUnlock()
	if m == "" {
		m = SecondaryModeImmediate
	}
	return d, e, sy, m
}

// CopyToSecondary copies a single original file to the secondary backup
// directory. Always called per upload: it records activity (so the idle worker
// can tell the node is busy) and, in idle mode, queues the copy for the
// worker, which makes it once uploads are quiet instead of competing for disk
// with the upload.
func (s *Storage) CopyToSecondary(id, ext string, takenAt *time.Time) {
	s.noteUploadActivity()

	s.secondaryMu.RLock()
	dir := s.secondaryDir
	enabled := s.secondaryEnabled
	mode := s.secondaryMode
	s.secondaryMu.RUnlock()

	if !enabled || dir == "" || !s.mirrorsTree(originalsTree) {
		return
	}
	srcPath, err := s.OriginalPath(id, ext)
	if err != nil {
		log.Printf("[secondary-backup] source not found for %s: %v", id, err)
		return
	}
	if mode == SecondaryModeIdle {
		// Deferred: the worker copies it once uploads quiet down.
		s.QueueCopyToSecondary(srcPath)
		return
	}

	t := time.Now()
	if takenAt != nil {
		t = *takenAt
	}
	dstDir := filepath.Join(dir, "originals", fmt.Sprintf("%d", t.Year()), fmt.Sprintf("%02d", t.Month()))
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		log.Printf("[secondary-backup] mkdir failed %s: %v", dstDir, err)
		s.secondaryFailed()
		return
	}

	dstPath := filepath.Join(dstDir, id+ext)
	if err := s.copyToMirror(srcPath, dstPath); err != nil {
		s.mirrorCopyFailed(srcPath, srcPath, err)
	}
}

// DeleteFromSecondary removes a file from the secondary backup directory.
func (s *Storage) DeleteFromSecondary(id, ext string) {
	s.secondaryMu.RLock()
	dir := s.secondaryDir
	enabled := s.secondaryEnabled
	s.secondaryMu.RUnlock()

	if !enabled || dir == "" {
		return
	}

	pattern := filepath.Join(dir, "originals", "*", "*", id+ext)
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return
	}
	for _, m := range matches {
		os.Remove(m)
	}
}

// SyncToSecondary performs a full sync of all originals to the secondary directory.
// Runs in the calling goroutine — caller should use `go store.SyncToSecondary()`.
func (s *Storage) SyncToSecondary() {
	s.secondaryMu.RLock()
	dir := s.secondaryDir
	enabled := s.secondaryEnabled
	s.secondaryMu.RUnlock()

	if !enabled || dir == "" {
		return
	}

	s.syncingMu.Lock()
	if s.syncing {
		s.syncingMu.Unlock()
		log.Printf("[secondary-backup] sync already in progress, skipping")
		return
	}
	s.syncing = true
	s.syncingMu.Unlock()
	defer func() {
		s.syncingMu.Lock()
		s.syncing = false
		s.syncingMu.Unlock()
	}()

	log.Printf("[secondary-backup] starting full sync to %s", dir)
	// This pass covers whatever was missed before it started.
	s.lastFullSync.Store(s.clock().UnixNano())
	s.catchUp.Store(false)
	s.copyMissed.Store(false)
	copied, skipped, failed := 0, 0, 0

	s.pruneSecondary(dir)
	dataDir := s.DataDir()
	for _, tree := range s.mirroredDataTrees() {
		srcDir := filepath.Join(dataDir, tree)
		c, sk, f := s.syncTree(srcDir, filepath.Join(dir, tree))
		copied += c
		skipped += sk
		failed += f
	}
	if s.mirrorsProjects() {
		c, sk, f := s.syncProjects(dir)
		copied += c
		skipped += sk
		failed += f
	}

	log.Printf("[secondary-backup] sync complete: %d copied, %d skipped, %d failed", copied, skipped, failed)
	if failed > 0 {
		// Retried in full once the pause is over.
		s.syncRetryAfter.Store(s.clock().Add(FailedSyncPause).UnixNano())
		s.copyMissed.Store(true)
		s.reportSecondaryFailure()
	} else {
		s.syncRetryAfter.Store(0)
	}
}

// syncTree copies every file under srcDir that is missing under dstDir, or
// whose copy differs in size or is older, keeping relative paths. failed
// counts the files whose folder or copy could not be written.
func (s *Storage) syncTree(srcDir, dstRoot string) (copied, skipped, failed int) {
	filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if skip, walkErr := skipUnmirrored(srcDir, path, info, err); skip {
			return walkErr
		}
		// Relative path inside the tree (e.g., "2024/05/abc.jpg")
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return nil
		}
		dstPath := filepath.Join(dstRoot, rel)

		// Skip if the destination already holds a current copy
		if dstInfo, err := os.Stat(dstPath); !needsMirror(info, dstInfo, err) {
			skipped++
			return nil
		}

		dstDir := filepath.Dir(dstPath)
		if err := os.MkdirAll(dstDir, 0755); err != nil {
			log.Printf("[secondary-backup] sync mkdir failed %s: %v", dstDir, err)
			failed++
			return nil
		}
		if err := s.copyToMirror(path, dstPath); errors.Is(err, errSourceChanged) {
			// Being rewritten (a snapshot): copied again on the next tick.
			log.Printf("[secondary-backup] %s changed while it was copied; copying it again later", rel)
			s.enqueue(path, false)
		} else if err != nil {
			log.Printf("[secondary-backup] sync copy failed %s: %v", rel, err)
			failed++
		} else {
			copied++
		}
		return nil
	})
	return copied, skipped, failed
}

// copyFileProbe, when set (tests only), runs after copyFile has copied the
// bytes and before it checks the source again.
var copyFileProbe func(src string)

// copyFile copies src to dst through a temporary beside dst and a rename, so
// dst is always a whole copy, old or new. It copies from src opened once and
// commits only if src kept its size and modification time and is still the
// same file (not replaced, as a snapshot is) when the copy is done; else it
// discards the temporary and returns errSourceChanged.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return err
	}

	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if probe := copyFileProbe; probe != nil {
		probe(src)
	}
	after, err := os.Stat(src)
	if err != nil || n != before.Size() || after.Size() != before.Size() ||
		!after.ModTime().Equal(before.ModTime()) || !os.SameFile(before, after) {
		os.Remove(tmp)
		return fmt.Errorf("%s: %w", src, errSourceChanged)
	}
	return os.Rename(tmp, dst)
}
