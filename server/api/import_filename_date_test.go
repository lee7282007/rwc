package api

import (
	"testing"
	"time"
)

func TestTakenAtFromFilename(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		want     string // "" means no date could be parsed
	}{
		// The layout this library's exported files use.
		{"exported photo", "2020-11-21 121120.jpg", "2020-11-21 12:11:20"},
		{"heic", "2019-06-03 193940.heic", "2019-06-03 19:39:40"},
		{"duplicate suffix", "2021-01-10 210237(1).jpg", "2021-01-10 21:02:37"},
		{"png", "2018-10-26 084952.png", "2018-10-26 08:49:52"},

		// Other common camera/phone layouts worth handling for future imports.
		{"android img", "IMG_20200101_123456.jpg", "2020-01-01 12:34:56"},
		{"compact", "20200101_123456.jpg", "2020-01-01 12:34:56"},
		{"dashed datetime", "2020-01-01_12-34-56.jpg", "2020-01-01 12:34:56"},
		{"date only", "2015-08-09.jpg", "2015-08-09 00:00:00"},

		// Must not guess.
		{"no date", "vacation.jpg", ""},
		{"screenshot word", "Screenshot.png", ""},
		{"impossible month", "2020-13-01 121120.jpg", ""},
		{"impossible day", "2020-02-31 121120.jpg", ""},
		// A nonsense time doesn't discredit the date — keep the day, drop the
		// clock, rather than throwing away a photo's real date.
		{"impossible hour falls back to date", "2020-01-01 251120.jpg", "2020-01-01 00:00:00"},
		{"absurd year", "1799-01-01 121120.jpg", ""},
		{"bare number run", "123456789012345.jpg", ""},
	}

	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := takenAtFromFilename(tc.filename, shanghai)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("takenAtFromFilename(%q) = %v, want nil", tc.filename, got)
				}
				return
			}
			if got == nil {
				t.Fatalf("takenAtFromFilename(%q) = nil, want %s", tc.filename, tc.want)
			}
			if s := got.Format("2006-01-02 15:04:05"); s != tc.want {
				t.Errorf("takenAtFromFilename(%q) = %s, want %s", tc.filename, s, tc.want)
			}
		})
	}
}

// A filename records the wall clock where the shot was taken. It is read in
// the owner's home zone, not in the Mac's: a Beijing export imported on a New
// York Mac must not land 12 hours late.
func TestTakenAtFromFilenameUsesTheHomeZone(t *testing.T) {
	macInNewYork(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	got := takenAtFromFilename("2020-11-21 121120.jpg", shanghai)
	if got == nil {
		t.Fatal("takenAtFromFilename returned nil")
	}
	if want := time.Date(2020, 11, 21, 4, 11, 20, 0, time.UTC); !got.Equal(want) {
		t.Errorf("takenAtFromFilename = %v, want %v (12:11:20 in Shanghai)", got.UTC(), want)
	}
}
