package timeline

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// Every day in the timeline is a calendar day of the home zone, never of the
// Mac's own zone: the node's Mac runs on New York time while its owner reads
// Beijing time. Tests that read a day run the Mac in New York so a
// time.Local reading shows.

func zoneForTest(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func macInNewYorkForTest(t *testing.T) {
	t.Helper()
	saved := time.Local
	time.Local = zoneForTest(t, "America/New_York")
	t.Cleanup(func() { time.Local = saved })
}

// photos.taken_at is stored as UTC text ("2026-07-30 16:30:00 +0000 UTC");
// its first 10 characters are the UTC date, which is the day before in
// Shanghai for a photo taken after 16:00 UTC (spec §2: 12 photo days).
func TestDayOfIsTheHomeZoneDateNotTheStoredTextDate(t *testing.T) {
	macInNewYorkForTest(t)
	shanghai := zoneForTest(t, "Asia/Shanghai")
	taken := time.Date(2026, 7, 30, 16, 30, 0, 0, time.UTC)
	if text := taken.String(); text[:10] != "2026-07-30" {
		t.Fatalf("stored text %q: the fixture must put the UTC date first", text)
	}
	if got := DayOf(taken, shanghai); got != "2026-07-31" {
		t.Errorf("DayOf(16:30 UTC, Shanghai) = %s, want 2026-07-31", got)
	}
	if got := DayOfUnix(taken.Unix(), shanghai); got != "2026-07-31" {
		t.Errorf("DayOfUnix(16:30 UTC, Shanghai) = %s, want 2026-07-31", got)
	}
	// 15:59:59 UTC is still 23:59:59 on the 30th in Shanghai.
	if got := DayOfUnix(taken.Unix()-31*60-1, shanghai); got != "2026-07-30" {
		t.Errorf("DayOfUnix(15:59:59 UTC, Shanghai) = %s, want 2026-07-30", got)
	}
}

func TestPhotoTimeIsTakenAtElseCreatedAt(t *testing.T) {
	taken := time.Date(2026, 7, 30, 16, 30, 0, 0, time.UTC)
	created := time.Date(2026, 8, 2, 1, 0, 0, 0, time.UTC)
	if got := PhotoTime(&model.Photo{TakenAt: &taken, CreatedAt: created}); !got.Equal(taken) {
		t.Errorf("PhotoTime with taken_at = %v, want %v", got, taken)
	}
	if got := PhotoTime(&model.Photo{CreatedAt: created}); !got.Equal(created) {
		t.Errorf("PhotoTime without taken_at = %v, want %v", got, created)
	}
}

func TestDayStartAndDayEndBoundTheHomeZoneDay(t *testing.T) {
	macInNewYorkForTest(t)
	shanghai := zoneForTest(t, "Asia/Shanghai")
	start, err := DayStart("2026-10-01", shanghai)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 10, 1, 0, 0, 0, 0, shanghai).Unix(); start != want {
		t.Errorf("DayStart = %d, want %d", start, want)
	}
	end, err := DayEnd("2026-10-01", shanghai)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 10, 1, 23, 59, 59, 0, shanghai).Unix(); end != want {
		t.Errorf("DayEnd = %d, want %d", end, want)
	}
	if DayOfUnix(start, shanghai) != "2026-10-01" || DayOfUnix(end, shanghai) != "2026-10-01" || DayOfUnix(end+1, shanghai) != "2026-10-02" {
		t.Errorf("bounds leave the day: start %s, end %s, end+1 %s",
			DayOfUnix(start, shanghai), DayOfUnix(end, shanghai), DayOfUnix(end+1, shanghai))
	}
	for _, bad := range []string{"", "2026-10-32", "2026/10/01", "2026-1-01", "10/01"} {
		if _, err := DayStart(bad, shanghai); err == nil {
			t.Errorf("DayStart(%q) accepted", bad)
		}
		if _, err := DayEnd(bad, shanghai); err == nil {
			t.Errorf("DayEnd(%q) accepted", bad)
		}
	}
}

// A home zone with daylight saving has 23- and 25-hour days; DayEnd is the
// next day's midnight minus one second, so it is right on both.
func TestDayEndAcrossADaylightSavingChange(t *testing.T) {
	newYork := zoneForTest(t, "America/New_York")
	for _, c := range []struct {
		day   string
		hours int64
	}{
		{"2026-03-08", 23}, // clocks go forward at 02:00
		{"2026-11-01", 25}, // clocks go back at 02:00
		{"2026-07-01", 24},
	} {
		start, err1 := DayStart(c.day, newYork)
		end, err2 := DayEnd(c.day, newYork)
		if err1 != nil || err2 != nil {
			t.Fatalf("%s: %v, %v", c.day, err1, err2)
		}
		if got := end - start + 1; got != c.hours*3600 {
			t.Errorf("%s lasts %d s, want %d h", c.day, got, c.hours)
		}
		next, _ := DayStart(AddDays(c.day, 1), newYork)
		if end != next-1 {
			t.Errorf("%s: DayEnd %d is not the next DayStart %d minus 1", c.day, end, next)
		}
		if got := time.Unix(end, 0).In(newYork).Format("15:04:05"); got != "23:59:59" {
			t.Errorf("%s: DayEnd reads %s locally, want 23:59:59", c.day, got)
		}
	}
}

func TestAddDaysAndDaysInAreCalendarArithmetic(t *testing.T) {
	macInNewYorkForTest(t) // the spring-forward day in New York must still add 1 day
	for _, c := range []struct {
		day  string
		n    int
		want string
	}{
		{"2024-02-28", 1, "2024-02-29"},
		{"2024-02-29", 1, "2024-03-01"},
		{"2025-01-01", -1, "2024-12-31"},
		{"2026-03-08", 1, "2026-03-09"},
		{"2026-10-09", 0, "2026-10-09"},
		{"2025-09-30", 2, "2025-10-02"},
		{"", 1, ""},
		{"2026-02-30", 1, ""},
		{"2026/10/09", 1, ""},
	} {
		if got := AddDays(c.day, c.n); got != c.want {
			t.Errorf("AddDays(%q, %d) = %q, want %q", c.day, c.n, got, c.want)
		}
	}
	for _, c := range []struct {
		from, to string
		want     int
	}{
		{"2025-04-01", "2025-04-06", 6},
		{"2025-04-01", "2025-04-01", 1},
		{"2025-04-06", "2025-04-01", 0},
		{"2024-02-01", "2024-03-01", 30},
		{"2024-01-01", "2024-12-31", 366},
		{"2025-01-01", "2025-12-31", 365},
		{"2026-03-01", "2026-03-31", 31},
		{"", "2025-04-01", 0},
		{"2025-04-01", "2025-04-31", 0},
	} {
		if got := DaysIn(c.from, c.to); got != c.want {
			t.Errorf("DaysIn(%q, %q) = %d, want %d", c.from, c.to, got, c.want)
		}
	}
}

func TestMonthArithmetic(t *testing.T) {
	macInNewYorkForTest(t)
	shanghai := zoneForTest(t, "Asia/Shanghai")
	if got := MonthOf("2026-10-09"); got != "2026-10" {
		t.Errorf("MonthOf = %q, want 2026-10", got)
	}
	if got := MonthOf("2026"); got != "" {
		t.Errorf("MonthOf(short) = %q, want empty", got)
	}
	start, err := MonthStart("2026-10", shanghai)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 10, 1, 0, 0, 0, 0, shanghai).Unix(); start != want {
		t.Errorf("MonthStart(2026-10) = %d, want %d", start, want)
	}
	if DayOfUnix(start-1, shanghai) != "2026-09-30" {
		t.Errorf("one second before MonthStart is %s, want 2026-09-30", DayOfUnix(start-1, shanghai))
	}
	for _, bad := range []string{"", "2026-13", "2026-00", "2026-1", "2026-10-01"} {
		if _, err := MonthStart(bad, shanghai); err == nil {
			t.Errorf("MonthStart(%q) accepted", bad)
		}
	}
	for _, c := range []struct{ month, next, prev string }{
		{"2026-10", "2026-11", "2026-09"},
		{"2025-12", "2026-01", "2025-11"},
		{"2026-01", "2026-02", "2025-12"},
		{"2024-02", "2024-03", "2024-01"},
		{"2026-13", "", ""},
		{"", "", ""},
	} {
		if got := NextMonth(c.month); got != c.next {
			t.Errorf("NextMonth(%q) = %q, want %q", c.month, got, c.next)
		}
		if got := PrevMonth(c.month); got != c.prev {
			t.Errorf("PrevMonth(%q) = %q, want %q", c.month, got, c.prev)
		}
	}
}
