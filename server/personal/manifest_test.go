package personal

import (
	"database/sql"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// manifestCST pins the node's time zone to China Standard Time for the test.
func manifestCST(t *testing.T) {
	t.Helper()
	old := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	t.Cleanup(func() { time.Local = old })
}

// rawEventKey is a calendar key as the phone builds it:
// calendar id | event id | this occurrence's start (UTC stamp, or the date
// for an all-day event).
func rawEventKey(eventID, start string) string {
	return rawWorkCal + "|" + eventID + "|" + start
}

// rawTimedEvent stores a timed event row the way SaveEvents would.
// deletedAt "" leaves the row live.
func rawTimedEvent(t *testing.T, db *sql.DB, owner, device, key, fp, startAt, endAt, deletedAt string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO phone_events (owner_user_id, device_id, item_key, calendar_id, calendar_name,
		account_name, title, all_day, start_at, end_at, time_zone, sort_at, fingerprint, first_synced_at, updated_at, deleted_at)
		VALUES (?, ?, ?, ?, '工作', 'iCloud', '项目评审', 0, ?, ?, 'Asia/Shanghai', ?, ?,
		        '2026-09-01T02:00:00Z', '2026-09-01T02:00:00Z', NULLIF(?, ''))`,
		owner, device, key, rawWorkCal, startAt, endAt, startAt, fp, deletedAt); err != nil {
		t.Fatalf("seed timed event %s: %v", key, err)
	}
}

// rawAllDayEvent stores an all-day event row; endDate is the inclusive last
// day and sort_at the node-local (CST) midnight of startDate.
func rawAllDayEvent(t *testing.T, db *sql.DB, owner, device, key, fp, startDate, endDate, deletedAt string) {
	t.Helper()
	day, err := time.ParseInLocation(dateLayout, startDate, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO phone_events (owner_user_id, device_id, item_key, calendar_id, calendar_name,
		account_name, title, all_day, start_date, end_date, sort_at, fingerprint, first_synced_at, updated_at, deleted_at)
		VALUES (?, ?, ?, ?, '中国节假日', '订阅日历', '中秋节', 1, ?, ?, ?, ?,
		        '2026-09-01T02:00:00Z', '2026-09-01T02:00:00Z', NULLIF(?, ''))`,
		owner, device, key, rawWorkCal, startDate, endDate, fmtUTC(day), fp, deletedAt); err != nil {
		t.Fatalf("seed all-day event %s: %v", key, err)
	}
}

// rawContact stores a contact row first synced in 2019.
func rawContact(t *testing.T, db *sql.DB, owner, device, key, fp, displayName, deletedAt string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO phone_contacts (owner_user_id, device_id, item_key, display_name, fingerprint,
		first_synced_at, updated_at, deleted_at)
		VALUES (?, ?, ?, ?, ?, '2019-05-01T08:00:00Z', '2019-05-01T08:00:00Z', NULLIF(?, ''))`,
		owner, device, key, displayName, fp, deletedAt); err != nil {
		t.Fatalf("seed contact %s: %v", key, err)
	}
}

// rawDeletedAt reads a row's deleted_at ("" when live); the row must exist.
func rawDeletedAt(t *testing.T, db *sql.DB, table, owner, device, key string) string {
	t.Helper()
	var at string
	err := db.QueryRow(`SELECT COALESCE(deleted_at, '') FROM `+table+`
		WHERE owner_user_id = ? AND device_id = ? AND item_key = ?`, owner, device, key).Scan(&at)
	if err != nil {
		t.Fatalf("read %s %s: %v", table, key, err)
	}
	return at
}

// manifestOf builds a manifest from key, fp pairs.
func manifestOf(pairs ...string) []ManifestItem {
	var items []ManifestItem
	for i := 0; i+1 < len(pairs); i += 2 {
		items = append(items, ManifestItem{Key: pairs[i], FP: pairs[i+1]})
	}
	return items
}

// iOS Contacts identifiers.
const (
	rawHeWei       = "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson"
	rawYangYunpeng = "5B2C7E19-8D3A-4F60-9A1B-2C3D4E5F6071:ABPerson"
	rawZhangMin    = "7A9D3E55-1C2B-4D8E-8F90-A1B2C3D4E5F6:ABPerson"
)

func TestManifestAsksForNewAndChangedItemsOnly(t *testing.T) {
	s, db := openRawStore(t)
	same := rawEventKey("1A2B3C4D-0000-4000-8000-000000000001", "2026-10-08T01:00:00Z")
	changed := rawEventKey("1A2B3C4D-0000-4000-8000-000000000002", "2026-10-09T01:00:00Z")
	added := rawEventKey("1A2B3C4D-0000-4000-8000-000000000003", "2026-10-10T01:00:00Z")
	rawTimedEvent(t, db, rawOwner, rawPhone, same, rawFP("same"), "2026-10-08T01:00:00Z", "2026-10-08T02:00:00Z", "")
	rawTimedEvent(t, db, rawOwner, rawPhone, changed, rawFP("changed v1"), "2026-10-09T01:00:00Z", "2026-10-09T02:00:00Z", "")

	now := time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC)
	res, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone,
		manifestOf(added, rawFP("added"), changed, rawFP("changed v2"), same, rawFP("same")), now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{changed, added}; !reflect.DeepEqual(res.Need, want) {
		t.Fatalf("Need = %v, want %v (changed and new, sorted; unchanged left out)", res.Need, want)
	}
	if res.Total != 2 || res.Deleted != 0 {
		t.Fatalf("Total = %d, Deleted = %d; want 2 rows on the node and nothing deleted", res.Total, res.Deleted)
	}
}

func TestManifestMarksMissingRowsDeletedAndRestoresThemWhenTheyReturn(t *testing.T) {
	s, db := openRawStore(t)
	rawContact(t, db, rawOwner, rawPhone, rawHeWei, rawFP("何伟"), "何伟", "")
	rawContact(t, db, rawOwner, rawPhone, rawYangYunpeng, rawFP("杨云鹏"), "杨云鹏", "")
	rawContact(t, db, rawOwner, rawPhone, rawZhangMin, rawFP("张敏"), "张敏", "")

	first := time.Date(2026, 9, 30, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	res, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone,
		manifestOf(rawHeWei, rawFP("何伟"), rawYangYunpeng, rawFP("杨云鹏")), first)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 1 || res.Total != 2 || res.Need == nil || len(res.Need) != 0 {
		t.Fatalf("first manifest = %+v; want 1 deleted, 2 live, need []", res)
	}
	if got := rawDeletedAt(t, db, "phone_contacts", rawOwner, rawPhone, rawZhangMin); got != "2026-09-30T02:00:00Z" {
		t.Fatalf("张敏 deleted_at = %q, want the manifest time in UTC", got)
	}

	second := first.Add(time.Hour)
	res, err = s.ApplyManifest(KindContacts, rawOwner, rawPhone, manifestOf(rawHeWei, rawFP("何伟")), second)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 1 || res.Total != 1 {
		t.Fatalf("second manifest = %+v; want only 杨云鹏 newly deleted and 1 live", res)
	}
	if got := rawDeletedAt(t, db, "phone_contacts", rawOwner, rawPhone, rawZhangMin); got != "2026-09-30T02:00:00Z" {
		t.Fatalf("张敏 deleted_at = %q; an already deleted row keeps its first deletion time", got)
	}

	third := second.Add(time.Hour)
	res, err = s.ApplyManifest(KindContacts, rawOwner, rawPhone,
		manifestOf(rawHeWei, rawFP("何伟"), rawYangYunpeng, rawFP("杨云鹏"), rawZhangMin, rawFP("张敏 新号码")), third)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{rawZhangMin}; !reflect.DeepEqual(res.Need, want) || res.Deleted != 0 || res.Total != 3 {
		t.Fatalf("third manifest = %+v; want need [张敏] (fp changed; 杨云鹏 unchanged), 0 deleted, 3 live", res)
	}
	for _, key := range []string{rawYangYunpeng, rawZhangMin} {
		if got := rawDeletedAt(t, db, "phone_contacts", rawOwner, rawPhone, key); got != "" {
			t.Fatalf("%s deleted_at = %q after it came back, want live", key, got)
		}
	}
}

func TestEmptyManifestMarksNothingDeleted(t *testing.T) {
	s, db := openRawStore(t)
	rawContact(t, db, rawOwner, rawPhone, rawHeWei, rawFP("何伟"), "何伟", "")
	rawContact(t, db, rawOwner, rawPhone, rawYangYunpeng, rawFP("杨云鹏"), "杨云鹏", "")
	future := rawEventKey("1A2B3C4D-0000-4000-8000-000000000004", "2026-10-12T06:00:00Z")
	rawTimedEvent(t, db, rawOwner, rawPhone, future, rawFP("future"), "2026-10-12T06:00:00Z", "2026-10-12T07:00:00Z", "")

	now := time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC)
	res, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || res.Total != 2 || res.Need == nil || len(res.Need) != 0 {
		t.Fatalf("empty contacts manifest = %+v; want nothing deleted, 2 live, need []", res)
	}
	res, err = s.ApplyManifest(KindCalendar, rawOwner, rawPhone, []ManifestItem{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || res.Total != 1 {
		t.Fatalf("empty calendar manifest = %+v; want nothing deleted, 1 live", res)
	}
	for table, key := range map[string]string{"phone_contacts": rawHeWei, "phone_events": future} {
		if got := rawDeletedAt(t, db, table, rawOwner, rawPhone, key); got != "" {
			t.Fatalf("%s %s deleted_at = %q, want live", table, key, got)
		}
	}
	states, err := s.SyncStates(rawOwner, KindContacts)
	if err != nil || len(states) != 1 || states[0].Count != 0 || !states[0].LastManifestAt.Equal(now) {
		t.Fatalf("SyncStates = %+v, %v; the empty manifest is still recorded, with 0 keys", states, err)
	}
}

func TestManifestOnlyTouchesItsOwnAccountDeviceAndKind(t *testing.T) {
	s, db := openRawStore(t)
	rawContact(t, db, rawOwner, rawPhone, rawHeWei, rawFP("何伟"), "何伟", "")
	rawContact(t, db, rawOwner, rawPhone2, rawHeWei, rawFP("何伟"), "何伟", "")
	rawContact(t, db, rawOwner, rawPhone2, rawYangYunpeng, rawFP("杨云鹏"), "杨云鹏", "")
	rawContact(t, db, rawOwner2, rawPhone, rawHeWei, rawFP("何伟"), "何伟", "")
	meeting := rawEventKey("1A2B3C4D-0000-4000-8000-000000000005", "2026-10-12T06:00:00Z")
	rawTimedEvent(t, db, rawOwner, rawPhone, meeting, rawFP("meeting"), "2026-10-12T06:00:00Z", "2026-10-12T07:00:00Z", "")

	now := time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC)
	res, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, manifestOf(rawYangYunpeng, rawFP("杨云鹏")), now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{rawYangYunpeng}; !reflect.DeepEqual(res.Need, want) {
		t.Fatalf("Need = %v, want %v: another device's copy does not count", res.Need, want)
	}
	if res.Deleted != 1 || res.Total != 0 {
		t.Fatalf("result = %+v; want only this phone's 何伟 deleted and nothing live", res)
	}
	if got := rawDeletedAt(t, db, "phone_contacts", rawOwner, rawPhone, rawHeWei); got != "2026-09-30T02:00:00Z" {
		t.Fatalf("this phone's 何伟 deleted_at = %q", got)
	}
	for _, other := range []struct{ table, owner, device, key string }{
		{"phone_contacts", rawOwner, rawPhone2, rawHeWei},
		{"phone_contacts", rawOwner2, rawPhone, rawHeWei},
		{"phone_events", rawOwner, rawPhone, meeting},
	} {
		if got := rawDeletedAt(t, db, other.table, other.owner, other.device, other.key); got != "" {
			t.Fatalf("%+v was marked deleted (%q) by another account's, device's or kind's manifest", other, got)
		}
	}
}

func TestManifestRecordsTheSyncState(t *testing.T) {
	s, _ := openRawStore(t)
	k1 := rawEventKey("4E5F6071-0000-4000-8000-000000000001", "2026-10-08T01:00:00Z")
	k2 := rawEventKey("4E5F6071-0000-4000-8000-000000000002", "2026-10-09T01:00:00Z")
	k3 := rawEventKey("4E5F6071-0000-4000-8000-000000000003", "2026-10-10")
	first := time.Date(2026, 9, 30, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if _, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone,
		manifestOf(k1, rawFP("1"), k2, rawFP("2"), k3, rawFP("3")), first); err != nil {
		t.Fatal(err)
	}
	second := first.Add(10 * time.Minute)
	if _, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone, manifestOf(k1, rawFP("1")), second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone2, nil, first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, manifestOf(rawHeWei, rawFP("何伟")), first); err != nil {
		t.Fatal(err)
	}

	states, err := s.SyncStates(rawOwner, KindCalendar)
	if err != nil {
		t.Fatal(err)
	}
	want := []SyncState{
		{DeviceID: rawPhone2, Kind: KindCalendar, LastManifestAt: first.UTC(), Count: 0},
		{DeviceID: rawPhone, Kind: KindCalendar, LastManifestAt: second.UTC(), Count: 1},
	}
	if !reflect.DeepEqual(states, want) {
		t.Fatalf("SyncStates(calendar) = %+v\nwant %+v (one row per device, ordered by device id, latest manifest)", states, want)
	}
	if states, err := s.SyncStates(rawOwner, KindContacts); err != nil || len(states) != 1 || states[0].Count != 1 {
		t.Fatalf("SyncStates(contacts) = %+v, %v", states, err)
	}
	if states, err := s.SyncStates(rawOwner2, KindCalendar); err != nil || len(states) != 0 {
		t.Fatalf("another account's SyncStates = %+v, %v; want none", states, err)
	}
}

func TestManifestWithFortyThousandKeys(t *testing.T) {
	s, db := openRawStore(t)
	key := func(i int) string { return fmt.Sprintf("%08X-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson", i) }
	gone := "FFFFFFFF-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson"
	rawContact(t, db, rawOwner, rawPhone, key(0), rawFP("0"), "联系人 0", "")
	rawContact(t, db, rawOwner, rawPhone, key(1), rawFP("1 old"), "联系人 1", "")
	rawContact(t, db, rawOwner, rawPhone, gone, rawFP("gone"), "已删联系人", "")

	items := make([]ManifestItem, 0, 40000)
	for i := 40000 - 1; i >= 0; i-- {
		items = append(items, ManifestItem{Key: key(i), FP: rawFP(fmt.Sprint(i))})
	}
	res, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, items, time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ApplyManifest with 40,000 keys: %v", err)
	}
	if len(res.Need) != 39999 || !sort.StringsAreSorted(res.Need) {
		t.Fatalf("Need has %d keys (sorted %v); want 39999, sorted", len(res.Need), sort.StringsAreSorted(res.Need))
	}
	if res.Need[0] != key(1) {
		t.Fatalf("Need[0] = %q, want the changed key %q (the unchanged one is not needed)", res.Need[0], key(1))
	}
	if res.Deleted != 1 || res.Total != 2 {
		t.Fatalf("Deleted = %d, Total = %d; want 1 and 2", res.Deleted, res.Total)
	}
}

func TestManifestDuplicateKeysLastOneWins(t *testing.T) {
	s, db := openRawStore(t)
	rawContact(t, db, rawOwner, rawPhone, rawHeWei, rawFP("何伟 v2"), "何伟", "")
	res, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone,
		manifestOf(rawHeWei, rawFP("何伟 v1"), rawHeWei, rawFP("何伟 v2")), time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Need) != 0 || res.Total != 1 {
		t.Fatalf("result = %+v; the last fp listed for a key counts", res)
	}
	states, err := s.SyncStates(rawOwner, KindContacts)
	if err != nil || len(states) != 1 || states[0].Count != 1 {
		t.Fatalf("SyncStates = %+v, %v; want Count 1 (distinct keys)", states, err)
	}
}

func TestApplyManifestRefusesAnUnknownKind(t *testing.T) {
	s, db := openRawStore(t)
	_, err := s.ApplyManifest(Kind("reminders"), rawOwner, rawPhone, manifestOf(rawHeWei, rawFP("何伟")), time.Now())
	if err == nil || !strings.Contains(err.Error(), `unknown kind "reminders"`) {
		t.Fatalf("err = %v, want unknown kind", err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM phone_sync_state`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("phone_sync_state rows = %d, %v; want none", n, err)
	}
}

func TestManifestNeverDeletesCalendarRowsThatEndedBeforeTheHorizon(t *testing.T) {
	manifestCST(t)
	s, db := openRawStore(t)
	// 01:00 in China is still the previous day in UTC, so the all-day cut
	// only comes out right when it uses the node's local date.
	now := time.Date(2026, 9, 30, 1, 0, 0, 0, time.Local) // 2026-09-29T17:00:00Z; horizon 2026-09-15T17:00:00Z
	ev := func(n int, start string) string {
		return rawEventKey(fmt.Sprintf("2C3D4E5F-0000-4000-8000-%012d", n), start)
	}
	ended15 := ev(1, "2026-09-14T16:00:00Z")
	ended13 := ev(2, "2026-09-16T16:00:00Z")
	longRunning := ev(3, "2026-09-01T01:00:00Z")
	future := ev(4, "2026-10-02T01:00:00Z")
	allDay15 := ev(5, "2026-09-15")
	allDay14 := ev(6, "2026-09-16")
	listed := ev(7, "2026-10-01")
	rawTimedEvent(t, db, rawOwner, rawPhone, ended15, rawFP("15"), "2026-09-14T16:00:00Z", "2026-09-14T17:00:00Z", "")
	rawTimedEvent(t, db, rawOwner, rawPhone, ended13, rawFP("13"), "2026-09-16T16:00:00Z", "2026-09-16T17:00:00Z", "")
	rawTimedEvent(t, db, rawOwner, rawPhone, longRunning, rawFP("long"), "2026-09-01T01:00:00Z", "2026-10-05T01:00:00Z", "")
	rawTimedEvent(t, db, rawOwner, rawPhone, future, rawFP("future"), "2026-10-02T01:00:00Z", "2026-10-02T02:00:00Z", "")
	rawAllDayEvent(t, db, rawOwner, rawPhone, allDay15, rawFP("allday 15"), "2026-09-15", "2026-09-15", "")
	rawAllDayEvent(t, db, rawOwner, rawPhone, allDay14, rawFP("allday 14"), "2026-09-16", "2026-09-16", "")
	rawAllDayEvent(t, db, rawOwner, rawPhone, listed, rawFP("国庆节"), "2026-10-01", "2026-10-07", "")

	res, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone, manifestOf(listed, rawFP("国庆节")), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 4 || res.Total != 3 || len(res.Need) != 0 {
		t.Fatalf("result = %+v; want 4 deleted, 3 live (two past the horizon + the listed one), need []", res)
	}
	for key, want := range map[string]string{
		ended15:     "",
		allDay15:    "",
		listed:      "",
		ended13:     "2026-09-29T17:00:00Z",
		longRunning: "2026-09-29T17:00:00Z",
		future:      "2026-09-29T17:00:00Z",
		allDay14:    "2026-09-29T17:00:00Z",
	} {
		if got := rawDeletedAt(t, db, "phone_events", rawOwner, rawPhone, key); got != want {
			t.Errorf("%s deleted_at = %q, want %q", key, got, want)
		}
	}
}

func TestSettledCalendarRowsStillRestoreAndAskForChanges(t *testing.T) {
	manifestCST(t)
	s, db := openRawStore(t)
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.Local)
	restored := rawEventKey("3D4E5F60-0000-4000-8000-000000000001", "2026-03-02T01:00:00Z")
	edited := rawEventKey("3D4E5F60-0000-4000-8000-000000000002", "2026-03-03T01:00:00Z")
	rawTimedEvent(t, db, rawOwner, rawPhone, restored, rawFP("restored"), "2026-03-02T01:00:00Z", "2026-03-02T02:00:00Z",
		"2026-04-10T02:00:00Z")
	rawTimedEvent(t, db, rawOwner, rawPhone, edited, rawFP("edited v1"), "2026-03-03T01:00:00Z", "2026-03-03T02:00:00Z", "")

	res, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone,
		manifestOf(restored, rawFP("restored"), edited, rawFP("edited v2")), now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{edited}; !reflect.DeepEqual(res.Need, want) || res.Total != 2 || res.Deleted != 0 {
		t.Fatalf("result = %+v; want need [edited], 2 live, 0 deleted", res)
	}
	if got := rawDeletedAt(t, db, "phone_events", rawOwner, rawPhone, restored); got != "" {
		t.Fatalf("a listed old event stays deleted (%q); listing it must restore it", got)
	}
}

func TestContactsHaveNoDeletionHorizon(t *testing.T) {
	manifestCST(t)
	s, db := openRawStore(t)
	rawContact(t, db, rawOwner, rawPhone, rawHeWei, rawFP("何伟"), "何伟", "")
	rawContact(t, db, rawOwner, rawPhone, rawZhangMin, rawFP("张敏"), "张敏", "")
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.Local)
	res, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, manifestOf(rawHeWei, rawFP("何伟")), now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 1 || rawDeletedAt(t, db, "phone_contacts", rawOwner, rawPhone, rawZhangMin) != "2026-09-30T02:00:00Z" {
		t.Fatalf("result = %+v; a contact synced years ago and now missing must be marked deleted", res)
	}
}

func TestStaleDevicesComparesEachDeviceWithTheOwnersNewestSync(t *testing.T) {
	s, _ := openRawStore(t)
	// Long before the real clock: staleness is relative to the owner's
	// newest sync, never to time.Now.
	newest := time.Date(2025, 3, 1, 2, 0, 0, 0, time.UTC)
	for device, at := range map[string]time.Time{
		"A0000000-0000-4000-8000-000000000001": newest,
		"B0000000-0000-4000-8000-000000000002": newest.Add(-31 * 24 * time.Hour),
		"C0000000-0000-4000-8000-000000000003": newest.Add(-29 * 24 * time.Hour),
		"D0000000-0000-4000-8000-000000000004": newest.Add(-StaleAfter),
	} {
		if _, err := s.ApplyManifest(KindCalendar, rawOwner, device, nil, at); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := s.StaleDevices(rawOwner, KindCalendar)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"B0000000-0000-4000-8000-000000000002": true}; !reflect.DeepEqual(stale, want) {
		t.Fatalf("StaleDevices = %v, want only the device 31 days behind (29 and exactly 30 days are not stale)", stale)
	}
}

func TestStaleDevicesKeepsKindsAndAccountsApart(t *testing.T) {
	s, db := openRawStore(t)
	newest := time.Date(2025, 3, 1, 2, 0, 0, 0, time.UTC)
	old := newest.Add(-31 * 24 * time.Hour)
	if _, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone, nil, newest); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone2, nil, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone2, nil, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyManifest(KindCalendar, rawOwner2, rawPhone2, nil, old.Add(-9*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO phone_sync_state (owner_user_id, device_id, kind, last_manifest_at, item_count)
		VALUES (?, 'E0000000-0000-4000-8000-000000000005', 'calendar', '2024-13-01 garbage', 0)`, rawOwner); err != nil {
		t.Fatal(err)
	}

	stale, err := s.StaleDevices(rawOwner, KindCalendar)
	if err != nil || !reflect.DeepEqual(stale, map[string]bool{rawPhone2: true}) {
		t.Fatalf("calendar StaleDevices = %v, %v; want only the old phone (an unreadable time is skipped)", stale, err)
	}
	for _, c := range []struct {
		owner string
		kind  Kind
	}{
		{rawOwner, KindContacts},                               // the old phone is this account's only contacts device
		{rawOwner2, KindCalendar},                              // another account's newer phone does not count
		{"c1d2e3f4-a5b6-4c7d-8e9f-0a1b2c3d4e5f", KindContacts}, // an account that never synced
	} {
		stale, err := s.StaleDevices(c.owner, c.kind)
		if err != nil || stale == nil || len(stale) != 0 {
			t.Fatalf("StaleDevices(%s, %s) = %#v, %v; want an empty, non-nil map", c.owner, c.kind, stale, err)
		}
	}
}
