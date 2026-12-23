package wechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	v1DATMagic = []byte{0x07, 0x08, 0x56, 0x31, 0x08, 0x07}
	v2DATMagic = []byte{0x07, 0x08, 0x56, 0x32, 0x08, 0x07}
)

const (
	maxDATVerificationBytes = 32 << 20
	maxDATDecodeBytes       = 256 << 20
)

var imageCodeFile = regexp.MustCompile(`^key_([0-9]+)_.+\.statistic$`)

// imageDATDecoder is deliberately in-memory only. Its key material must never
// reach the state database, logs, API responses, or managed media tree.
type imageDATDecoder struct {
	aesKey []byte
	xorKey byte
}

func (d *imageDATDecoder) decodeFile(path string) ([]byte, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if info.Size() < 15 || info.Size() > maxDATDecodeBytes {
		return nil, "", errors.New("wechat: image dat size is unsupported")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	plain, ext, err := decodeDAT(data, d.aesKey, d.xorKey)
	if err != nil {
		return nil, "", err
	}
	if ext == ".wxgf" {
		return wxgfPreview(plain)
	}
	if err := validateReadableImage(plain); err != nil {
		return nil, "", err
	}
	return plain, ext, nil
}

// Fully decode pixels before publishing a file, rather than trusting magic.
func validateReadableImage(data []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 100000000 {
		return errors.New("wechat: invalid image dimensions or format")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return errors.New("wechat: image pixel validation failed")
	}
	return nil
}

// WXGF is a container, not raw HEVC. Extract the VPS-led bitstream and make
// a PNG first-frame preview. The encrypted original remains the full backup,
// including any animation/alpha data this preview does not represent.
func wxgfPreview(data []byte) ([]byte, string, error) {
	parts := wxgfPartitions(data)
	if len(parts) == 0 {
		return nil, "", errors.New("wechat: wxgf HEVC stream unavailable")
	}
	// The largest partition is the main still image. Container headers can
	// contain false start codes; each partition has a validated big-endian size.
	stream := parts[0]
	for _, p := range parts[1:] {
		if len(p) > len(stream) {
			stream = p
		}
	}
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		for _, p := range []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"} {
			if st, e := os.Stat(p); e == nil && st.Mode()&0111 != 0 {
				bin = p
				break
			}
		}
	}
	if bin == "" {
		return nil, "", errors.New("wechat: wxgf requires ffmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-v", "error", "-xerror", "-threads", "1", "-f", "hevc", "-i", "pipe:0", "-frames:v", "1", "-threads", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1")
	cmd.Stdin = bytes.NewReader(stream)
	output, err := cmd.Output()
	if err != nil {
		return nil, "", errors.New("wechat: wxgf frame conversion failed")
	}
	if err := validateReadableImage(output); err != nil {
		return nil, "", err
	}
	return output, ".preview.png", nil
}

func wxgfPartitions(data []byte) [][]byte {
	if len(data) < 15 || !bytes.HasPrefix(data, []byte("wxgf")) {
		return nil
	}
	start := max(int(data[4]), 4)
	// A four-byte Annex-B start code also contains the three-byte pattern at
	// its second byte. Search the unambiguous form first; mixing both scans
	// lets a metadata false positive skip a later real HEVC record.
	for _, pattern := range [][]byte{{0, 0, 0, 1}, {0, 0, 1}} {
		var out [][]byte
		for offset := start; offset < len(data); {
			rel := bytes.Index(data[offset:], pattern)
			if rel < 0 {
				break
			}
			i := offset + rel
			if i < 4 {
				offset = i + 1
				continue
			}
			n := int(binary.BigEndian.Uint32(data[i-4 : i]))
			if n < len(pattern)+2 || n > len(data)-i {
				offset = i + 1
				continue
			}
			out = append(out, data[i:i+n])
			offset = i + n
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// deriveImageKeys derives the in-memory V2 image key from WeChat's local
// account code and normalized account ID. Callers must never persist key.
func deriveImageKeys(code, wxid string) (byte, string) {
	sum := md5.Sum([]byte(code + wxid))
	return byte(parseCodeByte(code)), hex.EncodeToString(sum[:])[:16]
}

func parseCodeByte(code string) uint64 {
	var value uint64
	for _, r := range code {
		if r < '0' || r > '9' {
			return 0
		}
		value = value*10 + uint64(r-'0')
	}
	return value
}

// normalizeImageWXID matches WeChat's V2 key derivation: wxid accounts keep
// their stable first component, while ordinary account IDs lose a trailing
// four-character installation suffix.
func normalizeImageWXID(wxid string) string {
	wxid = strings.TrimSpace(wxid)
	parts := strings.Split(wxid, "_")
	if len(parts) < 2 {
		return wxid
	}
	if parts[0] == "wxid" {
		return strings.Join(parts[:2], "_")
	}
	last := parts[len(parts)-1]
	if len(last) == 4 {
		for _, r := range last {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				return wxid
			}
		}
		return strings.Join(parts[:len(parts)-1], "_")
	}
	return wxid
}

// findVerifiedV2ImageDecoder chooses a decoder only when it decrypts every
// independently sampled V2 image. One sample is not enough evidence to use a
// candidate key against a real account.
func findVerifiedV2ImageDecoder(codes, wxids []string, samples [][]byte) (*imageDATDecoder, error) {
	if len(samples) < 2 {
		return nil, errors.New("wechat: need at least two V2 image samples to verify decoder")
	}
	for _, code := range codes {
		for _, wxid := range wxids {
			xorKey, key := deriveImageKeys(code, normalizeImageWXID(wxid))
			valid := true
			for _, sample := range samples {
				if _, _, err := decodeDAT(sample, []byte(key), xorKey); err != nil {
					valid = false
					break
				}
			}
			if valid {
				return &imageDATDecoder{aesKey: []byte(key), xorKey: xorKey}, nil
			}
		}
	}
	return nil, errors.New("wechat: no verified image decoder key")
}

// imageCodesUnderDataDir reads only the numeric code embedded in kvcomm
// metadata names. It intentionally never reads, logs, or persists file
// contents or code values.
func imageCodesUnderDataDir(dataDir string) ([]string, error) {
	seen := map[string]bool{}
	err := filepath.WalkDir(dataDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Base(filepath.Dir(path)) != "kvcomm" {
			return nil
		}
		match := imageCodeFile.FindStringSubmatch(d.Name())
		if len(match) == 2 {
			seen[match[1]] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(seen))
	for code := range seen {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes, nil
}

func imageDecoderForAccount(acct *Account) (*imageDATDecoder, error) {
	dataDir := acct.ContainerDataDir
	if dataDir == "" {
		var ok bool
		if dataDir, ok = accountDataDir(acct.DBStorageDir); !ok {
			return nil, errors.New("wechat: account is not in a supported container")
		}
	}
	codes, err := imageCodesUnderDataDir(dataDir)
	if err != nil {
		return nil, err
	}
	samples, err := v2ImageSamples(filepath.Dir(acct.DBStorageDir), 3)
	if err != nil {
		return nil, err
	}
	return findVerifiedV2ImageDecoder(codes, []string{acct.WxID}, samples)
}

func accountDataDir(dbStorageDir string) (string, bool) {
	for dir := filepath.Clean(dbStorageDir); ; dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "xwechat_files" {
			documents := filepath.Dir(dir)
			if filepath.Base(documents) != "Documents" {
				return "", false
			}
			dataDir := filepath.Dir(documents)
			return dataDir, filepath.Base(dataDir) == "Data"
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
	}
}

func v2ImageSamples(accountRoot string, max int) ([][]byte, error) {
	var samples [][]byte
	base := filepath.Join(accountRoot, "msg", "attach")
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || len(samples) >= max || !strings.EqualFold(filepath.Ext(d.Name()), ".dat") || !hasImageDir(path) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() < 15 || info.Size() > maxDATVerificationBytes {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || !equalPrefix(data, v2DATMagic) {
			return nil
		}
		samples = append(samples, data)
		return nil
	})
	if os.IsNotExist(err) {
		return samples, nil
	}
	return samples, err
}

func hasImageDir(path string) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Base(dir), "img") {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
	}
}

// decodeDAT returns readable image bytes for WeChat V1/V2 .dat data. V2
// requires a verified 16-byte ASCII AES key; V1 uses WeChat's fixed key.
func decodeDAT(data, aesKey []byte, xorKey byte) ([]byte, string, error) {
	if ext := imageExtension(data); ext != "" {
		return data, ext, nil
	}
	if len(data) < 15 {
		return nil, "", errors.New("wechat: truncated image dat")
	}
	key := aesKey
	if equalPrefix(data, v1DATMagic) {
		key = []byte("cfcd208495d565ef")
	} else if !equalPrefix(data, v2DATMagic) {
		return nil, "", errors.New("wechat: unsupported image dat format")
	}
	if len(key) < aes.BlockSize {
		return nil, "", errors.New("wechat: image AES key unavailable")
	}
	aesSize := int(binary.LittleEndian.Uint32(data[6:10]))
	xorSize := int(binary.LittleEndian.Uint32(data[10:14]))
	if aesSize < 0 || xorSize < 0 {
		return nil, "", errors.New("wechat: invalid image dat sizes")
	}
	block, err := aes.NewCipher(key[:aes.BlockSize])
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, cipherSize := range datCipherSizes(aesSize, xorSize, len(data)) {
		out, ext, err := decodeDATLayout(data, block, xorKey, cipherSize, xorSize)
		if err == nil {
			return out, ext, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, "", lastErr
	}
	return nil, "", errors.New("wechat: invalid image dat layout")
}

// datCipherSizes accepts both V2 layouts observed in WeChat's local cache:
// aes_size may name padded plaintext, ciphertext, or a fixed encrypted prefix;
// xor_size may be a capacity larger than the tail actually written.
func datCipherSizes(aesSize, xorSize, dataLen int) []int {
	maxCipher := dataLen - 15
	seen := map[int]bool{}
	var out []int
	add := func(size int) {
		if size > 0 && size <= maxCipher && size%aes.BlockSize == 0 && !seen[size] {
			seen[size] = true
			out = append(out, size)
		}
	}
	// Canonical layout: PKCS7 padded AES prefix, unchanged middle, XOR tail.
	// Prefer this boundary; a middle region can itself be block-aligned.
	add(aesSize + aes.BlockSize - aesSize%aes.BlockSize)
	add(aesSize)
	if aesSize%aes.BlockSize == 0 {
		add(aesSize + aes.BlockSize)
	}
	return out
}

func decodeDATLayout(data []byte, block cipher.Block, xorKey byte, cipherSize, xorSize int) ([]byte, string, error) {
	plain := make([]byte, cipherSize)
	for offset := 0; offset < cipherSize; offset += aes.BlockSize {
		block.Decrypt(plain[offset:offset+aes.BlockSize], data[15+offset:15+offset+aes.BlockSize])
	}
	if len(plain) == 0 || int(plain[len(plain)-1]) == 0 || int(plain[len(plain)-1]) > aes.BlockSize {
		return nil, "", errors.New("wechat: image AES key did not validate")
	}
	pad := int(plain[len(plain)-1])
	for _, b := range plain[len(plain)-pad:] {
		if int(b) != pad {
			return nil, "", errors.New("wechat: image AES key did not validate")
		}
	}
	plain = plain[:len(plain)-pad]
	rest := append([]byte(nil), data[15+cipherSize:]...)
	if xorSize > len(rest) {
		xorSize = len(rest)
	}
	for i := len(rest) - xorSize; i < len(rest); i++ {
		rest[i] ^= xorKey
	}
	out := append(plain, rest...)
	ext := imageExtension(out)
	if ext == "" {
		return nil, "", fmt.Errorf("wechat: decrypted image magic unknown")
	}
	return out, ext, nil
}

func equalPrefix(data, prefix []byte) bool {
	if len(data) < len(prefix) {
		return false
	}
	for i := range prefix {
		if data[i] != prefix[i] {
			return false
		}
	}
	return true
}

func imageExtension(data []byte) string {
	switch {
	case equalPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return ".jpg"
	case equalPrefix(data, []byte{0x89, 0x50, 0x4e, 0x47}):
		return ".png"
	case equalPrefix(data, []byte("GIF")):
		return ".gif"
	case equalPrefix(data, []byte("RIFF")) && len(data) >= 12 && string(data[8:12]) == "WEBP":
		return ".webp"
	case equalPrefix(data, []byte("wxgf")):
		return ".wxgf"
	case equalPrefix(data, []byte("BM")):
		return ".bmp"
	case equalPrefix(data, []byte{'I', 'I', 42, 0}), equalPrefix(data, []byte{'M', 'M', 0, 42}):
		return ".tif"
	}
	return ""
}
