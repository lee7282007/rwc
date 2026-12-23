package wechat

import (
	"path/filepath"
	"testing"
)

// openReadOnly's DSN used the mattn/go-sqlite3-style "_busy_timeout" param;
// the vendored modernc.org/sqlite only recognizes "_pragma=busy_timeout(n)",
// so it was silently ignored and every read of a decrypted WeChat database
// got no timeout at all against a concurrent lock.
func TestOpenReadOnlyAppliesBusyTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message.db")
	buildPlainDB(t, path)

	db, err := openReadOnly(path)
	if err != nil {
		t.Fatalf("openReadOnly: %v", err)
	}
	defer db.Close()

	var timeout int
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", timeout)
	}
}
