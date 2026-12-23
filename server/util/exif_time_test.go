package util

import (
	"bytes"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/util/exiftest"
)

// macInNewYork runs a test the way the node runs: the Mac's zone is New York
// while the photos were taken on Beijing time. Nothing in capture-time
// parsing may depend on it.
func macInNewYork(t *testing.T) {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = old })
}

func utc(y int, mo time.Month, d, h, mi, s int) time.Time {
	return time.Date(y, mo, d, h, mi, s, 0, time.UTC)
}

// wallOf is a TakenWall's clock reading, zone-free.
func wallOf(t *time.Time) string {
	if t == nil {
		return "<nil>"
	}
	return t.Format("2006-01-02 15:04:05")
}

func checkInstant(t *testing.T, got *ExifData, want time.Time, source string) {
	t.Helper()
	if got.TakenAt == nil {
		t.Fatalf("TakenAt = nil, want %v (wall %s)", want, wallOf(got.TakenWall))
	}
	if !got.TakenAt.Equal(want) {
		t.Errorf("TakenAt = %v, want %v", got.TakenAt.UTC(), want)
	}
	if got.TakenAt.Location() != time.UTC {
		t.Errorf("TakenAt location = %v, want UTC (a fixed zone corrupts the stored text)", got.TakenAt.Location())
	}
	if got.ZoneSource != source {
		t.Errorf("ZoneSource = %q, want %q", got.ZoneSource, source)
	}
}

// An iPhone writes OffsetTimeOriginal next to DateTimeOriginal. Read as one
// they are an exact instant, whatever zone the node itself is in.
func TestExtractExifReadsOffsetTimeOriginal(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 14:26:42", OffsetTimeOriginal: "+08:00",
	})))
	checkInstant(t, got, utc(2026, 7, 30, 6, 26, 42), "offset")
	if w := wallOf(got.TakenWall); w != "2026-07-30 14:26:42" {
		t.Errorf("TakenWall = %s, want the camera's clock 2026-07-30 14:26:42", w)
	}
}

// A trip photo keeps its own offset rather than the home zone's.
func TestExtractExifKeepsATravelOffset(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2025:08:24 16:54:39", OffsetTimeOriginal: "+02:00",
	})))
	checkInstant(t, got, utc(2025, 8, 24, 14, 54, 39), "offset")
}

// No offset and no GPS time: only the wall clock is known. It must come back
// as a wall clock for the caller to place, not as a New York instant.
func TestExtractExifWithoutZoneGivesOnlyTheWallClock(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 14:26:42",
	})))
	if got.TakenAt != nil {
		t.Errorf("TakenAt = %v, want nil: the file does not say which zone its clock was in", got.TakenAt)
	}
	if got.ZoneSource != "" {
		t.Errorf("ZoneSource = %q, want empty", got.ZoneSource)
	}
	if w := wallOf(got.TakenWall); w != "2026-07-30 14:26:42" {
		t.Errorf("TakenWall = %s, want 2026-07-30 14:26:42", w)
	}
}

// GPS records UTC. Its distance from the wall clock, snapped to a whole hour,
// is the zone the camera's clock was in.
func TestExtractExifDerivesTheZoneFromGPSTime(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 14:26:42",
		// The fix lags the shutter by half a minute.
		GPSDateStamp: "2026:07:30", GPSTime: [3]float64{6, 26, 10},
	})))
	checkInstant(t, got, utc(2026, 7, 30, 6, 26, 42), "gps-time")
}

// The GPS date is UTC too: early morning in Beijing is the previous day there.
func TestExtractExifGPSTimeAcrossMidnight(t *testing.T) {
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 07:10:00",
		GPSDateStamp:     "2026:07:29", GPSTime: [3]float64{23, 9, 30},
	})))
	checkInstant(t, got, utc(2026, 7, 29, 23, 10, 0), "gps-time")
}

// A GPS time that sits half an hour off any whole-hour zone is a stale fix,
// not a zone in use there (+08:30): it must not be trusted.
func TestExtractExifRejectsAStaleGPSTime(t *testing.T) {
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 14:26:42",
		GPSDateStamp:     "2026:07:30", GPSTime: [3]float64{5, 56, 42},
	})))
	if got.TakenAt != nil {
		t.Errorf("TakenAt = %v (%s), want nil for a +08:30 GPS residual", got.TakenAt, got.ZoneSource)
	}
	if w := wallOf(got.TakenWall); w != "2026-07-30 14:26:42" {
		t.Errorf("TakenWall = %s, want 2026-07-30 14:26:42", w)
	}
}

// India's +05:30 is a real zone, so a half-hour GPS offset there is kept.
func TestExtractExifAcceptsAHalfHourZoneFromGPS(t *testing.T) {
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2024:01:15 12:00:00",
		GPSDateStamp:     "2024:01:15", GPSTime: [3]float64{6, 31, 0},
	})))
	checkInstant(t, got, utc(2024, 1, 15, 6, 30, 0), "gps-time")
}

// The offset tag outranks GPS: it is what the camera knew.
func TestExtractExifPrefersTheOffsetToGPS(t *testing.T) {
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 14:26:42", OffsetTimeOriginal: "+08:00",
		GPSDateStamp: "2026:07:30", GPSTime: [3]float64{1, 0, 0},
	})))
	checkInstant(t, got, utc(2026, 7, 30, 6, 26, 42), "offset")
}

// HEIC carries the same EXIF inside its container. This is the format that
// started arriving as New York time once the embedded-TIFF fallback landed.
func TestExtractExifReadsTheOffsetInsideHEIC(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.HEIC(exiftest.Fields{
		DateTimeOriginal: "2026:09:23 19:24:58", OffsetTimeOriginal: "+08:00",
	})))
	checkInstant(t, got, utc(2026, 9, 23, 11, 24, 58), "offset")
}

// A PNG screenshot's EXIF often has only IFD0 DateTime, paired with
// OffsetTime rather than OffsetTimeOriginal.
func TestExtractExifReadsDateTimeWithOffsetTimeInPNG(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.PNG(exiftest.Fields{
		DateTime: "2026:09:24 16:41:54", OffsetTime: "+08:00",
	})))
	checkInstant(t, got, utc(2026, 9, 24, 8, 41, 54), "offset")
}

func TestExtractExifPNGWithoutZoneGivesTheWallClock(t *testing.T) {
	macInNewYork(t)
	got := ExtractExif(bytes.NewReader(exiftest.PNG(exiftest.Fields{
		DateTime: "2026:09:24 16:41:54",
	})))
	if got.TakenAt != nil {
		t.Errorf("TakenAt = %v, want nil", got.TakenAt)
	}
	if w := wallOf(got.TakenWall); w != "2026-09-24 16:41:54" {
		t.Errorf("TakenWall = %s, want 2026-09-24 16:41:54", w)
	}
}

// OffsetTimeOriginal describes DateTimeOriginal only; it must not be pinned
// onto an IFD0 DateTime, which may be a later edit.
func TestExtractExifDoesNotPairDateTimeWithOffsetTimeOriginal(t *testing.T) {
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTime: "2026:09:24 16:41:54", OffsetTimeOriginal: "+08:00",
	})))
	if got.TakenAt != nil {
		t.Errorf("TakenAt = %v, want nil", got.TakenAt)
	}
}

// A malformed offset is ignored, leaving the wall clock.
func TestExtractExifIgnoresAMalformedOffset(t *testing.T) {
	got := ExtractExif(bytes.NewReader(exiftest.JPEG(exiftest.Fields{
		DateTimeOriginal: "2026:07:30 14:26:42", OffsetTimeOriginal: "   :  ",
	})))
	if got.TakenAt != nil {
		t.Errorf("TakenAt = %v, want nil", got.TakenAt)
	}
	if w := wallOf(got.TakenWall); w != "2026-07-30 14:26:42" {
		t.Errorf("TakenWall = %s", w)
	}
}

func TestWallInReadsTheClockInTheGivenZone(t *testing.T) {
	macInNewYork(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	wall := time.Date(2026, 7, 30, 14, 26, 42, 0, time.UTC)
	if got := WallIn(wall, shanghai); !got.Equal(utc(2026, 7, 30, 6, 26, 42)) {
		t.Errorf("WallIn = %v, want 06:26:42Z", got.UTC())
	}
}

func TestImpliedOffset(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want int // minutes, -1 = rejected
	}{
		{8*time.Hour + 30*time.Second, 480},
		{8*time.Hour - 4*time.Minute, 480},
		{2*time.Hour + 19*time.Minute, 120},
		{8*time.Hour + 30*time.Minute, -1}, // stale fix, +8:30 is no zone in use
		{5*time.Hour + 31*time.Minute, 330},
		{-4 * time.Hour, -240},
		{15 * time.Hour, -1},
	}
	for _, c := range cases {
		loc, ok := impliedOffset(c.d)
		got := -1
		if ok {
			_, off := time.Date(2020, 1, 1, 0, 0, 0, 0, loc).Zone()
			got = off / 60
		}
		if got != c.want {
			t.Errorf("impliedOffset(%v) = %d, want %d", c.d, got, c.want)
		}
	}
}

func TestParseExifOffset(t *testing.T) {
	for s, want := range map[string]int{"+08:00": 480, "-04:00": -240, "+05:45": 345} {
		loc, ok := parseExifOffset(s)
		if !ok {
			t.Fatalf("%s rejected", s)
		}
		if _, off := time.Date(2020, 1, 1, 0, 0, 0, 0, loc).Zone(); off/60 != want {
			t.Errorf("%s = %d", s, off/60)
		}
	}
	for _, s := range []string{"", "   :  ", "+8:00", "+15:00", "08:00"} {
		if _, ok := parseExifOffset(s); ok {
			t.Errorf("%q accepted", s)
		}
	}
}
