//go:build wechatlive

package wechat

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// go test -tags wechatlive -run TestLiveMirror -v ./wechat
// WECHAT_LIVE_DIR: where the mirror goes; WECHAT_LIVE_MINUTES: how long to poll.
func TestLiveMirror(t *testing.T) {
	home, _ := os.UserHomeDir()
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("WECHAT_LIVE_DIR")
	if dir == "" {
		t.Fatal("WECHAT_LIVE_DIR")
	}
	refs, err := ListDBs(acct)
	if err != nil {
		t.Fatal(err)
	}
	var k pageKeys
	full := filepath.Join(dir, "full")
	os.MkdirAll(full, 0700)
	for _, ref := range refs {
		key, err := LoadKey(acct.WxID, ref.RelPath)
		if err != nil {
			t.Fatalf("%s: key: %v", ref.RelPath, err)
		}
		a := filepath.Join(full, mirrorName(ref.RelPath))
		if err := defaultDecrypt(ref.AbsPath, key, a); err != nil {
			t.Fatalf("%s: full decrypt: %v", ref.RelPath, err)
		}
		start := time.Now()
		var b string
		var st MirrorStats
		for i := 0; i < 5; i++ {
			if b, st, err = k.mirrorDB(dir, ref.AbsPath, ref.RelPath, key); err == nil {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			t.Fatalf("%s: mirror: %v", ref.RelPath, err)
		}
		t.Logf("%s: first mirror %v: %+v (WAL %d bytes)", ref.RelPath, time.Since(start).Round(time.Millisecond), st, ref.WALSize)
		ca, cb := countRows(t, a), countRows(t, b)
		t.Logf("%s: rows old way %d, mirror %d, integrity %s", ref.RelPath, ca, cb, integrity(t, b))
		start = time.Now()
		_, st, err = k.mirrorDB(dir, ref.AbsPath, ref.RelPath, key)
		t.Logf("%s: second pass %v: %+v err=%v", ref.RelPath, time.Since(start).Round(time.Millisecond), st, err)
	}
	os.RemoveAll(full)

	mins := 5
	if v := os.Getenv("WECHAT_LIVE_MINUTES"); v != "" {
		if _, err := fmt.Sscan(v, &mins); err != nil {
			t.Fatal(err)
		}
	}
	lastMain := map[string]time.Time{}
	for _, ref := range refs {
		lastMain[ref.RelPath] = ref.ModTime
	}
	deadline := time.Now().Add(time.Duration(mins) * time.Minute)
	total := 0
	for time.Now().Before(deadline) {
		time.Sleep(30 * time.Second)
		refs, _ = ListDBs(acct)
		for _, ref := range refs {
			key, _ := LoadKey(acct.WxID, ref.RelPath)
			start := time.Now()
			b, st, err := k.mirrorDB(dir, ref.AbsPath, ref.RelPath, key)
			total += st.Written
			cp := ""
			if !ref.ModTime.Equal(lastMain[ref.RelPath]) {
				cp = " (main file changed: checkpoint)"
				lastMain[ref.RelPath] = ref.ModTime
			}
			rows := -1
			if err == nil {
				rows = countRows(t, b)
			}
			t.Logf("%s %s: %v written=%d/%d fromWAL=%d rows=%d err=%v%s", time.Now().Format("15:04:05"), ref.RelPath,
				time.Since(start).Round(time.Millisecond), st.Written, st.Pages, st.FromWAL, rows, err, cp)
		}
	}
	t.Logf("polling: %d pages written in total (%d KB)", total, total*4)
}

func countRows(t *testing.T, path string) int {
	db, err := openReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	names := tableNames(t, db)
	n := 0
	for _, name := range names {
		var c int
		if err := db.QueryRow(`SELECT count(*) FROM "` + name + `"`).Scan(&c); err == nil {
			n += c
		}
	}
	return n
}

func tableNames(t *testing.T, db *sql.DB) []string {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		if !strings.HasPrefix(s, "sqlite_") {
			out = append(out, s)
		}
	}
	return out
}

func integrity(t *testing.T, path string) string {
	db, err := openReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var s string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&s); err != nil {
		return err.Error()
	}
	return s
}
