package meeting

import (
	"errors"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

var t0 = time.Date(2026, 10, 20, 6, 41, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func audio(id string, startSec int, durMs int64) Item {
	return Item{ID: id, Kind: model.MeetingAudio, StartedAt: at(startSec), DurationMs: durMs}
}

func video(id string, startSec int, durMs int64, sound bool) Item {
	return Item{ID: id, Kind: model.MeetingVideo, StartedAt: at(startSec), DurationMs: durMs,
		Path: "/v/" + id + ".mov", HasAudio: sound}
}

func photo(id string, startSec int) Item {
	return Item{ID: id, Kind: model.MeetingPhoto, StartedAt: at(startSec)}
}

func pieceIDs(p Plan) string {
	s := ""
	for _, pc := range p.Pieces {
		s += pc.ItemID + " "
	}
	return s
}

// 5 minutes of audio, a 30 s video, then 2 more minutes of audio: the
// recording plays them in that order and is 7:30 long.
func TestPlanSplicesVideoBetweenAudioStretches(t *testing.T) {
	plan, err := BuildPlan([]Item{
		audio("aud-001", 331, 120000),
		video("vid-000", 300, 30000, true),
		audio("aud-000", 0, 300000),
	}, 420000)
	if err != nil {
		t.Fatal(err)
	}
	if got := pieceIDs(plan); got != "aud-000 vid-000 aud-001 " {
		t.Fatalf("pieces = %q", got)
	}
	a0, v, a1 := plan.Pieces[0], plan.Pieces[1], plan.Pieces[2]
	if a0.StartMs != 0 || a0.DurMs != 300000 {
		t.Errorf("first stretch = %+v", a0)
	}
	if v.Path != "/v/vid-000.mov" || !v.HasAudio || v.DurMs != 30000 {
		t.Errorf("video = %+v", v)
	}
	// The second stretch reads the audio file where the first ended.
	if a1.StartMs != 300000 || a1.DurMs != 120000 {
		t.Errorf("second stretch = %+v", a1)
	}
	want := map[string]int64{"aud-000": 0, "vid-000": 300000, "aud-001": 330000}
	for id, off := range want {
		if plan.Offsets[id] != off {
			t.Errorf("offset %s = %d, want %d", id, plan.Offsets[id], off)
		}
	}
	if plan.TotalMs != 450000 || !plan.NeedsSplice() {
		t.Errorf("total = %d, splice = %v", plan.TotalMs, plan.NeedsSplice())
	}
}

// The phone's lengths are approximate; the last stretch takes whatever the
// audio file really holds after the others.
func TestPlanLastStretchRunsToTheEndOfTheFile(t *testing.T) {
	plan, _ := BuildPlan([]Item{
		audio("aud-000", 0, 60000),
		video("vid-000", 60, 10000, true),
		audio("aud-001", 71, 50000),
	}, 125000)
	if last := plan.Pieces[2]; last.StartMs != 60000 || last.DurMs != 65000 {
		t.Errorf("last stretch = %+v", last)
	}
	if plan.TotalMs != 135000 {
		t.Errorf("total = %d", plan.TotalMs)
	}
}

func TestPlanStretchOfUnknownLengthRunsUntilTheNextPiece(t *testing.T) {
	plan, _ := BuildPlan([]Item{
		audio("aud-000", 0, 0),
		photo("pic-000", 20), // photos don't interrupt the audio
		video("vid-000", 90, 10000, false),
		audio("aud-001", 101, 0),
	}, 200000)
	if a0 := plan.Pieces[0]; a0.DurMs != 90000 {
		t.Errorf("first stretch = %+v", a0)
	}
	if a1 := plan.Pieces[2]; a1.StartMs != 90000 || a1.DurMs != 110000 {
		t.Errorf("second stretch = %+v", a1)
	}
}

// A photo lands where the piece running at that moment had got to.
func TestPlanPutsPhotosWhereTheyWereTaken(t *testing.T) {
	plan, _ := BuildPlan([]Item{
		audio("aud-000", 0, 300000),
		photo("pic-000", 120),
		video("vid-000", 300, 30000, true),
		photo("pic-001", 310), // while the video ran
		audio("aud-001", 331, 60000),
		photo("pic-002", 900), // long after: clamped to the end of the stretch
	}, 360000)
	want := map[string]int64{"pic-000": 120000, "pic-001": 310000, "pic-002": 390000}
	for id, off := range want {
		if plan.Offsets[id] != off {
			t.Errorf("offset %s = %d, want %d", id, plan.Offsets[id], off)
		}
	}
	for _, p := range plan.Pieces {
		if p.Kind == model.MeetingPhoto {
			t.Errorf("a photo became a piece: %+v", p)
		}
	}
}

// Without ffmpeg the node stores the phone's audio as it is: videos then take
// no time in the recording, and the plan says nothing needs splicing.
func TestPlanWithVideosLeftOutKeepsTheAudioAsItIs(t *testing.T) {
	plan, _ := BuildPlan([]Item{
		audio("aud-000", 0, 300000),
		video("vid-000", 300, 0, true),
		audio("aud-001", 331, 120000),
	}, 420000)
	if plan.NeedsSplice() {
		t.Error("a plan without video lengths asks for a splice")
	}
	if plan.Offsets["vid-000"] != 300000 || plan.Offsets["aud-001"] != 300000 || plan.TotalMs != 420000 {
		t.Errorf("offsets = %v, total = %d", plan.Offsets, plan.TotalMs)
	}
}

func TestPlanNeedsAudio(t *testing.T) {
	if _, err := BuildPlan([]Item{photo("pic-000", 0)}, 1000); !errors.Is(err, ErrNoAudio) {
		t.Errorf("err = %v", err)
	}
}
