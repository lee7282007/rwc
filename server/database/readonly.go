package database

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// OpenReadOnly opens an existing main database for reading only, without
// migrations or pragma writes. The DSN is built as cmd/fixtakenzone's openDB
// does: url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery:
// "mode=ro&_pragma=busy_timeout(5000)"}; one connection; Ping. A missing file
// is an error and is never created; every write fails (SQLITE_READONLY).
// For developer tools such as cmd/facecalib; the node never calls it.
func OpenReadOnly(path string) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("database: open read-only: %w", err)
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("database: open read-only: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("database: open read-only: %w", err)
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("database: open read-only: %w", err)
	}
	return &DB{conn: conn}, nil
}
