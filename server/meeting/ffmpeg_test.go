package meeting

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/lee7282007/rwc/server/model"
)

func tools(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	ffmpeg, err1 := exec.LookPath("ffmpeg")
	ffprobe, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	return ffmpeg, ffprobe
}

func generate(t *testing.T, ffmpeg string, args ...string) {
	t.Helper()
	cmd := exec.Command(ffmpeg, append([]string{"-nostdin", "-y", "-v", "error"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
}

// Real files through real ffmpeg: 3 s of phone audio split around a 2 s video
// with sound and a 1 s video without, gives a 6 s recording.
func TestSpliceJoinsAudioAndVideoSound(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	phone := filepath.Join(dir, "phone.m4a")
	withSound := filepath.Join(dir, "a.mp4")
	silent := filepath.Join(dir, "b.mp4")
	generate(t, ffmpeg, "-f", "lavfi", "-i", "sine=frequency=440:duration=3", "-c:a", "aac", phone)
	generate(t, ffmpeg, "-f", "lavfi", "-i", "testsrc=size=64x64:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=2", "-shortest", "-c:v", "libx264", "-c:a", "aac", withSound)
	generate(t, ffmpeg, "-f", "lavfi", "-i", "testsrc=size=64x64:rate=10:duration=1", "-c:v", "libx264", silent)

	ctx := context.Background()
	audioMs, hasAudio, err := Probe(ctx, ffprobe, phone)
	if err != nil || !hasAudio {
		t.Fatalf("probe phone audio = %d %v %v", audioMs, hasAudio, err)
	}
	vMs, vSound, err := Probe(ctx, ffprobe, withSound)
	if err != nil || !vSound {
		t.Fatalf("probe video = %d %v %v", vMs, vSound, err)
	}
	sMs, sSound, err := Probe(ctx, ffprobe, silent)
	if err != nil || sSound {
		t.Fatalf("probe silent video = %d %v %v", sMs, sSound, err)
	}

	plan, err := BuildPlan([]Item{
		audio("aud-000", 0, 1000),
		{ID: "vid-000", Kind: model.MeetingVideo, StartedAt: at(1), DurationMs: vMs, Path: withSound, HasAudio: true},
		audio("aud-001", 3, 1000),
		{ID: "vid-001", Kind: model.MeetingVideo, StartedAt: at(4), DurationMs: sMs, Path: silent},
		audio("aud-002", 5, 0),
	}, audioMs)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "meeting.m4a")
	if err := Splice(ctx, ffmpeg, phone, plan, out); err != nil {
		t.Fatal(err)
	}
	gotMs, gotSound, err := Probe(ctx, ffprobe, out)
	if err != nil || !gotSound {
		t.Fatalf("probe result = %d %v %v", gotMs, gotSound, err)
	}
	// AAC frames round each piece up a little; allow a tenth of a second.
	if diff := gotMs - plan.TotalMs; diff < -100 || diff > 100 {
		t.Errorf("spliced length = %d ms, planned %d ms", gotMs, plan.TotalMs)
	}
	if plan.TotalMs < 5900 || plan.TotalMs > 6100 {
		t.Errorf("planned length = %d ms, want about 6 s", plan.TotalMs)
	}
}
