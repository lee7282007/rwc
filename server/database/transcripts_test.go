package database

import (
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func addMedia(t *testing.T, db *DB, id, mime, assetID string, takenAt time.Time) {
	t.Helper()
	at := takenAt
	if err := db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".mov", MimeType: mime, Size: 1,
		Checksum: id, DeviceID: "d1", ClientAssetID: assetID, TakenAt: &at}); err != nil {
		t.Fatalf("CreatePhoto: %v", err)
	}
}

func TestSaveAndGetTranscript(t *testing.T) {
	db := openTestDB(t)
	if got, err := db.GetTranscript(model.TranscriptVideo, "v1"); err != nil || got != nil {
		t.Fatalf("GetTranscript before save = %v, %v; want nil, nil", got, err)
	}
	in := &model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "大家好\n今天讲溯源", Model: "ggml-test.bin", DurationMs: 4000,
		Segments: []model.TranscriptSegment{{StartMs: 0, EndMs: 1500, Text: "大家好"}, {StartMs: 2000, EndMs: 4000, Text: "今天讲溯源"}}}
	if err := db.SaveTranscript(in); err != nil {
		t.Fatalf("SaveTranscript: %v", err)
	}
	got, err := db.GetTranscript(model.TranscriptVideo, "v1")
	if err != nil || got == nil {
		t.Fatalf("GetTranscript = %v, %v", got, err)
	}
	if got.Status != model.TranscriptDone || got.Text != in.Text || len(got.Segments) != 2 ||
		got.Segments[1].StartMs != 2000 || got.DurationMs != 4000 || got.Model != "ggml-test.bin" {
		t.Errorf("round trip = %+v", got)
	}
	if got.UpdatedAt.IsZero() {
		t.Error("UpdatedAt not parsed")
	}
}

func TestFailureCountsAttemptsAndSuccessClearsError(t *testing.T) {
	db := openTestDB(t)
	for i := 0; i < 2; i++ {
		if err := db.RecordTranscriptFailure(model.TranscriptVideo, "v1", "boom"); err != nil {
			t.Fatalf("RecordTranscriptFailure: %v", err)
		}
	}
	got, _ := db.GetTranscript(model.TranscriptVideo, "v1")
	if got.Status != model.TranscriptFailed || got.Attempts != 2 || got.Error != "boom" {
		t.Fatalf("after two failures = %+v", got)
	}
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptNoSpeech})
	got, _ = db.GetTranscript(model.TranscriptVideo, "v1")
	if got.Status != model.TranscriptNoSpeech || got.Error != "" {
		t.Errorf("after success = %+v", got)
	}
}

func TestDeletePhotoDropsItsTranscript(t *testing.T) {
	db := openTestDB(t)
	addMedia(t, db, "v1", "video/quicktime", "a1", time.Now())
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone})
	if err := db.DeletePhoto("v1"); err != nil {
		t.Fatalf("DeletePhoto: %v", err)
	}
	if got, _ := db.GetTranscript(model.TranscriptVideo, "v1"); got != nil {
		t.Errorf("transcript survived photo delete: %+v", got)
	}
}

func TestListTranscribePendingSelectsTheBackfill(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -60)
	addMedia(t, db, "recent", "video/quicktime", "a-recent", now.AddDate(0, 0, -1))
	addMedia(t, db, "old", "video/quicktime", "a-old", old)
	addMedia(t, db, "old-new-backup", "video/mp4", "a-onb", old) // shot long ago, backed up now
	addMedia(t, db, "live", "video/quicktime", "a-live#live", now)
	addMedia(t, db, "photo", "image/jpeg", "a-photo", now)
	addMedia(t, db, "done", "video/mp4", "a-done", now)
	addMedia(t, db, "gave-up", "video/mp4", "a-gu", now)
	addMedia(t, db, "retry", "video/mp4", "a-retry", now)
	// "old" was also backed up long ago.
	if _, err := db.conn.Exec(`UPDATE photos SET created_at = ? WHERE id = 'old'`, old.Format(dbTimeLayout)); err != nil {
		t.Fatal(err)
	}
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "done", Status: model.TranscriptDone})
	for i := 0; i < 3; i++ {
		db.RecordTranscriptFailure(model.TranscriptVideo, "gave-up", "x")
	}
	db.RecordTranscriptFailure(model.TranscriptVideo, "retry", "x")
	if err := db.CreateRecording(&model.Recording{ID: "rec-old", Title: "周会", RelPath: "2026/a.m4a",
		Size: 1, RecordedAt: old, Checksum: "c", DeviceID: "d1"}); err != nil {
		t.Fatal(err)
	}

	jobs, err := db.ListTranscribePending(now.AddDate(0, 0, -30), 3)
	if err != nil {
		t.Fatalf("ListTranscribePending: %v", err)
	}
	got := map[string]string{}
	for _, j := range jobs {
		got[j.ID] = j.Kind
	}
	want := map[string]string{"recent": "video", "old-new-backup": "video", "retry": "video", "rec-old": "recording"}
	if len(got) != len(want) {
		t.Fatalf("pending = %v, want %v", got, want)
	}
	for id, kind := range want {
		if got[id] != kind {
			t.Errorf("pending[%s] = %q, want %q (all: %v)", id, got[id], kind, got)
		}
	}
}

// A row whose taken_at was stored with a non-UTC offset (the driver renders
// it as e.g. "2026-09-28 02:00:00 -0400 EDT") must still land in the right
// UTC time window: plain text comparison against a UTC bound is off by hours.
func TestListTranscriptEntriesHandlesNonUTCStoredTime(t *testing.T) {
	db := openTestDB(t)
	edt := time.FixedZone("EDT", -4*3600)
	takenAt := time.Date(2026, 9, 28, 2, 0, 0, 0, edt) // == 2026-09-28 06:00 UTC
	if err := db.CreatePhoto(&model.Photo{ID: "v1", Filename: "v1.mov", MimeType: "video/quicktime", Size: 1,
		Checksum: "v1", DeviceID: "d1", TakenAt: &takenAt}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone, Text: "内容"}); err != nil {
		t.Fatal(err)
	}

	in, err := db.ListTranscriptEntries(TranscriptFilter{
		From:  time.Date(2026, 9, 28, 5, 30, 0, 0, time.UTC),
		To:    time.Date(2026, 9, 28, 6, 30, 0, 0, time.UTC),
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListTranscriptEntries: %v", err)
	}
	if len(in) != 1 || in[0].MediaID != "v1" {
		t.Fatalf("window containing 06:00 UTC should include the video: %+v", in)
	}

	out, err := db.ListTranscriptEntries(TranscriptFilter{
		From:  time.Date(2026, 9, 28, 1, 0, 0, 0, time.UTC),
		To:    time.Date(2026, 9, 28, 3, 0, 0, 0, time.UTC),
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListTranscriptEntries: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("window before 06:00 UTC should exclude the video: %+v", out)
	}
}

func TestListTranscriptEntriesFiltersAndSearches(t *testing.T) {
	db := openTestDB(t)
	day := time.Date(2026, 9, 28, 3, 0, 0, 0, time.UTC)
	addMedia(t, db, "v1", "video/quicktime", "a1", day)
	addMedia(t, db, "v2", "video/quicktime", "a2", day.AddDate(0, 0, -10))
	db.CreateRecording(&model.Recording{ID: "r1", Title: "周会", RelPath: "2026/r1.m4a", Size: 1,
		RecordedAt: day.Add(time.Hour), Checksum: "c", DeviceID: "d1"})
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone, Text: "所有内容可以溯源"})
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v2", Status: model.TranscriptDone, Text: "去公园"})
	db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r1", Status: model.TranscriptDone, Text: "溯源接口下周交付"})

	all, err := db.ListTranscriptEntries(TranscriptFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListTranscriptEntries: %v", err)
	}
	if len(all) != 3 || all[0].MediaID != "r1" || all[0].Name != "周会" || all[1].MediaID != "v1" || all[1].Name != "v1.mov" {
		t.Fatalf("newest-first listing wrong: %+v", all)
	}
	if !all[1].MediaTime.Equal(day) {
		t.Errorf("MediaTime = %v, want %v", all[1].MediaTime, day)
	}

	window, _ := db.ListTranscriptEntries(TranscriptFilter{From: day.Add(-time.Hour), To: day.Add(30 * time.Minute), Limit: 10})
	if len(window) != 1 || window[0].MediaID != "v1" {
		t.Errorf("time window = %+v", window)
	}
	hits, _ := db.ListTranscriptEntries(TranscriptFilter{Keyword: "溯源", Kind: model.TranscriptVideo, Limit: 10})
	if len(hits) != 1 || hits[0].MediaID != "v1" {
		t.Errorf("keyword+kind = %+v", hits)
	}
	// LIKE wildcards in the keyword are literal.
	if none, _ := db.ListTranscriptEntries(TranscriptFilter{Keyword: "%", Limit: 10}); len(none) != 0 {
		t.Errorf("keyword %% matched %d rows", len(none))
	}
	for _, e := range all {
		if strings.TrimSpace(e.Status) == "" {
			t.Errorf("entry without status: %+v", e)
		}
	}
}
