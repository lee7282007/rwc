package personal

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

// Real-shaped ids: registry user ids are lowercase UUIDs, iPhone device ids
// are identifierForVendor UUIDs, and calendar ids are EventKit identifiers.
const (
	rawOwner   = "3f2b8c1e-7a4d-4e21-9b6f-0c5d8e7a1b23"
	rawOwner2  = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	rawPhone   = "6F1C2A9E-3B4D-4E5F-8A7B-9C0D1E2F3A4B"
	rawPhone2  = "0B5E8D7C-1A2B-4C3D-8E9F-A0B1C2D3E4F5"
	rawWorkCal = "E1C9A6A2-5B53-4D0B-9E5F-6C1B8F0D2A11"
)

// rawFP is a fingerprint in the phone's format: 64 lowercase hex digits.
func rawFP(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// openRawStore opens a real node main database (one connection, as on the
// node) in a temp dir and the phone-data store on it. The *sql.DB is for
// seeding and inspecting rows with raw SQL.
func openRawStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := Open(db.SQL())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s, db.SQL()
}

func TestOpenCreatesThePhoneTablesAndRunsAgainOnEveryStart(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(db.SQL()); err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := Open(db.SQL()); err != nil {
		t.Fatalf("second Open on the same database: %v", err)
	}
	if _, err := db.SQL().Exec(`INSERT INTO phone_contacts (owner_user_id, device_id, item_key, display_name, fingerprint)
		VALUES (?, ?, '410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson', '何伟', ?)`,
		rawOwner, rawPhone, rawFP("何伟 v1")); err != nil {
		t.Fatalf("insert: %v", err)
	}
	db.Close()

	db2, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if _, err := Open(db2.SQL()); err != nil {
		t.Fatalf("Open after a restart: %v", err)
	}
	var n int
	if err := db2.SQL().QueryRow(`SELECT count(*) FROM phone_contacts`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("contacts after restart = %d, %v; want the 1 row kept", n, err)
	}
	if err := db2.SQL().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN
		('phone_events', 'phone_contacts', 'phone_sync_state',
		 'idx_phone_events_owner_sort', 'idx_phone_contacts_owner_name')`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("schema objects = %d, %v; want 3 tables and 2 indexes", n, err)
	}
}

func TestPhoneRowsAreUniquePerOwnerDeviceAndKey(t *testing.T) {
	_, db := openRawStore(t)
	insert := func(owner, device string) error {
		_, err := db.Exec(`INSERT INTO phone_events (owner_user_id, device_id, item_key) VALUES (?, ?, ?)`,
			owner, device, rawWorkCal+"|7D3F0B7C-2E45-4C1A-9B8E-5A6F7C8D9E0F|2026-09-30T01:20:00Z")
		return err
	}
	if err := insert(rawOwner, rawPhone); err != nil {
		t.Fatal(err)
	}
	if err := insert(rawOwner, rawPhone); err == nil {
		t.Fatal("a second row with the same owner, device and key was accepted")
	}
	if err := insert(rawOwner, rawPhone2); err != nil {
		t.Fatalf("same key from another device: %v", err)
	}
	if err := insert(rawOwner2, rawPhone); err != nil {
		t.Fatalf("same key under another account: %v", err)
	}
}

func TestPhoneTimeColumnsComeBackAsTheTextWritten(t *testing.T) {
	_, db := openRawStore(t)
	if _, err := db.Exec(`INSERT INTO phone_events (owner_user_id, device_id, item_key, all_day, start_date, end_date)
		VALUES (?, ?, ?, 1, '2026-10-01', '2026-10-07')`,
		rawOwner, rawPhone, rawWorkCal+"|8C1D2E3F-4A5B-4C6D-9E7F-0A1B2C3D4E5F|2026-10-01"); err != nil {
		t.Fatal(err)
	}
	var startDate, endDate string
	var deleted sql.NullString
	if err := db.QueryRow(`SELECT start_date, end_date, deleted_at FROM phone_events`).
		Scan(&startDate, &endDate, &deleted); err != nil {
		t.Fatal(err)
	}
	if startDate != "2026-10-01" || endDate != "2026-10-07" {
		t.Fatalf("read back %q %q, want 2026-10-01 2026-10-07; the driver must not turn dates into times",
			startDate, endDate)
	}
	if deleted.Valid {
		t.Fatalf("deleted_at = %q, want NULL (live) by default", deleted.String)
	}

	// The driver parses TEXT read from a column declared DATE, DATETIME or
	// TIMESTAMP into a time.Time, and database/sql formats that as RFC 3339
	// when it is scanned into a string. A date shows it ("2026-10-01" comes
	// back as "2026-10-01T00:00:00Z"), but a whole-second UTC instant comes
	// back as the same text, so for instants only the declared types tell (D5).
	var n int
	var notText string
	if err := db.QueryRow(`SELECT count(*), COALESCE(group_concat(
			CASE WHEN upper(p.type) <> 'TEXT' THEN m.name || '.' || p.name || ' ' || p.type END, ', '), '')
		FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table' AND m.name IN ('phone_events', 'phone_contacts', 'phone_sync_state')
		AND p.name IN ('start_at', 'end_at', 'start_date', 'end_date', 'sort_at', 'first_synced_at',
		               'updated_at', 'deleted_at', 'last_manifest_at')`).Scan(&n, &notText); err != nil {
		t.Fatal(err)
	}
	if n != 12 {
		t.Fatalf("found %d time columns, want 12 (8 in phone_events, 3 in phone_contacts, 1 in phone_sync_state)", n)
	}
	if notText != "" {
		t.Fatalf("time columns declared other than TEXT: %s; the driver would parse them into times", notText)
	}
}

func TestKindTable(t *testing.T) {
	for kind, want := range map[Kind]string{
		KindCalendar:      "phone_events",
		KindContacts:      "phone_contacts",
		Kind("reminders"): "",
	} {
		if got := kind.table(); got != want {
			t.Errorf("Kind(%q).table() = %q, want %q", kind, got, want)
		}
	}
}

func TestStoreTimeHelpers(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	at := time.Date(2026, 9, 30, 9, 20, 0, 500, cst)
	if got := fmtUTC(at); got != "2026-09-30T01:20:00Z" {
		t.Fatalf("fmtUTC = %q, want 2026-09-30T01:20:00Z", got)
	}
	back := parseUTC("2026-09-30T01:20:00Z")
	if !back.Equal(at.Truncate(time.Second)) || back.Location() != time.UTC {
		t.Fatalf("parseUTC = %v (%v), want the same instant in UTC", back, back.Location())
	}
	for _, bad := range []string{"", "2026-09-30 01:20:00", "2026-09-30", "garbage"} {
		if got := parseUTC(bad); !got.IsZero() {
			t.Errorf("parseUTC(%q) = %v, want zero", bad, got)
		}
	}
}

func TestEscapeLikeMatchesWildcardsLiterally(t *testing.T) {
	if got := escapeLike(`100%_a\b`); got != `100\%\_a\\b` {
		t.Fatalf("escapeLike = %q", got)
	}
}

func TestMarshalJSONKeepsHTMLCharactersAndHasNoNewline(t *testing.T) {
	got := marshalJSON([]string{"<何伟> & co"})
	if got != `["<何伟> & co"]` {
		t.Fatalf("marshalJSON = %q, want [\"<何伟> & co\"] unescaped and without a trailing newline", got)
	}
	if strings.HasSuffix(got, "\n") {
		t.Fatal("trailing newline kept")
	}
}

func TestNonNilTurnsNilIntoAnEmptyList(t *testing.T) {
	var none []string
	if got := nonNil(none); got == nil || len(got) != 0 {
		t.Fatalf("nonNil(nil) = %#v, want an empty non-nil slice", got)
	}
	if got := marshalJSON(nonNil(none)); got != "[]" {
		t.Fatalf("marshalJSON(nonNil(nil)) = %q, want []", got)
	}
	some := []string{"同事"}
	if got := nonNil(some); len(got) != 1 || got[0] != "同事" {
		t.Fatalf("nonNil(%v) = %v", some, got)
	}
}
