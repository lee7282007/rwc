package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Each of the six library writes runs the hook once, after the write: the
// hook already reads what was written. The 时间线 refreshes its photo side
// from it.
func TestLibraryChangeHookFollowsEachLibraryWrite(t *testing.T) {
	db := openTestDB(t)
	var calls int
	var check func() bool
	var seen []bool
	db.SetOnLibraryChange(func() {
		calls++
		seen = append(seen, check())
	})
	taken := time.Date(2026, 9, 28, 14, 30, 5, 0, time.UTC)
	moved := taken.Add(-2 * time.Hour)
	lat, lon := 31.2304, 121.4737
	photo := func() *model.Photo {
		p, err := db.GetPhoto("p1")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	writes := []struct {
		name  string
		write func() error
		check func() bool
	}{
		{"CreatePhoto", func() error {
			return db.CreatePhoto(&model.Photo{ID: "p1", Filename: "IMG_0001.HEIC", MimeType: "image/heic", Size: 1,
				Checksum: "sum-p1", DeviceID: "d1", ClientAssetID: "a1", TakenAt: &taken, OwnerUserID: "u1"})
		}, func() bool { return photo() != nil }},
		{"UpdateLocation", func() error { return db.UpdateLocation("p1", &lat, &lon) },
			func() bool { p := photo(); return p.Latitude != nil && *p.Latitude == lat }},
		{"UpdateTakenAt", func() error { return db.UpdateTakenAt("p1", moved) },
			func() bool { p := photo(); return p.TakenAt != nil && p.TakenAt.Equal(moved) }},
		{"CreateRecording", func() error {
			return db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: "2026/r1.m4a", Size: 1,
				DurationMs: 60_000, RecordedAt: taken, TzOffsetMin: 480, Checksum: "sum-r1", DeviceID: "d1", OwnerUserID: "u1"})
		}, func() bool { r, err := db.GetRecording("r1"); return err == nil && r != nil }},
		{"SaveTranscript", func() error {
			return db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r1",
				Status: model.TranscriptDone, Text: "大家好", DurationMs: 60_000})
		}, func() bool {
			tr, err := db.GetTranscript(model.TranscriptRecording, "r1")
			return err == nil && tr != nil && tr.Status == model.TranscriptDone
		}},
		{"DeletePhoto", func() error { return db.DeletePhoto("p1") }, func() bool { return photo() == nil }},
	}
	for i, w := range writes {
		check = w.check
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if calls != i+1 || !seen[i] {
			t.Fatalf("after %s: %d hook calls (want %d), write visible to the hook: %v", w.name, calls, i+1, seen[i:])
		}
	}

	// A write that fails runs no hook.
	check = func() bool { return true }
	if err := db.CreateRecording(&model.Recording{ID: "r1", RelPath: "2026/r1.m4a", RecordedAt: taken}); err == nil {
		t.Fatal("a second recording r1 was stored")
	}
	if calls != len(writes) {
		t.Fatalf("a failed CreateRecording ran the hook (%d calls)", calls)
	}
	// Cleared: nothing runs.
	db.SetOnLibraryChange(nil)
	if err := db.UpdateLocation("p1", nil, nil); err != nil {
		t.Fatal(err)
	}
	if calls != len(writes) {
		t.Fatalf("a cleared hook ran (%d calls)", calls)
	}
}

// On a closed database every one of the six writes fails, and none runs the hook.
func TestLibraryChangeHookSkipsFailedWrites(t *testing.T) {
	db := openTestDB(t)
	var calls int
	db.SetOnLibraryChange(func() { calls++ })
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 28, 14, 30, 5, 0, time.UTC)
	for name, write := range map[string]func() error{
		"CreatePhoto":    func() error { return db.CreatePhoto(&model.Photo{ID: "p1", TakenAt: &at}) },
		"DeletePhoto":    func() error { return db.DeletePhoto("p1") },
		"UpdateLocation": func() error { return db.UpdateLocation("p1", nil, nil) },
		"UpdateTakenAt":  func() error { return db.UpdateTakenAt("p1", at) },
		"CreateRecording": func() error {
			return db.CreateRecording(&model.Recording{ID: "r1", RelPath: "2026/r1.m4a", RecordedAt: at})
		},
		"SaveTranscript": func() error {
			return db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "p1", Status: model.TranscriptDone})
		},
	} {
		if err := write(); err == nil {
			t.Errorf("%s on a closed database succeeded", name)
		}
	}
	if calls != 0 {
		t.Fatalf("failed writes ran the hook %d times", calls)
	}
}
