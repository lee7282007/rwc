// Package wechat decrypts and reads a local macOS WeChat 4.x message store.
//
// The databases use the SQLCipher 4 on-disk format: each 4096-byte page ends
// with a 16-byte IV and a 64-byte HMAC-SHA512, and page 1 begins with a
// 16-byte salt in place of the SQLite magic. The per-database encryption key
// is the raw 32-byte key recovered from the running client's memory (see the
// keygrab tool); it is used directly as the AES-256 key, while the page MAC
// key is derived from it. This file only turns an encrypted database into a
// standard SQLite file — reading rows is reader.go's job.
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
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	pageSize        = 4096
	saltSize        = 16
	ivSize          = 16
	hmacSize        = 64
	reserveSize     = ivSize + hmacSize // 80: IV + HMAC-SHA512 at the tail of every page
	keySize         = 32
	macKDFIter      = 2      // SQLCipher derives the MAC key with a fast 2-round PBKDF2
	passwordKDFIter = 256000 // WeChat 4.1.10.31+ derives a page key from its master key
)

// sqliteHeader is the 16-byte magic that a standard SQLite file starts with;
// in an encrypted database its place is taken by the salt.
var sqliteHeader = []byte("SQLite format 3\x00")

// ErrBadKey means the key failed the page-1 HMAC check, so it cannot decrypt
// this database (wrong key, or the client re-keyed after a re-login).
var ErrBadKey = errors.New("wechat: bad key")

// deriveMacKey reproduces SQLCipher's page-MAC key derivation: PBKDF2-HMAC-SHA512
// over the raw encryption key, salted with the database salt XORed by 0x3a, with
// a 2-round fast KDF, producing a 32-byte key.
func deriveMacKey(encKey, salt []byte) ([]byte, error) {
	macSalt := make([]byte, len(salt))
	for i, b := range salt {
		macSalt[i] = b ^ 0x3a
	}
	return pbkdf2.Key(sha512.New, string(encKey), macSalt, macKDFIter, keySize)
}

// pageHMAC computes the stored HMAC for a page: HMAC-SHA512 over the
// ciphertext, then the IV, then the little-endian 1-based page number.
func pageHMAC(macKey, ciphertext, iv []byte, pgno uint32) []byte {
	mac := hmac.New(sha512.New, macKey)
	mac.Write(ciphertext)
	mac.Write(iv)
	var pg [4]byte
	binary.LittleEndian.PutUint32(pg[:], pgno)
	mac.Write(pg[:])
	return mac.Sum(nil)
}

// decodeKey turns the 64-hex-character key into 32 raw bytes.
func decodeKey(keyHex string) ([]byte, error) {
	k, err := hex.DecodeString(keyHex)
	if err != nil {
		return nil, fmt.Errorf("wechat: decode key: %w", err)
	}
	if len(k) != keySize {
		return nil, fmt.Errorf("wechat: key is %d bytes, want %d", len(k), keySize)
	}
	return k, nil
}

// VerifyKey checks keyHex against the database's first page without decrypting
// the rest. It returns ErrBadKey when the page-1 HMAC does not match.
func VerifyKey(encPath, keyHex string) error {
	masterKey, err := decodeKey(keyHex)
	if err != nil {
		return err
	}
	f, err := os.Open(encPath)
	if err != nil {
		return err
	}
	defer f.Close()

	page := make([]byte, pageSize)
	if _, err := io.ReadFull(f, page); err != nil {
		return fmt.Errorf("wechat: read first page: %w", err)
	}
	_, err = effectivePageKey(masterKey, page)
	return err
}

// effectivePageKey validates a WeChat master key against page 1 and returns
// the AES page key. Older clients store the page key directly; WeChat 4.1.10.31+
// stores a master key and derives a unique page key per database salt.
func effectivePageKey(masterKey, page []byte) ([]byte, error) {
	if len(page) < pageSize {
		return nil, fmt.Errorf("wechat: first page is %d bytes, want %d", len(page), pageSize)
	}
	salt := page[:saltSize]
	macKey, err := deriveMacKey(masterKey, salt)
	if err != nil {
		return nil, err
	}
	if verifyPage(macKey, page, 1) {
		return masterKey, nil
	}
	pageKey, err := pbkdf2.Key(sha512.New, string(masterKey), salt, passwordKDFIter, keySize)
	if err != nil {
		return nil, fmt.Errorf("wechat: derive password-mode page key: %w", err)
	}
	macKey, err = deriveMacKey(pageKey, salt)
	if err != nil {
		return nil, err
	}
	if !verifyPage(macKey, page, 1) {
		return nil, ErrBadKey
	}
	return pageKey, nil
}

// verifyPage reports whether the page's stored HMAC matches. The ciphertext for
// page 1 starts after the 16-byte salt; for later pages it starts at offset 0.
func verifyPage(macKey, page []byte, pgno uint32) bool {
	start := 0
	if pgno == 1 {
		start = saltSize
	}
	ciphertext := page[start : pageSize-reserveSize]
	iv := page[pageSize-reserveSize : pageSize-hmacSize]
	stored := page[pageSize-hmacSize:]
	return hmac.Equal(stored, pageHMAC(macKey, ciphertext, iv, pgno))
}

// DecryptDB decrypts the SQLCipher database at encPath into a standard SQLite
// file at outPath. It verifies the key against page 1 first (returning
// ErrBadKey on mismatch), then decrypts every page. Free (all-zero) pages are
// passed through unchanged.
func DecryptDB(encPath, keyHex, outPath string) error {
	masterKey, err := decodeKey(keyHex)
	if err != nil {
		return err
	}
	in, err := os.Open(encPath)
	if err != nil {
		return err
	}
	defer in.Close()

	first := make([]byte, pageSize)
	if _, err := io.ReadFull(in, first); err != nil {
		return fmt.Errorf("wechat: read first page: %w", err)
	}
	pageKey, err := effectivePageKey(masterKey, first)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(pageKey)
	if err != nil {
		return err
	}

	out, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}

	page := make([]byte, pageSize)
	zeroReserve := make([]byte, reserveSize)
	for pgno := uint32(1); ; pgno++ {
		n, err := io.ReadFull(in, page)
		if err == io.EOF {
			break
		}
		if err == io.ErrUnexpectedEOF {
			// A trailing partial page: pad and treat as free space.
			for i := n; i < pageSize; i++ {
				page[i] = 0
			}
		} else if err != nil {
			return fmt.Errorf("wechat: read page %d: %w", pgno, err)
		}

		if isZero(page) {
			if _, err := out.Write(page); err != nil {
				return err
			}
			continue
		}

		start := 0
		var prefix []byte
		if pgno == 1 {
			start = saltSize
			prefix = sqliteHeader
		}
		ciphertext := page[start : pageSize-reserveSize]
		iv := page[pageSize-reserveSize : pageSize-hmacSize]
		plain := make([]byte, len(ciphertext))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)

		if _, err := out.Write(prefix); err != nil {
			return err
		}
		if _, err := out.Write(plain); err != nil {
			return err
		}
		if _, err := out.Write(zeroReserve); err != nil {
			return err
		}
	}
	return nil
}

func isZero(b []byte) bool {
	return bytes.IndexFunc(b, func(r rune) bool { return r != 0 }) < 0
}
