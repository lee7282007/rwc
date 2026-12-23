// Package exiftest builds small media files in their real container formats
// (JPEG, PNG, a HEIC-shaped container, MP4) carrying the capture metadata the
// node reads: EXIF date/time, the EXIF 2.31 offset tags, GPS date/time and
// position, and the QuickTime movie header's creation time. It exists for
// tests in several packages and is not used by the node itself.
package exiftest

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"sort"
	"time"
)

// Fields is the metadata to write. Empty strings and nil pointers are left
// out of the file.
type Fields struct {
	DateTime           string // IFD0 DateTime, "2006:01:02 15:04:05"
	OffsetTime         string // pairs with DateTime, "+08:00"
	DateTimeOriginal   string // Exif DateTimeOriginal
	OffsetTimeOriginal string // pairs with DateTimeOriginal

	// GPSDateStamp ("2006:01:02") and GPSTime (hours, minutes, seconds, UTC)
	// are written together when GPSDateStamp is set.
	GPSDateStamp string
	GPSTime      [3]float64

	// Latitude/Longitude in signed degrees, written when both are set.
	Latitude, Longitude *float64

	Width, Height uint32 // PixelXDimension/PixelYDimension when non-zero

	// LensModel is the Exif LensModel tag (0xA434), as an iPhone writes it:
	// "iPhone 15 Pro front TrueDepth camera 2.69mm f/1.9".
	LensModel string
}

const (
	typeASCII    = 2
	typeLong     = 4
	typeRational = 5
)

type entry struct {
	tag   uint16
	typ   uint16
	count uint32
	data  []byte
}

var be = binary.BigEndian

func ascii(tag uint16, s string) entry {
	b := append([]byte(s), 0)
	return entry{tag, typeASCII, uint32(len(b)), b}
}

func long(tag uint16, v uint32) entry {
	b := make([]byte, 4)
	be.PutUint32(b, v)
	return entry{tag, typeLong, 1, b}
}

func rationals(tag uint16, vals ...[2]uint32) entry {
	b := make([]byte, 8*len(vals))
	for i, v := range vals {
		be.PutUint32(b[i*8:], v[0])
		be.PutUint32(b[i*8+4:], v[1])
	}
	return entry{tag, typeRational, uint32(len(vals)), b}
}

// rat writes v as a rational with millisecond precision.
func rat(v float64) [2]uint32 { return [2]uint32{uint32(math.Round(v * 1000)), 1000} }

// dms writes signed degrees as degrees/minutes/seconds rationals.
func dms(deg float64) [][2]uint32 {
	deg = math.Abs(deg)
	d := math.Floor(deg)
	m := math.Floor((deg - d) * 60)
	s := ((deg-d)*60 - m) * 60
	return [][2]uint32{{uint32(d), 1}, {uint32(m), 1}, rat(s)}
}

// TIFF is a big-endian TIFF/EXIF block holding f: IFD0, then the Exif and
// GPS sub-IFDs when they have anything to hold.
func TIFF(f Fields) []byte {
	var ifd0, exifIFD, gpsIFD []entry
	if f.DateTime != "" {
		ifd0 = append(ifd0, ascii(0x0132, f.DateTime))
	}
	if f.DateTimeOriginal != "" {
		exifIFD = append(exifIFD, ascii(0x9003, f.DateTimeOriginal))
	}
	if f.OffsetTime != "" {
		exifIFD = append(exifIFD, ascii(0x9010, f.OffsetTime))
	}
	if f.OffsetTimeOriginal != "" {
		exifIFD = append(exifIFD, ascii(0x9011, f.OffsetTimeOriginal))
	}
	if f.Width != 0 {
		exifIFD = append(exifIFD, long(0xA002, f.Width))
	}
	if f.Height != 0 {
		exifIFD = append(exifIFD, long(0xA003, f.Height))
	}
	if f.LensModel != "" {
		exifIFD = append(exifIFD, ascii(0xA434, f.LensModel))
	}
	if f.Latitude != nil && f.Longitude != nil {
		latRef, lonRef := "N", "E"
		if *f.Latitude < 0 {
			latRef = "S"
		}
		if *f.Longitude < 0 {
			lonRef = "W"
		}
		gpsIFD = append(gpsIFD,
			ascii(0x0001, latRef), rationals(0x0002, dms(*f.Latitude)...),
			ascii(0x0003, lonRef), rationals(0x0004, dms(*f.Longitude)...))
	}
	if f.GPSDateStamp != "" {
		gpsIFD = append(gpsIFD,
			rationals(0x0007, rat(f.GPSTime[0]), rat(f.GPSTime[1]), rat(f.GPSTime[2])),
			ascii(0x001D, f.GPSDateStamp))
	}

	ifdSize := func(es []entry) uint32 { return uint32(2 + 12*len(es) + 4) }
	// Pointer entries hold placeholder offsets until the layout is known;
	// their count is all the layout depends on.
	if len(exifIFD) > 0 {
		ifd0 = append(ifd0, long(0x8769, 0))
	}
	if len(gpsIFD) > 0 {
		ifd0 = append(ifd0, long(0x8825, 0))
	}
	off := uint32(8)
	ifd0Off := off
	off += ifdSize(ifd0)
	exifOff := off
	if len(exifIFD) > 0 {
		off += ifdSize(exifIFD)
	}
	gpsOff := off
	if len(gpsIFD) > 0 {
		off += ifdSize(gpsIFD)
	}
	for i := range ifd0 {
		switch ifd0[i].tag {
		case 0x8769:
			be.PutUint32(ifd0[i].data, exifOff)
		case 0x8825:
			be.PutUint32(ifd0[i].data, gpsOff)
		}
	}

	out := make([]byte, off)
	copy(out, []byte{'M', 'M', 0, 42})
	be.PutUint32(out[4:], ifd0Off)
	var extra bytes.Buffer
	dataOff := off
	writeIFD := func(at uint32, es []entry) {
		sort.Slice(es, func(i, j int) bool { return es[i].tag < es[j].tag })
		be.PutUint16(out[at:], uint16(len(es)))
		p := at + 2
		for _, e := range es {
			be.PutUint16(out[p:], e.tag)
			be.PutUint16(out[p+2:], e.typ)
			be.PutUint32(out[p+4:], e.count)
			if len(e.data) <= 4 {
				copy(out[p+8:], e.data)
			} else {
				be.PutUint32(out[p+8:], dataOff+uint32(extra.Len()))
				extra.Write(e.data)
				if extra.Len()%2 == 1 {
					extra.WriteByte(0) // values start on a word boundary
				}
			}
			p += 12
		}
		be.PutUint32(out[p:], 0) // no next IFD
	}
	writeIFD(ifd0Off, ifd0)
	if len(exifIFD) > 0 {
		writeIFD(exifOff, exifIFD)
	}
	if len(gpsIFD) > 0 {
		writeIFD(gpsOff, gpsIFD)
	}
	return append(out, extra.Bytes()...)
}

func smallImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 90, A: 255})
		}
	}
	return img
}

// JPEG is a decodable 8×8 JPEG with f in an APP1 Exif segment, the way a
// camera writes it.
func JPEG(f Fields) []byte {
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, smallImage(), nil); err != nil {
		panic(err)
	}
	payload := append([]byte("Exif\x00\x00"), TIFF(f)...)
	var out bytes.Buffer
	out.Write(enc.Bytes()[:2]) // SOI
	out.Write([]byte{0xFF, 0xE1})
	var n [2]byte
	be.PutUint16(n[:], uint16(len(payload)+2))
	out.Write(n[:])
	out.Write(payload)
	out.Write(enc.Bytes()[2:])
	return out.Bytes()
}

// PNG is a decodable 8×8 PNG with f in an eXIf chunk, as screenshots and
// edited images carry it.
func PNG(f Fields) []byte {
	var enc bytes.Buffer
	if err := png.Encode(&enc, smallImage()); err != nil {
		panic(err)
	}
	b := enc.Bytes()
	const ihdrEnd = 8 + 8 + 13 + 4 // signature, IHDR header, data, CRC
	data := TIFF(f)
	var chunk bytes.Buffer
	var n [4]byte
	be.PutUint32(n[:], uint32(len(data)))
	chunk.Write(n[:])
	chunk.WriteString("eXIf")
	chunk.Write(data)
	be.PutUint32(n[:], crc32.ChecksumIEEE(append([]byte("eXIf"), data...)))
	chunk.Write(n[:])

	var out bytes.Buffer
	out.Write(b[:ihdrEnd])
	out.Write(chunk.Bytes())
	out.Write(b[ihdrEnd:])
	return out.Bytes()
}

// HEIC is shaped like an iPhone HEIC as far as the EXIF reader is concerned:
// an ftyp box, other boxes, then the "Exif\0\0"-prefixed TIFF block inside
// the container rather than at byte zero.
func HEIC(f Fields) []byte {
	var buf bytes.Buffer
	buf.Write([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00heicmif1"))
	buf.Write(bytes.Repeat([]byte{0x11}, 3000)) // meta/iinf/iloc boxes
	buf.Write([]byte("\x00\x00\x00\x06Exif\x00\x00"))
	buf.Write(TIFF(f))
	buf.Write(bytes.Repeat([]byte{0x22}, 512)) // image data
	return buf.Bytes()
}

// quickTimeEpoch is where mvhd creation times count from.
var quickTimeEpoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)

func box(typ string, payload ...[]byte) []byte {
	var body bytes.Buffer
	for _, p := range payload {
		body.Write(p)
	}
	out := make([]byte, 8, 8+body.Len())
	be.PutUint32(out, uint32(8+body.Len()))
	copy(out[4:], typ)
	return append(out, body.Bytes()...)
}

// MP4 is an MP4 whose movie header (mvhd, version 0) records created as its
// creation time, with the media data box first and the movie box after it,
// as cameras write them. A zero created writes 0, "unknown".
func MP4(created time.Time) []byte {
	return mp4(created, 0)
}

// MP4V1 is MP4 with a version 1 (64-bit) movie header.
func MP4V1(created time.Time) []byte {
	return mp4(created, 1)
}

func mp4(created time.Time, version byte) []byte {
	var secs uint64
	if !created.IsZero() {
		secs = uint64(created.Sub(quickTimeEpoch) / time.Second)
	}
	var mvhd []byte
	if version == 1 {
		mvhd = make([]byte, 4+8+8+4+8+80)
		mvhd[0] = 1
		be.PutUint64(mvhd[4:], secs)  // creation
		be.PutUint64(mvhd[12:], secs) // modification
		be.PutUint32(mvhd[20:], 600)  // timescale
	} else {
		mvhd = make([]byte, 4+4+4+4+4+80)
		be.PutUint32(mvhd[4:], uint32(secs))
		be.PutUint32(mvhd[8:], uint32(secs))
		be.PutUint32(mvhd[12:], 600)
	}
	return append(append(
		box("ftyp", []byte("mp42\x00\x00\x00\x00mp42isom")),
		box("mdat", bytes.Repeat([]byte{0x33}, 256))...),
		box("moov", box("mvhd", mvhd), box("trak", bytes.Repeat([]byte{0}, 16)))...)
}
