package timeline

import (
	"time"

	"github.com/lee7282007/rwc/server/model"
)

// DayLayout is how the index writes a day: a calendar date in the home zone.
const DayLayout = "2006-01-02"

// MonthLayout is how the index writes a month of the home zone.
const MonthLayout = "2006-01"

// DayOf is t's calendar date in loc, the home zone. Never take a photo's
// date from the first 10 characters of photos.taken_at: that text is UTC.
func DayOf(t time.Time, loc *time.Location) string { return t.In(loc).Format(DayLayout) }

// DayOfUnix is DayOf for unix seconds (messages, index times).
func DayOfUnix(sec int64, loc *time.Location) string { return DayOf(time.Unix(sec, 0), loc) }

// DayStart is 00:00:00 of day in loc, as unix seconds.
func DayStart(day string, loc *time.Location) (int64, error) {
	d, err := time.Parse(DayLayout, day)
	if err != nil {
		return 0, err
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc).Unix(), nil
}

// DayEnd is the last second of day in loc: the next day's midnight minus one
// second, so a 23- or 25-hour day of a zone with daylight saving is right.
func DayEnd(day string, loc *time.Location) (int64, error) {
	d, err := time.Parse(DayLayout, day)
	if err != nil {
		return 0, err
	}
	return time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, loc).Add(-time.Second).Unix(), nil
}

// AddDays moves day by n calendar days (computed in UTC, so no zone's
// daylight saving shifts it); "" for a malformed day.
func AddDays(day string, n int) string {
	d, err := time.Parse(DayLayout, day)
	if err != nil {
		return ""
	}
	return d.AddDate(0, 0, n).Format(DayLayout)
}

// DaysIn counts the calendar days from from to to, both included; 0 when to
// is before from or either is malformed.
func DaysIn(from, to string) int {
	f, err1 := time.Parse(DayLayout, from)
	t, err2 := time.Parse(DayLayout, to)
	if err1 != nil || err2 != nil || t.Before(f) {
		return 0
	}
	return int((t.Unix()-f.Unix())/86400) + 1
}

// MonthOf is day's month ("2026-10" of "2026-10-09"); "" for a shorter text.
func MonthOf(day string) string {
	if len(day) < len(MonthLayout) {
		return ""
	}
	return day[:len(MonthLayout)]
}

// MonthStart is 00:00:00 on the first of month in loc, as unix seconds.
func MonthStart(month string, loc *time.Location) (int64, error) {
	m, err := time.Parse(MonthLayout, month)
	if err != nil {
		return 0, err
	}
	return time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, loc).Unix(), nil
}

// NextMonth is the month after month; "" for a malformed month.
func NextMonth(month string) string { return shiftMonth(month, 1) }

// PrevMonth is the month before month; "" for a malformed month.
func PrevMonth(month string) string { return shiftMonth(month, -1) }

func shiftMonth(month string, n int) string {
	m, err := time.Parse(MonthLayout, month)
	if err != nil {
		return ""
	}
	return m.AddDate(0, n, 0).Format(MonthLayout)
}

// PhotoTime is p.TakenAt, else p.CreatedAt (library's photoTime rule).
func PhotoTime(p *model.Photo) time.Time {
	if p.TakenAt != nil {
		return *p.TakenAt
	}
	return p.CreatedAt
}
