package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// testCipher encrypts pages the way SQLCipher 4 / WeChat do, for building
// databases and WALs by hand.
type testCipher struct {
	t      *testing.T
	salt   []byte
	block  cipher.Block
	macKey []byte
	ivSeed byte
}

func newTestCipher(t *testing.T, salt []byte) *testCipher {
	t.Helper()
	key, _ := hex.DecodeString(testKey)
	mac, err := deriveMacKey(key, salt)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	return &testCipher{t: t, salt: salt, block: block, macKey: mac}
}

// page encrypts payload (filled with fill) as page pgno, with a fresh IV as
// every SQLCipher write has.
func (c *testCipher) page(pgno uint32, fill byte) []byte {
	c.ivSeed++
	start := 0
	if pgno == 1 {
		start = saltSize
	}
	plain := bytes.Repeat([]byte{fill}, pageSize-reserveSize-start)
	iv := bytes.Repeat([]byte{c.ivSeed}, ivSize)
	ct := make([]byte, len(plain))
	cipher.NewCBCEncrypter(c.block, iv).CryptBlocks(ct, plain)
	out := make([]byte, 0, pageSize)
	if pgno == 1 {
		out = append(out, c.salt...)
	}
	out = append(out, ct...)
	out = append(out, iv...)
	return append(out, pageHMAC(c.macKey, ct, iv, pgno)...)
}

// want is the mirror's plaintext for a page built by page(pgno, fill).
func wantPlain(pgno uint32, fill byte) []byte {
	out := make([]byte, pageSize)
	start := 0
	if pgno == 1 {
		copy(out, sqliteHeader)
		start = saltSize
	}
	copy(out[start:pageSize-reserveSize], bytes.Repeat([]byte{fill}, pageSize-reserveSize-start))
	if pgno == 1 {
		out[18], out[19] = 1, 1
	}
	return out
}

// walFrame is one frame to put in a test WAL.
type walFrame struct {
	pgno, commit uint32
	page         []byte
	badSalt      bool
	badSum       bool
}

// buildWAL writes a little-endian-checksum WAL like SQLite's.
func buildWAL(frames []walFrame) []byte {
	order := binary.LittleEndian
	var b bytes.Buffer
	hdr := make([]byte, 32)
	binary.BigEndian.PutUint32(hdr[0:], 0x377f0682)
	binary.BigEndian.PutUint32(hdr[4:], 3007000)
	binary.BigEndian.PutUint32(hdr[8:], pageSize)
	binary.BigEndian.PutUint32(hdr[16:], 0x11111111)
	binary.BigEndian.PutUint32(hdr[20:], 0x22222222)
	s0, s1 := walChecksum(order, hdr[:24], 0, 0)
	binary.BigEndian.PutUint32(hdr[24:], s0)
	binary.BigEndian.PutUint32(hdr[28:], s1)
	b.Write(hdr)
	for _, f := range frames {
		fh := make([]byte, 24)
		binary.BigEndian.PutUint32(fh[0:], f.pgno)
		binary.BigEndian.PutUint32(fh[4:], f.commit)
		copy(fh[8:16], hdr[16:24])
		if f.badSalt {
			fh[8] ^= 0xff
		}
		s0, s1 = walChecksum(order, fh[:8], s0, s1)
		s0, s1 = walChecksum(order, f.page, s0, s1)
		binary.BigEndian.PutUint32(fh[16:], s0)
		binary.BigEndian.PutUint32(fh[20:], s1)
		if f.badSum {
			fh[16] ^= 0xff
		}
		b.Write(fh)
		b.Write(f.page)
	}
	return b.Bytes()
}

func writePages(t *testing.T, path string, parts ...[]byte) {
	t.Helper()
	if err := os.WriteFile(path, bytes.Join(parts, nil), 0600); err != nil {
		t.Fatal(err)
	}
}

func readMirror(t *testing.T, path string) [][]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b)%pageSize != 0 {
		t.Fatalf("mirror is %d bytes, not whole pages", len(b))
	}
	var pages [][]byte
	for i := 0; i < len(b); i += pageSize {
		pages = append(pages, b[i:i+pageSize])
	}
	return pages
}

func TestMirrorMatchesFullDecrypt(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "e.db")
	salt := bytes.Repeat([]byte{0x5a}, saltSize)
	expected := buildTestCipherDB(t, src, testKey, salt, testPlains())

	var k pageKeys
	plain, st, err := k.mirrorDB(filepath.Join(dir, "m"), src, "message/message_0.db", testKey)
	if err != nil {
		t.Fatal(err)
	}
	if st.Pages != 2 || st.Written != 2 {
		t.Fatalf("stats = %+v, want 2 pages written", st)
	}
	want := bytes.Join(expected, nil)
	want[18], want[19] = 1, 1
	got, _ := os.ReadFile(plain)
	if !bytes.Equal(got, want) {
		t.Fatal("mirror differs from a full decrypt")
	}
}

func TestMirrorWritesOnlyChangedPages(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "e.db")
	mdir := filepath.Join(dir, "m")
	c := newTestCipher(t, bytes.Repeat([]byte{0x33}, saltSize))
	p1, p2, p3 := c.page(1, 1), c.page(2, 2), c.page(3, 3)
	writePages(t, src, p1, p2, p3)

	var k pageKeys
	if _, st, err := k.mirrorDB(mdir, src, "r.db", testKey); err != nil || st.Written != 3 {
		t.Fatalf("first pass: %+v %v", st, err)
	}
	if _, st, err := k.mirrorDB(mdir, src, "r.db", testKey); err != nil || st.Written != 0 {
		t.Fatalf("unchanged pass: %+v %v", st, err)
	}

	// Page 2 rewritten, a page 4 added.
	writePages(t, src, p1, c.page(2, 9), p3, c.page(4, 4))
	plain, st, err := k.mirrorDB(mdir, src, "r.db", testKey)
	if err != nil || st.Written != 2 || st.Pages != 4 {
		t.Fatalf("changed pass: %+v %v", st, err)
	}
	got := readMirror(t, plain)
	for i, fill := range []byte{1, 9, 3, 4} {
		if !bytes.Equal(got[i], wantPlain(uint32(i+1), fill)) {
			t.Fatalf("page %d wrong", i+1)
		}
	}

	// Shrunk back to two pages.
	writePages(t, src, p1, p2)
	plain, st, err = k.mirrorDB(mdir, src, "r.db", testKey)
	if err != nil || st.Written != 1 || len(readMirror(t, plain)) != 2 {
		t.Fatalf("shrunk pass: %+v %v", st, err)
	}
	if !bytes.Equal(readMirror(t, plain)[1], wantPlain(2, 2)) {
		t.Fatal("page 2 not back to its old content")
	}
}

func TestMirrorLaysCommittedWALOverPages(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "e.db")
	c := newTestCipher(t, bytes.Repeat([]byte{0x44}, saltSize))
	writePages(t, src, c.page(1, 1), c.page(2, 2), c.page(3, 3))
	writePages(t, src+"-wal", buildWAL([]walFrame{
		{pgno: 2, page: c.page(2, 20)},
		{pgno: 4, commit: 4, page: c.page(4, 40)}, // commit: db is 4 pages
		{pgno: 2, commit: 4, page: c.page(2, 21)}, // newer version of page 2
		{pgno: 3, page: c.page(3, 30)},            // never committed
		{pgno: 1, commit: 4, page: c.page(1, 10), badSalt: true},
	}))

	var k pageKeys
	plain, st, err := k.mirrorDB(filepath.Join(dir, "m"), src, "r.db", testKey)
	if err != nil {
		t.Fatal(err)
	}
	if st.Pages != 4 || st.FromWAL != 2 {
		t.Fatalf("stats = %+v, want 4 pages, 2 from the WAL", st)
	}
	got := readMirror(t, plain)
	for i, fill := range []byte{1, 21, 3, 40} {
		if !bytes.Equal(got[i], wantPlain(uint32(i+1), fill)) {
			t.Fatalf("page %d wrong", i+1)
		}
	}
}

func TestWALStopsAtTornFrame(t *testing.T) {
	c := newTestCipher(t, bytes.Repeat([]byte{0x44}, saltSize))
	pages, n := walPages(buildWAL([]walFrame{
		{pgno: 2, commit: 2, page: c.page(2, 1)},
		{pgno: 3, commit: 3, page: c.page(3, 1), badSum: true},
		{pgno: 4, commit: 4, page: c.page(4, 1)},
	}))
	if n != 2 || len(pages) != 1 || pages[2] == nil {
		t.Fatalf("got %d pages, db size %d; want page 2 only, size 2", len(pages), n)
	}
}

// A page caught mid-write fails its HMAC: the pass reports ErrSourceChanged,
// and the next pass still rewrites that page.
func TestMirrorBadPageIsRetried(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "e.db")
	mdir := filepath.Join(dir, "m")
	c := newTestCipher(t, bytes.Repeat([]byte{0x55}, saltSize))
	p1 := c.page(1, 1)
	writePages(t, src, p1, c.page(2, 2))
	var k pageKeys
	if _, _, err := k.mirrorDB(mdir, src, "r.db", testKey); err != nil {
		t.Fatal(err)
	}

	torn := c.page(2, 7)
	torn[100] ^= 0xff
	writePages(t, src, p1, torn)
	if _, _, err := k.mirrorDB(mdir, src, "r.db", testKey); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("err = %v, want ErrSourceChanged", err)
	}

	writePages(t, src, p1, c.page(2, 7))
	plain, st, err := k.mirrorDB(mdir, src, "r.db", testKey)
	if err != nil || st.Written != 1 {
		t.Fatalf("retry: %+v %v", st, err)
	}
	if !bytes.Equal(readMirror(t, plain)[1], wantPlain(2, 7)) {
		t.Fatal("page 2 not updated on retry")
	}
}

func TestMirrorBadKey(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "e.db")
	c := newTestCipher(t, bytes.Repeat([]byte{0x66}, saltSize))
	writePages(t, src, c.page(1, 1))
	var k pageKeys
	wrong := "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
	if _, _, err := k.mirrorDB(filepath.Join(dir, "m"), src, "r.db", wrong); !errors.Is(err, ErrBadKey) {
		t.Fatalf("err = %v, want ErrBadKey", err)
	}
}

// The WAL reader against a WAL written by SQLite itself: the main file's
// pages with the committed frames laid over them are the database as SQLite
// reads it, rows not yet checkpointed included.
func TestWALPagesFromRealSQLite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "w.db")
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(wal)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE m(id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		if _, err := db.Exec(`INSERT INTO m(body) VALUES (?)`, fmt.Sprintf("message %d %s", i, bytes.Repeat([]byte("x"), 100))); err != nil {
			t.Fatal(err)
		}
	}
	main, _ := os.ReadFile(path)
	wal, _ := os.ReadFile(path + "-wal")
	overlay, n := walPages(wal)
	if n == 0 || len(overlay) == 0 {
		t.Fatalf("no committed frames read from a %d-byte WAL", len(wal))
	}
	out := make([]byte, int(n)*pageSize)
	copy(out, main)
	for pgno, p := range overlay {
		copy(out[int(pgno-1)*pageSize:], p)
	}
	out[18], out[19] = 1, 1
	merged := filepath.Join(dir, "merged.db")
	writePages(t, merged, out)

	r, err := openReadOnly(merged)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var count int
	if err := r.QueryRow(`SELECT count(*) FROM m`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 300 {
		t.Fatalf("merged database has %d rows, want 300", count)
	}
}

func TestDBRefStampSeesWAL(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "message")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(base, "message_0.db")
	writePages(t, p, []byte("enc"))
	refs, err := ListDBs(&Account{DBStorageDir: dir})
	if err != nil || len(refs) != 1 {
		t.Fatalf("ListDBs = %v, %v", refs, err)
	}
	t0, s0 := refs[0].stamp()

	writePages(t, p+"-wal", []byte("wal"))
	refs, _ = ListDBs(&Account{DBStorageDir: dir})
	t1, s1 := refs[0].stamp()
	if t0 == t1 && s0 == s1 {
		t.Fatal("a new WAL did not change the stamp")
	}
}
