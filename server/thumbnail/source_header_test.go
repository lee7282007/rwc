package thumbnail

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// readHeaderFile runs readSourceHeader on a file.
func readHeaderFile(t *testing.T, path string) SourceHeader {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer f.Close()
	h, err := readSourceHeader(f)
	if err != nil {
		t.Fatalf("readSourceHeader() error = %v", err)
	}
	return h
}

// A JPEG's header gives its stored size and the EXIF orientation the
// pipeline applies; the oriented size swaps width and height for 5–8.
func TestReadSourceHeaderJPEG(t *testing.T) {
	for _, o := range []int{1, 2, 3, 4, 5, 6, 7, 8} {
		path := filepath.Join(t.TempDir(), "o.jpg")
		writeJPEGWithOrientation(t, path, 40, 20, o)
		h := readHeaderFile(t, path)
		if h.Width != 40 || h.Height != 20 || h.Orientation != o {
			t.Errorf("tag %d: header = %+v, want 40x20 orientation %d", o, h, o)
		}
		w, ht := h.Oriented()
		if swap := o >= 5; (swap && (w != 20 || ht != 40)) || (!swap && (w != 40 || ht != 20)) {
			t.Errorf("tag %d: oriented = %dx%d", o, w, ht)
		}
	}
}

// No EXIF block means no transform: orientation 1.
func TestReadSourceHeaderJPEGWithoutExif(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.jpg")
	writePlainJPEG(t, path, 30, 50)
	h := readHeaderFile(t, path)
	if h.Width != 30 || h.Height != 50 || h.Orientation != 1 {
		t.Errorf("header = %+v, want 30x50 orientation 1", h)
	}
}

// The pipeline applies EXIF orientation to JPEG data only (imaging reads it
// from the JPEG APP1 segment), so a PNG is always orientation 1.
func TestReadSourceHeaderPNG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 12, 7))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	h := readHeaderFile(t, path)
	if h.Orientation != 1 {
		t.Errorf("header = %+v, want orientation 1", h)
	}
}

// A HEIF image's orientation is its primary item's irot (anticlockwise
// quarter turns) then imir; sips writes it into its JPEG as the EXIF tag,
// which the pipeline then applies.
func TestReadSourceHeaderHEIF(t *testing.T) {
	cases := []struct {
		name string
		heif heifSpec
		want int
	}{
		{"no transform", heifSpec{w: 4032, h: 3024, irot: -1, imir: -1}, 1},
		{"irot 0", heifSpec{w: 4032, h: 3024, irot: 0, imir: -1}, 1},
		{"portrait (irot 3)", heifSpec{w: 4032, h: 3024, irot: 3, imir: -1}, 6},
		{"upside down (irot 2)", heifSpec{w: 4032, h: 3024, irot: 2, imir: -1}, 3},
		{"irot 1", heifSpec{w: 4032, h: 3024, irot: 1, imir: -1}, 8},
		{"mirror left-right", heifSpec{w: 4032, h: 3024, irot: -1, imir: 0}, 2},
		{"mirror top-bottom", heifSpec{w: 4032, h: 3024, irot: -1, imir: 1}, 4},
		{"irot 3 + mirror left-right", heifSpec{w: 4032, h: 3024, irot: 3, imir: 0}, 5},
		{"irot 3 + mirror top-bottom", heifSpec{w: 4032, h: 3024, irot: 3, imir: 1}, 7},
		{"irot 1 + mirror left-right", heifSpec{w: 4032, h: 3024, irot: 1, imir: 0}, 7},
		{"irot 2 + mirror left-right", heifSpec{w: 4032, h: 3024, irot: 2, imir: 0}, 4},
		{"32-bit item ids, 16-bit property indices", heifSpec{w: 640, h: 480, irot: 3, imir: -1, wide: true}, 6},
		{"primary item listed second", heifSpec{w: 640, h: 480, irot: 3, imir: -1, otherItemFirst: true}, 6},
		{"meta after mdat", heifSpec{w: 640, h: 480, irot: 2, imir: -1, mdatFirst: true}, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, err := readSourceHeader(bytes.NewReader(buildHEIF(c.heif)))
			if err != nil {
				t.Fatalf("readSourceHeader() error = %v", err)
			}
			if h.Width != c.heif.w || h.Height != c.heif.h || h.Orientation != c.want {
				t.Errorf("header = %+v, want %dx%d orientation %d", h, c.heif.w, c.heif.h, c.want)
			}
		})
	}
}

// A file that is neither a JPEG, a HEIF nor another decodable image is an error.
func TestReadSourceHeaderGarbage(t *testing.T) {
	if _, err := readSourceHeader(bytes.NewReader([]byte("not an image at all"))); err == nil {
		t.Error("readSourceHeader(garbage) error = nil, want an error")
	}
}

// A HEIC as macOS writes it (sips from a JPEG tagged "rotate 90"): the
// header says orientation 6, and the pipeline's decode turns it upright.
func TestReadSourceHeaderRealHEIC(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sips only exists on macOS")
	}
	if _, err := exec.LookPath("sips"); err != nil {
		t.Skip("sips not available")
	}
	dir := t.TempDir()
	jpg := filepath.Join(dir, "src.jpg")
	writeJPEGWithOrientation(t, jpg, 40, 20, 6)
	heic := filepath.Join(dir, "src.heic")
	if out, err := exec.Command("sips", "-s", "format", "heic", jpg, "--out", heic).CombinedOutput(); err != nil {
		t.Skipf("sips cannot produce heic here: %v (%s)", err, out)
	}
	h := readHeaderFile(t, heic)
	if h.Width != 40 || h.Height != 20 || h.Orientation != 6 {
		t.Fatalf("header = %+v, want 40x20 orientation 6", h)
	}
	img, err := Load(heic)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if w, ht := h.Oriented(); img.Bounds().Dx() != w || img.Bounds().Dy() != ht {
		t.Errorf("pipeline decode = %v, header says %dx%d", img.Bounds(), w, ht)
	}
}

func writePlainJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	writeJPEGWithOrientation(t, path, w, h, 1)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seg := exifOrientationSegment(1)
	data = append(data[:2:2], data[2+len(seg):]...) // drop the APP1 segment again
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

// heifSpec describes a synthetic HEIF file: only the boxes a header read
// looks at, no coded image.
type heifSpec struct {
	w, h           int
	irot, imir     int  // -1 = property absent
	wide           bool // pitm/ipma version 1 (32-bit item ids), ipma flags 1 (16-bit indices)
	otherItemFirst bool // ipma lists a thumbnail item before the primary one
	mdatFirst      bool // the meta box comes after a media data box
}

func box(typ string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	out := binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))
	return append(append(out, typ...), body...)
}

func fullBox(typ string, version byte, flags uint32, payload ...[]byte) []byte {
	vf := binary.BigEndian.AppendUint32(nil, uint32(version)<<24|flags&0xffffff)
	return box(typ, append([][]byte{vf}, payload...)...)
}

func buildHEIF(s heifSpec) []byte {
	const primary, thumb = 1, 2
	var version byte
	var flags uint32
	if s.wide {
		version, flags = 1, 1
	}
	id := func(v int) []byte {
		if s.wide {
			return binary.BigEndian.AppendUint32(nil, uint32(v))
		}
		return binary.BigEndian.AppendUint16(nil, uint16(v))
	}
	assoc := func(index int, essential bool) []byte {
		if s.wide {
			v := uint16(index)
			if essential {
				v |= 0x8000
			}
			return binary.BigEndian.AppendUint16(nil, v)
		}
		v := byte(index)
		if essential {
			v |= 0x80
		}
		return []byte{v}
	}

	// ipco: 1 = the primary's ispe, 2 = a thumbnail's ispe, then irot/imir.
	props := [][]byte{
		fullBox("ispe", 0, 0, binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, uint32(s.w)), uint32(s.h))),
		fullBox("ispe", 0, 0, binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, 320), 240)),
	}
	primaryAssoc := [][]byte{assoc(1, false)}
	if s.irot >= 0 {
		props = append(props, box("irot", []byte{byte(s.irot)}))
		primaryAssoc = append(primaryAssoc, assoc(len(props), true))
	}
	if s.imir >= 0 {
		props = append(props, box("imir", []byte{byte(s.imir)}))
		primaryAssoc = append(primaryAssoc, assoc(len(props), true))
	}
	entry := func(item int, as [][]byte) []byte {
		return bytes.Join(append([][]byte{id(item), {byte(len(as))}}, as...), nil)
	}
	entries := [][]byte{entry(primary, primaryAssoc)}
	if s.otherItemFirst {
		entries = [][]byte{entry(thumb, [][]byte{assoc(2, false)}), entry(primary, primaryAssoc)}
	}
	ipma := fullBox("ipma", version, flags, append([][]byte{binary.BigEndian.AppendUint32(nil, uint32(len(entries)))}, entries...)...)
	meta := fullBox("meta", 0, 0,
		fullBox("hdlr", 0, 0, make([]byte, 4), []byte("pict"), make([]byte, 13)),
		fullBox("pitm", version, 0, id(primary)),
		box("iprp", box("ipco", props...), ipma),
	)
	ftyp := box("ftyp", []byte("heic"), make([]byte, 4), []byte("mif1heic"))
	mdat := box("mdat", bytes.Repeat([]byte{0xAB}, 300))
	if s.mdatFirst {
		return bytes.Join([][]byte{ftyp, mdat, meta}, nil)
	}
	return bytes.Join([][]byte{ftyp, meta, mdat}, nil)
}
