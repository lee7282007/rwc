package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestDecodeV2PreservesPlaintextMiddle(t *testing.T) {
	key := []byte("0123456789abcdef")
	head := append([]byte{0xff, 0xd8, 0xff}, bytes.Repeat([]byte{0x11}, 1021)...)
	middle, tail := bytes.Repeat([]byte{0x32}, 123), []byte{0xff, 0xd9}
	dat := buildV2DAT(t, key, 0x88, head, tail)
	boundary := len(dat) - len(tail)
	dat = append(append(append([]byte{}, dat[:boundary]...), middle...), dat[boundary:]...)
	got, _, err := decodeDAT(dat, key, 0x88)
	want := append(append(head, middle...), tail...)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("plaintext middle corrupted", err)
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 12, 8))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestReadableImageRejectsMagicOnly(t *testing.T) {
	if err := validateReadableImage([]byte{0xff, 0xd8, 0xff, 0xe0}); err == nil {
		t.Fatal("magic alone is not an image")
	}
	if err := validateReadableImage(testPNG(t)); err != nil {
		t.Fatal(err)
	}
}

func TestWXGFPartitionSkipsHeaderStartCode(t *testing.T) {
	header := make([]byte, 24)
	copy(header, []byte("wxgf"))
	header[4] = 24
	copy(header[8:], []byte{0, 0, 0, 1, 0x40, 1, 0})
	stream := []byte{0, 0, 0, 1, 0x40, 1, 0x0c, 0x01, 0xff, 0xff}
	size := make([]byte, 4)
	binary.BigEndian.PutUint32(size, uint32(len(stream)))
	raw := append(append(header, size...), stream...)
	parts := wxgfPartitions(raw)
	if len(parts) != 1 || !bytes.Equal(parts[0], stream) {
		t.Fatal("container header mistaken for HEVC data")
	}
}

// A three-byte pattern in container metadata can overlap an otherwise valid
// record. WXGF's parser must prefer four-byte Annex-B records globally before
// it considers the looser three-byte form, or it can skip the actual payload.
func TestWXGFPartitionPrefersFourByteAnnexBRecords(t *testing.T) {
	raw := make([]byte, 15)
	copy(raw, []byte("wxgf"))
	raw[4] = 15
	binary.BigEndian.PutUint32(raw[11:15], 20)
	raw = append(raw, []byte{0, 0, 1}...)
	raw = append(raw, bytes.Repeat([]byte{0x7f}, 7)...)
	stream := append([]byte{0, 0, 0, 1, 0x40, 1}, bytes.Repeat([]byte{0x42}, 24)...)
	size := make([]byte, 4)
	binary.BigEndian.PutUint32(size, uint32(len(stream)))
	raw = append(raw, size...)
	raw = append(raw, stream...)

	parts := wxgfPartitions(raw)
	if len(parts) != 1 || !bytes.Equal(parts[0], stream) {
		t.Fatal("three-byte metadata pattern hid the actual HEVC payload")
	}
}

func TestDecodeV2DAT(t *testing.T) {
	code, wxid := "123456", "wxid_test"
	_, key := deriveImageKeys(code, wxid)
	plain := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x41}, 12)...)
	tail := []byte{0x42, 0x43, 0x44}
	dat := buildV2DAT(t, []byte(key), 0x88, plain, tail)
	got, ext, err := decodeDAT(dat, []byte(key), 0x88)
	if err != nil {
		t.Fatal(err)
	}
	if ext != ".jpg" || !bytes.Equal(got, append(plain, tail...)) {
		t.Fatalf("decoded ext=%q bytes=%x", ext, got)
	}
}

func TestDecodeV2DATRejectsWrongKey(t *testing.T) {
	_, key := deriveImageKeys("123456", "wxid_test")
	dat := buildV2DAT(t, []byte(key), 0x88, bytes.Repeat([]byte{0xff}, 16), nil)
	if _, _, err := decodeDAT(dat, []byte("wrong-key-12345"), 0x88); err == nil {
		t.Fatal("wrong AES key must fail")
	}
}

func TestDecodeV2DATUsesActualCipherBoundary(t *testing.T) {
	_, key := deriveImageKeys("123456", "wxid_test")
	plain := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x21}, 12)...)
	dat := buildV2DAT(t, []byte(key), 0x40, plain, []byte{0x33})
	// Some V2 writers record the encrypted (rather than unpadded plaintext)
	// length. The physical tail boundary remains authoritative.
	binary.LittleEndian.PutUint32(dat[6:10], uint32(32))
	got, ext, err := decodeDAT(dat, []byte(key), 0x40)
	if err != nil || ext != ".jpg" || !bytes.Equal(got, append(plain, 0x33)) {
		t.Fatalf("decodeDAT = %q, %q, %v", got, ext, err)
	}
}

func TestDecodeV2DATAllowsShorterThanDeclaredXORTail(t *testing.T) {
	_, key := deriveImageKeys("123456", "wxid_test")
	plain := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x22}, 12)...)
	tail := []byte{0x33, 0x44, 0x55}
	dat := buildV2DAT(t, []byte(key), 0x40, plain, tail)
	// This V2 layout reports a tail buffer capacity rather than the bytes
	// actually present. The encrypted area is explicitly 32 bytes.
	binary.LittleEndian.PutUint32(dat[6:10], uint32(32))
	binary.LittleEndian.PutUint32(dat[10:14], uint32(len(tail)+8))
	got, ext, err := decodeDAT(dat, []byte(key), 0x40)
	if err != nil || ext != ".jpg" || !bytes.Equal(got, append(plain, tail...)) {
		t.Fatalf("decodeDAT = %q, %q, %v", got, ext, err)
	}
}

func buildV2DAT(t *testing.T, key []byte, xor byte, plain, tail []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	ciphertext := make([]byte, len(padded))
	for i := 0; i < len(padded); i += aes.BlockSize {
		block.Encrypt(ciphertext[i:i+aes.BlockSize], padded[i:i+aes.BlockSize])
	}
	out := make([]byte, 15+len(ciphertext)+len(tail))
	copy(out, []byte{0x07, 0x08, 0x56, 0x32, 0x08, 0x07})
	binary.LittleEndian.PutUint32(out[6:10], uint32(len(plain)))
	binary.LittleEndian.PutUint32(out[10:14], uint32(len(tail)))
	for i := range tail {
		out[15+len(ciphertext)+i] = tail[i] ^ xor
	}
	copy(out[15:], ciphertext)
	return out
}

func TestDeriveImageKeys(t *testing.T) {
	xor, key := deriveImageKeys("123456", "wxid_test")
	want := md5.Sum([]byte("123456wxid_test"))
	if xor != 0x40 || key != hex.EncodeToString(want[:])[:16] {
		t.Fatalf("derived xor=%x key=%q", xor, key)
	}
}

func TestNormalizeImageWXID(t *testing.T) {
	for _, test := range []struct{ in, want string }{
		{"wxid_abcdef_1234", "wxid_abcdef"},
		{"alice_ab12", "alice"},
		{"plain_namer", "plain_namer"},
	} {
		if got := normalizeImageWXID(test.in); got != test.want {
			t.Errorf("normalizeImageWXID(%q) = %q, want %q", test.in, got, test.want)
		}
	}
}

func TestFindVerifiedV2ImageDecoderRequiresEverySample(t *testing.T) {
	code, wxid := "123456", "wxid_test"
	xor, key := deriveImageKeys(code, wxid)
	first := buildV2DAT(t, []byte(key), xor, append([]byte{0xff, 0xd8, 0xff}, bytes.Repeat([]byte{1}, 16)...), nil)
	second := buildV2DAT(t, []byte(key), xor, append([]byte{0x89, 0x50, 0x4e, 0x47}, bytes.Repeat([]byte{2}, 16)...), nil)
	decoder, err := findVerifiedV2ImageDecoder([]string{"999999", code}, []string{wxid}, [][]byte{first, second})
	if err != nil {
		t.Fatal(err)
	}
	if decoder.xorKey != xor || !bytes.Equal(decoder.aesKey, []byte(key)) {
		t.Fatal("wrong decoder selected")
	}
	if _, err := findVerifiedV2ImageDecoder([]string{code}, []string{wxid}, [][]byte{first}); err == nil {
		t.Fatal("one sample must not be accepted as a verified key")
	}
}

func TestImageCodesUnderDataDir(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Library", "Caches", "network", "kvcomm", "key_123456_extra.statistic")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	codes, err := imageCodesUnderDataDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 1 || codes[0] != "123456" {
		t.Fatalf("codes = %#v", codes)
	}
}
