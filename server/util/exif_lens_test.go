package util

import (
	"bytes"
	"io"
	"testing"

	"github.com/lee7282007/rwc/server/util/exiftest"
)

// The lens tag tells a front-camera shot from the rest: the face worker uses
// it to find who "我" is.
func TestExtractExifReadsTheLensModel(t *testing.T) {
	front := "iPhone 15 Pro front TrueDepth camera 2.69mm f/1.9"
	back := "iPhone 15 Pro back triple camera 6.765mm f/1.78"
	cases := []struct {
		name string
		file []byte
		want string
	}{
		{"JPEG from the front camera", exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2026:05:01 09:30:00", LensModel: front}), front},
		{"HEIC from the back camera", exiftest.HEIC(exiftest.Fields{DateTimeOriginal: "2026:05:01 09:30:00", LensModel: back}), back},
		{"padded with spaces", exiftest.JPEG(exiftest.Fields{LensModel: "  " + front + "  "}), front},
		{"no lens tag", exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2026:05:01 09:30:00"}), ""},
	}
	for _, c := range cases {
		if got := ExtractExif(bytes.NewReader(c.file)).LensModel; got != c.want {
			t.Errorf("%s: LensModel = %q, want %q", c.name, got, c.want)
		}
	}
}

// The face worker reads only the first 256 KiB of an original: a HEIC keeps
// its metadata near the front, however large the image data after it.
func TestExtractExifFindsTheLensModelWithin256KiB(t *testing.T) {
	front := "iPhone 13 mini front camera 2.71mm f/2.2"
	file := append(exiftest.HEIC(exiftest.Fields{LensModel: front}), bytes.Repeat([]byte{0x33}, 4<<20)...)
	if got := ExtractExif(io.LimitReader(bytes.NewReader(file), 256<<10)).LensModel; got != front {
		t.Fatalf("LensModel through a 256 KiB limit = %q, want %q", got, front)
	}
}
