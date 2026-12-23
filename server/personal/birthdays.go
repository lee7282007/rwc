package personal

import (
	"fmt"
	"sort"
	"time"
)

// Upcoming is one birthday or other contact date falling in the window.
type Upcoming struct {
	ContactID   int64
	DisplayName string
	Label       string // ContactDate.Label
	CustomLabel string
	Month, Day  int       // as stored (2/29 stays 2/29)
	Year        int       // 0 when unknown (incl. <= 1604)
	On          time.Time // the day it falls on, midnight in today's Location
	InDays      int       // 0 = today
	Age         int       // On.Year()-Year when Year > 0 and the result > 0, else 0
}

// unknownBirthYear: address books synced from some accounts store a
// year-less date with year 1604; that year and earlier ones count as unknown.
const unknownBirthYear = 1604

// UpcomingDates lists the dates falling on today .. today+days-1 (§9.4).
// Days are counted in today's Location: the caller passes "now" in the zone
// it shows dates in (the MCP tool: Store.DisplayZone), never time.Local
// implicitly.
func UpcomingDates(contacts []Contact, today time.Time, days int) []Upcoming {
	loc := today.Location()
	start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	out := []Upcoming{}
	for _, c := range contacts {
		for _, d := range c.Dates {
			// Any day of the month in a leap year is a real date (2/29 is).
			if d.Month < 1 || d.Month > 12 || d.Day < 1 || d.Day > daysInMonth(2000, time.Month(d.Month)) {
				continue
			}
			year := d.Year
			if year <= unknownBirthYear {
				year = 0
			}
			y := start.Year()
			on := dateOccurrence(y, d, loc)
			if on.Before(start) {
				y++
				on = dateOccurrence(y, d, loc)
			}
			inDays := civilDaysBetween(start, on)
			if inDays >= days {
				continue
			}
			age := 0
			if year > 0 && y-year > 0 {
				age = y - year
			}
			out = append(out, Upcoming{
				ContactID: c.ID, DisplayName: c.DisplayName, Label: d.Label, CustomLabel: d.CustomLabel,
				Month: d.Month, Day: d.Day, Year: year, On: on, InDays: inDays, Age: age,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.InDays != b.InDays {
			return a.InDays < b.InDays
		}
		if a.DisplayName != b.DisplayName {
			return a.DisplayName < b.DisplayName
		}
		if a.ContactID != b.ContactID {
			return a.ContactID < b.ContactID
		}
		return a.Label < b.Label
	})
	// The same person's date synced from two devices shows once.
	seen := map[string]bool{}
	kept := out[:0]
	for _, u := range out {
		key := fmt.Sprintf("%s\x00%d\x00%d\x00%s\x00%s", u.DisplayName, u.Month, u.Day, u.Label, u.CustomLabel)
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, u)
	}
	return kept
}

// isLeapYear reports whether February of y has 29 days.
func isLeapYear(y int) bool {
	return y%4 == 0 && (y%100 != 0 || y%400 == 0)
}

// daysInMonth is the number of days in month m of year y.
func daysInMonth(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// dateOccurrence is d's day in year y at midnight in loc; Feb 29 falls on
// Feb 28 in a non-leap year.
func dateOccurrence(y int, d ContactDate, loc *time.Location) time.Time {
	day := d.Day
	if d.Month == 2 && d.Day == 29 && !isLeapYear(y) {
		day = 28
	}
	return time.Date(y, time.Month(d.Month), day, 0, 0, 0, 0, loc)
}

// civilDaysBetween counts calendar days from a to b, both taken as dates;
// working in UTC keeps a daylight-saving change from shortening a day.
func civilDaysBetween(a, b time.Time) int {
	ua := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC)
	ub := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, time.UTC)
	return int(ub.Sub(ua) / (24 * time.Hour))
}
