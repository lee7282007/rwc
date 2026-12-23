package personal

import (
	"testing"
	"time"
)

// birthdayContact is a contact as DatedContacts returns it.
func birthdayContact(id int64, name string, dates ...ContactDate) Contact {
	return Contact{ID: id, DisplayName: name, Dates: dates}
}

func TestUpcomingDatesMovesFeb29ToFeb28InNonLeapYears(t *testing.T) {
	contacts := []Contact{birthdayContact(7, "何伟", ContactDate{Year: 1992, Month: 2, Day: 29, Label: "birthday"})}
	for _, tc := range []struct {
		today  string
		days   int
		on     string
		inDays int
		age    int
	}{
		{"2027-02-20", 30, "2027-02-28", 8, 35},
		{"2028-02-20", 30, "2028-02-29", 9, 36},
		{"2027-02-28", 1, "2027-02-28", 0, 35},
		{"2027-03-01", 366, "2028-02-29", 365, 36},
	} {
		got := UpcomingDates(contacts, queryDay(t, tc.today), tc.days)
		if len(got) != 1 {
			t.Fatalf("today %s: %+v, want one date", tc.today, got)
		}
		u := got[0]
		if !u.On.Equal(queryDay(t, tc.on)) || u.InDays != tc.inDays || u.Age != tc.age || u.Month != 2 || u.Day != 29 ||
			u.Year != 1992 || u.ContactID != 7 || u.DisplayName != "何伟" || u.Label != "birthday" {
			t.Errorf("today %s: %+v; want on %s in %d days, age %d", tc.today, u, tc.on, tc.inDays, tc.age)
		}
	}
}

func TestUpcomingDatesWithoutAKnownYearHaveNoAge(t *testing.T) {
	contacts := []Contact{
		birthdayContact(1, "何伟", ContactDate{Year: 0, Month: 10, Day: 3, Label: "birthday"}),
		birthdayContact(2, "杨云鹏", ContactDate{Year: 1604, Month: 10, Day: 4, Label: "birthday"}), // synced "no year"
		birthdayContact(3, "王小明", ContactDate{Year: 1990, Month: 10, Day: 5, Label: "birthday"}),
		birthdayContact(4, "李娜", ContactDate{Year: 2016, Month: 10, Day: 6, Label: "anniversary"}),
		birthdayContact(5, "陈晨", ContactDate{Year: 2027, Month: 10, Day: 7, Label: "anniversary"}), // set in the future: no negative age
	}
	got := UpcomingDates(contacts, queryDay(t, "2026-09-30"), 30)
	want := []struct {
		name          string
		year, age, in int
	}{
		{"何伟", 0, 0, 3},
		{"杨云鹏", 0, 0, 4},
		{"王小明", 1990, 36, 5},
		{"李娜", 2016, 10, 6},
		{"陈晨", 2027, 0, 7},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if u := got[i]; u.DisplayName != w.name || u.Year != w.year || u.Age != w.age || u.InDays != w.in {
			t.Errorf("#%d = %+v, want %+v", i, u, w)
		}
	}
}

func TestUpcomingDatesWindowIncludesTodayAndStopsBeforeDays(t *testing.T) {
	contacts := []Contact{
		birthdayContact(1, "何伟", ContactDate{Year: 1990, Month: 9, Day: 30, Label: "birthday"}),
		birthdayContact(2, "杨云鹏", ContactDate{Year: 1990, Month: 10, Day: 29, Label: "birthday"}),
		birthdayContact(3, "王小明", ContactDate{Year: 1990, Month: 10, Day: 30, Label: "birthday"}),
		birthdayContact(4, "李娜", ContactDate{Year: 1990, Month: 9, Day: 29, Label: "birthday"}),
	}
	today := time.Date(2026, 9, 30, 23, 30, 0, 0, queryCST) // late evening is still today
	got := UpcomingDates(contacts, today, 30)
	if len(got) != 2 || got[0].DisplayName != "何伟" || got[0].InDays != 0 || got[1].DisplayName != "杨云鹏" || got[1].InDays != 29 {
		t.Fatalf("30 days: %+v; want today (0) and day 29, not day 30", got)
	}
	if !got[0].On.Equal(queryDay(t, "2026-09-30")) || got[0].On.Location() != queryCST {
		t.Fatalf("On = %v, want midnight in today's zone", got[0].On)
	}
	got = UpcomingDates(contacts, today, 366)
	if len(got) != 4 || got[2].DisplayName != "王小明" || got[2].InDays != 30 || got[3].DisplayName != "李娜" ||
		got[3].InDays != 364 || !got[3].On.Equal(queryDay(t, "2027-09-29")) {
		t.Fatalf("366 days: %+v; yesterday's comes round next year", got)
	}
}

func TestUpcomingDatesWrapFromDecemberIntoJanuary(t *testing.T) {
	contacts := []Contact{
		birthdayContact(1, "何伟", ContactDate{Year: 1990, Month: 1, Day: 5, Label: "birthday"}),
		birthdayContact(2, "杨云鹏", ContactDate{Year: 1988, Month: 12, Day: 25, Label: "birthday"}),
	}
	got := UpcomingDates(contacts, queryDay(t, "2026-12-20"), 30)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if u := got[0]; u.DisplayName != "杨云鹏" || !u.On.Equal(queryDay(t, "2026-12-25")) || u.InDays != 5 || u.Age != 38 {
		t.Errorf("first = %+v", u)
	}
	if u := got[1]; u.DisplayName != "何伟" || !u.On.Equal(queryDay(t, "2027-01-05")) || u.InDays != 16 || u.Age != 37 {
		t.Errorf("second = %+v; want 2027-01-05, 16 days, 37", u)
	}
}

func TestUpcomingDatesSkipsImpossibleDatesSortsAndDedupes(t *testing.T) {
	contacts := []Contact{
		// The iPad's copy of 何伟 comes first in the input but has the higher id.
		birthdayContact(9, "何伟", ContactDate{Year: 1990, Month: 10, Day: 3, Label: "birthday"}),
		birthdayContact(3, "何伟",
			ContactDate{Year: 1990, Month: 10, Day: 3, Label: "birthday"},
			ContactDate{Year: 2015, Month: 10, Day: 3, Label: "anniversary"}),
		// Two custom dates of one person on one day are two dates.
		birthdayContact(4, "杨云鹏",
			ContactDate{Year: 0, Month: 10, Day: 3, Label: "custom", CustomLabel: "入职纪念日"},
			ContactDate{Year: 0, Month: 10, Day: 3, Label: "custom", CustomLabel: "领证纪念日"}),
		birthdayContact(5, "王小明",
			ContactDate{Year: 1990, Month: 9, Day: 31, Label: "birthday"},
			ContactDate{Year: 1990, Month: 13, Day: 1, Label: "birthday"},
			ContactDate{Year: 1990, Month: 10, Day: 0, Label: "other"}),
		birthdayContact(6, "Tom Smith", ContactDate{Year: 0, Month: 10, Day: 2, Label: "birthday"}),
	}
	got := UpcomingDates(contacts, queryDay(t, "2026-09-30"), 30)
	want := []struct {
		name, label, custom string
		id                  int64
		in                  int
	}{
		{"Tom Smith", "birthday", "", 6, 2},
		{"何伟", "anniversary", "", 3, 3},
		{"何伟", "birthday", "", 3, 3},
		// Everything the sort looks at ties: the stable sort keeps the card's order.
		{"杨云鹏", "custom", "入职纪念日", 4, 3},
		{"杨云鹏", "custom", "领证纪念日", 4, 3},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if u := got[i]; u.DisplayName != w.name || u.Label != w.label || u.CustomLabel != w.custom || u.ContactID != w.id || u.InDays != w.in {
			t.Errorf("#%d = %+v, want %+v", i, u, w)
		}
	}
	// 9/31, 13/1 and 10/0 are not dates: they never show, not even rolled
	// over to 10/1, 1/1 or 9/30.
	for _, u := range UpcomingDates(contacts, queryDay(t, "2026-09-30"), 366) {
		if u.DisplayName == "王小明" {
			t.Errorf("impossible date listed: %+v", u)
		}
	}
}

func TestUpcomingDatesCountsCalendarDaysAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// US clocks spring forward on 2026-03-08: 03-07 to 03-09 is 47 hours.
	today := time.Date(2026, 3, 7, 12, 0, 0, 0, ny)
	got := UpcomingDates([]Contact{birthdayContact(1, "Tom Smith", ContactDate{Year: 1990, Month: 3, Day: 9, Label: "birthday"})}, today, 7)
	if len(got) != 1 || got[0].InDays != 2 || !got[0].On.Equal(time.Date(2026, 3, 9, 0, 0, 0, 0, ny)) || got[0].Age != 36 {
		t.Fatalf("got %+v; want 2 days, on 03-09 local midnight, age 36", got)
	}
}
