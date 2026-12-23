package personal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Event is one calendar occurrence as the node holds it.
type Event struct {
	ID             int64
	DeviceID       string
	Key            string
	CalendarID     string
	CalendarName   string
	AccountName    string
	Title          string
	AllDay         bool
	Start          time.Time // timed, UTC; zero for all-day
	End            time.Time
	TimeZone       string
	StartDate      string // all-day "2006-01-02"; "" for timed
	EndDate        string // all-day inclusive last day
	Location       string
	Notes          string
	Attendees      []Attendee // never nil
	Recurring      bool
	RecurrenceRule string
	URL            string
	FirstSyncedAt  time.Time // UTC
	UpdatedAt      time.Time // UTC
	DeletedAt      time.Time // UTC; zero when live
}

// EventFilter selects the events ListEvents returns.
type EventFilter struct {
	Owner          string
	From, To       time.Time // half-open [From, To); both non-zero
	Keyword        string    // title, location, notes, attendees (LIKE %k%)
	Calendar       string    // calendar_name LIKE %c%
	IncludeDeleted bool      // also deleted rows and stale devices' rows (D40)
	Limit          int       // <= 0 means 100
	// Location is the zone whose dates all-day rows match and sort on (the
	// phone calendar's, Store.DisplayZone); nil means time.Local.
	Location *time.Location
}

// eventSelectColumns is what ListEvents and GetEvent read, in
// scanEventRow's order.
const eventSelectColumns = `id, device_id, item_key, calendar_id, calendar_name, account_name, title, all_day,
	start_at, end_at, time_zone, start_date, end_date, location, notes, attendees,
	recurring, recurrence_rule, url, first_synced_at, updated_at, COALESCE(deleted_at, '')`

// scanEventRow reads one row selected with eventSelectColumns.
func scanEventRow(r interface{ Scan(...any) error }) (Event, error) {
	var e Event
	var allDay, recurring int
	var startAt, endAt, attendees, firstSynced, updated, deleted string
	if err := r.Scan(&e.ID, &e.DeviceID, &e.Key, &e.CalendarID, &e.CalendarName, &e.AccountName, &e.Title, &allDay,
		&startAt, &endAt, &e.TimeZone, &e.StartDate, &e.EndDate, &e.Location, &e.Notes, &attendees,
		&recurring, &e.RecurrenceRule, &e.URL, &firstSynced, &updated, &deleted); err != nil {
		return Event{}, err
	}
	e.AllDay = allDay != 0
	e.Recurring = recurring != 0
	e.Start = parseUTC(startAt)
	e.End = parseUTC(endAt)
	decodeStoredJSON(attendees, &e.Attendees)
	e.Attendees = nonNil(e.Attendees)
	e.FirstSyncedAt = parseUTC(firstSynced)
	e.UpdatedAt = parseUTC(updated)
	e.DeletedAt = parseUTC(deleted)
	return e, nil
}

// decodeStoredJSON reads a JSON column this package wrote. A value that does
// not decode leaves v empty: one damaged row must not hide the others.
func decodeStoredJSON(s string, v any) {
	_ = json.Unmarshal([]byte(s), v)
}

// eventDedupeKey is D16's identity (§9.3): the same title, start and end,
// timed or all-day, is one event however many devices or calendars hold it.
func eventDedupeKey(e Event) string {
	if e.AllDay {
		return "1|" + e.Title + "|" + e.StartDate + "|" + e.EndDate
	}
	return "0|" + e.Title + "|" + fmtUTC(e.Start) + "|" + fmtUTC(e.End)
}

// ListEvents returns up to Limit events after cross-device dedupe (D16),
// ordered by start in f.Location; more reports that others matched.
func (s *Store) ListEvents(f EventFilter) (events []Event, more bool, err error) {
	if !f.To.After(f.From) {
		return nil, false, fmt.Errorf("personal: event range %s – %s is empty", fmtUTC(f.From), fmtUTC(f.To))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	// Read before the query: the main database has one connection, so no
	// other statement may run while the rows below are open.
	var stale map[string]bool
	if !f.IncludeDeleted {
		if stale, err = s.StaleDevices(f.Owner, KindCalendar); err != nil {
			return nil, false, err
		}
	}
	// All-day rows match on the dates the range covers in loc; the exclusive
	// end's day is not covered.
	loc := orLocal(f.Location)
	firstDate := f.From.In(loc).Format(dateLayout)
	lastDate := f.To.Add(-time.Nanosecond).In(loc).Format(dateLayout)
	q := `SELECT ` + eventSelectColumns + `
		FROM phone_events
		WHERE owner_user_id = ?
		  AND ((all_day = 0 AND start_at < ? AND (end_at > ? OR start_at >= ?))
		    OR (all_day = 1 AND start_date <= ? AND end_date >= ?))`
	args := []any{f.Owner, fmtUTC(f.To), fmtUTC(f.From), fmtUTC(f.From), lastDate, firstDate}
	if !f.IncludeDeleted {
		q += ` AND deleted_at IS NULL`
	}
	if k := strings.TrimSpace(f.Keyword); k != "" {
		like := "%" + escapeLike(k) + "%"
		q += ` AND (title LIKE ? ESCAPE '\' OR location LIKE ? ESCAPE '\' OR notes LIKE ? ESCAPE '\' OR attendees LIKE ? ESCAPE '\')`
		args = append(args, like, like, like, like)
	}
	if c := strings.TrimSpace(f.Calendar); c != "" {
		q += ` AND calendar_name LIKE ? ESCAPE '\'`
		args = append(args, "%"+escapeLike(c)+"%")
	}
	q += ` ORDER BY sort_at, (deleted_at IS NOT NULL), device_id, item_key`

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	events = []Event{}
	seen := map[string]bool{}
	for rows.Next() {
		e, err := scanEventRow(rows)
		if err != nil {
			return nil, false, err
		}
		// A stale device's row is dropped before it can claim a dedupe key,
		// so it never hides the same event on a device that still syncs.
		if stale[e.DeviceID] {
			continue
		}
		key := eventDedupeKey(e)
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(events) == limit {
			more = true
			break
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	// sort_at puts an all-day row at midnight of its first day in the node's
	// zone at upload; in loc that midnight can be hours away, so the page is
	// sorted again the way loc's day has it. Equal times keep the query's
	// order. Only the page is re-sorted: near the limit, a row that sorts
	// within a few hours of the last one shown may be left for "more".
	sort.SliceStable(events, func(i, j int) bool {
		return eventSortTime(events[i], loc).Before(eventSortTime(events[j], loc))
	})
	return events, more, nil
}

// eventSortTime is when e starts in loc: a timed event's start, or midnight
// of an all-day event's first day.
func eventSortTime(e Event, loc *time.Location) time.Time {
	if !e.AllDay {
		return e.Start
	}
	d, err := time.ParseInLocation(dateLayout, e.StartDate, loc)
	if err != nil {
		return time.Time{}
	}
	return d
}

// GetEvent returns one of owner's events by id, deleted or not and from a
// stale device or not; nil, nil when there is none or it is another
// account's.
func (s *Store) GetEvent(owner string, id int64) (*Event, error) {
	e, err := scanEventRow(s.db.QueryRow(`SELECT `+eventSelectColumns+`
		FROM phone_events WHERE owner_user_id = ? AND id = ?`, owner, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// CalendarSummary is one calendar on one device, with its live event count.
type CalendarSummary struct {
	DeviceID     string
	CalendarName string
	AccountName  string
	Events       int // live rows
}

// ListCalendars lists owner's calendars per device that hold live events,
// stale devices included, ordered by device_id, calendar_name, account_name.
func (s *Store) ListCalendars(owner string) ([]CalendarSummary, error) {
	rows, err := s.db.Query(`SELECT device_id, calendar_name, account_name, COUNT(*) FROM phone_events
		WHERE owner_user_id = ? AND deleted_at IS NULL
		GROUP BY device_id, calendar_name, account_name
		ORDER BY device_id, calendar_name, account_name`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarSummary{}
	for rows.Next() {
		var c CalendarSummary
		if err := rows.Scan(&c.DeviceID, &c.CalendarName, &c.AccountName, &c.Events); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
