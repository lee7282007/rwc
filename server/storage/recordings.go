package storage

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Meeting recordings live apart from the photo library, under names a person
// can read: the point is that the user's own tools — an AI assistant pointed
// at the folder, a file browser — find "2026-09-24 1430 周会.m4a" without
// going through this app.
const RecordingsDirName = "录音"

const (
	defaultRecordingTitle = "会议"
	maxRecordingTitle     = 60
)

// SanitizeRecordingTitle makes a title safe as a file name on every file
// system the node might run on (exFAT, NTFS, ext4): path separators and the
// characters Windows forbids are dropped, whitespace runs become one space,
// and the result is capped so the full name stays well under 255 bytes.
func SanitizeRecordingTitle(title string) string {
	var b strings.Builder
	space := false
	for _, r := range title {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r):
			continue
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	s := strings.TrimSpace(b.String())
	// A name of only dots is "." or ".." — never a file.
	if strings.Trim(s, ".") == "" {
		return defaultRecordingTitle
	}
	if r := []rune(s); len(r) > maxRecordingTitle {
		s = strings.TrimSpace(string(r[:maxRecordingTitle]))
	}
	return s
}

// recordingLocalTime is the wall clock the phone showed when recording began.
// The node may sit in another time zone; the file name should match what the
// person remembers.
func recordingLocalTime(recordedAt time.Time, tzOffsetMin int) time.Time {
	return recordedAt.In(time.FixedZone("", tzOffsetMin*60))
}

// RecordingFileName is "YYYY-MM-DD HHmm <title>.m4a" in the phone's local time.
func RecordingFileName(title string, recordedAt time.Time, tzOffsetMin int) string {
	local := recordingLocalTime(recordedAt, tzOffsetMin)
	return local.Format("2006-01-02 1504") + " " + SanitizeRecordingTitle(title) + ".m4a"
}

// RecordingsDir is the absolute folder holding every recording.
func (s *Storage) RecordingsDir() string {
	return filepath.Join(s.DataDir(), RecordingsDirName)
}

// RecordingPath resolves a path relative to RecordingsDir.
func (s *Storage) RecordingPath(rel string) string {
	return filepath.Join(s.RecordingsDir(), rel)
}

// freeRecordingName picks the first unused "<name>", "<name> (2)", … in dir.
// skip, when set, is a path that counts as free: a file being renamed may
// keep its own name.
func freeRecordingName(dir, name, skip string) string {
	base := strings.TrimSuffix(name, ".m4a")
	for n := 1; ; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s (%d).m4a", base, n)
		}
		full := filepath.Join(dir, candidate)
		if full == skip {
			return candidate
		}
		if _, err := os.Stat(full); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
}

// recordingTarget works out where a recording belongs: its year folder and a
// free file name in it.
func (s *Storage) recordingTarget(title string, recordedAt time.Time, tzOffsetMin int, skip string) (rel string, err error) {
	local := recordingLocalTime(recordedAt, tzOffsetMin)
	year := local.Format("2006")
	dir := filepath.Join(s.RecordingsDir(), year)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	name := freeRecordingName(dir, RecordingFileName(title, recordedAt, tzOffsetMin), skip)
	return filepath.Join(year, name), nil
}

// PlaceRecording moves a fully received upload into the recordings folder and
// returns its path relative to RecordingsDir.
func (s *Storage) PlaceRecording(srcPath, title string, recordedAt time.Time, tzOffsetMin int) (string, error) {
	rel, err := s.recordingTarget(title, recordedAt, tzOffsetMin, "")
	if err != nil {
		return "", err
	}
	dst := s.RecordingPath(rel)
	if err := os.Rename(srcPath, dst); err != nil {
		// Staging and the data dir can sit on different volumes.
		if cerr := copyFile(srcPath, dst); cerr != nil {
			return "", cerr
		}
		os.Remove(srcPath)
	}
	s.noteUploadActivity()
	return rel, nil
}

// RenameRecording gives a stored recording a new title, keeping its date.
func (s *Storage) RenameRecording(rel, title string, recordedAt time.Time, tzOffsetMin int) (string, error) {
	oldPath := s.RecordingPath(rel)
	newRel, err := s.recordingTarget(title, recordedAt, tzOffsetMin, oldPath)
	if err != nil {
		return "", err
	}
	if newRel == rel {
		return rel, nil
	}
	if err := os.Rename(oldPath, s.RecordingPath(newRel)); err != nil {
		return "", err
	}
	s.RenameRecordingOnSecondary(rel, newRel)
	return newRel, nil
}

// CopyRecordingToSecondary mirrors one recording right away in immediate
// mode; in idle mode the worker copies it once uploads are quiet.
func (s *Storage) CopyRecordingToSecondary(rel string) {
	s.secondaryMu.RLock()
	dir, enabled, mode := s.secondaryDir, s.secondaryEnabled, s.secondaryMode
	s.secondaryMu.RUnlock()
	if !enabled || dir == "" {
		return
	}
	if mode == SecondaryModeIdle {
		s.QueueCopyToSecondary(s.RecordingPath(rel))
		return
	}
	dst := filepath.Join(dir, RecordingsDirName, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		log.Printf("[secondary-backup] mkdir failed %s: %v", filepath.Dir(dst), err)
		s.secondaryFailed()
		return
	}
	if err := s.copyToMirror(s.RecordingPath(rel), dst); err != nil {
		s.mirrorCopyFailed(s.RecordingPath(rel), filepath.Join(RecordingsDirName, rel), err)
	}
}

// RenameRecordingOnSecondary keeps the mirror's name in step, so a renamed
// recording is not left behind twice under both names.
func (s *Storage) RenameRecordingOnSecondary(oldRel, newRel string) {
	s.secondaryMu.RLock()
	dir, enabled := s.secondaryDir, s.secondaryEnabled
	s.secondaryMu.RUnlock()
	if !enabled || dir == "" {
		return
	}
	oldPath := filepath.Join(dir, RecordingsDirName, oldRel)
	if _, err := os.Stat(oldPath); err != nil {
		return // not mirrored yet; the next sync copies it under the new name
	}
	newPath := filepath.Join(dir, RecordingsDirName, newRel)
	if err := os.MkdirAll(filepath.Dir(newPath), 0755); err == nil {
		os.Rename(oldPath, newPath)
	}
}
