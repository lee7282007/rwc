package database

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func rec(id, device, owner, checksum string, at time.Time) *model.Recording {
	return &model.Recording{ID: id, Title: "会议", RelPath: "2026/" + id + ".m4a", Size: 10,
		DurationMs: 60000, RecordedAt: at, TzOffsetMin: 480, Checksum: checksum,
		DeviceID: device, OwnerUserID: owner}
}

func TestRecordingRoundTrip(t *testing.T) {
	db := burstDB(t)
	at := time.Date(2026, 9, 24, 6, 30, 0, 0, time.UTC)
	if err := db.CreateRecording(rec("r1", "phone", "u1", "sum1", at)); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetRecording("r1")
	if err != nil || got == nil {
		t.Fatalf("GetRecording = %v, %v", got, err)
	}
	if got.Title != "会议" || got.RelPath != "2026/r1.m4a" || got.DurationMs != 60000 ||
		!got.RecordedAt.Equal(at) || got.TzOffsetMin != 480 || got.OwnerUserID != "u1" {
		t.Errorf("round trip = %+v", got)
	}
	if missing, err := db.GetRecording("nope"); err != nil || missing != nil {
		t.Errorf("unknown id = %v, %v", missing, err)
	}
}

// The same audio from the same phone is one recording; from another phone
// it is someone else's copy.
func TestRecordingChecksumIsPerDevice(t *testing.T) {
	db := burstDB(t)
	at := time.Now().UTC()
	if err := db.CreateRecording(rec("r1", "phone", "u1", "sum", at)); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.RecordingByChecksum("phone", "sum"); got == nil || got.ID != "r1" {
		t.Errorf("same device lookup = %v", got)
	}
	if got, _ := db.RecordingByChecksum("tablet", "sum"); got != nil {
		t.Errorf("other device matched %v", got)
	}
}

func TestListRecordingsNewestFirstAndScoped(t *testing.T) {
	db := burstDB(t)
	base := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	for i, r := range []*model.Recording{
		rec("old", "p", "u1", "a", base),
		rec("new", "p", "u1", "b", base.Add(48*time.Hour)),
		rec("theirs", "q", "u2", "c", base.Add(24*time.Hour)),
	} {
		if err := db.CreateRecording(r); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	all, err := db.ListRecordings("")
	if err != nil {
		t.Fatal(err)
	}
	if ids := recIDs(all); ids != "new,theirs,old" {
		t.Errorf("all = %s", ids)
	}
	mine, _ := db.ListRecordings("u1")
	if ids := recIDs(mine); ids != "new,old" {
		t.Errorf("u1 = %s", ids)
	}
}

func recIDs(rs []*model.Recording) string {
	s := ""
	for i, r := range rs {
		if i > 0 {
			s += ","
		}
		s += r.ID
	}
	return s
}

func TestMeetingItemsRoundTripInPlayOrder(t *testing.T) {
	db := burstDB(t)
	at := time.Date(2026, 10, 20, 6, 41, 0, 0, time.UTC)
	r := rec("m1", "phone", "u1", "sum", at)
	r.Items = []model.MeetingItem{
		{ItemID: "aud-001", Kind: model.MeetingAudio, StartedAt: at.Add(6 * time.Minute), DurationMs: 60000, OffsetMs: 330000},
		{ItemID: "vid-000", Kind: model.MeetingVideo, StartedAt: at.Add(5 * time.Minute), DurationMs: 30000,
			Checksum: "vsum", PhotoID: "p-vid", OffsetMs: 300000},
		{ItemID: "aud-000", Kind: model.MeetingAudio, StartedAt: at, DurationMs: 300000},
	}
	if err := db.CreateRecording(r); err != nil {
		t.Fatal(err)
	}
	got, err := db.MeetingItems("m1")
	if err != nil {
		t.Fatal(err)
	}
	ids := ""
	for _, it := range got {
		ids += it.ItemID + " "
	}
	if ids != "aud-000 vid-000 aud-001 " {
		t.Errorf("order = %q", ids)
	}
	v := got[1]
	if v.Kind != model.MeetingVideo || v.PhotoID != "p-vid" || v.Checksum != "vsum" ||
		v.DurationMs != 30000 || v.OffsetMs != 300000 || !v.StartedAt.Equal(at.Add(5*time.Minute)) {
		t.Errorf("video item = %+v", v)
	}
	if plain, _ := db.MeetingItems("nope"); len(plain) != 0 {
		t.Errorf("a recording without items has %d", len(plain))
	}
}

// A meeting whose items cannot be stored is not stored at all: a recording
// row without its videos would look complete and never be retried.
func TestMeetingIsStoredWholeOrNotAtAll(t *testing.T) {
	db := burstDB(t)
	at := time.Now().UTC()
	r := rec("m1", "phone", "u1", "sum", at)
	dup := model.MeetingItem{ItemID: "aud-000", Kind: model.MeetingAudio, StartedAt: at}
	r.Items = []model.MeetingItem{dup, dup}
	if err := db.CreateRecording(r); err == nil {
		t.Fatal("duplicate item ids were accepted")
	}
	if got, _ := db.GetRecording("m1"); got != nil {
		t.Errorf("recording stored without its items: %+v", got)
	}
}

func TestUpdateRecordingTitle(t *testing.T) {
	db := burstDB(t)
	if err := db.CreateRecording(rec("r1", "p", "u", "s", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateRecordingTitle("r1", "周会", "2026/周会.m4a"); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetRecording("r1")
	if got.Title != "周会" || got.RelPath != "2026/周会.m4a" {
		t.Errorf("after rename = %+v", got)
	}
}
