package database

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

const testPhone = "13800000001"

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func issue(t *testing.T, db *DB, phone, code, ip string) time.Duration {
	t.Helper()
	wait, err := db.IssueSMSCode(phone, code, ip, 5*time.Minute)
	if err != nil {
		t.Fatalf("issue code: %v", err)
	}
	return wait
}

// age makes every code issued so far look d older.
func age(t *testing.T, db *DB, d time.Duration) {
	t.Helper()
	by := fmt.Sprintf("-%d seconds", int(d.Seconds()))
	if _, err := db.conn.Exec(`UPDATE sms_codes SET created_at = datetime(created_at, ?), expires_at = datetime(expires_at, ?)`, by, by); err != nil {
		t.Fatalf("age codes: %v", err)
	}
}

func verify(t *testing.T, db *DB, phone, code string) bool {
	t.Helper()
	ok, err := db.VerifySMSCode(phone, code)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	return ok
}

func TestVerifySMSCodeRefusesAnExpiredCode(t *testing.T) {
	db := openTestDB(t)
	issue(t, db, testPhone, "123456", "")
	age(t, db, 5*time.Minute+time.Second)
	if verify(t, db, testPhone, "123456") {
		t.Error("a code still worked after five minutes")
	}
}

func TestANewCodeReplacesTheOldOne(t *testing.T) {
	db := openTestDB(t)
	issue(t, db, testPhone, "111111", "")
	age(t, db, time.Minute)
	if wait := issue(t, db, testPhone, "222222", ""); wait != 0 {
		t.Fatalf("refused after a minute: wait %v", wait)
	}
	if verify(t, db, testPhone, "111111") {
		t.Error("the old code still worked")
	}
	if !verify(t, db, testPhone, "222222") {
		t.Error("the new code did not work")
	}
}

func TestIssueSMSCodeLimitsOnePhone(t *testing.T) {
	db := openTestDB(t)
	for i := 0; i < 5; i++ {
		if wait := issue(t, db, testPhone, "111111", ""); wait != 0 {
			t.Fatalf("code %d refused: wait %v", i+1, wait)
		}
		age(t, db, time.Minute)
	}
	wait := issue(t, db, testPhone, "111111", "")
	if wait < 54*time.Minute || wait > 56*time.Minute {
		t.Errorf("sixth code within the hour: wait %v, want about 55m", wait)
	}
	if other := issue(t, db, "13800000002", "111111", ""); other != 0 {
		t.Errorf("another phone was held back: wait %v", other)
	}
	age(t, db, time.Hour)
	for i := 0; i < 5; i++ {
		if wait := issue(t, db, testPhone, "111111", ""); wait != 0 {
			t.Fatalf("code %d of the next hour refused: wait %v", i+1, wait)
		}
		age(t, db, time.Minute)
	}
	age(t, db, time.Hour)
	if wait := issue(t, db, testPhone, "111111", ""); wait < 20*time.Hour {
		t.Errorf("eleventh code of the day: wait %v, want most of a day", wait)
	}
}

func TestIssueSMSCodeLimitsOneAddress(t *testing.T) {
	db := openTestDB(t)
	for i := 0; i < 30; i++ {
		if wait := issue(t, db, fmt.Sprintf("138000001%02d", i), "111111", "203.0.113.9"); wait != 0 {
			t.Fatalf("code %d refused: wait %v", i+1, wait)
		}
	}
	if issue(t, db, testPhone, "111111", "203.0.113.9") == 0 {
		t.Error("the 31st code in an hour from one address went out")
	}
	if wait := issue(t, db, testPhone, "111111", "203.0.113.10"); wait != 0 {
		t.Errorf("another address was held back: wait %v", wait)
	}
}

func TestIssueSMSCodeLimitsTheWholeServicePerDay(t *testing.T) {
	db := openTestDB(t)
	for i := 0; i < 500; i++ {
		if _, err := db.conn.Exec(`INSERT INTO sms_codes (phone, code, expires_at) VALUES (?, '111111', datetime('now'))`, fmt.Sprintf("1390000%04d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if issue(t, db, testPhone, "111111", "") == 0 {
		t.Error("the 501st code of the day went out")
	}
}

func TestCleanupKeepsWhatTheLimitsCount(t *testing.T) {
	db := openTestDB(t)
	issue(t, db, testPhone, "111111", "")
	verify(t, db, testPhone, "111111")
	if err := db.CleanExpiredSMSCodes(); err != nil {
		t.Fatal(err)
	}
	if issue(t, db, testPhone, "111111", "") == 0 {
		t.Error("cleanup reset the limits")
	}
	age(t, db, 25*time.Hour)
	if err := db.CleanExpiredSMSCodes(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.conn.QueryRow(`SELECT COUNT(*) FROM sms_codes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d codes left after a day, want 0", n)
	}
}

func TestOpenAddsTheLimitColumnsToAnOlderDatabase(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	path := onlyDatabaseFile(t, dir)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`ALTER TABLE sms_codes DROP COLUMN ip`, `ALTER TABLE sms_codes DROP COLUMN attempts`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	issue(t, db, testPhone, "111111", "")
	if !verify(t, db, testPhone, "111111") {
		t.Error("login does not work on an upgraded database")
	}
}

func onlyDatabaseFile(t *testing.T, dir string) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, "*.db"))
	if err != nil || len(found) != 1 {
		t.Fatalf("database files: %v %v", found, err)
	}
	return found[0]
}
