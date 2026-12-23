package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// buildTestCipherDB writes a SQLCipher-4-format encrypted database to path,
// built independently (the inverse of DecryptDB) so a passing round-trip
// proves DecryptDB matches the on-disk format. It returns the plaintext that
// DecryptDB is expected to reproduce for each page.
//
// plains[i] is the plaintext payload for page i+1:
//   - page 1: 4000 bytes (the bytes that follow the 16-byte salt/header)
//   - page n: 4016 bytes
func buildTestCipherDB(t *testing.T, path, keyHex string, salt []byte, plains [][]byte) [][]byte {
	t.Helper()
	encKey, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatalf("bad key hex: %v", err)
	}
	macKey, err := deriveMacKey(encKey, salt)
	if err != nil {
		t.Fatalf("deriveMacKey: %v", err)
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}

	var file bytes.Buffer
	expected := make([][]byte, len(plains))
	for i, plain := range plains {
		pgno := i + 1
		iv := make([]byte, ivSize)
		for j := range iv {
			iv[j] = byte((pgno*31 + j) & 0xff)
		}
		ct := make([]byte, len(plain))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, plain)

		mac := hmac.New(sha512.New, macKey)
		mac.Write(ct)
		mac.Write(iv)
		var pg [4]byte
		binary.LittleEndian.PutUint32(pg[:], uint32(pgno))
		mac.Write(pg[:])
		tag := mac.Sum(nil)

		if pgno == 1 {
			file.Write(salt) // 16
			file.Write(ct)   // 4000
			file.Write(iv)   // 16
			file.Write(tag)  // 64
			expected[i] = append(append(append([]byte{}, sqliteHeader...), plain...), make([]byte, reserveSize)...)
		} else {
			file.Write(ct)  // 4016
			file.Write(iv)  // 16
			file.Write(tag) // 64
			expected[i] = append(append([]byte{}, plain...), make([]byte, reserveSize)...)
		}
	}
	if file.Len() != pageSize*len(plains) {
		t.Fatalf("built db size %d, want %d", file.Len(), pageSize*len(plains))
	}
	if err := os.WriteFile(path, file.Bytes(), 0600); err != nil {
		t.Fatalf("write db: %v", err)
	}
	return expected
}

const testKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func testPlains() [][]byte {
	p1 := make([]byte, pageSize-saltSize-reserveSize) // 4000
	for i := range p1 {
		p1[i] = byte(i & 0xff)
	}
	p2 := make([]byte, pageSize-reserveSize) // 4016
	for i := range p2 {
		p2[i] = byte((i * 7) & 0xff)
	}
	return [][]byte{p1, p2}
}

func TestVerifyKey(t *testing.T) {
	dir := t.TempDir()
	enc := filepath.Join(dir, "e.db")
	salt := bytes.Repeat([]byte{0x5a}, saltSize)
	buildTestCipherDB(t, enc, testKey, salt, testPlains())

	if err := VerifyKey(enc, testKey); err != nil {
		t.Fatalf("VerifyKey(correct) = %v, want nil", err)
	}
	wrong := "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
	if err := VerifyKey(enc, wrong); err != ErrBadKey {
		t.Fatalf("VerifyKey(wrong) = %v, want ErrBadKey", err)
	}
}

func TestDecryptRoundTrip(t *testing.T) {
	dir := t.TempDir()
	enc := filepath.Join(dir, "e.db")
	out := filepath.Join(dir, "p.db")
	salt := bytes.Repeat([]byte{0x5a}, saltSize)
	expected := buildTestCipherDB(t, enc, testKey, salt, testPlains())

	if err := DecryptDB(enc, testKey, out); err != nil {
		t.Fatalf("DecryptDB: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	want := append(append([]byte{}, expected[0]...), expected[1]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("decrypted bytes differ (got %d, want %d)", len(got), len(want))
	}
	if !bytes.Equal(got[:len(sqliteHeader)], sqliteHeader) {
		t.Fatalf("page1 does not start with SQLite magic")
	}
}

func TestDecryptPasswordModeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	enc := filepath.Join(dir, "e.db")
	out := filepath.Join(dir, "p.db")
	salt := bytes.Repeat([]byte{0x5a}, saltSize)
	masterKey, err := hex.DecodeString(testKey)
	if err != nil {
		t.Fatalf("decode master key: %v", err)
	}
	pageKey, err := pbkdf2.Key(sha512.New, string(masterKey), salt, 256000, keySize)
	if err != nil {
		t.Fatalf("derive password-mode page key: %v", err)
	}
	expected := buildTestCipherDB(t, enc, hex.EncodeToString(pageKey), salt, testPlains())

	if err := DecryptDB(enc, testKey, out); err != nil {
		t.Fatalf("DecryptDB(password mode): %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read decrypted DB: %v", err)
	}
	want := append(append([]byte{}, expected[0]...), expected[1]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("password-mode decrypted bytes differ (got %d, want %d)", len(got), len(want))
	}
}

func TestDecryptBadKey(t *testing.T) {
	dir := t.TempDir()
	enc := filepath.Join(dir, "e.db")
	out := filepath.Join(dir, "p.db")
	salt := bytes.Repeat([]byte{0x5a}, saltSize)
	buildTestCipherDB(t, enc, testKey, salt, testPlains())

	wrong := "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
	if err := DecryptDB(enc, wrong, out); err != ErrBadKey {
		t.Fatalf("DecryptDB(wrong) = %v, want ErrBadKey", err)
	}
}
