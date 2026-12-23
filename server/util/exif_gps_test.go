package util

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// buildTiffWithGPS produces a minimal big-endian TIFF/EXIF block carrying only
// a GPS IFD, so the tests don't need real photos on disk.
func buildTiffWithGPS(latRef, lonRef byte, lat, lon [3][2]uint32) []byte {
	const (
		gpsIFDOff = 26
		latOff    = 80
		lonOff    = 104
	)
	b := make([]byte, 128)
	be := binary.BigEndian

	copy(b[0:], []byte{'M', 'M', 0, 42})
	be.PutUint32(b[4:], 8) // IFD0 at 8

	be.PutUint16(b[8:], 1)          // one entry
	be.PutUint16(b[10:], 0x8825)    // GPSInfoIFDPointer
	be.PutUint16(b[12:], 4)         // LONG
	be.PutUint32(b[14:], 1)         // count
	be.PutUint32(b[18:], gpsIFDOff) // -> GPS IFD
	be.PutUint32(b[22:], 0)         // no next IFD

	be.PutUint16(b[gpsIFDOff:], 4) // four GPS entries
	e := gpsIFDOff + 2

	putEntry := func(off int, tag, typ uint16, count uint32, write func(dst []byte)) {
		be.PutUint16(b[off:], tag)
		be.PutUint16(b[off+2:], typ)
		be.PutUint32(b[off+4:], count)
		write(b[off+8:])
	}
	putEntry(e, 0x0001, 2, 2, func(d []byte) { d[0] = latRef }) // GPSLatitudeRef
	putEntry(e+12, 0x0002, 5, 3, func(d []byte) { be.PutUint32(d, latOff) })
	putEntry(e+24, 0x0003, 2, 2, func(d []byte) { d[0] = lonRef }) // GPSLongitudeRef
	putEntry(e+36, 0x0004, 5, 3, func(d []byte) { be.PutUint32(d, lonOff) })
	be.PutUint32(b[e+48:], 0) // no next IFD

	for i := 0; i < 3; i++ {
		be.PutUint32(b[latOff+i*8:], lat[i][0])
		be.PutUint32(b[latOff+i*8+4:], lat[i][1])
		be.PutUint32(b[lonOff+i*8:], lon[i][0])
		be.PutUint32(b[lonOff+i*8+4:], lon[i][1])
	}
	return b
}

// beijing ≈ 39°54'37.1"N 116°24'26.6"E
func beijingGPS() ([3][2]uint32, [3][2]uint32) {
	lat := [3][2]uint32{{39, 1}, {54, 1}, {371, 10}}
	lon := [3][2]uint32{{116, 1}, {24, 1}, {266, 10}}
	return lat, lon
}

func closeTo(got, want float64) bool { return math.Abs(got-want) < 0.001 }

func TestExtractExifReadsGPSFromTiff(t *testing.T) {
	lat, lon := beijingGPS()
	data := buildTiffWithGPS('N', 'E', lat, lon)

	got := ExtractExif(bytes.NewReader(data))
	if got.Latitude == nil || got.Longitude == nil {
		t.Fatalf("GPS not extracted: lat=%v lon=%v", got.Latitude, got.Longitude)
	}
	if !closeTo(*got.Latitude, 39.9103) {
		t.Errorf("Latitude = %v, want ≈39.9103", *got.Latitude)
	}
	if !closeTo(*got.Longitude, 116.4074) {
		t.Errorf("Longitude = %v, want ≈116.4074", *got.Longitude)
	}
}

// HEIC wraps the same TIFF block inside its container, so the extractor has to
// find it rather than expecting it at byte zero. This is the case that matters
// most here: HEIC is the single largest format in the library.
func TestExtractExifFindsGPSInsideContainer(t *testing.T) {
	lat, lon := beijingGPS()
	tiff := buildTiffWithGPS('N', 'E', lat, lon)

	var buf bytes.Buffer
	buf.Write([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00heicmif1"))
	buf.Write(bytes.Repeat([]byte{0x11}, 3000)) // container boxes
	buf.Write([]byte("Exif\x00\x00"))
	buf.Write(tiff)

	got := ExtractExif(bytes.NewReader(buf.Bytes()))
	if got.Latitude == nil || got.Longitude == nil {
		t.Fatalf("GPS not found inside container: lat=%v lon=%v", got.Latitude, got.Longitude)
	}
	if !closeTo(*got.Latitude, 39.9103) || !closeTo(*got.Longitude, 116.4074) {
		t.Errorf("got %v,%v want ≈39.9103,116.4074", *got.Latitude, *got.Longitude)
	}
}

// Southern/western hemispheres must come back negative.
func TestExtractExifHandlesSouthWest(t *testing.T) {
	lat := [3][2]uint32{{33, 1}, {51, 1}, {0, 1}}  // 33°51'S
	lon := [3][2]uint32{{151, 1}, {12, 1}, {0, 1}} // 151°12'W
	got := ExtractExif(bytes.NewReader(buildTiffWithGPS('S', 'W', lat, lon)))
	if got.Latitude == nil || got.Longitude == nil {
		t.Fatal("GPS not extracted")
	}
	if !closeTo(*got.Latitude, -33.85) {
		t.Errorf("Latitude = %v, want ≈-33.85", *got.Latitude)
	}
	if !closeTo(*got.Longitude, -151.2) {
		t.Errorf("Longitude = %v, want ≈-151.2", *got.Longitude)
	}
}

func TestExtractExifNoGPSLeavesNil(t *testing.T) {
	// A file with no EXIF at all (e.g. a screenshot) must not invent a location.
	got := ExtractExif(bytes.NewReader(bytes.Repeat([]byte{0x42}, 4096)))
	if got.Latitude != nil || got.Longitude != nil {
		t.Errorf("expected nil GPS, got %v,%v", got.Latitude, got.Longitude)
	}
}

// 0,0 is the null island: real EXIF writes it when the fix failed, so it must
// be rejected rather than pinning thousands of photos off the coast of Africa.
func TestExtractExifRejectsNullIsland(t *testing.T) {
	zero := [3][2]uint32{{0, 1}, {0, 1}, {0, 1}}
	got := ExtractExif(bytes.NewReader(buildTiffWithGPS('N', 'E', zero, zero)))
	if got.Latitude != nil || got.Longitude != nil {
		t.Errorf("expected 0,0 to be rejected, got %v,%v", got.Latitude, got.Longitude)
	}
}

func TestExtractExifRejectsOutOfRange(t *testing.T) {
	bad := [3][2]uint32{{200, 1}, {0, 1}, {0, 1}} // 200° is impossible
	got := ExtractExif(bytes.NewReader(buildTiffWithGPS('N', 'E', bad, bad)))
	if got.Latitude != nil || got.Longitude != nil {
		t.Errorf("expected out-of-range to be rejected, got %v,%v", got.Latitude, got.Longitude)
	}
}
