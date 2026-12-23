package faces

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
)

// cropFiles is the node's storage layout in a temp dir; it counts preview
// lookups, so a cache hit (no lookup, no decode) is observable.
type cropFiles struct {
	dir     string
	lookups atomic.Int64
}

func newCropFiles(t *testing.T) *cropFiles {
	t.Helper()
	f := &cropFiles{dir: t.TempDir()}
	for _, d := range []string{f.OriginalsDir(), filepath.Join(f.dir, "thumbnails", "preview")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *cropFiles) OriginalPath(id, ext string) (string, error) {
	return "", fmt.Errorf("original not found: %s", id)
}
func (f *cropFiles) ThumbnailPath(id, size string) string {
	f.lookups.Add(1)
	return filepath.Join(f.dir, "thumbnails", size, id+".jpg")
}
func (f *cropFiles) OriginalsDir() string { return filepath.Join(f.dir, "originals") }
func (f *cropFiles) Available() bool      { return true }

var _ library.Files = (*cropFiles)(nil)

// cropPreviewW and cropPreviewH are the test preview's size: one red level
// per pixel column, so a crop's first and last columns say where it was cut.
const cropPreviewW, cropPreviewH = 256, 192

// writeCropPreview writes id's preview as the thumbnail worker does (a
// JPEG): red = x, green = y scaled to 0..255, blue 0.
func writeCropPreview(t *testing.T, f *cropFiles, id string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, cropPreviewW, cropPreviewH))
	for y := 0; y < cropPreviewH; y++ {
		for x := 0; x < cropPreviewW; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y * 255 / (cropPreviewH - 1)), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "thumbnails", "preview", id+".jpg"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// decodeCrop decodes a crop and checks it is a size×size JPEG.
func decodeCrop(t *testing.T, b []byte, size int) image.Image {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(b))
	if err != nil || format != "jpeg" {
		t.Fatalf("crop is not a JPEG: %v (format %q)", err, format)
	}
	if got := img.Bounds().Size(); got.X != size || got.Y != size {
		t.Fatalf("crop is %dx%d, want %dx%d", got.X, got.Y, size, size)
	}
	return img
}

// cropRed and cropGreen read one channel of a decoded crop pixel as 0..255.
func cropRed(img image.Image, x, y int) int {
	r, _, _, _ := img.At(img.Bounds().Min.X+x, img.Bounds().Min.Y+y).RGBA()
	return int(r >> 8)
}
func cropGreen(img image.Image, x, y int) int {
	_, g, _, _ := img.At(img.Bounds().Min.X+x, img.Bounds().Min.Y+y).RGBA()
	return int(g >> 8)
}

// cropNear allows for JPEG's loss on a smooth gradient.
func cropNear(got, want int) bool { return math.Abs(float64(got-want)) <= 5 }

const cropPhoto = "6f2b9c1e-4d3a-4b8e-9f10-2a7c5e8d1b34"

func TestCropCutsASquareAroundTheFace(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	// The face is x 64..96, y 48..96 px: the square side is 1.6 × 48 = 76.8,
	// so 77 px from (42, 34), centred on (80, 72). Asking for 77 px keeps
	// every pixel as it was cut.
	b, err := c.Crop(cropPhoto, grouping.Box{X: 0.25, Y: 0.25, W: 0.125, H: 0.25}, 77)
	if err != nil {
		t.Fatalf("Crop: %v", err)
	}
	img := decodeCrop(t, b, 77)
	if r0, r1 := cropRed(img, 0, 38), cropRed(img, 76, 38); !cropNear(r0, 42) || !cropNear(r1, 118) {
		t.Errorf("crop spans red %d..%d, want 42..118 (x 42..118)", r0, r1)
	}
	if g0, g1 := cropGreen(img, 38, 0), cropGreen(img, 38, 76); !cropNear(g0, 34*255/191) || !cropNear(g1, 110*255/191) {
		t.Errorf("crop spans green %d..%d, want %d..%d (y 34..110)", g0, g1, 34*255/191, 110*255/191)
	}
}

func TestCropShiftsTheSquareInsideTheImage(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	// A face at the right edge: the 61 px square centred on x 249.6 would
	// start at 219 and leave the image; it is shifted to start at 195.
	b, err := c.Crop(cropPhoto, grouping.Box{X: 0.95, Y: 0.4, W: 0.05, H: 0.2}, 61)
	if err != nil {
		t.Fatalf("Crop: %v", err)
	}
	img := decodeCrop(t, b, 61)
	if r0, r1 := cropRed(img, 0, 30), cropRed(img, 60, 30); !cropNear(r0, 195) || !cropNear(r1, 255) {
		t.Errorf("crop spans red %d..%d, want 195..255", r0, r1)
	}
	// A face as big as the photo: the side is capped at the shorter side
	// (192 px) and centred, x 32..223.
	b, err = c.Crop(cropPhoto, grouping.Box{X: 0, Y: 0, W: 1, H: 1}, 192)
	if err != nil {
		t.Fatalf("Crop of the whole photo: %v", err)
	}
	img = decodeCrop(t, b, 192)
	if r0, r1 := cropRed(img, 0, 96), cropRed(img, 191, 96); !cropNear(r0, 32) || !cropNear(r1, 223) {
		t.Errorf("whole-photo crop spans red %d..%d, want 32..223", r0, r1)
	}
}

func TestCropSizeDefaultsAndLimits(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	box := grouping.Box{X: 0.25, Y: 0.25, W: 0.125, H: 0.25}
	for _, tc := range []struct{ ask, want int }{{0, 160}, {-3, 160}, {10, 48}, {100, 100}, {5000, 320}} {
		b, err := c.Crop(cropPhoto, box, tc.ask)
		if err != nil {
			t.Fatalf("Crop size %d: %v", tc.ask, err)
		}
		decodeCrop(t, b, tc.want)
	}
}

func TestCropRefusesBoxesOutsideThePhoto(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	for _, box := range []grouping.Box{
		{X: 0.5, Y: 0.5, W: 0.6, H: 0.1},   // past the right edge
		{X: 0.1, Y: 0.95, W: 0.1, H: 0.1},  // past the bottom
		{X: -0.01, Y: 0.1, W: 0.1, H: 0.1}, // left of the frame
		{X: 0.1, Y: 0.1, W: 0, H: 0.1},     // no width
		{X: 0.1, Y: 0.1, W: 0.1, H: -0.1},  // negative height
		{X: math.NaN(), Y: 0.1, W: 0.1, H: 0.1},
		{X: 0.1, Y: 0.1, W: math.Inf(1), H: 0.1},
		{X: 0.90015, Y: 0.1, W: 0.1, H: 0.1},  // 0.00015 past the right edge
		{X: 0.1, Y: -0.00015, W: 0.1, H: 0.1}, // 0.00015 above the top
	} {
		if _, err := c.Crop(cropPhoto, box, 64); !errors.Is(err, ErrBadBox) {
			t.Errorf("Crop(%+v) = %v, want ErrBadBox", box, err)
		}
	}
	if n := f.lookups.Load(); n != 0 {
		t.Errorf("bad boxes looked up %d previews, want none", n)
	}
}

func TestCropAcceptsABoxJustPastTheEdgeAndClampsIt(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	// The store's tolerance exactly: x+w = 1.0001 and y = −0.0001 (in float64,
	// 0.9001+0.1 ≤ 1+1e-4 holds, as for every pair of 4-decimal values).
	past := grouping.Box{X: 0.9001, Y: -0.0001, W: 0.1, H: 0.2}
	b, err := c.Crop(cropPhoto, past, 64)
	if err != nil {
		t.Fatalf("Crop of a box 0.0001 past the edges: %v", err)
	}
	clamped, ok := past.Clamp()
	if !ok || clamped.X+clamped.W > 1 || clamped.Y != 0 {
		t.Fatalf("Clamp(%+v) = %+v, %v", past, clamped, ok)
	}
	again, err := c.Crop(cropPhoto, clamped, 64)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("Crop of the clamped box = %d bytes, %v; want the same crop", len(again), err)
	}
	if n := f.lookups.Load(); n != 1 {
		t.Fatalf("preview looked up %d times, want 1: the clamped box is the same crop", n)
	}
}

func TestCropCachesTheLatestCropsInMemory(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	box := func(i int) grouping.Box {
		return grouping.Box{X: float64(i%100) / 200, Y: float64(i/100) / 20, W: 0.1, H: 0.1}
	}
	first, err := c.Crop(cropPhoto, box(0), 48)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := c.Crop(cropPhoto, box(0), 48); err != nil || !bytes.Equal(again, first) || f.lookups.Load() != 1 {
		t.Fatalf("second Crop = %v, lookups %d; want the cached crop and no second read", err, f.lookups.Load())
	}
	if _, err := c.Crop(cropPhoto, box(0), 64); err != nil || f.lookups.Load() != 2 {
		t.Fatalf("another size: %v, lookups %d; want a new crop", err, f.lookups.Load())
	}
	// Fill the cache to 512 crops: box(0) at 48 px is the oldest, then box(0)
	// at 64 px, then box(1)…box(510).
	for i := 1; i < cropCacheEntries-1; i++ {
		if _, err := c.Crop(cropPhoto, box(i), 48); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.lookups.Load(); n != cropCacheEntries {
		t.Fatalf("%d lookups filling the cache, want %d", n, cropCacheEntries)
	}
	// Using box(0) at 48 px again makes the 64 px crop the least recently
	// used; the 513th crop evicts it and nothing else.
	c.Crop(cropPhoto, box(0), 48)
	if _, err := c.Crop(cropPhoto, box(cropCacheEntries), 48); err != nil {
		t.Fatal(err)
	}
	before := f.lookups.Load()
	c.Crop(cropPhoto, box(0), 48)
	c.Crop(cropPhoto, box(1), 48)
	if f.lookups.Load() != before {
		t.Fatal("a recently used crop was evicted")
	}
	c.Crop(cropPhoto, box(0), 64)
	if f.lookups.Load() != before+1 {
		t.Fatal("the least recently used crop is still cached past 512 entries")
	}
}

func TestCropWithoutAPreview(t *testing.T) {
	f := newCropFiles(t)
	c := NewCropper(f)
	box := grouping.Box{X: 0.2, Y: 0.2, W: 0.2, H: 0.2}
	if _, err := c.Crop(cropPhoto, box, 64); !errors.Is(err, ErrNoPreview) {
		t.Fatalf("Crop with no preview = %v, want ErrNoPreview", err)
	}
	for _, id := range []string{"", "../../etc/passwd", `..\x`, "a/b"} {
		if _, err := c.Crop(id, box, 64); !errors.Is(err, ErrNoPreview) {
			t.Errorf("Crop(%q) = %v, want ErrNoPreview", id, err)
		}
	}
	if n := f.lookups.Load(); n != 1 {
		t.Fatalf("looked up %d previews, want 1: an id that is not a file name is never looked up", n)
	}
}

func TestCropWithTheDriveUnplugged(t *testing.T) {
	f := newCropFiles(t)
	writeCropPreview(t, f, cropPhoto)
	c := NewCropper(f)
	box := grouping.Box{X: 0.2, Y: 0.2, W: 0.2, H: 0.2}
	cached, err := c.Crop(cropPhoto, box, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.dir); err != nil { // the drive is gone: originals and previews
		t.Fatal(err)
	}
	if _, err := c.Crop(cropPhoto, box, 96); !errors.Is(err, library.ErrStorageUnavailable) {
		t.Fatalf("Crop with the drive gone = %v, want library.ErrStorageUnavailable", err)
	}
	if b, err := c.Crop(cropPhoto, box, 64); err != nil || !bytes.Equal(b, cached) {
		t.Fatalf("a cached crop with the drive gone = %v; want it served from memory", err)
	}
}
