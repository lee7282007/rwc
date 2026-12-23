package thumbnail

import (
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// HEIC originals from iPhones cannot be decoded by Go's image package; on
// macOS nodes we fall back to converting with the system `sips` tool.
func TestDecodeWithSipsHEIC(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sips fallback only exists on macOS")
	}
	if _, err := exec.LookPath("sips"); err != nil {
		t.Skip("sips not available")
	}

	dir := t.TempDir()
	pngPath := filepath.Join(dir, "src.png")
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatalf("create png: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	f.Close()

	heicPath := filepath.Join(dir, "src.heic")
	if out, err := exec.Command("sips", "-s", "format", "heic", pngPath, "--out", heicPath).CombinedOutput(); err != nil {
		t.Skipf("sips cannot produce heic here: %v (%s)", err, out)
	}

	decoded, err := decodeWithSips(heicPath)
	if err != nil {
		t.Fatalf("decodeWithSips() error = %v", err)
	}
	if decoded.Bounds().Dx() != 32 || decoded.Bounds().Dy() != 24 {
		t.Fatalf("decoded bounds = %v, want 32x24", decoded.Bounds())
	}
}

func TestIsVideoPath(t *testing.T) {
	videos := []string{"a.mov", "b.MP4", "c.m4v", "d.3gp", "e.webm", "/x/y/z.MKV"}
	for _, p := range videos {
		if !isVideoPath(p) {
			t.Errorf("isVideoPath(%q) = false, want true", p)
		}
	}
	images := []string{"a.jpg", "b.heic", "c.png", "d.webp", "noext"}
	for _, p := range images {
		if isVideoPath(p) {
			t.Errorf("isVideoPath(%q) = true, want false", p)
		}
	}
}
