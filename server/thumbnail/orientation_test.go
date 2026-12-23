package thumbnail

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// TestLoadHonoursExifOrientation covers portrait photos showing up
// sideways. A phone shooting in portrait writes landscape pixels plus an EXIF
// orientation tag; decoding without applying that tag rotates every such photo
// 90°, which is what the imported library looked like on the phone.
func TestLoadHonoursExifOrientation(t *testing.T) {
	// 40 wide x 20 tall on disk, tagged "rotate 90" => 20x40 when displayed.
	path := filepath.Join(t.TempDir(), "portrait.jpg")
	writeJPEGWithOrientation(t, path, 40, 20, 6)

	img, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	b := img.Bounds()
	if b.Dx() != 20 || b.Dy() != 40 {
		t.Errorf("decoded size = %dx%d, want 20x40 (EXIF orientation 6 must be applied)",
			b.Dx(), b.Dy())
	}
}

// An untagged image must pass through untouched.
func TestLoadLeavesUnrotatedImagesAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "landscape.jpg")
	writeJPEGWithOrientation(t, path, 40, 20, 1)

	img, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if b := img.Bounds(); b.Dx() != 40 || b.Dy() != 20 {
		t.Errorf("decoded size = %dx%d, want 40x20", b.Dx(), b.Dy())
	}
}

// writeJPEGWithOrientation writes a JPEG carrying an EXIF orientation tag.
func writeJPEGWithOrientation(t *testing.T, path string, w, h, orientation int) {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 8), B: 128, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, nil); err != nil {
		t.Fatalf("jpeg.Encode error = %v", err)
	}

	out := append([]byte{}, raw.Bytes()[:2]...) // SOI
	out = append(out, exifOrientationSegment(orientation)...)
	out = append(out, raw.Bytes()[2:]...)

	if err := os.WriteFile(path, out, 0644); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}
}

// exifOrientationSegment builds a minimal APP1/Exif segment holding just the
// orientation tag, in big-endian TIFF byte order.
func exifOrientationSegment(orientation int) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM")                                     // big endian
	binary.Write(&tiff, binary.BigEndian, uint16(42))          // magic
	binary.Write(&tiff, binary.BigEndian, uint32(8))           // IFD0 offset
	binary.Write(&tiff, binary.BigEndian, uint16(1))           // one entry
	binary.Write(&tiff, binary.BigEndian, uint16(0x0112))      // Orientation
	binary.Write(&tiff, binary.BigEndian, uint16(3))           // SHORT
	binary.Write(&tiff, binary.BigEndian, uint32(1))           // count
	binary.Write(&tiff, binary.BigEndian, uint16(orientation)) // value
	binary.Write(&tiff, binary.BigEndian, uint16(0))           // pad to 4 bytes
	binary.Write(&tiff, binary.BigEndian, uint32(0))           // next IFD

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)

	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(payload)+2))
	return append(seg, payload...)
}
