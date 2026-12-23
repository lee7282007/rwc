package personal

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

// itemsDevice is an iPhone's device id (identifierForVendor) as it arrives
// in X-Device-ID.
const itemsDevice = "6F1C2D3E-4A5B-4C6D-8E7F-9A0B1C2D3E4F"

// itemsWireEvents is a POST /api/calendar/items body as the phone sends it
// (§7.2): a meeting with one attendee who has no email, a weekly meeting
// whose times carry an offset, and a week-long holiday.
const itemsWireEvents = `{"device_id":"6F1C2D3E-4A5B-4C6D-8E7F-9A0B1C2D3E4F","items":[
 {"key":"CAL-1|EV-9|2026-09-30T01:20:00Z","fp":"b0c82a3ade3497964cb8034be915da179459287823d92b5717e6d642784c50e6",
  "calendar_id":"CAL-1","calendar_name":"工作","account_name":"iCloud","title":"项目评审","all_day":false,
  "start":"2026-09-30T01:20:00Z","end":"2026-09-30T02:00:00Z","time_zone":"Asia/Shanghai","start_date":"","end_date":"",
  "location":"会议室 3","notes":"带上周报",
  "attendees":[{"name":"杨云鹏","email":"","status":"pending","role":"optional"},{"name":"何伟","email":"hewei@example.com","status":"accepted","role":"required"}],
  "recurring":false,"recurrence_rule":"","url":""},
 {"key":"CAL-1|EV-12|2026-10-05T01:00:00Z","fp":"1248b7c394ca668965c78ca5d6f28406098181e5d99ea9424f39c4d7cbacf376",
  "calendar_id":"CAL-1","calendar_name":"工作","account_name":"iCloud","title":"周会","all_day":false,
  "start":"2026-10-05T09:00:00+08:00","end":"2026-10-05T10:00:00+08:00","time_zone":"Asia/Shanghai","start_date":"","end_date":"",
  "location":"","notes":"","attendees":[],"recurring":true,"recurrence_rule":"FREQ=WEEKLY;BYDAY=MO",
  "url":"https://meeting.example.com/j/123456"},
 {"key":"CAL-2|EV-7|2026-10-01","fp":"fdf5ccb269a3aa419efdca65c4fac01a6cfe85d897de938d27e673762f497f1c",
  "calendar_id":"CAL-2","calendar_name":"中国节假日","account_name":"订阅日历","title":"国庆节","all_day":true,
  "start":"","end":"","time_zone":"","start_date":"2026-10-01","end_date":"2026-10-07",
  "location":"","notes":"","attendees":[],"recurring":false,"recurrence_rule":"","url":""}
]}`

// itemsWireContact is a POST /api/contacts/items body as the phone sends it
// (§7.3); the avatar is a JPEG thumbnail in standard base64.
const itemsWireContact = `{"device_id":"6F1C2D3E-4A5B-4C6D-8E7F-9A0B1C2D3E4F","items":[
 {"key":"410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson","fp":"e47f00dc8a38216d2cd26b3d182ccd9e32b0c653794e4e9f91e960132fcc79ec",
  "display_name":"何伟",
  "name":{"given":"伟","middle":"","family":"何","prefix":"","suffix":"","nickname":"","phonetic_given":"wei","phonetic_middle":"","phonetic_family":"he"},
  "phones":[{"value":"+86 138-0013-8000","label":"mobile","custom_label":""},{"value":"010-12345678","label":"custom","custom_label":"工作2"}],
  "emails":[{"value":"hewei@example.com","label":"work","custom_label":""}],
  "addresses":[{"formatted":"","street":"中关村大街 1 号","city":"北京","state":"北京","postal_code":"100080","country":"中国","label":"work","custom_label":""}],
  "organizations":[{"company":"某某科技","department":"产品部","job_title":"产品经理"}],
  "dates":[{"year":1992,"month":2,"day":29,"label":"birthday","custom_label":""},{"year":0,"month":5,"day":20,"label":"anniversary","custom_label":""}],
  "websites":[],"social":[{"value":"123456789","label":"qq","custom_label":""}],
  "relations":[{"value":"李娜","label":"spouse","custom_label":""}],
  "groups":["同事"],"avatar":"/9j/4AAQSkZJRgABAQAAAQABAAD/2Q=="}
]}`

// itemsJPEGHex is hex(avatar) of the thumbnail in itemsWireContact.
const itemsJPEGHex = "FFD8FFE000104A46494600010100000100010000FFD9"

// openItemsStore opens a fresh node database and the phone-data store on it.
func openItemsStore(t *testing.T) *Store {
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
	return s
}

// itemsInLocal runs the rest of the test with time.Local set to loc.
func itemsInLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
}

// itemsDecode reads the items of a wire body the way the handler does.
func itemsDecode[T any](t *testing.T, body string) []T {
	t.Helper()
	var req struct {
		DeviceID string `json:"device_id"`
		Items    []T    `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("decode wire body: %v", err)
	}
	return req.Items
}

func itemsCount(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// itemsEventRow is one phone_events row as stored.
type itemsEventRow struct {
	ID                                    int64
	Owner, Device, Key                    string
	CalendarID, CalendarName, AccountName string
	Title                                 string
	AllDay                                bool
	StartAt, EndAt, TimeZone              string
	StartDate, EndDate, SortAt            string
	Location, Notes, Attendees            string
	Recurring                             bool
	RecurrenceRule, URL, Fingerprint      string
	FirstSyncedAt, UpdatedAt              string
	DeletedAt                             sql.NullString
}

func readItemsEvent(t *testing.T, s *Store, owner, device, key string) itemsEventRow {
	t.Helper()
	var r itemsEventRow
	err := s.db.QueryRow(`
		SELECT id, owner_user_id, device_id, item_key, calendar_id, calendar_name, account_name, title, all_day,
		       start_at, end_at, time_zone, start_date, end_date, sort_at, location, notes, attendees,
		       recurring, recurrence_rule, url, fingerprint, first_synced_at, updated_at, deleted_at
		FROM phone_events WHERE owner_user_id = ? AND device_id = ? AND item_key = ?`, owner, device, key).Scan(
		&r.ID, &r.Owner, &r.Device, &r.Key, &r.CalendarID, &r.CalendarName, &r.AccountName, &r.Title, &r.AllDay,
		&r.StartAt, &r.EndAt, &r.TimeZone, &r.StartDate, &r.EndDate, &r.SortAt, &r.Location, &r.Notes, &r.Attendees,
		&r.Recurring, &r.RecurrenceRule, &r.URL, &r.Fingerprint, &r.FirstSyncedAt, &r.UpdatedAt, &r.DeletedAt)
	if err != nil {
		t.Fatalf("read event %q: %v", key, err)
	}
	return r
}

// itemsContactRow is one phone_contacts row as stored; the avatar is read as
// its storage type and hex so the struct stays comparable.
type itemsContactRow struct {
	ID                                  int64
	Owner, Device, Key                  string
	DisplayName, GivenName, FamilyName  string
	Nickname, NameJSON                  string
	Company, Department, JobTitle       string
	Organizations, Phones, Emails       string
	Addresses, Dates, Websites          string
	Social, Relations, Groups           string
	AvatarType, AvatarHex               string
	PhonesNorm, SearchText, Fingerprint string
	FirstSyncedAt, UpdatedAt            string
	DeletedAt                           sql.NullString
}

func readItemsContact(t *testing.T, s *Store, owner, device, key string) itemsContactRow {
	t.Helper()
	var r itemsContactRow
	err := s.db.QueryRow(`
		SELECT id, owner_user_id, device_id, item_key, display_name, given_name, family_name, nickname, name_json,
		       company, department, job_title, organizations, phones, emails, addresses, dates, websites, social,
		       relations, contact_groups, typeof(avatar), hex(avatar), phones_norm, search_text, fingerprint,
		       first_synced_at, updated_at, deleted_at
		FROM phone_contacts WHERE owner_user_id = ? AND device_id = ? AND item_key = ?`, owner, device, key).Scan(
		&r.ID, &r.Owner, &r.Device, &r.Key, &r.DisplayName, &r.GivenName, &r.FamilyName, &r.Nickname, &r.NameJSON,
		&r.Company, &r.Department, &r.JobTitle, &r.Organizations, &r.Phones, &r.Emails, &r.Addresses, &r.Dates,
		&r.Websites, &r.Social, &r.Relations, &r.Groups, &r.AvatarType, &r.AvatarHex, &r.PhonesNorm, &r.SearchText,
		&r.Fingerprint, &r.FirstSyncedAt, &r.UpdatedAt, &r.DeletedAt)
	if err != nil {
		t.Fatalf("read contact %q: %v", key, err)
	}
	return r
}

func TestSaveEventsStoresWireItemsWithTimesInUTC(t *testing.T) {
	itemsInLocal(t, time.FixedZone("CST", 8*60*60))
	s := openItemsStore(t)
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)

	saved, rejected, err := s.SaveEvents("u-1", itemsDevice, itemsDecode[EventItem](t, itemsWireEvents), now)
	if err != nil || saved != 3 || rejected == nil || len(rejected) != 0 {
		t.Fatalf("SaveEvents = %d, %#v, %v; want 3, []string{}, nil", saved, rejected, err)
	}

	const stamp = "2026-09-30T10:00:00Z"
	want := []itemsEventRow{
		{
			Owner: "u-1", Device: itemsDevice, Key: "CAL-1|EV-9|2026-09-30T01:20:00Z",
			CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud", Title: "项目评审",
			StartAt: "2026-09-30T01:20:00Z", EndAt: "2026-09-30T02:00:00Z", TimeZone: "Asia/Shanghai",
			SortAt: "2026-09-30T01:20:00Z", Location: "会议室 3", Notes: "带上周报",
			Attendees:     `[{"name":"杨云鹏","email":"","status":"pending","role":"optional"},{"name":"何伟","email":"hewei@example.com","status":"accepted","role":"required"}]`,
			Fingerprint:   "b0c82a3ade3497964cb8034be915da179459287823d92b5717e6d642784c50e6",
			FirstSyncedAt: stamp, UpdatedAt: stamp,
		},
		{
			// Sent with a +08:00 offset; stored as the same instant in UTC.
			Owner: "u-1", Device: itemsDevice, Key: "CAL-1|EV-12|2026-10-05T01:00:00Z",
			CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud", Title: "周会",
			StartAt: "2026-10-05T01:00:00Z", EndAt: "2026-10-05T02:00:00Z", TimeZone: "Asia/Shanghai",
			SortAt: "2026-10-05T01:00:00Z", Attendees: "[]",
			Recurring: true, RecurrenceRule: "FREQ=WEEKLY;BYDAY=MO", URL: "https://meeting.example.com/j/123456",
			Fingerprint:   "1248b7c394ca668965c78ca5d6f28406098181e5d99ea9424f39c4d7cbacf376",
			FirstSyncedAt: stamp, UpdatedAt: stamp,
		},
		{
			// All-day: the dates as sent, ordered at Beijing midnight of the first day.
			Owner: "u-1", Device: itemsDevice, Key: "CAL-2|EV-7|2026-10-01",
			CalendarID: "CAL-2", CalendarName: "中国节假日", AccountName: "订阅日历", Title: "国庆节", AllDay: true,
			StartDate: "2026-10-01", EndDate: "2026-10-07", SortAt: "2026-09-30T16:00:00Z", Attendees: "[]",
			Fingerprint:   "fdf5ccb269a3aa419efdca65c4fac01a6cfe85d897de938d27e673762f497f1c",
			FirstSyncedAt: stamp, UpdatedAt: stamp,
		},
	}
	for _, w := range want {
		got := readItemsEvent(t, s, "u-1", itemsDevice, w.Key)
		w.ID = got.ID
		if got != w {
			t.Errorf("stored event %q:\n got %+v\nwant %+v", w.Key, got, w)
		}
	}
}

func TestSaveEventsOrdersAllDayEventsAtNodeLocalMidnight(t *testing.T) {
	zones := []struct {
		loc    *time.Location
		sortAt string
	}{
		{time.FixedZone("CST", 8*60*60), "2026-09-24T16:00:00Z"},
		{time.UTC, "2026-09-25T00:00:00Z"},
		{time.FixedZone("EDT", -4*60*60), "2026-09-25T04:00:00Z"},
	}
	for _, z := range zones {
		t.Run(z.loc.String(), func(t *testing.T) {
			itemsInLocal(t, z.loc)
			s := openItemsStore(t)
			item := EventItem{
				Key: "CAL-2|EV-3|2026-09-25", FP: "1a9069ffc43cdce7bcfc870d0d0da23c77af96dedb4adf639460a3553cf12022",
				CalendarID: "CAL-2", CalendarName: "中国节假日", AccountName: "订阅日历", Title: "中秋节",
				AllDay: true, StartDate: "2026-09-25", EndDate: "2026-09-25", Attendees: []Attendee{},
			}
			if saved, rejected, err := s.SaveEvents("u-1", itemsDevice, []EventItem{item}, time.Now()); err != nil || saved != 1 || len(rejected) != 0 {
				t.Fatalf("SaveEvents = %d, %v, %v", saved, rejected, err)
			}
			got := readItemsEvent(t, s, "u-1", itemsDevice, item.Key)
			if got.SortAt != z.sortAt || got.StartDate != "2026-09-25" || got.EndDate != "2026-09-25" || got.StartAt != "" {
				t.Fatalf("sort_at=%q start_date=%q end_date=%q start_at=%q; want sort_at %q, dates kept, no start_at",
					got.SortAt, got.StartDate, got.EndDate, got.StartAt, z.sortAt)
			}
		})
	}
}

func TestSaveEventsRejectsInvalidItemsAndStoresTheRest(t *testing.T) {
	s := openItemsStore(t)
	timed := func(key, start, end string) EventItem {
		return EventItem{
			Key: key, FP: "35541bce5677586e68719138d6153273a7551e655428e7ae5b73005b4ae5c8fc",
			CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud", Title: "客户拜访",
			Start: start, End: end, TimeZone: "Asia/Shanghai", Attendees: []Attendee{},
		}
	}
	allDay := func(key, first, last string) EventItem {
		return EventItem{
			Key: key, FP: "35541bce5677586e68719138d6153273a7551e655428e7ae5b73005b4ae5c8fc",
			CalendarID: "CAL-3", CalendarName: "家庭", AccountName: "iCloud", Title: "回老家",
			AllDay: true, StartDate: first, EndDate: last, Attendees: []Attendee{},
		}
	}
	noFP := timed("CAL-1|EV-22|2026-10-08T06:00:00Z", "2026-10-08T06:00:00Z", "2026-10-08T07:30:00Z")
	noFP.FP = ""
	items := []EventItem{
		timed("CAL-1|EV-20|2026-10-08T06:00:00Z", "2026-10-08T06:00:00Z", "2026-10-08T07:30:00Z"), // good
		timed("", "2026-10-08T06:00:00Z", "2026-10-08T07:30:00Z"),                                 // no key
		noFP,
		timed("CAL-1|EV-23|2026-10-08 14:00", "2026-10-08 14:00", "2026-10-08 15:30"),             // not RFC3339
		timed("CAL-1|EV-24|2026-10-08T06:00:00Z", "2026-10-08T06:00:00Z", "2026-10-08T05:00:00Z"), // ends before it starts
		timed("CAL-1|EV-25|2026-10-09T01:00:00Z", "2026-10-09T01:00:00Z", "2026-10-09T01:00:00Z"), // zero length: kept
		timed("CAL-1|EV-26|", "", ""),                                // timed without times
		allDay("CAL-3|EV-30|2026-10-01", "2026-10-01", "2026-10-03"), // good
		allDay("CAL-3|EV-31|2026/10/01", "2026/10/01", "2026/10/03"), // wrong date layout
		allDay("CAL-3|EV-32|2026-10-1", "2026-10-1", "2026-10-3"),    // unpadded date
		allDay("CAL-3|EV-33|2026-10-07", "2026-10-07", "2026-10-01"), // last day before first
		allDay("CAL-3|EV-34|", "", ""),                               // all-day without dates
	}

	saved, rejected, err := s.SaveEvents("u-1", itemsDevice, items, time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("SaveEvents: %v", err)
	}
	wantRejected := []string{
		"", "CAL-1|EV-22|2026-10-08T06:00:00Z", "CAL-1|EV-23|2026-10-08 14:00", "CAL-1|EV-24|2026-10-08T06:00:00Z",
		"CAL-1|EV-26|", "CAL-3|EV-31|2026/10/01", "CAL-3|EV-32|2026-10-1", "CAL-3|EV-33|2026-10-07", "CAL-3|EV-34|",
	}
	if saved != 3 || !reflect.DeepEqual(rejected, wantRejected) {
		t.Fatalf("SaveEvents = %d, %q; want 3, %q", saved, rejected, wantRejected)
	}
	if n := itemsCount(t, s, "phone_events"); n != 3 {
		t.Fatalf("phone_events has %d rows, want 3", n)
	}
	if got := readItemsEvent(t, s, "u-1", itemsDevice, "CAL-1|EV-25|2026-10-09T01:00:00Z"); got.StartAt != got.EndAt {
		t.Fatalf("zero-length event stored as %q–%q", got.StartAt, got.EndAt)
	}
}

func TestSaveEventsStoresOnlyTheTimeFieldsOfTheEventsKind(t *testing.T) {
	s := openItemsStore(t)
	// Each item also carries the other kind's time fields. The phone sends ""
	// there (§7.2), but the node stores only the fields of the item's own kind
	// (§6.4).
	allDay := EventItem{
		Key: "CAL-3|EV-40|2026-10-01", FP: "83ee92ae9d10acfd61402509c958090a0164c7107626d9503e3e89da5acbf749",
		CalendarID: "CAL-3", CalendarName: "家庭", AccountName: "iCloud", Title: "国庆出游",
		AllDay: true, StartDate: "2026-10-01", EndDate: "2026-10-07",
		Start: "2026-09-30T16:00:00Z", End: "2026-10-07T16:00:00Z", TimeZone: "Asia/Shanghai",
		Attendees: []Attendee{},
	}
	timed := EventItem{
		Key: "CAL-1|EV-41|2026-10-08T06:00:00Z", FP: "116cff13424a534933ad940c9919042e7964e4a58dcc2b9974db16d1dbb1513a",
		CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud", Title: "客户拜访",
		Start: "2026-10-08T06:00:00Z", End: "2026-10-08T07:30:00Z", TimeZone: "Asia/Shanghai",
		StartDate: "2026-10-08", EndDate: "2026-10-08",
		Attendees: []Attendee{},
	}
	saved, rejected, err := s.SaveEvents("u-1", itemsDevice, []EventItem{allDay, timed}, time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC))
	if err != nil || saved != 2 || len(rejected) != 0 {
		t.Fatalf("SaveEvents = %d, %v, %v; want 2, [], nil", saved, rejected, err)
	}
	a := readItemsEvent(t, s, "u-1", itemsDevice, allDay.Key)
	if a.StartAt != "" || a.EndAt != "" || a.TimeZone != "" || a.StartDate != "2026-10-01" || a.EndDate != "2026-10-07" {
		t.Errorf("all-day row: start_at=%q end_at=%q time_zone=%q start_date=%q end_date=%q; want only the dates",
			a.StartAt, a.EndAt, a.TimeZone, a.StartDate, a.EndDate)
	}
	tm := readItemsEvent(t, s, "u-1", itemsDevice, timed.Key)
	if tm.StartDate != "" || tm.EndDate != "" || tm.StartAt != "2026-10-08T06:00:00Z" || tm.EndAt != "2026-10-08T07:30:00Z" || tm.TimeZone != "Asia/Shanghai" {
		t.Errorf("timed row: start_date=%q end_date=%q start_at=%q end_at=%q time_zone=%q; want only the times and the zone",
			tm.StartDate, tm.EndDate, tm.StartAt, tm.EndAt, tm.TimeZone)
	}
}

func TestSaveEventsUpsertKeepsIDAndFirstSyncAndClearsDeleted(t *testing.T) {
	s := openItemsStore(t)
	first := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	item := itemsDecode[EventItem](t, itemsWireEvents)[0]
	if _, _, err := s.SaveEvents("u-1", itemsDevice, []EventItem{item}, first); err != nil {
		t.Fatal(err)
	}
	before := readItemsEvent(t, s, "u-1", itemsDevice, item.Key)
	// A manifest marked it deleted in between; the phone then sends it again.
	if _, err := s.db.Exec(`UPDATE phone_events SET deleted_at = ? WHERE id = ?`, "2026-10-01T08:00:00Z", before.ID); err != nil {
		t.Fatal(err)
	}

	item.Title = "项目评审（改到 3 号会议室）"
	item.FP = "35541bce5677586e68719138d6153273a7551e655428e7ae5b73005b4ae5c8fc"
	item.Attendees = nil
	later := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if saved, rejected, err := s.SaveEvents("u-1", itemsDevice, []EventItem{item}, later); err != nil || saved != 1 || len(rejected) != 0 {
		t.Fatalf("second SaveEvents = %d, %v, %v", saved, rejected, err)
	}
	after := readItemsEvent(t, s, "u-1", itemsDevice, item.Key)
	if after.ID != before.ID {
		t.Fatalf("id changed from %d to %d", before.ID, after.ID)
	}
	if after.FirstSyncedAt != "2026-09-30T10:00:00Z" || after.UpdatedAt != "2026-10-01T12:00:00Z" {
		t.Fatalf("first_synced_at=%q updated_at=%q; want the first save's and the second's", after.FirstSyncedAt, after.UpdatedAt)
	}
	if after.DeletedAt.Valid {
		t.Fatalf("deleted_at = %q, want NULL after the item came back", after.DeletedAt.String)
	}
	if after.Title != item.Title || after.Fingerprint != item.FP || after.Attendees != "[]" {
		t.Fatalf("row not overwritten: title=%q fp=%q attendees=%q", after.Title, after.Fingerprint, after.Attendees)
	}

	// The same key from another device or another account is a row of its own.
	if _, _, err := s.SaveEvents("u-1", "8B2E4F60-1A2B-4C3D-9E8F-0A1B2C3D4E5F", []EventItem{item}, later); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SaveEvents("u-2", itemsDevice, []EventItem{item}, later); err != nil {
		t.Fatal(err)
	}
	if n := itemsCount(t, s, "phone_events"); n != 3 {
		t.Fatalf("phone_events has %d rows, want 3 (one per owner and device)", n)
	}
	if got := readItemsEvent(t, s, "u-1", itemsDevice, item.Key); got.ID != before.ID || got.Title != item.Title {
		t.Fatalf("another device's save changed this device's row: %+v", got)
	}
}

func TestSaveContactsStoresEveryField(t *testing.T) {
	s := openItemsStore(t)
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	saved, rejected, err := s.SaveContacts("u-1", itemsDevice, itemsDecode[ContactItem](t, itemsWireContact), now)
	if err != nil || saved != 1 || rejected == nil || len(rejected) != 0 {
		t.Fatalf("SaveContacts = %d, %#v, %v; want 1, []string{}, nil", saved, rejected, err)
	}

	const key = "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson"
	got := readItemsContact(t, s, "u-1", itemsDevice, key)
	want := itemsContactRow{
		ID: got.ID, Owner: "u-1", Device: itemsDevice, Key: key,
		DisplayName: "何伟", GivenName: "伟", FamilyName: "何",
		NameJSON: `{"given":"伟","middle":"","family":"何","prefix":"","suffix":"","nickname":"","phonetic_given":"wei","phonetic_middle":"","phonetic_family":"he"}`,
		Company:  "某某科技", Department: "产品部", JobTitle: "产品经理",
		Organizations: `[{"company":"某某科技","department":"产品部","job_title":"产品经理"}]`,
		Phones:        `[{"value":"+86 138-0013-8000","label":"mobile","custom_label":""},{"value":"010-12345678","label":"custom","custom_label":"工作2"}]`,
		Emails:        `[{"value":"hewei@example.com","label":"work","custom_label":""}]`,
		Addresses:     `[{"formatted":"","street":"中关村大街 1 号","city":"北京","state":"北京","postal_code":"100080","country":"中国","label":"work","custom_label":""}]`,
		Dates:         `[{"year":1992,"month":2,"day":29,"label":"birthday","custom_label":""},{"year":0,"month":5,"day":20,"label":"anniversary","custom_label":""}]`,
		Websites:      `[]`,
		Social:        `[{"value":"123456789","label":"qq","custom_label":""}]`,
		Relations:     `[{"value":"李娜","label":"spouse","custom_label":""}]`,
		Groups:        `["同事"]`,
		AvatarType:    "blob", AvatarHex: itemsJPEGHex,
		PhonesNorm:    " 13800138000 01012345678 ",
		SearchText:    "何伟\n何伟\n伟 何\n伟\n何\nhewei\nwei he\n某某科技\n产品部\n产品经理\nhewei@example.com",
		Fingerprint:   "e47f00dc8a38216d2cd26b3d182ccd9e32b0c653794e4e9f91e960132fcc79ec",
		FirstSyncedAt: "2026-09-30T10:00:00Z", UpdatedAt: "2026-09-30T10:00:00Z",
	}
	if got != want {
		t.Fatalf("stored contact:\n got %+v\nwant %+v", got, want)
	}
}

func TestSaveContactsSortsGroupsAndStoresMissingListsAsEmpty(t *testing.T) {
	s := openItemsStore(t)
	c := ContactItem{
		Key: "8F0C5B1A-2D3E-4F60-9A7B-1C2D3E4F5A6B:ABPerson", FP: "e7e9366b72b47586b41cf4ab98b3c2fc9115412c0ce114f9d9af27877b42d2c4",
		DisplayName: "张三", Groups: []string{"朋友", "同事", "家人"},
	}
	// In no group at all: Groups is nil.
	noGroups := ContactItem{
		Key: "9D4E5F60-7182-4D9E-8FA0-2B3C4D5E6F70:ABPerson", FP: "808b4f6221599eee052ba9c7a1a1c6374b96bb1a5f172f305dcd19bc8b7bc9a8",
		DisplayName: "李四",
	}
	if saved, rejected, err := s.SaveContacts("u-1", itemsDevice, []ContactItem{c, noGroups}, time.Now()); err != nil || saved != 2 || len(rejected) != 0 {
		t.Fatalf("SaveContacts = %d, %v, %v", saved, rejected, err)
	}
	got := readItemsContact(t, s, "u-1", itemsDevice, c.Key)
	if got.Groups != `["同事","家人","朋友"]` {
		t.Fatalf("contact_groups = %s, want sorted", got.Groups)
	}
	if c.Groups[0] != "朋友" {
		t.Fatalf("SaveContacts reordered the caller's groups: %q", c.Groups)
	}
	if g := readItemsContact(t, s, "u-1", itemsDevice, noGroups.Key).Groups; g != "[]" {
		t.Fatalf("contact_groups of a contact in no group = %s, want []", g)
	}
	for name, v := range map[string]string{
		"organizations": got.Organizations, "phones": got.Phones, "emails": got.Emails, "addresses": got.Addresses,
		"dates": got.Dates, "websites": got.Websites, "social": got.Social, "relations": got.Relations,
	} {
		if v != "[]" {
			t.Errorf("%s = %s, want []", name, v)
		}
	}
	if got.AvatarType != "null" || got.PhonesNorm != "" || got.Company != "" || got.SearchText != "张三" {
		t.Fatalf("avatar=%s phones_norm=%q company=%q search_text=%q", got.AvatarType, got.PhonesNorm, got.Company, got.SearchText)
	}
	if want := `{"given":"","middle":"","family":"","prefix":"","suffix":"","nickname":"","phonetic_given":"","phonetic_middle":"","phonetic_family":""}`; got.NameJSON != want {
		t.Fatalf("name_json = %s, want %s", got.NameJSON, want)
	}
}

func TestSaveContactsRejectsInvalidItemsAndStoresTheRest(t *testing.T) {
	s := openItemsStore(t)
	good := itemsDecode[ContactItem](t, itemsWireContact)[0]
	noKey := good
	noKey.Key = ""
	noFP := good
	noFP.Key, noFP.FP = "5A1B2C3D-4E5F-4A6B-8C7D-9E0F1A2B3C4D:ABPerson", ""
	unpadded := good
	unpadded.Key = "6B2C3D4E-5F60-4B7C-9D8E-0F1A2B3C4D5E:ABPerson"
	unpadded.Avatar = "/9j/4AAQSkZJRgABAQAAAQABAAD/2Q" // RawStdEncoding: not what the phone sends
	dataURI := good
	dataURI.Key = "7C3D4E5F-6071-4C8D-8E9F-1A2B3C4D5E6F:ABPerson"
	dataURI.Avatar = "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2Q=="

	saved, rejected, err := s.SaveContacts("u-1", itemsDevice, []ContactItem{good, noKey, noFP, unpadded, dataURI}, time.Now())
	if err != nil {
		t.Fatalf("SaveContacts: %v", err)
	}
	wantRejected := []string{"", noFP.Key, unpadded.Key, dataURI.Key}
	if saved != 1 || !reflect.DeepEqual(rejected, wantRejected) {
		t.Fatalf("SaveContacts = %d, %q; want 1, %q", saved, rejected, wantRejected)
	}
	if n := itemsCount(t, s, "phone_contacts"); n != 1 {
		t.Fatalf("phone_contacts has %d rows, want 1", n)
	}
}

func TestSaveContactsUpsertKeepsIDAndClearsDeleted(t *testing.T) {
	s := openItemsStore(t)
	c := itemsDecode[ContactItem](t, itemsWireContact)[0]
	first := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	if _, _, err := s.SaveContacts("u-1", itemsDevice, []ContactItem{c}, first); err != nil {
		t.Fatal(err)
	}
	before := readItemsContact(t, s, "u-1", itemsDevice, c.Key)
	if _, err := s.db.Exec(`UPDATE phone_contacts SET deleted_at = ? WHERE id = ?`, "2026-10-01T08:00:00Z", before.ID); err != nil {
		t.Fatal(err)
	}

	// New number, picture removed on the phone.
	c.FP = "53bf732bd1a83724ba45bdd4f4d73647f86f0ce27db1c4c377191f5870ee9052"
	c.Phones = []LabeledValue{{Value: "+86 139 1234 5678", Label: "mobile"}}
	c.Avatar = ""
	later := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if saved, rejected, err := s.SaveContacts("u-1", itemsDevice, []ContactItem{c}, later); err != nil || saved != 1 || len(rejected) != 0 {
		t.Fatalf("second SaveContacts = %d, %v, %v", saved, rejected, err)
	}
	after := readItemsContact(t, s, "u-1", itemsDevice, c.Key)
	if after.ID != before.ID || after.FirstSyncedAt != "2026-09-30T10:00:00Z" || after.UpdatedAt != "2026-10-01T12:00:00Z" {
		t.Fatalf("id %d→%d, first_synced_at=%q, updated_at=%q", before.ID, after.ID, after.FirstSyncedAt, after.UpdatedAt)
	}
	if after.DeletedAt.Valid {
		t.Fatalf("deleted_at = %q, want NULL", after.DeletedAt.String)
	}
	if after.PhonesNorm != " 13912345678 " || after.AvatarType != "null" || after.Fingerprint != c.FP {
		t.Fatalf("row not overwritten: phones_norm=%q avatar=%s fp=%q", after.PhonesNorm, after.AvatarType, after.Fingerprint)
	}
	if n := itemsCount(t, s, "phone_contacts"); n != 1 {
		t.Fatalf("phone_contacts has %d rows, want 1", n)
	}
}

func TestContactSearchText(t *testing.T) {
	cases := []struct {
		name string
		in   ContactItem
		want string
	}{
		{
			"chinese name with pinyin, company and email",
			itemsDecode[ContactItem](t, itemsWireContact)[0],
			"何伟\n何伟\n伟 何\n伟\n何\nhewei\nwei he\n某某科技\n产品部\n产品经理\nhewei@example.com",
		},
		{
			"western name with nickname",
			ContactItem{
				DisplayName: "John Appleseed",
				Name:        Name{Given: "John", Family: "Appleseed", Nickname: "Johnny"},
				Emails:      []LabeledValue{{Value: "john.appleseed@example.com", Label: "home"}, {Value: "john@work.example.com", Label: "work"}},
			},
			"John Appleseed\nAppleseedJohn\nJohn Appleseed\nJohn\nAppleseed\nJohnny\njohn.appleseed@example.com\njohn@work.example.com",
		},
		{
			// Middle comes between Given and Family; every organization counts,
			// not only the first one that fills the company column.
			"middle name and two organizations",
			ContactItem{
				DisplayName: "John Fitzgerald Appleseed",
				Name:        Name{Given: "John", Middle: "Fitzgerald", Family: "Appleseed"},
				Organizations: []Organization{
					{Company: "Apple", JobTitle: "工程师"},
					{Company: "某某科技", Department: "产品部"},
				},
			},
			"John Fitzgerald Appleseed\nAppleseedJohn\nJohn Appleseed\nJohn\nFitzgerald\nAppleseed\nApple\n工程师\n某某科技\n产品部",
		},
		{
			// A joined form with one part missing is that part, never " 王".
			"family name only",
			ContactItem{DisplayName: "王", Name: Name{Family: "王", PhoneticFamily: "wang"}},
			"王\n王\n王\n王\nwang\nwang",
		},
		{
			"company card",
			ContactItem{DisplayName: "招商银行", Organizations: []Organization{{Company: "招商银行"}}},
			"招商银行\n招商银行",
		},
		{
			"number only",
			ContactItem{Phones: []LabeledValue{{Value: "95588", Label: "work"}}},
			"",
		},
	}
	for _, c := range cases {
		if got := contactSearchText(c.in); got != c.want {
			t.Errorf("%s: contactSearchText = %q, want %q", c.name, got, c.want)
		}
	}
}
