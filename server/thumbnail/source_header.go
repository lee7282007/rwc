package thumbnail

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
)

// SourceHeader is what an original's leading bytes say about the image the
// thumbnail pipeline makes from it, read without decoding any pixels.
type SourceHeader struct {
	Width, Height int // stored pixel size, before Orientation is applied
	// Orientation is the EXIF orientation (1–8) that Load applies:
	// a JPEG's own tag, read the way imaging reads it; a HEIF image's
	// irot/imir properties, which sips writes into its JPEG as that tag;
	// 1 for every other format, whose tag the pipeline never applies.
	Orientation int
}

// Oriented is the size of the upright image: orientations 5–8 turn it a
// quarter turn, so they swap width and height.
func (h SourceHeader) Oriented() (w, ht int) {
	if h.Orientation >= 5 && h.Orientation <= 8 {
		return h.Height, h.Width
	}
	return h.Width, h.Height
}

// heifMetaLimit bounds the HEIF meta box read into memory. An iPhone
// photo's is a few kilobytes.
const heifMetaLimit = 8 << 20

// readSourceHeader reads an original's header: its stored size and the
// orientation the pipeline applies. Only the leading bytes are read (for a
// HEIF file whose meta box follows its media data, that box too).
func readSourceHeader(r io.ReaderAt) (SourceHeader, error) {
	var head [12]byte
	n, _ := r.ReadAt(head[:], 0)
	switch {
	case n >= 2 && head[0] == 0xFF && head[1] == 0xD8:
		return readJPEGHeader(r)
	case n >= 12 && string(head[4:8]) == "ftyp":
		return readHEIFHeader(r)
	}
	cfg, _, err := image.DecodeConfig(stream(r))
	if err != nil {
		return SourceHeader{}, fmt.Errorf("image header: %w", err)
	}
	return SourceHeader{Width: cfg.Width, Height: cfg.Height, Orientation: 1}, nil
}

func stream(r io.ReaderAt) *bufio.Reader {
	return bufio.NewReaderSize(io.NewSectionReader(r, 0, math.MaxInt64), 16<<10)
}

func readJPEGHeader(r io.ReaderAt) (SourceHeader, error) {
	cfg, err := jpeg.DecodeConfig(stream(r))
	if err != nil {
		return SourceHeader{}, fmt.Errorf("jpeg header: %w", err)
	}
	o := jpegOrientation(stream(r))
	if o == 0 {
		o = 1
	}
	return SourceHeader{Width: cfg.Width, Height: cfg.Height, Orientation: o}, nil
}

// jpegOrientation is the EXIF orientation imaging.AutoOrientation applies to
// a JPEG, found the way imaging finds it: in IFD0 of the first APP1 segment,
// which must be an Exif one. 0 when there is none or it is unreadable.
func jpegOrientation(r io.Reader) int {
	var u16 [2]byte
	read16 := func(order binary.ByteOrder) (uint16, bool) {
		if _, err := io.ReadFull(r, u16[:]); err != nil {
			return 0, false
		}
		return order.Uint16(u16[:]), true
	}
	skip := func(n int64) bool {
		_, err := io.CopyN(io.Discard, r, n)
		return err == nil
	}
	if soi, ok := read16(binary.BigEndian); !ok || soi != 0xFFD8 {
		return 0
	}
	for {
		marker, ok1 := read16(binary.BigEndian)
		size, ok2 := read16(binary.BigEndian)
		if !ok1 || !ok2 || marker>>8 != 0xFF {
			return 0
		}
		if marker == 0xFFE1 {
			break
		}
		if size < 2 || !skip(int64(size)-2) {
			return 0
		}
	}
	var exifHead [6]byte
	if _, err := io.ReadFull(r, exifHead[:]); err != nil || string(exifHead[:4]) != "Exif" {
		return 0
	}
	var order binary.ByteOrder
	switch bo, _ := read16(binary.BigEndian); bo {
	case 0x4D4D:
		order = binary.BigEndian
	case 0x4949:
		order = binary.LittleEndian
	default:
		return 0
	}
	if !skip(2) {
		return 0
	}
	var u32 [4]byte
	if _, err := io.ReadFull(r, u32[:]); err != nil {
		return 0
	}
	offset := order.Uint32(u32[:])
	if offset < 8 || !skip(int64(offset)-8) {
		return 0
	}
	count, ok := read16(order)
	if !ok {
		return 0
	}
	for i := 0; i < int(count); i++ {
		tag, ok := read16(order)
		if !ok {
			return 0
		}
		if tag != 0x0112 {
			if !skip(10) {
				return 0
			}
			continue
		}
		if !skip(6) {
			return 0
		}
		v, ok := read16(order)
		if !ok || v < 1 || v > 8 {
			return 0
		}
		return int(v)
	}
	return 0
}

var errNoHEIFMeta = errors.New("heif: no meta box")

// readHEIFHeader finds the top-level meta box and reads the primary item's
// size (ispe) and transforms (irot, imir) from it.
func readHEIFHeader(r io.ReaderAt) (SourceHeader, error) {
	var off int64
	for i := 0; i < 256; i++ {
		size, hdr, typ, err := boxHeaderAt(r, off)
		if err != nil {
			return SourceHeader{}, errNoHEIFMeta
		}
		if typ == "meta" {
			if size == 0 || size-hdr > heifMetaLimit {
				return SourceHeader{}, fmt.Errorf("heif: meta box of %d bytes", size)
			}
			buf := make([]byte, size-hdr)
			if _, err := r.ReadAt(buf, off+hdr); err != nil {
				return SourceHeader{}, fmt.Errorf("heif: read meta: %w", err)
			}
			return parseHEIFMeta(buf)
		}
		if size == 0 { // the last box, to the end of the file
			break
		}
		off += size
	}
	return SourceHeader{}, errNoHEIFMeta
}

// boxHeaderAt reads the ISO BMFF box header at off: the box's whole size (0
// = to the end of the file), the header's length and the box type.
func boxHeaderAt(r io.ReaderAt, off int64) (size, hdr int64, typ string, err error) {
	var b [16]byte
	n, err := r.ReadAt(b[:], off)
	if n < 8 {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return 0, 0, "", err
	}
	size, hdr, typ = int64(binary.BigEndian.Uint32(b[:4])), 8, string(b[4:8])
	if size == 1 {
		if n < 16 {
			return 0, 0, "", io.ErrUnexpectedEOF
		}
		size, hdr = int64(binary.BigEndian.Uint64(b[8:16])), 16
	}
	if size != 0 && size < hdr {
		return 0, 0, "", fmt.Errorf("heif: bad %q box size %d", typ, size)
	}
	return size, hdr, typ, nil
}

// eachBox calls fn for each box laid end to end in buf.
func eachBox(buf []byte, fn func(typ string, payload []byte) error) error {
	for len(buf) >= 8 {
		size, hdr, typ := uint64(binary.BigEndian.Uint32(buf[:4])), uint64(8), string(buf[4:8])
		if size == 1 {
			if len(buf) < 16 {
				return io.ErrUnexpectedEOF
			}
			size, hdr = binary.BigEndian.Uint64(buf[8:16]), 16
		}
		if size == 0 {
			size = uint64(len(buf))
		}
		if size < hdr || size > uint64(len(buf)) {
			return fmt.Errorf("heif: bad %q box size %d", typ, size)
		}
		if err := fn(typ, buf[hdr:size]); err != nil {
			return err
		}
		buf = buf[size:]
	}
	return nil
}

// heifProperty is one ipco entry.
type heifProperty struct {
	typ     string
	payload []byte
}

// parseHEIFMeta reads the meta box's payload (a full box: version and flags
// first): the primary item (pitm), the properties (ipco) and which item has
// which (ipma).
func parseHEIFMeta(meta []byte) (SourceHeader, error) {
	if len(meta) < 4 {
		return SourceHeader{}, io.ErrUnexpectedEOF
	}
	primary, havePrimary := uint32(0), false
	var props []heifProperty
	assoc := map[uint32][]int{} // item id -> 1-based ipco indices, in order
	err := eachBox(meta[4:], func(typ string, p []byte) error {
		switch typ {
		case "pitm":
			if len(p) < 6 {
				return io.ErrUnexpectedEOF
			}
			if p[0] == 0 {
				primary = uint32(binary.BigEndian.Uint16(p[4:6]))
			} else {
				if len(p) < 8 {
					return io.ErrUnexpectedEOF
				}
				primary = binary.BigEndian.Uint32(p[4:8])
			}
			havePrimary = true
		case "iprp":
			return eachBox(p, func(typ string, p []byte) error {
				switch typ {
				case "ipco":
					return eachBox(p, func(typ string, p []byte) error {
						props = append(props, heifProperty{typ, p})
						return nil
					})
				case "ipma":
					return parseIPMA(p, assoc)
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return SourceHeader{}, err
	}
	if !havePrimary {
		return SourceHeader{}, errors.New("heif: no primary item")
	}
	h := SourceHeader{}
	m := identity
	for _, index := range assoc[primary] {
		if index < 1 || index > len(props) {
			continue
		}
		p := props[index-1]
		switch p.typ {
		case "ispe":
			if h.Width == 0 && len(p.payload) >= 12 {
				h.Width = int(binary.BigEndian.Uint32(p.payload[4:8]))
				h.Height = int(binary.BigEndian.Uint32(p.payload[8:12]))
			}
		case "irot":
			if len(p.payload) >= 1 {
				for range p.payload[0] & 3 {
					m = rotateCCW.after(m)
				}
			}
		case "imir":
			if len(p.payload) >= 1 {
				if p.payload[0]&1 == 0 {
					m = mirrorLeftRight.after(m)
				} else {
					m = mirrorTopBottom.after(m)
				}
			}
		}
	}
	if h.Width == 0 || h.Height == 0 {
		return SourceHeader{}, errors.New("heif: primary item has no size")
	}
	h.Orientation = m.exif()
	return h, nil
}

// parseIPMA adds an ipma box's associations to assoc.
func parseIPMA(p []byte, assoc map[uint32][]int) error {
	if len(p) < 8 {
		return io.ErrUnexpectedEOF
	}
	version, wideIndex := p[0], p[3]&1 == 1
	count := binary.BigEndian.Uint32(p[4:8])
	p = p[8:]
	for range count {
		var item uint32
		if version < 1 {
			if len(p) < 2 {
				return io.ErrUnexpectedEOF
			}
			item, p = uint32(binary.BigEndian.Uint16(p)), p[2:]
		} else {
			if len(p) < 4 {
				return io.ErrUnexpectedEOF
			}
			item, p = binary.BigEndian.Uint32(p), p[4:]
		}
		if len(p) < 1 {
			return io.ErrUnexpectedEOF
		}
		n := int(p[0])
		p = p[1:]
		for range n {
			var index int
			if wideIndex {
				if len(p) < 2 {
					return io.ErrUnexpectedEOF
				}
				index, p = int(binary.BigEndian.Uint16(p)&0x7FFF), p[2:]
			} else {
				if len(p) < 1 {
					return io.ErrUnexpectedEOF
				}
				index, p = int(p[0]&0x7F), p[1:]
			}
			assoc[item] = append(assoc[item], index)
		}
	}
	return nil
}

// transform is a 2x2 integer matrix taking stored pixel directions (x right,
// y down) to displayed ones: one of the eight EXIF orientations.
type transform [4]int

var (
	identity        = transform{1, 0, 0, 1}
	rotateCCW       = transform{0, 1, -1, 0} // a quarter turn anticlockwise on screen (EXIF 8)
	mirrorLeftRight = transform{-1, 0, 0, 1} // about a vertical axis (EXIF 2)
	mirrorTopBottom = transform{1, 0, 0, -1} // about a horizontal axis (EXIF 4)
)

// after is t applied after u.
func (t transform) after(u transform) transform {
	return transform{
		t[0]*u[0] + t[1]*u[2], t[0]*u[1] + t[1]*u[3],
		t[2]*u[0] + t[3]*u[2], t[2]*u[1] + t[3]*u[3],
	}
}

// exifOrientations lists each EXIF orientation's transform, by value-1.
var exifOrientations = [8]transform{
	{1, 0, 0, 1},   // 1 as stored
	{-1, 0, 0, 1},  // 2 mirrored left-right
	{-1, 0, 0, -1}, // 3 half turn
	{1, 0, 0, -1},  // 4 mirrored top-bottom
	{0, 1, 1, 0},   // 5 transpose
	{0, -1, 1, 0},  // 6 a quarter turn clockwise
	{0, -1, -1, 0}, // 7 transverse
	{0, 1, -1, 0},  // 8 a quarter turn anticlockwise
}

func (t transform) exif() int {
	for i, e := range exifOrientations {
		if e == t {
			return i + 1
		}
	}
	return 1
}
