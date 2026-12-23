package database

import (
	"sort"
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

func TestTranscriptStatsCountsCharactersAndLeavesTheTextOut(t *testing.T) {
	db := openTestDB(t)
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptVideo, MediaID: "v1", Status: model.TranscriptDone,
		Text: "大家好\nhi", Model: "ggml-test.bin", DurationMs: 4000}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTranscript(&model.Transcript{Kind: model.TranscriptRecording, MediaID: "r1", Status: model.TranscriptNoSpeech, DurationMs: 19000}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordTranscriptFailure(model.TranscriptVideo, "v2", "boom"); err != nil {
		t.Fatal(err)
	}
	got, err := db.TranscriptStats()
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(got, func(i, j int) bool { return got[i].MediaID < got[j].MediaID })
	if len(got) != 3 {
		t.Fatalf("TranscriptStats = %+v, want 3 rows", got)
	}
	r1, v1, v2 := got[0], got[1], got[2]
	if v1.Kind != model.TranscriptVideo || v1.Status != model.TranscriptDone || v1.Chars != 6 || v1.DurationMs != 4000 {
		t.Errorf("v1 = %+v, want a done video of 6 characters (大家好, a newline, hi) lasting 4000 ms", v1)
	}
	if r1.Kind != model.TranscriptRecording || r1.Status != model.TranscriptNoSpeech || r1.Chars != 0 || r1.DurationMs != 19000 {
		t.Errorf("r1 = %+v, want a no_speech recording of 0 characters", r1)
	}
	if v2.Status != model.TranscriptFailed || v2.Chars != 0 {
		t.Errorf("v2 = %+v, want a failed row of 0 characters", v2)
	}
	for _, s := range got {
		if s.UpdatedAt.IsZero() || s.UpdatedAt.Location().String() != "UTC" {
			t.Errorf("%s UpdatedAt = %v, want a UTC time", s.MediaID, s.UpdatedAt)
		}
	}
}
