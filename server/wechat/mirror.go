package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A page mirror keeps a decrypted copy of a WeChat database and brings it up
// to date by decrypting only the pages that changed since the last pass.
//
// Decrypting the whole database every pass wrote two full copies (the
// encrypted copy and the plaintext) for a few new messages: about 60 MB per
// pass on the Mac in November 2026. SQLCipher encrypts each 4 KB page on its
// own, with a fresh IV and HMAC on every write, so a page whose HMAC tail is
// unchanged is unchanged; the rest are decrypted and written in place. Reads
// of the source cost nothing in wear; a few new messages now write a few
// pages.
//
// The mirror also reads the database's write-ahead log: WeChat writes new
// messages there first, and the main file only gets them when WeChat
// checkpoints. The committed WAL frames are laid over the main file's pages,
// so the mirror is the database as a reader of it sees it now.
//
// Beside <name>.plain the mirror keeps <name>.pages: the salt, then each
// page's fingerprint (the last 16 bytes of its HMAC; zeros for a free page),
// written after the pages, so a pass cut short only costs a redo.

// fingerprintSize is how much of a page's HMAC tail identifies it.
const fingerprintSize = 16

const mirrorMagic = "PBWM1\x00\x00\x00"

// ErrSourceChanged means the database or its WAL changed while it was read;
// the pass leaves the mirror's record alone and the next pass reads again.
var ErrSourceChanged = errors.New("wechat: database changed while it was read")

// MirrorStats says what a mirror pass did.
type MirrorStats struct {
	Pages   int // pages in the database now
	Written int // pages decrypted and written this pass
	FromWAL int // of Pages, how many came from the WAL
}

// pageKeys caches the AES and MAC keys per database: deriving a WeChat
// 4.1.10.31+ page key takes 256000 PBKDF2 rounds, too slow for every pass.
type pageKeys struct {
	mu sync.Mutex
	m  map[string]cachedPageKey
}

type cachedPageKey struct {
	master  string
	salt    [saltSize]byte
	pageKey []byte
	macKey  []byte
}

func (k *pageKeys) get(rel, keyHex string, page1 []byte) (pageKey, macKey []byte, err error) {
	var salt [saltSize]byte
	copy(salt[:], page1[:saltSize])
	k.mu.Lock()
	c, ok := k.m[rel]
	k.mu.Unlock()
	if ok && c.master == keyHex && c.salt == salt {
		return c.pageKey, c.macKey, nil
	}
	master, err := decodeKey(keyHex)
	if err != nil {
		return nil, nil, err
	}
	pageKey, err = effectivePageKey(master, page1)
	if err != nil {
		return nil, nil, err
	}
	macKey, err = deriveMacKey(pageKey, salt[:])
	if err != nil {
		return nil, nil, err
	}
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]cachedPageKey{}
	}
	k.m[rel] = cachedPageKey{master: keyHex, salt: salt, pageKey: pageKey, macKey: macKey}
	k.mu.Unlock()
	return pageKey, macKey, nil
}

// mirrorName is the file name stem for a db_storage-relative path.
func mirrorName(rel string) string { return strings.ReplaceAll(rel, "/", "_") }

// MirrorPaths are the plaintext and the fingerprint file of rel under dir.
func MirrorPaths(dir, rel string) (plain, pages string) {
	stem := filepath.Join(dir, mirrorName(rel))
	return stem + ".plain", stem + ".pages"
}

type fileStamp struct {
	size  int64
	mtime time.Time
	ok    bool
}

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{size: fi.Size(), mtime: fi.ModTime(), ok: true}
}

// readSource reads the database and its WAL, and returns ErrSourceChanged if
// either changed meanwhile (WeChat was writing).
func readSource(path string) (db, wal []byte, err error) {
	walPath := path + "-wal"
	b0, w0 := stampOf(path), stampOf(walPath)
	if db, err = os.ReadFile(path); err != nil {
		return nil, nil, err
	}
	if w0.ok {
		if wal, err = os.ReadFile(walPath); err != nil && !os.IsNotExist(err) {
			return nil, nil, err
		}
	}
	if b1, w1 := stampOf(path), stampOf(walPath); b1 != b0 || w1 != w0 {
		return nil, nil, ErrSourceChanged
	}
	return db, wal, nil
}

// walPages returns the pages of the WAL's committed frames, the newest
// version of each, and the database's size in pages after the last commit
// (0 when the WAL holds no commit). Frames from before the last checkpoint
// (other salts), a torn frame (bad checksum) and anything after the last
// commit frame are left out, as SQLite does.
func walPages(wal []byte) (map[uint32][]byte, uint32) {
	const hdr, fhdr = 32, 24
	if len(wal) < hdr {
		return nil, 0
	}
	var order binary.ByteOrder
	switch binary.BigEndian.Uint32(wal[0:4]) {
	case 0x377f0682:
		order = binary.LittleEndian
	case 0x377f0683:
		order = binary.BigEndian
	default:
		return nil, 0
	}
	if binary.BigEndian.Uint32(wal[8:12]) != pageSize {
		return nil, 0
	}
	salt1, salt2 := binary.BigEndian.Uint32(wal[16:20]), binary.BigEndian.Uint32(wal[20:24])
	s0, s1 := walChecksum(order, wal[:24], 0, 0)
	if s0 != binary.BigEndian.Uint32(wal[24:28]) || s1 != binary.BigEndian.Uint32(wal[28:32]) {
		return nil, 0
	}
	committed := map[uint32][]byte{}
	pending := map[uint32][]byte{}
	var dbPages uint32
	for off := hdr; off+fhdr+pageSize <= len(wal); off += fhdr + pageSize {
		fh := wal[off : off+fhdr]
		if binary.BigEndian.Uint32(fh[8:12]) != salt1 || binary.BigEndian.Uint32(fh[12:16]) != salt2 {
			break
		}
		page := wal[off+fhdr : off+fhdr+pageSize]
		s0, s1 = walChecksum(order, fh[:8], s0, s1)
		s0, s1 = walChecksum(order, page, s0, s1)
		if s0 != binary.BigEndian.Uint32(fh[16:20]) || s1 != binary.BigEndian.Uint32(fh[20:24]) {
			break
		}
		pgno := binary.BigEndian.Uint32(fh[0:4])
		if pgno == 0 {
			break
		}
		pending[pgno] = page
		if commit := binary.BigEndian.Uint32(fh[4:8]); commit != 0 {
			for p, b := range pending {
				committed[p] = b
			}
			pending = map[uint32][]byte{}
			dbPages = commit
		}
	}
	if dbPages == 0 {
		return nil, 0
	}
	return committed, dbPages
}

// walChecksum is SQLite's WAL checksum over b (a multiple of 8 bytes).
func walChecksum(order binary.ByteOrder, b []byte, s0, s1 uint32) (uint32, uint32) {
	for i := 0; i+8 <= len(b); i += 8 {
		s0 += order.Uint32(b[i:]) + s1
		s1 += order.Uint32(b[i+4:]) + s0
	}
	return s0, s1
}

// loadFingerprints reads a .pages file; nil when it is missing, damaged, or
// for another salt (the database was recreated).
func loadFingerprints(path string, salt []byte) [][fingerprintSize]byte {
	b, err := os.ReadFile(path)
	head := len(mirrorMagic) + saltSize
	if err != nil || len(b) < head || string(b[:len(mirrorMagic)]) != mirrorMagic ||
		!bytes.Equal(b[len(mirrorMagic):head], salt) || (len(b)-head)%fingerprintSize != 0 {
		return nil
	}
	fps := make([][fingerprintSize]byte, (len(b)-head)/fingerprintSize)
	for i := range fps {
		copy(fps[i][:], b[head+i*fingerprintSize:])
	}
	return fps
}

func saveFingerprints(path string, salt []byte, fps [][fingerprintSize]byte) error {
	var buf bytes.Buffer
	buf.WriteString(mirrorMagic)
	buf.Write(salt)
	for _, fp := range fps {
		buf.Write(fp[:])
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// mirrorDB brings the decrypted copy of the database at src (rel under
// db_storage) in dir up to date and returns its path.
func (k *pageKeys) mirrorDB(dir, src, rel, keyHex string) (string, MirrorStats, error) {
	var st MirrorStats
	db, wal, err := readSource(src)
	if err != nil {
		return "", st, err
	}
	if len(db) < pageSize {
		return "", st, fmt.Errorf("wechat: %s is %d bytes, too short", rel, len(db))
	}
	pageKey, macKey, err := k.get(rel, keyHex, db[:pageSize])
	if err != nil {
		return "", st, err
	}
	block, err := aes.NewCipher(pageKey)
	if err != nil {
		return "", st, err
	}
	salt := db[:saltSize]

	overlay, walSize := walPages(wal)
	n := uint32((len(db) + pageSize - 1) / pageSize)
	if walSize != 0 {
		n = walSize
	}
	st.Pages = int(n)

	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", st, err
	}
	plainPath, pagesPath := MirrorPaths(dir, rel)
	old := loadFingerprints(pagesPath, salt)
	if old != nil {
		if fi, err := os.Stat(plainPath); err != nil || fi.Size() != int64(len(old))*pageSize {
			old = nil
		}
	}
	out, err := os.OpenFile(plainPath, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return "", st, err
	}
	defer out.Close()

	fps := make([][fingerprintSize]byte, n)
	page := make([]byte, pageSize)
	plain := make([]byte, pageSize)
	for pgno := uint32(1); pgno <= n; pgno++ {
		if p, ok := overlay[pgno]; ok {
			copy(page, p)
			st.FromWAL++
		} else {
			clear(page)
			if off := int(pgno-1) * pageSize; off < len(db) {
				copy(page, db[off:])
			}
		}
		zero := isZero(page)
		if !zero {
			copy(fps[pgno-1][:], page[pageSize-fingerprintSize:])
		}
		if int(pgno) <= len(old) && old[pgno-1] == fps[pgno-1] {
			continue
		}
		if zero {
			clear(plain)
		} else {
			if !verifyPage(macKey, page, pgno) {
				// Mid-write, or a page we cannot read: try again next pass.
				return "", st, fmt.Errorf("%w (page %d of %s fails its HMAC)", ErrSourceChanged, pgno, rel)
			}
			start := 0
			if pgno == 1 {
				start = saltSize
			}
			clear(plain)
			cipher.NewCBCDecrypter(block, page[pageSize-reserveSize:pageSize-hmacSize]).
				CryptBlocks(plain[start:pageSize-reserveSize], page[start:pageSize-reserveSize])
			if pgno == 1 {
				copy(plain, sqliteHeader)
				// A rollback-journal header: the mirror is read, never written,
				// and in WAL mode SQLite would put -wal and -shm files beside it.
				plain[18], plain[19] = 1, 1
			}
		}
		if _, err := out.WriteAt(plain, int64(pgno-1)*pageSize); err != nil {
			return "", st, err
		}
		st.Written++
	}
	if err := out.Truncate(int64(n) * pageSize); err != nil {
		return "", st, err
	}
	if err := out.Sync(); err != nil {
		return "", st, err
	}
	if err := saveFingerprints(pagesPath, salt, fps); err != nil {
		return "", st, err
	}
	return plainPath, st, nil
}

// RemoveMirror deletes rel's mirror files in dir.
func RemoveMirror(dir, rel string) {
	plain, pages := MirrorPaths(dir, rel)
	_ = os.Remove(plain)
	_ = os.Remove(pages)
	_ = os.Remove(pages + ".tmp")
}
