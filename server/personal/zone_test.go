package personal

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// zoneUseNewYork runs the test with the Mac's zone set to New York, the
// node's real zone, while the phone and its user are on Beijing time.
func zoneUseNewYork(t *testing.T) *time.Location {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = old })
	return ny
}

// zoneTimed is a timed event in the given IANA zone ("" for a floating one).
func zoneTimed(id, title, start, end, zone string) EventItem {
	e := queryTimed(id, title, start, end)
	e.TimeZone = zone
	return e
}

// zoneSave saves items for owner as uploaded at the given time.
func zoneSave(t *testing.T, s *Store, owner string, at time.Time, items ...EventItem) {
	t.Helper()
	saved, rejected, err := s.SaveEvents(owner, queryPhoneA, items, at)
	if err != nil || len(rejected) != 0 || saved != len(items) {
		t.Fatalf("SaveEvents = %d, %v, %v; want all %d saved", saved, rejected, err, len(items))
	}
}

func zoneName(t *testing.T, s *Store, owner string) *time.Location {
	t.Helper()
	loc, err := s.DisplayZone(owner)
	if err != nil {
		t.Fatalf("DisplayZone(%q): %v", owner, err)
	}
	if loc == nil {
		t.Fatalf("DisplayZone(%q) = nil", owner)
	}
	return loc
}

func TestDisplayZoneIsTheMostCommonZoneOfTheOwnersLiveTimedEvents(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	review := zoneTimed("EV-1", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z", "Asia/Shanghai")
	lunch := zoneTimed("EV-2", "午饭", "2026-10-02T04:00:00Z", "2026-10-02T05:00:00Z", "Asia/Shanghai")
	call := zoneTimed("EV-3", "周会", "2026-10-05T02:00:00Z", "2026-10-05T03:00:00Z", "Asia/Shanghai")
	// A trip: two Tokyo events, the newest uploads of all, and three that the
	// phone has since deleted. Deleted rows, all-day rows and floating rows
	// don't count, and neither does another account's calendar.
	tokyo1 := zoneTimed("EV-4", "东京会面", "2026-10-20T01:00:00Z", "2026-10-20T02:00:00Z", "Asia/Tokyo")
	tokyo2 := zoneTimed("EV-5", "东京晚饭", "2026-10-20T10:00:00Z", "2026-10-20T12:00:00Z", "Asia/Tokyo")
	gone := []EventItem{
		zoneTimed("EV-6", "取消的东京行程 1", "2026-10-21T01:00:00Z", "2026-10-21T02:00:00Z", "Asia/Tokyo"),
		zoneTimed("EV-7", "取消的东京行程 2", "2026-10-21T03:00:00Z", "2026-10-21T04:00:00Z", "Asia/Tokyo"),
		zoneTimed("EV-8", "取消的东京行程 3", "2026-10-21T05:00:00Z", "2026-10-21T06:00:00Z", "Asia/Tokyo"),
	}
	holidays := []EventItem{
		queryAllDay("EV-9", "国庆节", "2026-10-01", "2026-10-07"),
		queryAllDay("EV-10", "重阳节", "2026-10-18", "2026-10-18"),
		queryAllDay("EV-11", "交房租", "2026-10-30", "2026-10-30"),
	}
	floating := []EventItem{
		zoneTimed("EV-12", "喝水", "2026-10-02T00:00:00Z", "2026-10-02T00:05:00Z", ""),
		zoneTimed("EV-13", "站起来", "2026-10-02T01:00:00Z", "2026-10-02T01:05:00Z", ""),
		zoneTimed("EV-14", "眼保健操", "2026-10-02T02:00:00Z", "2026-10-02T02:05:00Z", ""),
	}
	zoneSave(t, s, "u-1", at, review, lunch, call)
	zoneSave(t, s, "u-1", at, holidays...)
	zoneSave(t, s, "u-1", at, floating...)
	zoneSave(t, s, "u-1", at, gone...)
	zoneSave(t, s, "u-1", at.Add(time.Hour), tokyo1, tokyo2)
	keep := []string{review.Key, lunch.Key, call.Key, tokyo1.Key, tokyo2.Key}
	for _, e := range append(holidays, floating...) {
		keep = append(keep, e.Key)
	}
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, at.Add(2*time.Hour), keep...)
	for i := 0; i < 5; i++ {
		e := zoneTimed("EV-U2-"+string(rune('A'+i)), "u-2 的会", "2026-10-03T01:00:00Z", "2026-10-03T02:00:00Z", "Europe/London")
		zoneSave(t, s, "u-2", at, e)
	}

	if loc := zoneName(t, s, "u-1"); loc.String() != "Asia/Shanghai" {
		t.Fatalf("u-1's zone = %v, want Asia/Shanghai (3 live events vs Tokyo's 2 live + 3 deleted)", loc)
	}
	if loc := zoneName(t, s, "u-2"); loc.String() != "Europe/London" {
		t.Fatalf("u-2's zone = %v, want Europe/London", loc)
	}
}

func TestDisplayZoneBreaksATieByTheMostRecentlyUpdatedEvent(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	first := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	review := zoneTimed("EV-1", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z", "Asia/Shanghai")
	tokyo := zoneTimed("EV-2", "东京会面", "2026-10-20T01:00:00Z", "2026-10-20T02:00:00Z", "Asia/Tokyo")
	zoneSave(t, s, "u-1", first, review)
	zoneSave(t, s, "u-1", first.Add(time.Hour), tokyo)
	if loc := zoneName(t, s, "u-1"); loc.String() != "Asia/Tokyo" {
		t.Fatalf("1:1, Tokyo updated last: zone = %v, want Asia/Tokyo", loc)
	}
	// The meeting changes on the phone and uploads again, later.
	review.Location, review.FP = "会议室 5", queryFP(review.Key+" v2")
	zoneSave(t, s, "u-1", first.Add(2*time.Hour), review)
	if loc := zoneName(t, s, "u-1"); loc.String() != "Asia/Shanghai" {
		t.Fatalf("1:1, Shanghai updated last: zone = %v, want Asia/Shanghai", loc)
	}
}

func TestDisplayZoneFallsBackToTheMacsZone(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	// No events at all.
	if loc := zoneName(t, s, "u-1"); loc != time.Local {
		t.Fatalf("no events: zone = %v, want time.Local", loc)
	}
	// Only all-day and floating events: no zone to go by.
	zoneSave(t, s, "u-1", at,
		queryAllDay("EV-1", "国庆节", "2026-10-01", "2026-10-07"),
		zoneTimed("EV-2", "喝水", "2026-10-02T00:00:00Z", "2026-10-02T00:05:00Z", ""))
	if loc := zoneName(t, s, "u-1"); loc != time.Local {
		t.Fatalf("all-day and floating only: zone = %v, want time.Local", loc)
	}
	// Only a zone this node cannot load.
	zoneSave(t, s, "u-2", at,
		zoneTimed("EV-3", "亚特兰蒂斯的会", "2026-10-02T01:00:00Z", "2026-10-02T02:00:00Z", "Asia/Atlantis"))
	if loc := zoneName(t, s, "u-2"); loc != time.Local {
		t.Fatalf("unloadable zone: zone = %v, want time.Local", loc)
	}
	// The only zoned event deleted on the phone.
	only := zoneTimed("EV-4", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z", "Asia/Shanghai")
	zoneSave(t, s, "u-3", at, only)
	querySync(t, s, KindCalendar, "u-3", queryPhoneA, at.Add(time.Hour), "some-other-key")
	if loc := zoneName(t, s, "u-3"); loc != time.Local {
		t.Fatalf("only a deleted zoned event: zone = %v, want time.Local", loc)
	}
}

// The Mac runs New York time and the phone Beijing time: a day asked for in
// Beijing time must match all-day events by their Beijing dates, and list
// them first that day, as the phone does.
func TestListEventsMatchesAndSortsAllDayEventsInTheGivenZone(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	querySaveEvents(t, s, "u-1", queryPhoneA,
		queryAllDay("EV-1", "搬家", "2026-10-01", "2026-10-01"),
		queryAllDay("EV-2", "国庆节", "2026-10-01", "2026-10-07"),
		queryAllDay("EV-3", "交房租", "2026-10-02", "2026-10-02"),
		queryAllDay("EV-4", "体检", "2026-10-03", "2026-10-03"),
		queryTimed("EV-5", "项目评审", "2026-10-02T01:20:00Z", "2026-10-02T02:00:00Z"), // 09:20 in Beijing
		queryTimed("EV-6", "午饭", "2026-10-02T04:00:00Z", "2026-10-02T05:00:00Z"),   // 12:00 in Beijing
	)
	from := time.Date(2026, 10, 2, 0, 0, 0, 0, shanghai)
	events, _, err := s.ListEvents(EventFilter{Owner: "u-1", From: from.UTC(), To: from.AddDate(0, 0, 1).UTC(), Location: shanghai})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := queryEventTitles(events), []string{"国庆节", "交房租", "项目评审", "午饭"}; !slices.Equal(got, want) {
		t.Fatalf("10-02 in Beijing: %v, want %v", got, want)
	}
	// No zone given: the Mac's (New York) dates, as before. 10-02 00:00 in
	// Beijing is still 10-01 in New York, so 搬家 matches.
	events, _, err = s.ListEvents(EventFilter{Owner: "u-1", From: from.UTC(), To: from.AddDate(0, 0, 1).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if got := queryEventTitles(events); !slices.Contains(got, "搬家") || slices.Contains(got, "体检") {
		t.Fatalf("10-02 in Beijing matched on New York dates: %v, want 搬家 and not 体检", got)
	}
}

// zoneMany is n timed events in zone, a day apart from 10-02, their ids
// prefix-1 … prefix-n.
func zoneMany(prefix, zone string, n int) []EventItem {
	out := make([]EventItem, 0, n)
	for i := 1; i <= n; i++ {
		start := time.Date(2026, 10, 1+i, 1, 0, 0, 0, time.UTC)
		out = append(out, zoneTimed(fmt.Sprintf("%s-%d", prefix, i), prefix,
			start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339), zone))
	}
	return out
}

// zoneOffset is loc's offset from UTC, in seconds, on 2026-10-02.
func zoneOffset(loc *time.Location) int {
	_, off := time.Date(2026, 10, 2, 0, 0, 0, 0, loc).Zone()
	return off
}

func TestLoadZoneReadsNamesAndOffsets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int
	}{
		{"Asia/Shanghai", 8 * 3600},
		{"America/New_York", -4 * 3600},
		{"GMT+0800", 8 * 3600},  // iOS: a zone it knows only by its offset
		{"GMT+08:00", 8 * 3600}, // Android's custom zone id
		{"GMT-0930", -(9*3600 + 30*60)},
		{"UTC+05:30", 5*3600 + 30*60},
		{"UTC-03:00", -3 * 3600},
		{"GMT+8", 8 * 3600},
		{"GMT+1400", 14 * 3600},
		{"GMT", 0},
		{"UTC", 0},
		{"Etc/GMT-8", 8 * 3600},
	} {
		loc, ok := LoadZone(tc.name)
		if !ok || loc == nil {
			t.Errorf("LoadZone(%q) = %v, %v; want a zone", tc.name, loc, ok)
			continue
		}
		if loc.String() != tc.name {
			t.Errorf("LoadZone(%q) is named %q", tc.name, loc.String())
		}
		if off := zoneOffset(loc); off != tc.offset {
			t.Errorf("LoadZone(%q) offset = %d, want %d", tc.name, off, tc.offset)
		}
	}
	for _, name := range []string{"", "Asia/Atlantis", "GMT+", "GMT+1500", "GMT+08:60", "GMT+080", "GMT 0800", "UTC+8:00x", "Local", "../zoneinfo/UTC"} {
		if loc, ok := LoadZone(name); ok {
			t.Errorf("LoadZone(%q) = %v, want none", name, loc)
		}
	}
}

// The most common zone can't be loaded on this node: the next one in the
// vote is used, not the Mac's.
func TestDisplayZoneSkipsAZoneItCannotLoad(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	zoneSave(t, s, "u-1", at, zoneMany("亚特兰蒂斯", "Asia/Atlantis", 3)...)
	zoneSave(t, s, "u-1", at, zoneMany("北京", "Asia/Shanghai", 2)...)
	if loc := zoneName(t, s, "u-1"); loc.String() != "Asia/Shanghai" {
		t.Fatalf("3 Asia/Atlantis, 2 Asia/Shanghai: zone = %v, want Asia/Shanghai", loc)
	}
}

// iOS names a zone it knows only by its offset "GMT+0800" (meetings from an
// Exchange server); such a zone counts as that fixed offset.
func TestDisplayZoneReadsAnOffsetOnlyZone(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	zoneSave(t, s, "u-1", at, zoneMany("交换服务器的会", "GMT+0800", 3)...)
	zoneSave(t, s, "u-1", at, zoneMany("北京", "Asia/Shanghai", 2)...)
	if loc := zoneName(t, s, "u-1"); loc.String() != "GMT+0800" || zoneOffset(loc) != 8*3600 {
		t.Fatalf("3 GMT+0800, 2 Asia/Shanghai: zone = %v (offset %d), want GMT+0800 (+8h)", loc, zoneOffset(loc))
	}
	zoneSave(t, s, "u-2", at, zoneMany("安卓的会", "GMT+08:00", 1)...)
	if loc := zoneName(t, s, "u-2"); loc.String() != "GMT+08:00" || zoneOffset(loc) != 8*3600 {
		t.Fatalf("only GMT+08:00: zone = %v (offset %d), want GMT+08:00 (+8h)", loc, zoneOffset(loc))
	}
}

// A subscribed calendar of UTC times (sports, school or TV; iOS names its
// zone "GMT") can outnumber the user's own events. GMT, UTC and Etc/* win
// only when no other zone is present.
func TestDisplayZonePrefersAPlaceToUTC(t *testing.T) {
	zoneUseNewYork(t)
	s := queryStore(t)
	at := time.Date(2026, 10, 1, 16, 30, 0, 0, time.UTC)
	zoneSave(t, s, "u-1", at, zoneMany("英超", "GMT", 4)...)
	zoneSave(t, s, "u-1", at, zoneMany("北京", "Asia/Shanghai", 2)...)
	if loc := zoneName(t, s, "u-1"); loc.String() != "Asia/Shanghai" {
		t.Fatalf("4 GMT, 2 Asia/Shanghai: zone = %v, want Asia/Shanghai", loc)
	}

	zoneSave(t, s, "u-2", at, zoneMany("UTC 订阅", "UTC", 3)...)
	zoneSave(t, s, "u-2", at, zoneMany("Etc 订阅", "Etc/UTC", 3)...)
	zoneSave(t, s, "u-2", at, zoneMany("零时区", "GMT+0000", 3)...)
	zoneSave(t, s, "u-2", at, zoneMany("柏林", "Europe/Berlin", 1)...)
	if loc := zoneName(t, s, "u-2"); loc.String() != "Europe/Berlin" {
		t.Fatalf("UTC, Etc/UTC and GMT+0000 against 1 Europe/Berlin: zone = %v, want Europe/Berlin", loc)
	}

	// Nothing else present: the most common of them.
	zoneSave(t, s, "u-3", at, zoneMany("英超", "GMT", 3)...)
	zoneSave(t, s, "u-3", at, zoneMany("UTC 订阅", "UTC", 1)...)
	if loc := zoneName(t, s, "u-3"); loc.String() != "GMT" {
		t.Fatalf("3 GMT, 1 UTC: zone = %v, want GMT", loc)
	}
	// Nothing else this node can load.
	zoneSave(t, s, "u-4", at, zoneMany("亚特兰蒂斯", "Asia/Atlantis", 3)...)
	zoneSave(t, s, "u-4", at, zoneMany("英超", "GMT", 1)...)
	if loc := zoneName(t, s, "u-4"); loc.String() != "GMT" {
		t.Fatalf("3 Asia/Atlantis, 1 GMT: zone = %v, want GMT", loc)
	}
}
