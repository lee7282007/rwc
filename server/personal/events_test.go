package personal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

// Helpers for the query tests (events, contacts, birthdays) are prefixed
// "query" so they never collide with the store and items tests' helpers.

// queryCST is Beijing time, the zone the node's Mac runs in.
var queryCST = time.FixedZone("CST", 8*3600)

// queryNow is when the test phones sync: 2026-09-30 10:00 in Beijing.
var queryNow = time.Date(2026, 9, 30, 10, 0, 0, 0, queryCST)

// Phone device ids are IDFV-style UUIDs. queryPhoneA sorts before
// queryPhoneB, so ordering by device_id puts phone A's rows first.
const (
	queryPhoneA = "1B7E2C9A-4F3D-4A8E-9C21-6D5F0E8B3A17"
	queryPhoneB = "6F1C8B2E-3A4D-4B5C-9E7F-1A2B3C4D5E6F"
)

// queryUseCST runs the test with the Mac's zone set to Beijing time.
func queryUseCST(t *testing.T) {
	t.Helper()
	old := time.Local
	time.Local = queryCST
	t.Cleanup(func() { time.Local = old })
}

// queryStore opens a fresh main database and the phone-data store on its
// single connection, as the node does.
func queryStore(t *testing.T) *Store {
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

// queryFP is a fingerprint in the phone's format (64 lowercase hex).
func queryFP(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// queryDay is local midnight (Beijing) of a "2006-01-02" date.
func queryDay(t *testing.T, day string) time.Time {
	t.Helper()
	d, err := time.ParseInLocation(dateLayout, day, queryCST)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// queryWindow is [day 00:00, day+days 00:00) in Beijing time.
func queryWindow(t *testing.T, day string, days int) (time.Time, time.Time) {
	t.Helper()
	from := queryDay(t, day)
	return from, from.AddDate(0, 0, days)
}

// queryTimed is a timed event as the phone sends it (§7.2): UTC instants
// with seconds, the IANA zone, key "calendar|event|start".
func queryTimed(id, title, start, end string) EventItem {
	key := "CAL-1|" + id + "|" + start
	return EventItem{
		Key: key, FP: queryFP(key), CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud",
		Title: title, Start: start, End: end, TimeZone: "Asia/Shanghai", Attendees: []Attendee{},
	}
}

// queryAllDay is an all-day event: dates only, end_date the inclusive last day.
func queryAllDay(id, title, first, last string) EventItem {
	key := "CAL-2|" + id + "|" + first
	return EventItem{
		Key: key, FP: queryFP(key), CalendarID: "CAL-2", CalendarName: "中国节假日", AccountName: "订阅日历",
		Title: title, AllDay: true, StartDate: first, EndDate: last, Attendees: []Attendee{},
	}
}

func querySaveEvents(t *testing.T, s *Store, owner, device string, items ...EventItem) {
	t.Helper()
	saved, rejected, err := s.SaveEvents(owner, device, items, queryNow)
	if err != nil || len(rejected) != 0 || saved != len(items) {
		t.Fatalf("SaveEvents = %d, %v, %v; want all %d saved", saved, rejected, err, len(items))
	}
}

// querySync records a manifest from device at the given time listing keys;
// the device's other rows of that kind are marked deleted (§6.4).
func querySync(t *testing.T, s *Store, kind Kind, owner, device string, at time.Time, keys ...string) {
	t.Helper()
	items := make([]ManifestItem, 0, len(keys))
	for _, k := range keys {
		items = append(items, ManifestItem{Key: k, FP: queryFP(k)})
	}
	if _, err := s.ApplyManifest(kind, owner, device, items, at); err != nil {
		t.Fatalf("ApplyManifest: %v", err)
	}
}

func queryEventID(t *testing.T, s *Store, owner, device, key string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM phone_events WHERE owner_user_id = ? AND device_id = ? AND item_key = ?`,
		owner, device, key).Scan(&id); err != nil {
		t.Fatalf("event %s: %v", key, err)
	}
	return id
}

func queryEventTitles(events []Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Title)
	}
	return out
}

func TestListEventsReturnsTimedEventsOverlappingTheRange(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	querySaveEvents(t, s, "u-1", queryPhoneA,
		queryTimed("EV-1", "昨晚加班", "2026-09-29T15:00:00Z", "2026-09-29T16:00:00Z"), // 23:00–24:00 the day before
		queryTimed("EV-2", "跨夜值班", "2026-09-29T15:00:00Z", "2026-09-29T17:00:00Z"), // 23:00–01:00
		queryTimed("EV-3", "零点提醒", "2026-09-29T16:00:00Z", "2026-09-29T16:00:00Z"), // zero length at 00:00
		queryTimed("EV-4", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z"), // 09:20–10:00
		queryTimed("EV-5", "午间提醒", "2026-09-30T04:00:00Z", "2026-09-30T04:00:00Z"), // zero length at 12:00
		queryTimed("EV-6", "明天早会", "2026-09-30T16:00:00Z", "2026-09-30T16:30:00Z"), // starts as the range ends
	)
	from, to := queryWindow(t, "2026-09-30", 1)
	events, more, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil || more {
		t.Fatalf("ListEvents: more=%v err=%v", more, err)
	}
	want := []string{"跨夜值班", "零点提醒", "项目评审", "午间提醒"}
	if got := queryEventTitles(events); !slices.Equal(got, want) {
		t.Fatalf("titles = %v, want %v (half-open range, zero-length events at the start kept)", got, want)
	}
	e := events[2]
	if !e.Start.Equal(time.Date(2026, 9, 30, 1, 20, 0, 0, time.UTC)) || e.Start.Location() != time.UTC ||
		!e.End.Equal(time.Date(2026, 9, 30, 2, 0, 0, 0, time.UTC)) || e.AllDay || e.StartDate != "" ||
		e.TimeZone != "Asia/Shanghai" || e.DeviceID != queryPhoneA || e.Key != "CAL-1|EV-4|2026-09-30T01:20:00Z" ||
		e.CalendarName != "工作" || e.AccountName != "iCloud" || e.Attendees == nil || !e.DeletedAt.IsZero() {
		t.Fatalf("项目评审 = %+v", e)
	}
	if _, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: to, To: from}); err == nil {
		t.Fatal("a range whose end is before its start must be refused")
	}
	if _, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: from}); err == nil {
		t.Fatal("an empty range must be refused")
	}
}

func TestListEventsMatchesAllDayEventsByLocalDate(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	querySaveEvents(t, s, "u-1", queryPhoneA,
		queryAllDay("EV-1", "搬家", "2026-09-29", "2026-09-29"),
		queryAllDay("EV-2", "出差", "2026-09-28", "2026-10-02"),
		queryAllDay("EV-3", "交房租", "2026-09-30", "2026-09-30"),
		queryAllDay("EV-4", "国庆节", "2026-10-01", "2026-10-07"),
	)
	// 2026-09-30 in Beijing is 09-29 16:00Z – 09-30 16:00Z: by UTC dates it
	// would touch 09-29, by local dates it is 09-30 only. The range is given
	// in UTC, as the MCP tool parses an RFC 3339 "…Z" argument: the dates
	// must still be the Mac's local ones.
	from, to := queryWindow(t, "2026-09-30", 1)
	events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from.UTC(), To: to.UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := queryEventTitles(events), []string{"出差", "交房租"}; !slices.Equal(got, want) {
		t.Fatalf("2026-09-30: %v, want %v", got, want)
	}
	// A range ending at 06:00 Beijing time (22:00Z on 09-30) still covers
	// 10-01 locally.
	to = queryDay(t, "2026-10-01").Add(6 * time.Hour)
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from.UTC(), To: to.UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := queryEventTitles(events), []string{"出差", "交房租", "国庆节"}; !slices.Equal(got, want) {
		t.Fatalf("to 10-01 06:00: %v, want %v", got, want)
	}
	from, to = queryWindow(t, "2026-10-01", 1)
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := queryEventTitles(events), []string{"出差", "国庆节"}; !slices.Equal(got, want) {
		t.Fatalf("2026-10-01: %v, want %v", got, want)
	}
	e := events[1]
	if !e.AllDay || e.StartDate != "2026-10-01" || e.EndDate != "2026-10-07" || !e.Start.IsZero() || !e.End.IsZero() || e.TimeZone != "" {
		t.Fatalf("国庆节 = %+v", e)
	}
}

func TestListEventsSortsAllDayEventsAtLocalMidnight(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	querySaveEvents(t, s, "u-1", queryPhoneA,
		queryTimed("EV-1", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z"), // 09:20
		queryTimed("EV-2", "早起跑步", "2026-09-29T22:30:00Z", "2026-09-29T23:30:00Z"), // 06:30
		queryAllDay("EV-3", "交房租", "2026-09-30", "2026-09-30"),                     // 00:00 local
		queryTimed("EV-4", "跨夜值班", "2026-09-29T15:00:00Z", "2026-09-29T17:00:00Z"), // 23:00 the day before
	)
	from, to := queryWindow(t, "2026-09-30", 1)
	events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := queryEventTitles(events), []string{"跨夜值班", "交房租", "早起跑步", "项目评审"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestListEventsKeywordSearchesTitleLocationNotesAndAttendees(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	review := queryTimed("EV-1", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z")
	weekly := queryTimed("EV-2", "周会", "2026-09-30T02:00:00Z", "2026-09-30T03:00:00Z")
	weekly.Location = "会议室 3"
	oneOnOne := queryTimed("EV-3", "一对一", "2026-09-30T03:00:00Z", "2026-09-30T03:30:00Z")
	oneOnOne.Notes = "带上周报"
	visit := queryTimed("EV-4", "客户拜访", "2026-09-30T06:00:00Z", "2026-09-30T08:00:00Z")
	visit.Attendees = []Attendee{{Name: "何伟", Email: "hewei@example.com", Status: "accepted", Role: "required"}}
	done := queryTimed("EV-5", "完成度 100%", "2026-09-30T09:00:00Z", "2026-09-30T09:30:00Z")
	near := queryTimed("EV-6", "完成度 1000", "2026-09-30T10:00:00Z", "2026-09-30T10:30:00Z")
	querySaveEvents(t, s, "u-1", queryPhoneA, review, weekly, oneOnOne, visit, done, near)
	from, to := queryWindow(t, "2026-09-30", 1)
	for _, tc := range []struct {
		keyword string
		want    []string
	}{
		{"评审", []string{"项目评审"}},
		{"会议室", []string{"周会"}},
		{"周报", []string{"一对一"}},
		{"何伟", []string{"客户拜访"}},
		{"HEWEI@example", []string{"客户拜访"}},
		{"100%", []string{"完成度 100%"}}, // "%" is literal
		{"没有这个", nil},
	} {
		events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to, Keyword: tc.keyword})
		if err != nil {
			t.Fatal(err)
		}
		if got := queryEventTitles(events); !slices.Equal(got, tc.want) {
			t.Errorf("keyword %q: %v, want %v", tc.keyword, got, tc.want)
		}
	}
}

func TestListEventsFiltersByCalendarName(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	querySaveEvents(t, s, "u-1", queryPhoneA,
		queryTimed("EV-1", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z"),
		queryAllDay("EV-2", "国庆节", "2026-10-01", "2026-10-07"),
	)
	from, to := queryWindow(t, "2026-09-30", 7)
	for _, tc := range []struct {
		calendar string
		want     []string
	}{
		{"节假日", []string{"国庆节"}},
		{"工作", []string{"项目评审"}},
		{"私人", nil},
		{"工_", nil}, // "_" is literal, not a wildcard
		{"", []string{"项目评审", "国庆节"}},
	} {
		events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to, Calendar: tc.calendar})
		if err != nil {
			t.Fatal(err)
		}
		if got := queryEventTitles(events); !slices.Equal(got, tc.want) {
			t.Errorf("calendar %q: %v, want %v", tc.calendar, got, tc.want)
		}
	}
}

func TestListEventsHidesDeletedEventsUnlessAsked(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	keep := queryTimed("EV-1", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z")
	gone := queryTimed("EV-2", "取消的会", "2026-10-02T06:00:00Z", "2026-10-02T07:00:00Z")
	querySaveEvents(t, s, "u-1", queryPhoneA, keep, gone)
	// The phone's next manifest no longer lists the cancelled meeting.
	deletedAt := queryNow.Add(time.Hour)
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, deletedAt, keep.Key)
	from, to := queryWindow(t, "2026-10-02", 1)

	events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if got := queryEventTitles(events); !slices.Equal(got, []string{"项目评审"}) {
		t.Fatalf("default: %v, want only the live event", got)
	}
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to, IncludeDeleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := queryEventTitles(events); !slices.Equal(got, []string{"项目评审", "取消的会"}) {
		t.Fatalf("include_deleted: %v", got)
	}
	if !events[0].DeletedAt.IsZero() || !events[1].DeletedAt.Equal(deletedAt) {
		t.Fatalf("DeletedAt = %v / %v, want zero / %v", events[0].DeletedAt, events[1].DeletedAt, deletedAt)
	}
}

func TestListEventsShowsAnEventOnTwoDevicesOnce(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	review := queryTimed("EV-1", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z")
	// The phone also holds the meeting in a second calendar: the same event.
	family := review
	family.CalendarID, family.CalendarName, family.Key = "CAL-3", "家庭", "CAL-3|EV-5|2026-09-30T01:20:00Z"
	family.FP = queryFP(family.Key)
	holiday := queryAllDay("EV-2", "国庆节", "2026-10-01", "2026-10-07")
	querySaveEvents(t, s, "u-1", queryPhoneA, review, family, holiday)
	// The iPad holds the same account: the same events under other ids, whose
	// calendar ids sort before the phone's, so only device_id puts the
	// phone's copies first. It also has the same title on another day, and
	// the same title and start with a later end: both are other events.
	padReview := review
	padReview.CalendarID, padReview.Key = "CAL-0", "CAL-0|EV-41|2026-09-30T01:20:00Z"
	padHoliday := holiday
	padHoliday.CalendarID, padHoliday.Key = "CAL-0", "CAL-0|EV-42|2026-10-01"
	longer := queryTimed("EV-43", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:30:00Z")
	longer.CalendarID, longer.Key = "CAL-9", "CAL-9|EV-43|2026-09-30T01:20:00Z"
	later := queryTimed("EV-3", "项目评审", "2026-10-01T01:20:00Z", "2026-10-01T02:00:00Z")
	querySaveEvents(t, s, "u-1", queryPhoneB, padReview, padHoliday, longer, later)
	from, to := queryWindow(t, "2026-09-30", 7)

	events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := queryEventTitles(events), []string{"项目评审", "项目评审", "国庆节", "项目评审"}; !slices.Equal(got, want) {
		t.Fatalf("titles = %v, want %v", got, want)
	}
	if events[0].DeviceID != queryPhoneA || events[2].DeviceID != queryPhoneA {
		t.Fatalf("devices = %s, %s; the first device in order wins a tie", events[0].DeviceID, events[2].DeviceID)
	}
	if events[1].Key != longer.Key || events[3].Key != later.Key {
		t.Fatalf("keys = %s, %s; want the later-ending meeting and the next day's", events[1].Key, events[3].Key)
	}

	// The meeting is deleted on the phone, in both calendars: with
	// include_deleted the iPad's live copy is the one shown.
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, queryNow.Add(time.Hour), holiday.Key)
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to, IncludeDeleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 || events[0].Key != padReview.Key || !events[0].DeletedAt.IsZero() {
		t.Fatalf("include_deleted: %+v; want the iPad's live 项目评审 first", events)
	}
}

func TestListEventsLimitCountsDistinctEvents(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	var phone, pad []EventItem
	for i := 1; i <= 3; i++ {
		start := fmt.Sprintf("2026-09-30T0%d:00:00Z", i)
		e := queryTimed(fmt.Sprintf("EV-%d", i), fmt.Sprintf("会议 %d", i), start, fmt.Sprintf("2026-09-30T0%d:30:00Z", i))
		phone = append(phone, e)
		c := e
		c.CalendarID, c.Key = "CAL-9", fmt.Sprintf("CAL-9|EV-%d|%s", 40+i, start)
		c.FP = queryFP(c.Key)
		pad = append(pad, c)
	}
	querySaveEvents(t, s, "u-1", queryPhoneA, phone...)
	querySaveEvents(t, s, "u-1", queryPhoneB, pad...)
	from, to := queryWindow(t, "2026-09-30", 1)
	for _, tc := range []struct {
		limit int
		want  []string
		more  bool
	}{
		{2, []string{"会议 1", "会议 2"}, true},
		{3, []string{"会议 1", "会议 2", "会议 3"}, false}, // the iPad's copies are not "more"
		{0, []string{"会议 1", "会议 2", "会议 3"}, false},
	} {
		events, more, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to, Limit: tc.limit})
		if err != nil {
			t.Fatal(err)
		}
		if got := queryEventTitles(events); !slices.Equal(got, tc.want) || more != tc.more {
			t.Errorf("limit %d: %v more=%v, want %v more=%v", tc.limit, got, more, tc.want, tc.more)
		}
	}

	// Limit 0 means 100.
	var many []EventItem
	for i := 0; i < 101; i++ {
		start := queryDay(t, "2026-10-01").Add(time.Duration(i) * 10 * time.Minute)
		many = append(many, queryTimed(fmt.Sprintf("EV-%d", 100+i), fmt.Sprintf("提醒 %03d", i),
			start.UTC().Format(time.RFC3339), start.Add(5*time.Minute).UTC().Format(time.RFC3339)))
	}
	querySaveEvents(t, s, "u-2", queryPhoneA, many...)
	from, to = queryWindow(t, "2026-10-01", 1)
	events, more, err := s.ListEvents(EventFilter{Owner: "u-2", From: from, To: to})
	if err != nil || len(events) != 100 || !more || events[99].Title != "提醒 099" {
		t.Fatalf("default limit: %d events, more=%v, err=%v; want 100 and more", len(events), more, err)
	}
}

func TestEventQueriesSeeOnlyTheOwnersRows(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	mine := queryTimed("EV-1", "我的会", "2026-09-30T01:00:00Z", "2026-09-30T02:00:00Z")
	theirs := queryTimed("EV-2", "别人的会", "2026-09-30T01:00:00Z", "2026-09-30T02:00:00Z")
	unbound := queryTimed("EV-3", "未绑定节点的会", "2026-09-30T01:00:00Z", "2026-09-30T02:00:00Z")
	querySaveEvents(t, s, "u-1", queryPhoneA, mine)
	querySaveEvents(t, s, "u-2", queryPhoneB, theirs)
	querySaveEvents(t, s, "", queryPhoneA, unbound)
	from, to := queryWindow(t, "2026-09-30", 1)
	for owner, want := range map[string]string{"u-1": "我的会", "u-2": "别人的会", "": "未绑定节点的会"} {
		events, _, err := s.ListEvents(EventFilter{Owner: owner, From: from, To: to, IncludeDeleted: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := queryEventTitles(events); !slices.Equal(got, []string{want}) {
			t.Errorf("owner %q sees %v, want [%s]", owner, got, want)
		}
		cals, err := s.ListCalendars(owner)
		if err != nil || len(cals) != 1 || cals[0].Events != 1 {
			t.Errorf("owner %q calendars = %+v, %v", owner, cals, err)
		}
	}
	id := queryEventID(t, s, "u-1", queryPhoneA, mine.Key)
	if e, err := s.GetEvent("u-2", id); err != nil || e != nil {
		t.Fatalf("GetEvent(u-2, u-1's id) = %+v, %v; want nil, nil", e, err)
	}
	if e, err := s.GetEvent("u-1", id); err != nil || e == nil || e.Title != "我的会" {
		t.Fatalf("GetEvent(u-1) = %+v, %v", e, err)
	}
}

func TestListEventsLeavesOutDevicesThatStoppedSyncing(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	// The old iPhone (A) last synced 31 days before the new one (B). Its
	// weekly meeting was cancelled on the new phone but lives on in A's rows.
	oldSync := queryNow.AddDate(0, 0, -31)
	review := queryTimed("EV-1", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z")
	weekly := queryTimed("EV-2", "周例会", "2026-10-05T01:00:00Z", "2026-10-05T02:00:00Z")
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, oldSync, review.Key, weekly.Key)
	querySaveEvents(t, s, "u-1", queryPhoneA, review, weekly)
	newReview := review
	newReview.CalendarID, newReview.Key = "CAL-5", "CAL-5|EV-77|2026-10-02T01:20:00Z"
	querySync(t, s, KindCalendar, "u-1", queryPhoneB, queryNow, newReview.Key)
	querySaveEvents(t, s, "u-1", queryPhoneB, newReview)
	from, to := queryWindow(t, "2026-09-30", 7)

	events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	// A's copy of 项目评审 sorts first (device id) but must not hide B's.
	if got := queryEventTitles(events); !slices.Equal(got, []string{"项目评审"}) || events[0].DeviceID != queryPhoneB {
		t.Fatalf("default: %+v; want only the new phone's 项目评审", events)
	}
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to, IncludeDeleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := queryEventTitles(events); !slices.Equal(got, []string{"项目评审", "周例会"}) {
		t.Fatalf("include_deleted: %v", got)
	}
	weeklyID := queryEventID(t, s, "u-1", queryPhoneA, weekly.Key)
	if e, err := s.GetEvent("u-1", weeklyID); err != nil || e == nil || e.DeviceID != queryPhoneA {
		t.Fatalf("GetEvent of a stale device's row = %+v, %v", e, err)
	}
	cals, err := s.ListCalendars("u-1")
	if err != nil || len(cals) != 2 || cals[0].DeviceID != queryPhoneA || cals[0].Events != 2 {
		t.Fatalf("ListCalendars = %+v, %v; stale devices are still listed", cals, err)
	}

	// Synced again 29 days behind the newest: the old phone counts again.
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, queryNow.AddDate(0, 0, -29), review.Key, weekly.Key)
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if got := queryEventTitles(events); !slices.Equal(got, []string{"项目评审", "周例会"}) {
		t.Fatalf("after a recent sync: %v", got)
	}
}

func TestGetEventReturnsEveryField(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	item := EventItem{
		Key: "CAL-1|EV-9|2026-09-28T01:00:00Z", CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud",
		Title: "周例会", Start: "2026-09-28T01:00:00Z", End: "2026-09-28T02:00:00Z", TimeZone: "Asia/Shanghai",
		Location: "会议室 3", Notes: "1. 上周进展\n2. 本周计划",
		Attendees: []Attendee{
			{Name: "何伟", Email: "hewei@example.com", Status: "accepted", Role: "required"},
			{Name: "", Email: "yunpeng.yang@example.org", Status: "pending", Role: "optional"},
		},
		Recurring: true, RecurrenceRule: "FREQ=WEEKLY;BYDAY=MO", URL: "https://meeting.tencent.com/dm/5bQx8Tz",
	}
	item.FP = queryFP(item.Key + "v1")
	firstSync := queryNow.Add(-24 * time.Hour)
	if _, _, err := s.SaveEvents("u-1", queryPhoneA, []EventItem{item}, firstSync); err != nil {
		t.Fatal(err)
	}
	item.Notes, item.FP = "1. 上周进展\n2. 本周计划\n3. 其他", queryFP(item.Key+"v2")
	holiday := queryAllDay("EV-2", "国庆节", "2026-10-01", "2026-10-07")
	querySaveEvents(t, s, "u-1", queryPhoneA, item, holiday)
	id := queryEventID(t, s, "u-1", queryPhoneA, item.Key)

	e, err := s.GetEvent("u-1", id)
	if err != nil || e == nil {
		t.Fatalf("GetEvent = %v, %v", e, err)
	}
	got := *e
	if !got.Start.Equal(time.Date(2026, 9, 28, 1, 0, 0, 0, time.UTC)) || !got.End.Equal(time.Date(2026, 9, 28, 2, 0, 0, 0, time.UTC)) ||
		!got.FirstSyncedAt.Equal(firstSync) || !got.UpdatedAt.Equal(queryNow) || !got.DeletedAt.IsZero() {
		t.Fatalf("times: start %v end %v first %v updated %v deleted %v", got.Start, got.End, got.FirstSyncedAt, got.UpdatedAt, got.DeletedAt)
	}
	got.Start, got.End, got.FirstSyncedAt, got.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	want := Event{
		ID: id, DeviceID: queryPhoneA, Key: item.Key, CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud",
		Title: "周例会", TimeZone: "Asia/Shanghai", Location: "会议室 3", Notes: "1. 上周进展\n2. 本周计划\n3. 其他",
		Attendees: item.Attendees, Recurring: true, RecurrenceRule: "FREQ=WEEKLY;BYDAY=MO", URL: "https://meeting.tencent.com/dm/5bQx8Tz",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GetEvent =\n%+v\nwant\n%+v", got, want)
	}

	hid := queryEventID(t, s, "u-1", queryPhoneA, holiday.Key)
	h, err := s.GetEvent("u-1", hid)
	if err != nil || h == nil || !h.AllDay || h.StartDate != "2026-10-01" || h.EndDate != "2026-10-07" || !h.Start.IsZero() || h.Attendees == nil {
		t.Fatalf("all-day GetEvent = %+v, %v", h, err)
	}

	// Deleted on the phone: still readable, with the time it went.
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, queryNow.Add(time.Hour), holiday.Key)
	if e, err := s.GetEvent("u-1", id); err != nil || e == nil || !e.DeletedAt.Equal(queryNow.Add(time.Hour)) {
		t.Fatalf("deleted GetEvent = %+v, %v", e, err)
	}
	if e, err := s.GetEvent("u-1", id+1000); err != nil || e != nil {
		t.Fatalf("missing id: %+v, %v; want nil, nil", e, err)
	}
}

func TestListCalendarsCountsLiveEventsPerDeviceAndCalendar(t *testing.T) {
	queryUseCST(t)
	s := queryStore(t)
	review := queryTimed("EV-1", "项目评审", "2026-09-30T01:20:00Z", "2026-09-30T02:00:00Z")
	cancelled := queryTimed("EV-2", "取消的会", "2026-10-02T06:00:00Z", "2026-10-02T07:00:00Z")
	dentist := queryTimed("EV-3", "看牙", "2026-10-03T02:00:00Z", "2026-10-03T03:00:00Z")
	dentist.CalendarName = "私人"
	holiday := queryAllDay("EV-4", "国庆节", "2026-10-01", "2026-10-07")
	querySaveEvents(t, s, "u-1", queryPhoneA, review, cancelled, dentist, holiday)
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, queryNow.Add(time.Hour), review.Key, holiday.Key)
	exchange := queryTimed("EV-5", "部门周会", "2026-09-30T06:00:00Z", "2026-09-30T07:00:00Z")
	exchange.AccountName = "公司 Exchange"
	querySaveEvents(t, s, "u-1", queryPhoneB, exchange)

	cals, err := s.ListCalendars("u-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []CalendarSummary{
		{DeviceID: queryPhoneA, CalendarName: "中国节假日", AccountName: "订阅日历", Events: 1},
		{DeviceID: queryPhoneA, CalendarName: "工作", AccountName: "iCloud", Events: 1},
		{DeviceID: queryPhoneB, CalendarName: "工作", AccountName: "公司 Exchange", Events: 1},
	}
	if !reflect.DeepEqual(cals, want) {
		t.Fatalf("ListCalendars =\n%+v\nwant\n%+v (私人 has only a deleted event)", cals, want)
	}
	if none, err := s.ListCalendars("u-9"); err != nil || len(none) != 0 {
		t.Fatalf("unknown owner: %+v, %v", none, err)
	}
}
