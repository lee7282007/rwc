package wechat

import (
	"os"
	"path/filepath"
	"testing"
)

// makeFakeWeChat lays out an xwechat_files tree under home with one account and
// a handful of db files, and returns the account's wxid.
func makeFakeWeChat(t *testing.T, home string) string {
	t.Helper()
	wxid := "lixu_abc"
	base := filepath.Join(home, "Library/Containers/com.tencent.xinWeChat/Data/Documents/xwechat_files", wxid, "db_storage")
	files := []string{
		"message/message_0.db",
		"message/message_1.db",
		"message/message_fts.db",   // excluded
		"message/media_0.db",       // excluded
		"message/biz_message_0.db", // excluded
		"contact/contact.db",
		"session/session.db",
		"message/message_0.db-wal", // excluded (wal)
	}
	for _, f := range files {
		p := filepath.Join(base, f)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A non-account sibling that must be ignored.
	if err := os.MkdirAll(filepath.Join(home, "Library/Containers/com.tencent.xinWeChat/Data/Documents/xwechat_files/all_users"), 0700); err != nil {
		t.Fatal(err)
	}
	return wxid
}

func TestFindAccount(t *testing.T) {
	home := t.TempDir()
	wxid := makeFakeWeChat(t, home)

	acct, err := FindAccount(home)
	if err != nil {
		t.Fatalf("FindAccount: %v", err)
	}
	if acct.WxID != wxid {
		t.Fatalf("WxID = %q, want %q", acct.WxID, wxid)
	}
	if _, err := os.Stat(acct.DBStorageDir); err != nil {
		t.Fatalf("DBStorageDir not usable: %v", err)
	}
}

func TestFindAccountMissing(t *testing.T) {
	if _, err := FindAccount(t.TempDir()); err != ErrNoWeChat {
		t.Fatalf("FindAccount(empty) = %v, want ErrNoWeChat", err)
	}
}

func TestFindAccountAt(t *testing.T) {
	home := t.TempDir()
	moved := t.TempDir()
	wxid := makeFakeWeChat(t, moved)
	files := filepath.Join(moved, "Library/Containers/com.tencent.xinWeChat/Data/Documents/xwechat_files")
	for _, dir := range []string{
		filepath.Join(files, wxid), // one account's folder
		files,                      // xwechat_files itself
		filepath.Dir(files),        // the folder holding it
	} {
		acct, err := FindAccountAt(home, dir)
		if err != nil {
			t.Fatalf("FindAccountAt(%s): %v", dir, err)
		}
		if acct.WxID != wxid {
			t.Fatalf("FindAccountAt(%s).WxID = %q, want %q", dir, acct.WxID, wxid)
		}
		if want := filepath.Join(files, wxid, "db_storage"); acct.DBStorageDir != want {
			t.Fatalf("FindAccountAt(%s).DBStorageDir = %q, want %q", dir, acct.DBStorageDir, want)
		}
		if want := filepath.Join(home, "Library/Containers/com.tencent.xinWeChat/Data"); acct.ContainerDataDir != want {
			t.Fatalf("ContainerDataDir = %q, want %q", acct.ContainerDataDir, want)
		}
	}
}

func TestFindAccountAtIgnoresDefaultLocation(t *testing.T) {
	home := t.TempDir()
	makeFakeWeChat(t, home) // WeChat still in the default location
	for _, dir := range []string{"", t.TempDir(), filepath.Join(t.TempDir(), "gone")} {
		if _, err := FindAccountAt(home, dir); err != ErrNoWeChat {
			t.Fatalf("FindAccountAt(%q) = %v, want ErrNoWeChat", dir, err)
		}
	}
}

func TestListDBs(t *testing.T) {
	home := t.TempDir()
	makeFakeWeChat(t, home)
	acct, err := FindAccount(home)
	if err != nil {
		t.Fatal(err)
	}
	dbs, err := ListDBs(acct)
	if err != nil {
		t.Fatalf("ListDBs: %v", err)
	}
	got := map[string]bool{}
	for _, d := range dbs {
		got[d.RelPath] = true
		if d.Size == 0 || d.ModTime.IsZero() {
			t.Fatalf("db %s missing stat", d.RelPath)
		}
	}
	want := []string{"message/message_0.db", "message/message_1.db", "contact/contact.db", "session/session.db"}
	for _, w := range want {
		if !got[w] {
			t.Fatalf("ListDBs missing %s (got %v)", w, got)
		}
	}
	for _, bad := range []string{"message/message_fts.db", "message/media_0.db", "message/biz_message_0.db", "message/message_0.db-wal"} {
		if got[bad] {
			t.Fatalf("ListDBs should exclude %s", bad)
		}
	}
}
