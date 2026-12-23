package claudearchive

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// countingRemote wraps a store and counts the bytes written.
type countingRemote struct {
	Local
	bytes int64
	puts  []Put
}

func (c *countingRemote) Write(ctx context.Context, p Put) (int64, error) {
	var buf bytes.Buffer
	buf.ReadFrom(p.Data)
	c.bytes += int64(buf.Len())
	p.Data = &buf
	c.puts = append(c.puts, p)
	return c.Local.Write(ctx, p)
}

func setup(t *testing.T) (root, base string, r *countingRemote, p *Pusher) {
	root = filepath.Join(t.TempDir(), "projects")
	base = t.TempDir()
	r = &countingRemote{Local: Local{S: OpenStore(base)}}
	p = &Pusher{Root: func() string { return root }, Target: func() (string, Remote, bool) { return "mac.pb", r, true }}
	return
}

func TestPushCopiesAndKeepsDeleted(t *testing.T) {
	root, base, r, p := setup(t)
	write(t, filepath.Join(root, "-proj", "a.jsonl"), "line1\n")
	write(t, filepath.Join(root, "-proj", "memory", "MEMORY.md"), "- note\n")
	st, err := p.Once(context.Background())
	if err != nil || st.Files != 2 {
		t.Fatalf("first pass: %+v %v", st, err)
	}
	dst := filepath.Join(base, "claude-records", "mac.pb", "projects")
	if got := read(t, filepath.Join(dst, "-proj", "memory", "MEMORY.md")); got != "- note\n" {
		t.Fatalf("memory copy %q", got)
	}
	// Nothing changed: nothing goes.
	r.bytes = 0
	if st, err := p.Once(context.Background()); err != nil || st.Files != 0 || r.bytes != 0 {
		t.Fatalf("second pass sent %+v %d %v", st, r.bytes, err)
	}
	// Deleted on the host: the copy keeps it.
	os.Remove(filepath.Join(root, "-proj", "a.jsonl"))
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dst, "-proj", "a.jsonl")); got != "line1\n" {
		t.Fatalf("deleted file lost: %q", got)
	}
}

func TestTranscriptSendsOnlyTail(t *testing.T) {
	root, base, r, p := setup(t)
	src := filepath.Join(root, "-p", "s.jsonl")
	head := strings.Repeat("x", 10000) + "\n"
	write(t, src, head)
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(src, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("tail\n")
	f.Close()
	future := time.Now().Add(time.Minute)
	os.Chtimes(src, future, future)
	r.bytes = 0
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.bytes != 5 {
		t.Fatalf("sent %d bytes, want just the tail", r.bytes)
	}
	if got := read(t, filepath.Join(base, "claude-records", "mac.pb", "projects", "-p", "s.jsonl")); got != head+"tail\n" {
		t.Fatalf("copy is %d bytes", len(got))
	}
}

func TestRewrittenTranscriptGoesWhole(t *testing.T) {
	root, base, _, p := setup(t)
	src := filepath.Join(root, "-p", "s.jsonl")
	write(t, src, "aaaa\n")
	p.Once(context.Background())
	write(t, src, "bbbbbbbb\n") // longer, but not the same start
	future := time.Now().Add(time.Minute)
	os.Chtimes(src, future, future)
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(base, "claude-records", "mac.pb", "projects", "-p", "s.jsonl")); got != "bbbbbbbb\n" {
		t.Fatalf("copy %q", got)
	}
}

func TestMemoryEditGoesWhole(t *testing.T) {
	root, base, _, p := setup(t)
	src := filepath.Join(root, "-p", "memory", "x.md")
	write(t, src, "old note\n")
	p.Once(context.Background())
	write(t, src, "new note, longer\n")
	future := time.Now().Add(time.Minute)
	os.Chtimes(src, future, future)
	p.Once(context.Background())
	if got := read(t, filepath.Join(base, "claude-records", "mac.pb", "projects", "-p", "memory", "x.md")); got != "new note, longer\n" {
		t.Fatalf("copy %q", got)
	}
}

func TestShrunkFileKeepsOld(t *testing.T) {
	root, base, _, p := setup(t)
	src := filepath.Join(root, "-p", "memory", "x.md")
	write(t, src, "a long first version\n")
	p.Once(context.Background())
	write(t, src, "short\n")
	future := time.Now().Add(time.Minute)
	os.Chtimes(src, future, future)
	p.Once(context.Background())
	dir := filepath.Join(base, "claude-records", "mac.pb", "projects", "-p", "memory")
	if got := read(t, filepath.Join(dir, "x.md")); got != "short\n" {
		t.Fatalf("copy %q", got)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, "x.md.replaced-*"))
	if len(kept) != 1 || read(t, kept[0]) != "a long first version\n" {
		t.Fatalf("old version not kept: %v", kept)
	}
	// The kept copy is not in the manifest, so it does not make the file go again.
	m, _ := OpenStore(base).Manifest("mac.pb")
	if _, ok := m["-p/memory/"+filepath.Base(kept[0])]; ok {
		t.Fatal("kept copy listed")
	}
}

func TestBigFileInPieces(t *testing.T) {
	root, base, r, p := setup(t)
	big := bytes.Repeat([]byte("0123456789abcdef"), (Piece*2+1000)/16)
	src := filepath.Join(root, "-p", "big.jsonl")
	os.MkdirAll(filepath.Dir(src), 0o700)
	os.WriteFile(src, big, 0o600)
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.puts) != 3 || r.puts[0].Final || !r.puts[2].Final {
		t.Fatalf("pieces: %d", len(r.puts))
	}
	got, _ := os.ReadFile(filepath.Join(base, "claude-records", "mac.pb", "projects", "-p", "big.jsonl"))
	if !bytes.Equal(got, big) {
		t.Fatalf("copy %d bytes, want %d", len(got), len(big))
	}
}

func TestLinksNotFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	root, _, _, p := setup(t)
	write(t, filepath.Join(root, "-real", "memory", "a.md"), "x")
	os.Symlink(filepath.Join(root, "-real", "memory"), filepath.Join(root, "-alias"))
	files, err := Scan(root)
	if err != nil || len(files) != 1 {
		t.Fatalf("scan %v %v", files, err)
	}
	_ = p
}

func TestStoreRefusesBadPathsAndMissingDrive(t *testing.T) {
	s := OpenStore(t.TempDir())
	for _, bad := range []string{"../x", "/etc/passwd", "a/../../x", `a\b`, "C:/x", ""} {
		if _, err := s.Write(Put{Host: "h.pb", Path: bad, Final: true, Data: strings.NewReader("x")}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err := s.Write(Put{Host: "../h", Path: "a", Final: true, Data: strings.NewReader("x")}); err == nil {
		t.Fatal("accepted bad host")
	}
	gone := OpenStore(filepath.Join(t.TempDir(), "unplugged"))
	if _, err := gone.Write(Put{Host: "h.pb", Path: "a", Final: true, Data: strings.NewReader("x")}); err == nil {
		t.Fatal("wrote with the drive away")
	}
	if _, err := os.Stat(gone.Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created the copy under a missing drive")
	}
}

func TestAppendMismatch(t *testing.T) {
	s := OpenStore(t.TempDir())
	s.Write(Put{Host: "h.pb", Path: "a.jsonl", Final: true, Data: strings.NewReader("hello\n")})
	if _, err := s.Write(Put{Host: "h.pb", Path: "a.jsonl", Offset: 6, Check: "nope", Final: true, Data: strings.NewReader("x")}); !errors.Is(err, ErrMismatch) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Write(Put{Host: "h.pb", Path: "a.jsonl", Offset: 3, Final: true, Data: strings.NewReader("x")}); !errors.Is(err, ErrMismatch) {
		t.Fatalf("wrong offset: %v", err)
	}
}
