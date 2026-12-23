//go:build !lite

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// The staging janitor removes resumable-upload sessions that will never be
// finished. Only a session's own complete (or its checksum mismatch) deletes
// its files, so a session whose phone changed device id, gave up, or lost a
// race with another upload of the same file stays on the data drive for good.
// The janitor shares resumableLock with the upload handlers, which is why it
// lives in this package.
const (
	// stagingStoredGrace: a session whose bytes are already in the library is
	// removed once it has been quiet this long, so a request between two
	// chunks is not cut off for nothing.
	stagingStoredGrace = time.Hour
	// stagingStaleAfter: a session no phone has touched for this long (init
	// rewrites the .json, every chunk grows the .part) is removed. A phone
	// that still wants the file re-inits and starts again from zero.
	stagingStaleAfter = 30 * 24 * time.Hour
	// The first pass waits out startup work that shares the database; after
	// that a pass every few hours is plenty for leftovers measured in days.
	stagingFirstSweep = 2 * time.Minute
	stagingSweepEvery = 6 * time.Hour
	stagingMetaMax    = 64 << 10
)

var stagingSessionName = regexp.MustCompile(`^([0-9a-f]{64})\.(part|json)$`)

type stagingReason string

const (
	stagingKeepFresh  stagingReason = "fresh"
	stagingKeepActive stagingReason = "in-use"
	stagingKeepError  stagingReason = "lookup-error"
)

// stagingSweep is one pass over the staging folder. Its parts are fields so a
// test can make a removal fail or the drive go away mid-pass.
type stagingSweep struct {
	Dir string
	Now time.Time
	// Stored reports whether a session's bytes ("photo" or "recording") are
	// already in its account's library under any device id; owner is "" on
	// sessions from before they recorded it.
	Stored func(kind, owner, checksum string) (bool, error)
	// VolumeOK reports whether the data drive is there; checked before the
	// pass and after every failed removal.
	VolumeOK func() bool
	Remove   func(path string) error
}

type stagingResult struct {
	Stored, Stale int // sessions removed, by rule
	Orphans       int // "._" files removed whose main file was gone
	Freed         int64
	Kept          map[stagingReason]int
	Unknown       int           // names that are not ours; never touched
	Errors        int           // failed removals and lookups
	Skipped       bool          // drive absent before the pass: expected, not logged
	Aborted       bool          // drive went away during the pass
	Dropped       []stagingDrop // the stale (unfinished) sessions removed
	// The first failed database lookup of the pass and its upload id, so a
	// database that keeps failing is named in the log, once per pass.
	LookupErr   error
	LookupErrID string
}

type stagingDrop struct {
	ID       string
	Received int64
	Size     int64 // 0 when the metadata was unreadable
	Idle     time.Duration
}

// stagingMeta is the part of a session's .json the janitor needs; photo
// sessions (resumableMeta) have no kind, recordings say "recording".
type stagingMeta struct {
	Kind     string `json:"kind"`
	Checksum string `json:"checksum"`
	Size     int64  `json:"size"`
	DeviceID string `json:"device_id"`
	Owner    string `json:"owner_user_id"`
}

// newStagingSweep is a pass over the node's staging folder as it is now: the
// path is read fresh, so a data folder changed in the desktop app is followed.
func newStagingSweep(db *database.DB, store *storage.Storage, now time.Time) stagingSweep {
	return stagingSweep{
		Dir: store.StagingPath(),
		Now: now,
		Stored: func(kind, owner, checksum string) (bool, error) {
			if kind == recordingUploadKind {
				return db.HasRecordingChecksum(checksum)
			}
			return db.HasPhotoChecksum(owner, checksum)
		},
		// Available is only decided at startup, so an unplugged drive is
		// noticed by its originals folder going away (as library.usable does).
		VolumeOK: func() bool {
			if !store.Available() {
				return false
			}
			fi, err := os.Stat(store.OriginalsDir())
			return err == nil && fi.IsDir()
		},
		Remove: os.Remove,
	}
}

func (s stagingSweep) run() stagingResult {
	res := stagingResult{Kept: map[stagingReason]int{}}
	if !s.VolumeOK() {
		res.Skipped = true
		return res
	}
	if fi, err := os.Lstat(s.Dir); err != nil || !fi.IsDir() {
		return res // nothing staged, or not a real folder: nothing to do
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		if !s.VolumeOK() {
			res.Aborted = true
		} else {
			res.Errors++
		}
		return res
	}
	sessions := map[string]bool{}
	var companions []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "._") && stagingSessionName.MatchString(name[2:]):
			companions = append(companions, name)
		case stagingSessionName.MatchString(name):
			sessions[stagingSessionName.FindStringSubmatch(name)[1]] = true
		default:
			res.Unknown++
		}
	}
	ids := make([]string, 0, len(sessions))
	for id := range sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !s.sweepSession(id, &res) {
			res.Aborted = true
			return res
		}
	}

	// AppleDouble files whose main file is gone. On macOS the file system
	// removes "._x" together with x; a drive used from Windows or Linux
	// keeps them.
	for _, name := range companions {
		if _, err := os.Lstat(filepath.Join(s.Dir, name[2:])); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		path := filepath.Join(s.Dir, name)
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || s.Now.Sub(fi.ModTime()) < stagingStoredGrace {
			continue
		}
		gone, goOn := s.remove(path, &res)
		if !goOn {
			res.Aborted = true
			return res
		}
		if gone {
			res.Orphans++
			res.Freed += fi.Size()
		}
	}
	return res
}

type stagingFile struct {
	path string
	size int64
}

// sweepSession applies the rules to one upload id while holding its upload
// lock, so no request can write into a file that is being removed. It
// returns false when the drive went away and the pass must stop.
func (s stagingSweep) sweepSession(id string, res *stagingResult) bool {
	mu := resumableLock(id)
	if !mu.TryLock() {
		res.Kept[stagingKeepActive]++ // an init, a chunk or a complete is running
		return true
	}
	defer mu.Unlock()

	metaPath := filepath.Join(s.Dir, id+".json")
	var files []stagingFile // .part first, then .json: the .part holds the space
	var last time.Time
	var received int64
	for i, p := range []string{filepath.Join(s.Dir, id+".part"), metaPath} {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue // absent, or a symlink or folder we never made
		}
		files = append(files, stagingFile{p, fi.Size()})
		if fi.ModTime().After(last) {
			last = fi.ModTime()
		}
		if i == 0 {
			received = fi.Size()
		}
	}
	if len(files) == 0 {
		return true
	}
	idle := s.Now.Sub(last) // an mtime in the future reads as fresh

	meta, valid := readStagingMeta(metaPath, id)
	stored := false
	if valid && idle >= stagingStoredGrace {
		var err error
		if stored, err = s.Stored(meta.Kind, meta.Owner, meta.Checksum); err != nil {
			res.Kept[stagingKeepError]++ // never delete on a guess
			res.Errors++
			if res.LookupErr == nil {
				res.LookupErr, res.LookupErrID = err, id
			}
			return true
		}
	}
	if !stored && idle < stagingStaleAfter {
		res.Kept[stagingKeepFresh]++
		return true
	}

	for _, f := range files {
		gone, goOn := s.remove(f.path, res)
		if !goOn {
			return false
		}
		if !gone {
			return true // keep the rest as it is; a later pass tries again
		}
		res.Freed += f.size
	}
	// Then their AppleDouble companions: macOS removes those by itself on
	// the data drive, but off macOS they are ordinary leftovers.
	for _, f := range files {
		companion := filepath.Join(s.Dir, "._"+filepath.Base(f.path))
		ci, err := os.Lstat(companion)
		if err != nil || !ci.Mode().IsRegular() {
			continue
		}
		gone, goOn := s.remove(companion, res)
		if !goOn {
			return false
		}
		if gone {
			res.Freed += ci.Size()
		}
	}
	if stored {
		res.Stored++
	} else {
		res.Stale++
		res.Dropped = append(res.Dropped, stagingDrop{ID: id, Received: received, Size: meta.Size, Idle: idle})
	}
	return true
}

// remove deletes one file and reports whether it is gone and whether the pass
// may go on. After any failure the drive is checked again: an unplugged
// drive stops the pass, which the next one picks up where this one stopped.
func (s stagingSweep) remove(path string, res *stagingResult) (gone, goOn bool) {
	err := s.Remove(path)
	if err == nil {
		return true, true
	}
	if !s.VolumeOK() {
		return false, false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true, true
	}
	res.Errors++
	return false, true
}

// readStagingMeta reads a session's metadata and checks that it belongs to
// this id. A session whose metadata is missing, unreadable or another id's is
// never taken as stored; it can only go stale.
func readStagingMeta(path, id string) (stagingMeta, bool) {
	var m stagingMeta
	f, err := os.Open(path)
	if err != nil {
		return stagingMeta{}, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, stagingMetaMax+1))
	if err != nil || len(raw) > stagingMetaMax || json.Unmarshal(raw, &m) != nil || m.Checksum == "" {
		return stagingMeta{}, false
	}
	switch m.Kind {
	case "":
		m.Kind = "photo"
		return m, resumableUploadID(m.DeviceID, m.Checksum) == id
	case recordingUploadKind:
		return m, resumableUploadID(m.DeviceID, "recording\x00"+m.Checksum) == id
	}
	return stagingMeta{}, false
}

// StartStagingJanitor sweeps the upload staging folder a little after startup
// and then every few hours, until ctx ends.
func StartStagingJanitor(ctx context.Context, db *database.DB, store *storage.Storage) {
	go runStagingJanitor(ctx, stagingFirstSweep, stagingSweepEvery, func() {
		logStagingResult(log.Printf, newStagingSweep(db, store, time.Now()).run())
	})
}

func runStagingJanitor(ctx context.Context, first, every time.Duration, pass func()) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pass()
		t.Reset(every)
	}
}

// logStagingResult writes one line per unfinished upload dropped, one line
// naming the first failed database lookup, and one summary when anything was
// removed, failed or stopped. Ids are cut to eight characters and no file
// names are logged.
func logStagingResult(logf func(format string, args ...any), r stagingResult) {
	for _, d := range r.Dropped {
		of := ""
		if d.Size > 0 {
			of = " of " + formatBytes(uint64(d.Size))
		}
		logf("staging: dropped unfinished upload %s… idle %d days (%s%s received)",
			d.ID[:8], int(d.Idle.Hours()/24), formatBytes(uint64(d.Received)), of)
	}
	if r.LookupErr != nil {
		logf("staging: %d database lookups failed, sessions kept; first %s…: %v",
			r.Kept[stagingKeepError], r.LookupErrID[:8], r.LookupErr)
	}
	if r.Stored+r.Stale+r.Orphans == 0 && r.Errors == 0 && !r.Aborted {
		return
	}
	stopped := ""
	if r.Aborted {
		stopped = "; stopped: data drive unavailable"
	}
	kept := r.Kept[stagingKeepFresh] + r.Kept[stagingKeepActive] + r.Kept[stagingKeepError]
	logf("staging: removed %d already-backed-up and %d stale sessions, %d orphan ._ files, freed %s; kept %d (%d in use); %d errors%s",
		r.Stored, r.Stale, r.Orphans, formatBytes(uint64(r.Freed)), kept, r.Kept[stagingKeepActive], r.Errors, stopped)
}
