package burst

import (
	"image"
	"image/color"
	"math/rand"
	"testing"
	"time"
)

// A gradient with a little noise: enough structure for a stable hash.
func scene(seed int64) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, 64, 48))
	r := rand.New(rand.NewSource(seed))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			v := (x*3 + y*2 + r.Intn(20)) % 256
			img.SetGray(x, y, color.Gray{Y: uint8(v)})
		}
	}
	return img
}

// The same scene shifted by a pixel, as the next frame of a burst would be.
func shifted(src *image.Gray) *image.Gray {
	out := image.NewGray(src.Bounds())
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			out.SetGray(x, y, src.GrayAt(min(x+1, 63), y))
		}
	}
	return out
}

func TestNearIdenticalFramesHashClose(t *testing.T) {
	a := scene(1)
	if d := Distance(SignatureOf(a).Hash, SignatureOf(shifted(a)).Hash); d > DefaultMaxDistance {
		t.Errorf("shifted frame is %d bits away, want ≤ %d", d, DefaultMaxDistance)
	}
}

func TestDifferentScenesHashFar(t *testing.T) {
	a := scene(1)
	b := image.NewGray(image.Rect(0, 0, 64, 48))
	r := rand.New(rand.NewSource(9))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			b.SetGray(x, y, color.Gray{Y: uint8(r.Intn(256))})
		}
	}
	if d := Distance(SignatureOf(a).Hash, SignatureOf(b).Hash); d < 16 {
		t.Errorf("unrelated images are only %d bits apart", d)
	}
}

func TestBlurIsLessSharp(t *testing.T) {
	a := scene(1)
	blur := image.NewGray(a.Bounds())
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			sum := 0
			for dx := -2; dx <= 2; dx++ {
				sum += int(a.GrayAt(min(max(x+dx, 0), 63), y).Y)
			}
			blur.SetGray(x, y, color.Gray{Y: uint8(sum / 5)})
		}
	}
	if SignatureOf(blur).Sharpness >= SignatureOf(a).Sharpness {
		t.Error("blurred copy scored at least as sharp as the original")
	}
}

func at(sec int) time.Time { return time.Date(2026, 9, 1, 12, 0, sec, 0, time.UTC) }

func TestChainedBurstWithSharpestKept(t *testing.T) {
	photos := []Candidate{
		{ID: "a", TakenAt: at(0), Signature: Signature{Hash: 0, Sharpness: 1}},
		{ID: "b", TakenAt: at(3), Signature: Signature{Hash: 0b11, Sharpness: 3}},
		{ID: "c", TakenAt: at(6), Signature: Signature{Hash: 0b1111, Sharpness: 3}},
		// A minute later: a new run of one — not returned.
		{ID: "d", TakenAt: at(70), Signature: Signature{Hash: 0b1111, Sharpness: 9}},
	}
	groups := GroupPhotos(photos, DefaultMaxGap, DefaultMaxDistance)
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1", len(groups))
	}
	if len(groups[0].Members) != 3 {
		t.Errorf("members = %d, want 3 (a chains to c through b)", len(groups[0].Members))
	}
	if groups[0].Representative != "c" {
		t.Errorf("representative = %q, want c (sharpest, later on the tie)", groups[0].Representative)
	}
}

func TestDifferentLookingNeighboursAreNotABurst(t *testing.T) {
	photos := []Candidate{
		{ID: "a", TakenAt: at(0), Signature: Signature{Hash: 0}},
		{ID: "b", TakenAt: at(1), Signature: Signature{Hash: 0xFFFF}},
	}
	if g := GroupPhotos(photos, DefaultMaxGap, DefaultMaxDistance); len(g) != 0 {
		t.Errorf("got %d groups, want none", len(g))
	}
}

func TestOrderOfInputDoesNotMatter(t *testing.T) {
	photos := []Candidate{
		{ID: "b", TakenAt: at(2), Signature: Signature{Hash: 1, Sharpness: 2}},
		{ID: "a", TakenAt: at(0), Signature: Signature{Hash: 0, Sharpness: 1}},
	}
	g := GroupPhotos(photos, DefaultMaxGap, DefaultMaxDistance)
	if len(g) != 1 || g[0].Members[0].ID != "a" {
		t.Errorf("expected one group sorted by time, got %+v", g)
	}
}
