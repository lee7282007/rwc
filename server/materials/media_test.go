package materials

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

func newMedia(t *testing.T) (*Media, string) {
	t.Helper()
	s, data := newStore(t)
	m := NewMedia(s)
	if m.FFmpeg == "" || m.FFprobe == "" {
		t.Skip("ffmpeg not installed")
	}
	return m, data
}

func makeClip(t *testing.T, m *Media, abs string, args ...string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(abs), 0o755)
	out, err := exec.Command(m.FFmpeg, append(append([]string{"-y", "-v", "error"}, args...), abs)...).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg cannot make the clip: %s", out)
	}
}

func prepared(t *testing.T, m *Media) map[string]*model.Material {
	t.Helper()
	scan(t, m.Store)
	ms, _ := m.Store.DB.LiveMaterials(owner)
	out := map[string]*model.Material{}
	for _, mt := range ms {
		if err := m.Prepare(mt); err != nil {
			t.Fatalf("%s: %v", mt.Name, err)
		}
		out[mt.Name], _ = m.Store.DB.GetMaterial(owner, mt.ID)
	}
	return out
}

func TestPrepareWebmAndShortClip(t *testing.T) {
	m, data := newMedia(t)
	makeClip(t, m, filepath.Join(data, "materials/a.webm"), "-f", "lavfi", "-i", "testsrc=size=1280x720:rate=10:duration=2", "-c:v", "libvpx")
	makeClip(t, m, filepath.Join(data, "materials/short.webm"), "-f", "lavfi", "-i", "testsrc=size=320x180:rate=10:duration=0.3", "-c:v", "libvpx")
	for name, got := range prepared(t, m) {
		if got.ThumbStatus != model.ThumbReady || got.Width == 0 || got.DurationMS == 0 || m.Playable(got) {
			t.Fatalf("%s = %+v", name, got)
		}
		f, err := os.Open(m.ThumbPath(got.ID))
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(f)
		f.Close()
		if err != nil || cfg.Width != min(thumbSize, got.Width) {
			t.Fatalf("%s: cover %+v, %v", name, cfg, err)
		}
	}
}

func TestPrepareSoundAndPicture(t *testing.T) {
	m, data := newMedia(t)
	makeClip(t, m, filepath.Join(data, "materials/a.wav"), "-f", "lavfi", "-i", "sine=duration=1")
	makeClip(t, m, filepath.Join(data, "materials/onlysound.mp4"), "-f", "lavfi", "-i", "sine=duration=1", "-c:a", "aac")
	// Nothing drawn: the cover must be white, not black.
	f, err := os.Create(filepath.Join(data, "materials/clear.png"))
	if err != nil {
		t.Fatal(err)
	}
	png.Encode(f, image.NewNRGBA(image.Rect(0, 0, 1000, 500)))
	f.Close()
	got := prepared(t, m)
	for _, name := range []string{"a.wav", "onlysound.mp4"} {
		if g := got[name]; g.ThumbStatus != model.ThumbNone || g.DurationMS < 900 {
			t.Errorf("%s = %+v", name, g)
		}
	}
	if g := got["clear.png"]; g.ThumbStatus != model.ThumbReady || g.Width != 1000 || g.Height != 500 {
		t.Errorf("picture = %+v", g)
	}
	f, err = os.Open(m.ThumbPath(got["clear.png"].ID))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil || img.Bounds().Dx() != 640 {
		t.Fatalf("cover = %v, %v", img, err)
	}
	if g := color.GrayModel.Convert(img.At(5, 5)).(color.Gray); g.Y < 250 {
		t.Errorf("see-through became %v", g)
	}
}

func TestPrepareBrokenFileFailsOnce(t *testing.T) {
	m, data := newMedia(t)
	write(t, data, "materials/bad.mp4", "not a video")
	scan(t, m.Store)
	if err := m.Prepare(onlyLive(t, m.Store)); err == nil {
		t.Fatal("a broken file has a cover")
	}
	if left, _ := m.Store.DB.MaterialsNeedingThumb(0, 10); len(left) != 0 {
		t.Fatal("a broken file is tried again and again")
	}
	write(t, data, "materials/bad.mp4", "still not a video")
	scan(t, m.Store)
	if left, _ := m.Store.DB.MaterialsNeedingThumb(0, 10); len(left) != 1 {
		t.Fatal("a changed file is not tried again")
	}
}

// A drive that goes away must not leave covers marked as failed.
func TestPrepareWhileTheDriveGoesAway(t *testing.T) {
	m, data := newMedia(t)
	p := write(t, data, "materials/a.mp4", "not a video")
	scan(t, m.Store)
	mt := onlyLive(t, m.Store)
	pending := func(when string) {
		t.Helper()
		if left, _ := m.Store.DB.MaterialsNeedingThumb(0, 10); len(left) != 1 {
			t.Fatalf("%s: the cover was given up", when)
		}
	}
	m.Store.Usable = func() bool { return false }
	if err := m.Prepare(mt); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("away = %v", err)
	}
	pending("away")
	looks := 0
	m.Store.Usable = func() bool { looks++; return looks == 1 }
	if err := m.Prepare(mt); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("away halfway = %v", err)
	}
	pending("away halfway")
	// Gone before the drive check notices.
	m.Store.Usable = nil
	os.Remove(p)
	if err := m.Prepare(mt); err == nil {
		t.Fatal("a missing file has a cover")
	}
	pending("missing")
}

func waitPlay(t *testing.T, m *Media, mt *model.Material) (PlayState, error) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if st, err := m.Play(mt); err != nil || st.Path != "" {
			return st, err
		}
	}
	t.Fatal("never ready")
	return PlayState{}, nil
}

func TestPlay(t *testing.T) {
	m, data := newMedia(t)
	webm := filepath.Join(data, "materials/a.webm")
	makeClip(t, m, webm, "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration=2", "-c:v", "libvpx")
	makeClip(t, m, filepath.Join(data, "materials/b.weba"), "-f", "lavfi", "-i", "sine=duration=1", "-c:a", "libopus", "-f", "webm")
	makeClip(t, m, filepath.Join(data, "materials/c.mp4"), "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration=1", "-c:v", "libx264", "-pix_fmt", "yuv420p")
	write(t, data, "materials/bad.webm", "not a video")
	scan(t, m.Store)
	ms, _ := m.Store.DB.LiveMaterials(owner)
	got := map[string]*model.Material{}
	for _, mt := range ms {
		got[mt.Name] = mt // covers not made yet: playing must not wait for them
	}
	if st, err := m.Play(got["c.mp4"]); err != nil || filepath.Base(st.Path) != "c.mp4" {
		t.Fatalf("an MP4 is not played as it is: %+v, %v", st, err)
	}
	if st, err := m.Play(got["a.webm"]); err != nil || st.Path != "" {
		t.Fatalf("first call = %+v, %v", st, err)
	}
	st, err := waitPlay(t, m, got["a.webm"])
	if err != nil {
		t.Skipf("this computer cannot encode: %v", err)
	}
	if p, err := m.probe(context.Background(), st.Path, model.MaterialVideo); err != nil || p.codec != "h264" {
		t.Fatalf("copy = %+v, %v", p, err)
	}
	if st, err := waitPlay(t, m, got["b.weba"]); err != nil || filepath.Ext(st.Path) != ".m4a" {
		t.Fatalf("sound = %+v, %v", st, err)
	}
	if _, err := waitPlay(t, m, got["bad.webm"]); err == nil {
		t.Fatal("a broken file plays")
	}
	if _, err := m.Play(got["bad.webm"]); err == nil {
		t.Fatal("a broken file is converted again")
	}
	if b, _ := os.ReadFile(webm); len(b) == 0 {
		t.Fatal("the original was touched")
	}
}

func TestUpkeep(t *testing.T) {
	m, data := newMedia(t)
	m.Store.Wake = make(chan struct{}, 1)
	makeClip(t, m, filepath.Join(data, "materials/a.webm"), "-f", "lavfi", "-i", "testsrc=size=320x180:rate=10:duration=1", "-c:v", "libvpx")
	old := write(t, data, stagingDirName+"/mat-1", "cut short")
	fresh := write(t, data, stagingDirName+"/mat-2", "coming in")
	then := time.Now().Add(-48 * time.Hour)
	os.Chtimes(old, then, then)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Upkeep{Store: m.Store, Media: m, Owner: func() string { return owner }, Every: time.Hour}.Run(ctx)
		close(done)
	}()
	settled := func(n int) bool {
		ms, _ := m.Store.DB.LiveMaterials(owner)
		ok := len(ms) == n
		for _, mt := range ms {
			ok = ok && mt.ThumbStatus == model.ThumbReady && mt.SHA256 != ""
		}
		return ok
	}
	wait := func(n int) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !settled(n); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%d material(s) not settled", n)
			}
		}
	}
	wait(1)
	// An upload is seen to at once, not at the next check in an hour.
	f, err := os.Open(filepath.Join(data, "materials/a.webm"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := m.Store.Put(owner, "", "b.webm", f); err != nil {
		t.Fatal(err)
	}
	wait(2)
	cancel()
	<-done
	if _, err := os.Stat(old); err == nil {
		t.Error("an old cut-short upload is left")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("an upload coming in was removed")
	}
}
