package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecordingFileNameUsesThePhonesClock(t *testing.T) {
	// 06:30 UTC recorded in Beijing (UTC+8) was 14:30 on the phone.
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)
	if got := RecordingFileName("周会", at, 480); got != "2026-09-24 1430 周会.m4a" {
		t.Errorf("got %q", got)
	}
	// Crossing midnight moves the date too.
	late := time.Date(2026, 9, 24, 17, 5, 0, 0, time.UTC)
	if got := RecordingFileName("夜会", late, 480); got != "2026-09-25 0105 夜会.m4a" {
		t.Errorf("got %q", got)
	}
}

func TestSanitizeRecordingTitle(t *testing.T) {
	cases := map[string]string{
		"  周会  ": "周会",
		`项目/评审: 第*1?次 "定稿" <a>|b\c`: "项目评审 第1次 定稿 abc",
		"":        "会议",
		"   ":     "会议",
		"a\tb\nc": "a b c",
		"///":     "会议",
	}
	for in, want := range cases {
		if got := SanitizeRecordingTitle(in); got != want {
			t.Errorf("SanitizeRecordingTitle(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("会", 80)
	if got := SanitizeRecordingTitle(long); len([]rune(got)) != 60 {
		t.Errorf("long title kept %d runes, want 60", len([]rune(got)))
	}
}

func newRecStore(t *testing.T) *Storage {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func staged(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "part")
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlaceRecordingFilesByYearAndResolvesClashes(t *testing.T) {
	s := newRecStore(t)
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)

	rel, err := s.PlaceRecording(staged(t, "one"), "周会", at, 480)
	if err != nil {
		t.Fatal(err)
	}
	if rel != filepath.Join("2026", "2026-09-24 1430 周会.m4a") {
		t.Errorf("rel = %q", rel)
	}
	if b, _ := os.ReadFile(s.RecordingPath(rel)); string(b) != "one" {
		t.Errorf("content = %q", b)
	}
	if !strings.HasPrefix(s.RecordingPath(rel), filepath.Join(s.RecordingsDir())) ||
		filepath.Base(s.RecordingsDir()) != RecordingsDirName {
		t.Errorf("stored outside the recordings folder: %s", s.RecordingPath(rel))
	}

	rel2, err := s.PlaceRecording(staged(t, "two"), "周会", at, 480)
	if err != nil {
		t.Fatal(err)
	}
	if rel2 != filepath.Join("2026", "2026-09-24 1430 周会 (2).m4a") {
		t.Errorf("second rel = %q", rel2)
	}
	if b, _ := os.ReadFile(s.RecordingPath(rel)); string(b) != "one" {
		t.Error("the first recording was overwritten")
	}
}

func TestRenameRecordingKeepsTheDate(t *testing.T) {
	s := newRecStore(t)
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)
	rel, err := s.PlaceRecording(staged(t, "x"), "会议", at, 480)
	if err != nil {
		t.Fatal(err)
	}
	newRel, err := s.RenameRecording(rel, "季度复盘", at, 480)
	if err != nil {
		t.Fatal(err)
	}
	if newRel != filepath.Join("2026", "2026-09-24 1430 季度复盘.m4a") {
		t.Errorf("newRel = %q", newRel)
	}
	if _, err := os.Stat(s.RecordingPath(rel)); !os.IsNotExist(err) {
		t.Error("old file still there")
	}
	if b, _ := os.ReadFile(s.RecordingPath(newRel)); string(b) != "x" {
		t.Error("renamed file lost its content")
	}
	// Renaming to the same title is a no-op, not a " (2)".
	same, err := s.RenameRecording(newRel, "季度复盘", at, 480)
	if err != nil || same != newRel {
		t.Errorf("same-title rename = %q, %v", same, err)
	}
}

func TestSecondarySyncIncludesRecordings(t *testing.T) {
	s := newRecStore(t)
	sec := t.TempDir()
	s.SetSecondaryBackup(sec, true, "")
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)
	rel, err := s.PlaceRecording(staged(t, "mirror me"), "周会", at, 480)
	if err != nil {
		t.Fatal(err)
	}
	s.SyncToSecondary()
	b, err := os.ReadFile(filepath.Join(sec, RecordingsDirName, rel))
	if err != nil || string(b) != "mirror me" {
		t.Errorf("secondary copy = %q, %v", b, err)
	}
}
