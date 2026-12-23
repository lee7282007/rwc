package util

import (
	"bytes"
	"io"
	"math"
	"time"

	"github.com/rwcarlsen/goexif/exif"
)

// exifScanLimit caps how much of a file is read looking for the EXIF block.
// HEIC keeps its metadata near the front, so this is generous.
const exifScanLimit = 1 << 20 // 1 MiB

type ExifData struct {
	// TakenAt is the capture instant, in UTC, set only when the file pins the
	// zone its clock was in (ZoneSource says how). TakenWall is that clock
	// reading itself, set whenever the file has one: the fields of a time
	// carried in UTC, its zone unknown. Callers read it in the owner's home
	// zone with WallIn.
	TakenAt    *time.Time
	TakenWall  *time.Time
	ZoneSource string
	Width      int
	Height     int
	// Latitude/Longitude are nil unless the file carries a usable GPS fix.
	Latitude  *float64
	Longitude *float64
	// LensModel is the EXIF LensModel tag (0xA434), trimmed; "" when absent.
	// iPhone front shots carry "... front camera ..." or "... front TrueDepth camera ...".
	LensModel string
}

// tiffHeaders are the byte-order marks that begin a TIFF/EXIF block.
var tiffHeaders = [][]byte{
	{'M', 'M', 0x00, 0x2a}, // big endian
	{'I', 'I', 0x2a, 0x00}, // little endian
}

// ExtractExif reads capture time, dimensions and GPS from an image.
//
// It first tries a plain decode, which covers JPEG. HEIC — the most common
// format coming off an iPhone — wraps the very same TIFF/EXIF block inside its
// container, where a plain decode fails, so this falls back to locating the
// TIFF header in the leading bytes and decoding from there.
func ExtractExif(r io.Reader) *ExifData {
	head, err := io.ReadAll(io.LimitReader(r, exifScanLimit))
	if err != nil && len(head) == 0 {
		return &ExifData{}
	}

	x, err := exif.Decode(bytes.NewReader(head))
	if err != nil {
		x = decodeEmbeddedTiff(head)
	}
	if x == nil {
		return &ExifData{}
	}

	data := &ExifData{}

	captureTime(x, data)
	if w, err := x.Get(exif.PixelXDimension); err == nil {
		if v, err := w.Int(0); err == nil {
			data.Width = v
		}
	}
	if h, err := x.Get(exif.PixelYDimension); err == nil {
		if v, err := h.Int(0); err == nil {
			data.Height = v
		}
	}
	if lat, lon, err := x.LatLong(); err == nil && usableFix(lat, lon) {
		data.Latitude, data.Longitude = &lat, &lon
	}
	data.LensModel = exifString(x, exif.LensModel)

	return data
}

// decodeEmbeddedTiff finds a TIFF/EXIF block inside a container format (HEIC,
// HEIF) and decodes from it. Returns nil when no usable block is present.
func decodeEmbeddedTiff(head []byte) *exif.Exif {
	for _, marker := range tiffHeaders {
		for off := 0; ; {
			i := bytes.Index(head[off:], marker)
			if i < 0 {
				break
			}
			start := off + i
			if x, err := exif.Decode(bytes.NewReader(head[start:])); err == nil {
				return x
			}
			// A byte run can match the marker by chance; keep looking.
			off = start + 1
			if off >= len(head) {
				break
			}
		}
	}
	return nil
}

// usableFix rejects coordinates that are present but meaningless: out-of-range
// values, NaN, and exactly 0,0 — which cameras write when the fix failed and
// which would otherwise drop photos into the Gulf of Guinea.
func usableFix(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.IsInf(lat, 0) || math.IsInf(lon, 0) {
		return false
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return false
	}
	return lat != 0 || lon != 0
}
