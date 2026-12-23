package mcp

import (
	"strconv"
	"strings"
	"time"
)

// Messages of parseRange; a dated tool answers them as isError text.
const (
	rangeFromBad  = "from 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"
	rangeToBad    = "to 时间格式错误，用 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC3339。"
	rangeReversed = "from 晚于 to。"
)

// rangeArgs is the sentence each dated tool's description carries about from/to.
const rangeArgs = "from/to 可写 YYYY、YYYY-MM、YYYY-MM-DD 或 RFC 3339，只写日期时 to 含当天"

// parseRange reads from/to in loc (the home zone; DisplayZone for the
// calendar tools). "" is the zero time (open). A year, month or day runs
// from its first second to its last (inclusive); an RFC 3339 instant is that
// second. msg is "" or one of the messages above.
func parseRange(fromRaw, toRaw string, loc *time.Location) (from, to time.Time, msg string) {
	from, _, ok := rangeEnds(fromRaw, loc)
	if !ok {
		return time.Time{}, time.Time{}, rangeFromBad
	}
	_, to, ok = rangeEnds(toRaw, loc)
	if !ok {
		return time.Time{}, time.Time{}, rangeToBad
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return time.Time{}, time.Time{}, rangeReversed
	}
	return from, to, ""
}

// rangeEnds is the first and the last second s names in loc: a year
// (YYYY), a month (YYYY-MM), a day (YYYY-MM-DD) or an RFC 3339 instant
// (both ends that second). "" gives two zero times. The last second is the
// next period's first minus one second, which stays right on a day whose
// length a daylight saving change alters.
func rangeEnds(s string, loc *time.Location) (first, last time.Time, ok bool) {
	if len(s) == len("2006") && strings.Trim(s, "0123456789") == "" {
		y, _ := strconv.Atoi(s)
		first = time.Date(y, 1, 1, 0, 0, 0, 0, loc)
		return first, time.Date(y+1, 1, 1, 0, 0, 0, 0, loc).Add(-time.Second), true
	}
	if m, err := time.ParseInLocation("2006-01", s, loc); err == nil {
		return m, time.Date(m.Year(), m.Month()+1, 1, 0, 0, 0, 0, loc).Add(-time.Second), true
	}
	t, err := parseTimeIn(s, loc)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	if len(s) == len("2006-01-02") { // a day: parseTimeIn gave its 00:00:00 in loc
		return t, time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc).Add(-time.Second), true
	}
	return t, t, true
}
