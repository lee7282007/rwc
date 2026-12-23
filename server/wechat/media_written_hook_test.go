package wechat

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
)

// recordMediaWrites points the media hook at a list until the test ends.
func recordMediaWrites(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	SetMediaWrittenHook(func(dest string) {
		mu.Lock()
		defer mu.Unlock()
		if _, err := os.Stat(dest); err != nil {
			t.Errorf("hook ran before %s was in place: %v", dest, err)
		}
		got = append(got, dest)
	})
	t.Cleanup(func() { SetMediaWrittenHook(nil) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), got...)
		sort.Strings(out)
		return out
	}
}

// Each media file put in place under wechat-media is told to the hook once,
// with its path; a pass that writes nothing tells nothing.
func TestMediaWrittenHookRunsOnceForEachFilePutInPlace(t *testing.T) {
	writes := recordMediaWrites(t)
	acctRoot := filepath.Join(t.TempDir(), "account")
	for rel, body := range map[string]string{
		"msg/file/a.pdf":   "same-bytes",
		"msg/video/a.mp4":  "same-bytes",
		"msg/attach/b.bin": "unique-bytes",
	} {
		path := filepath.Join(acctRoot, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := testStore(t)
	dataDir := t.TempDir()
	m := NewMediaImporter(s, &Account{WxID: "test", DBStorageDir: filepath.Join(acctRoot, "db_storage")}, dataDir)
	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatalf("ImportOnce: %v", err)
	}
	assets, err := s.MediaAssets()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, a := range assets {
		want = append(want, filepath.Join(dataDir, "wechat-media", a.RelPath))
	}
	sort.Strings(want)
	got := writes()
	if len(got) != len(want) || len(want) != 2 {
		t.Fatalf("hook calls = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("hook calls = %q, want %q", got, want)
		}
	}

	if _, err := m.ImportOnce(context.Background()); err != nil {
		t.Fatalf("second ImportOnce: %v", err)
	}
	if got := writes(); len(got) != 2 {
		t.Fatalf("a pass that wrote nothing told the hook: %q", got)
	}
}

func TestMediaWrittenHookRunsForAWrittenFileAndNotForAFailedOne(t *testing.T) {
	writes := recordMediaWrites(t)
	dir := t.TempDir()
	dest := filepath.Join(dir, "ab", "voice.silk")
	if err := atomicWrite(dest, []byte("voice")); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src.bin")
	if err := os.WriteFile(src, []byte("bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := atomicCopy(src, filepath.Join(dir, "cd", "copy.bin"), 999); err == nil {
		t.Fatal("a copy of the wrong size succeeded")
	}
	if got := writes(); len(got) != 1 || got[0] != dest {
		t.Fatalf("hook calls = %q, want [%s]", got, dest)
	}
}
