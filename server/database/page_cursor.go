package database

import "time"

// PageCursor is where the previous page of a newest-first listing ended.
//
// The photo timeline and an album's photos both sort by (time, id), newest
// first. Before is the time of the previous page's last photo, exactly as
// stored, and BeforeID its id, so the next page resumes right after that
// photo even when it shares its second with others. A client that predates
// the id sends Before alone and gets what it always got: the photos strictly
// older than Before, which skips the rest of a shared second.
type PageCursor struct {
	Before   time.Time
	BeforeID string
}

// timelineKey is the time the photo timeline sorts by, as text: capture
// time, or upload time for a photo without one.
//
// The two are stored differently. taken_at is written by the driver from a
// UTC time.Time ("2026-07-30 06:26:42 +0000 UTC", see utcArg); created_at is
// SQLite's datetime('now'), also UTC but bare ("2026-07-30 06:26:42"), and
// sorts below every taken_at of its own second. Giving created_at taken_at's
// suffix puts both in one form, so they sort as one sequence and a cursor
// bound as a time.Time compares equal to the row it was read from, which is
// what lets a page resume after that row rather than skip or repeat it.
const timelineKey = `COALESCE(taken_at, created_at || ' +0000 UTC')`

// timelineOrder sorts the timeline newest first, ties broken by id so every
// page agrees on one order and a cursor can name a place in it.
const timelineOrder = ` ORDER BY ` + timelineKey + ` DESC, id DESC`

// timelineAfter limits a timeline query to the photos after cur, the end of
// the previous page.
func timelineAfter(cur *PageCursor) (string, []any) {
	if cur == nil {
		return "", nil
	}
	at := utcArg(&cur.Before)
	if cur.BeforeID == "" {
		// An old client: time alone, compared as it always has been.
		return " AND COALESCE(taken_at, created_at) < ?", []any{at}
	}
	return " AND (" + timelineKey + " < ? OR (" + timelineKey + " = ? AND id < ?))",
		[]any{at, at, cur.BeforeID}
}

// sqliteDatetime writes t the way SQLite's datetime('now') does, in UTC, so it
// compares equal to a column that default filled. Sub-second digits, which
// datetime('now') never writes, are kept so they cannot compare equal.
func sqliteDatetime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.999999999")
}
