package util

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/util/exiftest"
)

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

// The movie header's creation time is UTC, so it is an exact instant even
// when the filename only carries a wall clock. Cameras put the movie box
// after the media data, so the reader has to walk past it.
func TestVideoCreationTimeReadsTheMovieHeader(t *testing.T) {
	want := time.Date(2019, 6, 3, 11, 39, 40, 0, time.UTC)
	for name, data := range map[string][]byte{
		"v0.mp4": exiftest.MP4(want),
		"v1.mov": exiftest.MP4V1(want),
	} {
		got, ok := VideoCreationTime(writeTemp(t, name, data))
		if !ok {
			t.Errorf("%s: no creation time", name)
			continue
		}
		if !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("%s: got %v, want %v UTC", name, got, want)
		}
	}
}

func TestVideoCreationTimeMissing(t *testing.T) {
	cases := map[string][]byte{
		"zero.mp4":  exiftest.MP4(time.Time{}),
		"jpeg.mp4":  exiftest.JPEG(exiftest.Fields{}),
		"empty.mp4": {},
		// A box claiming to be smaller than its own header must not loop.
		"bad.mp4": {0, 0, 0, 4, 'm', 'o', 'o', 'v', 0, 0, 0, 0},
	}
	for name, data := range cases {
		if got, ok := VideoCreationTime(writeTemp(t, name, data)); ok {
			t.Errorf("%s: got %v, want none", name, got)
		}
	}
	if _, ok := VideoCreationTime(filepath.Join(t.TempDir(), "nope.mp4")); ok {
		t.Error("missing file: want none")
	}
}
