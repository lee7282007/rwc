package util

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	"github.com/rwcarlsen/goexif/exif"
	"github.com/rwcarlsen/goexif/tiff"
)

// goexif drops tags it has no name for, and it has none for the EXIF 2.31
// offset tags that iPhones write, so they are loaded from the Exif sub-IFD
// here. Its own DateTime() reads every clock as time.Local, which on a node
// whose Mac runs New York time turned Beijing photos 12 hours late.
const (
	offsetTime         exif.FieldName = "OffsetTime"         // pairs with DateTime
	offsetTimeOriginal exif.FieldName = "OffsetTimeOriginal" // pairs with DateTimeOriginal
)

var offsetFields = map[uint16]exif.FieldName{0x9010: offsetTime, 0x9011: offsetTimeOriginal}

// exifClockLayout is how EXIF writes a date and time.
const exifClockLayout = "2006:01:02 15:04:05"

// Where a capture instant's zone came from (ExifData.ZoneSource).
const (
	ZoneFromOffset    = "offset"    // OffsetTimeOriginal / OffsetTime
	ZoneFromMakerNote = "makernote" // Canon TimeInfo
	ZoneFromGPSTime   = "gps-time"  // wall clock minus the GPS UTC time
)

func loadOffsetTags(x *exif.Exif) {
	tag, err := x.Get(exif.ExifIFDPointer)
	if err != nil {
		return
	}
	off, err := tag.Int64(0)
	if err != nil {
		return
	}
	r := bytes.NewReader(x.Raw)
	if _, err := r.Seek(off, 0); err != nil {
		return
	}
	if d, _, err := tiff.DecodeDir(r, x.Tiff.Order); err == nil {
		x.LoadTags(d, offsetFields, false)
	}
}

func exifString(x *exif.Exif, name exif.FieldName) string {
	t, err := x.Get(name)
	if err != nil || t.Format() != tiff.StringVal {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(t.Val), "\x00"))
}

// parseExifOffset reads an EXIF offset tag: "+08:00", "-04:00".
func parseExifOffset(s string) (*time.Location, bool) {
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return nil, false
	}
	h, e1 := strconv.Atoi(s[1:3])
	m, e2 := strconv.Atoi(s[4:6])
	if e1 != nil || e2 != nil || h > 14 || m > 59 {
		return nil, false
	}
	sec := h*3600 + m*60
	if s[0] == '-' {
		sec = -sec
	}
	return time.FixedZone(s, sec), true
}

// gpsUTC is the GPS fix time, which EXIF records in UTC.
func gpsUTC(x *exif.Exif) (time.Time, bool) {
	ds := exifString(x, exif.GPSDateStamp)
	tt, err := x.Get(exif.GPSTimeStamp)
	if ds == "" || err != nil || tt.Count < 3 {
		return time.Time{}, false
	}
	day, err := time.Parse("2006:01:02", ds)
	if err != nil {
		return time.Time{}, false
	}
	var secs float64
	for i, unit := range []float64{3600, 60, 1} {
		n, d, err := tt.Rat2(i)
		if err != nil || d == 0 {
			return time.Time{}, false
		}
		secs += float64(n) / float64(d) * unit
	}
	return day.Add(time.Duration(secs * float64(time.Second))), true
}

// oddOffsets are the UTC offsets in use that are not whole hours, in minutes.
var oddOffsets = map[int]bool{-570: true, -210: true, 210: true, 270: true, 330: true, 345: true, 390: true, 525: true, 570: true, 630: true, 765: true}

// impliedOffset turns "wall clock minus GPS UTC" into a UTC offset. GPS
// timestamps can lag the shutter by minutes, so whole hours get ±20 min and
// the half/quarter-hour zones ±5 min; anything else is not trusted.
func impliedOffset(d time.Duration) (*time.Location, bool) {
	q := d.Round(time.Hour)
	if (d - q).Abs() > 20*time.Minute {
		q = d.Round(15 * time.Minute)
		if (d-q).Abs() > 5*time.Minute || !oddOffsets[int(q.Minutes())] {
			return nil, false
		}
	}
	if q < -12*time.Hour || q > 14*time.Hour {
		return nil, false
	}
	return time.FixedZone("", int(q.Seconds())), true
}

// WallIn reads a zone-less wall clock (its fields, whatever zone it is
// carried in) as a time in loc.
func WallIn(wall time.Time, loc *time.Location) time.Time {
	return time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), loc)
}

// captureTime fills TakenWall whenever the file has a clock reading, and
// TakenAt only when the file itself pins the zone. It never uses time.Local.
func captureTime(x *exif.Exif, data *ExifData) {
	loadOffsetTags(x)
	wallStr, offStr := exifString(x, exif.DateTimeOriginal), exifString(x, offsetTimeOriginal)
	if wallStr == "" {
		wallStr, offStr = exifString(x, exif.DateTime), exifString(x, offsetTime)
	}
	wall, err := time.ParseInLocation(exifClockLayout, wallStr, time.UTC)
	if err != nil {
		return
	}
	data.TakenWall = &wall
	var loc *time.Location
	if l, ok := parseExifOffset(offStr); ok {
		loc, data.ZoneSource = l, ZoneFromOffset
	} else if l, _ := x.TimeZone(); l != nil {
		loc, data.ZoneSource = l, ZoneFromMakerNote
	} else if g, ok := gpsUTC(x); ok {
		if l, ok := impliedOffset(wall.Sub(g)); ok {
			loc, data.ZoneSource = l, ZoneFromGPSTime
		}
	}
	if loc != nil {
		t := WallIn(wall, loc).UTC()
		data.TakenAt = &t
	}
}
