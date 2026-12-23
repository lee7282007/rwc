package wechat

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Account identifies one signed-in WeChat account's local store.
type Account struct {
	WxID         string
	DBStorageDir string
	// ContainerDataDir is WeChat's sandbox Data folder, which keeps the image
	// key metadata (kvcomm) even after the chat files are moved to another
	// disk. Empty means it is found above DBStorageDir.
	ContainerDataDir string
}

// DBRef is one source database to sync, with the stat used to detect changes.
type DBRef struct {
	RelPath string // forward-slash path under DBStorageDir, e.g. "message/message_0.db"
	AbsPath string
	ModTime time.Time
	Size    int64
	// WALModTime and WALSize are the write-ahead log's ("-wal" beside it),
	// zero when there is none. WeChat writes new messages there first.
	WALModTime time.Time
	WALSize    int64
}

// stamp is what tells a changed database: the later change time of the file
// and its WAL, in nanoseconds (a WAL is rewritten in place at the same size,
// often within a second), and their sizes together.
func (r DBRef) stamp() (mtime, size int64) {
	t := r.ModTime
	if r.WALModTime.After(t) {
		t = r.WALModTime
	}
	return t.UnixNano(), r.Size + r.WALSize
}

// ErrNoWeChat means no signed-in WeChat account store was found under home.
var ErrNoWeChat = errors.New("wechat: data dir not found")

// containerDataRel is WeChat's sandbox Data folder relative to the user's
// home directory; containerRel is its default chat-file location inside it.
const (
	containerDataRel = "Library/Containers/com.tencent.xinWeChat/Data"
	containerRel     = containerDataRel + "/Documents/xwechat_files"
)

// FindAccount locates the first account in WeChat's default location under
// home that has a db_storage directory.
func FindAccount(home string) (*Account, error) {
	return findAccountIn(filepath.Join(home, containerRel))
}

// FindAccountAt locates the account in a folder the user picked after moving
// WeChat's files off the default location: one account's folder (the one
// holding db_storage), xwechat_files itself, or the folder holding
// xwechat_files. The default location is not looked at. home still gives
// WeChat's sandbox, which keeps the image key metadata.
func FindAccountAt(home, dir string) (*Account, error) {
	if dir == "" {
		return nil, ErrNoWeChat
	}
	dir = filepath.Clean(dir)
	var acct *Account
	dbDir := filepath.Join(dir, "db_storage")
	if info, err := os.Stat(dbDir); err == nil && info.IsDir() {
		acct = &Account{WxID: filepath.Base(dir), DBStorageDir: dbDir}
	} else if a, err := findAccountIn(filepath.Join(dir, "xwechat_files")); err == nil {
		acct = a
	} else if a, err := findAccountIn(dir); err == nil {
		acct = a
	} else {
		return nil, ErrNoWeChat
	}
	acct.ContainerDataDir = filepath.Join(home, containerDataRel)
	return acct, nil
}

// findAccountIn returns the first account folder under root that has a
// db_storage directory. all_users and other non-account entries are skipped.
func findAccountIn(root string) (*Account, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, ErrNoWeChat
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "all_users" {
			continue
		}
		dbDir := filepath.Join(root, e.Name(), "db_storage")
		if info, err := os.Stat(dbDir); err == nil && info.IsDir() {
			return &Account{WxID: e.Name(), DBStorageDir: dbDir}, nil
		}
	}
	return nil, ErrNoWeChat
}

// messageDBPattern matches the primary per-chat message shards message_N.db,
// excluding fts/media/resource/biz variants.
var messageDBPattern = regexp.MustCompile(`^message_\d+\.db$`)

// mediaDBPattern matches WeChat's media shards media_N.db under message/,
// which hold voice audio. Only the voice export reads them; text sync does not.
var mediaDBPattern = regexp.MustCompile(`^media_\d+\.db$`)

// listMediaDBs returns every message/media_N.db shard, in name order. WAL and
// SHM sidecars and every other database are excluded; an account without a
// message folder has none.
func listMediaDBs(a *Account) ([]DBRef, error) {
	dir := filepath.Join(a.DBStorageDir, "message")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []DBRef
	for _, e := range entries {
		if e.IsDir() || !mediaDBPattern.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if os.IsNotExist(err) {
			continue // removed since the folder was read
		}
		if err != nil {
			return nil, err
		}
		out = append(out, DBRef{
			RelPath: "message/" + e.Name(),
			AbsPath: filepath.Join(dir, e.Name()),
			ModTime: info.ModTime(),
			Size:    info.Size(),
		})
	}
	return out, nil
}

// ListDBs returns the source databases worth syncing: the message shards, the
// contact database, and the session database. WAL and SHM sidecars and the
// fts/media/resource/biz variants are excluded.
func ListDBs(a *Account) ([]DBRef, error) {
	var out []DBRef
	err := filepath.WalkDir(a.DBStorageDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(a.DBStorageDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !wantDB(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		ref := DBRef{
			RelPath: rel,
			AbsPath: path,
			ModTime: info.ModTime(),
			Size:    info.Size(),
		}
		if wal, err := os.Stat(path + "-wal"); err == nil {
			ref.WALModTime, ref.WALSize = wal.ModTime(), wal.Size()
		}
		out = append(out, ref)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// wantDB reports whether a db_storage-relative path is a database we sync.
func wantDB(rel string) bool {
	if strings.HasSuffix(rel, "-wal") || strings.HasSuffix(rel, "-shm") {
		return false
	}
	switch rel {
	case "contact/contact.db", "session/session.db":
		return true
	}
	if strings.HasPrefix(rel, "message/") {
		return messageDBPattern.MatchString(strings.TrimPrefix(rel, "message/"))
	}
	return false
}
