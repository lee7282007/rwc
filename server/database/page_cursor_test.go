package database

import (
	"testing"
	"time"
)

// A keyset cursor resumes after the row it was read from only if, bound back
// into the query, it compares equal to that row's sort key. Checked for each
// way a sort time is stored: a capture time on the second, one under a
// second, and no capture time at all (created_at, bare datetime('now') text),
// each read back the way the handler builds next_cursor and parsed again
// the way it reads before.
func TestTimelineCursorComparesEqualToItsOwnRow(t *testing.T) {
	db := openUTCTestDB(t)
	putPhoto(t, db, "second", time.Date(2026, 7, 1, 12, 0, 5, 0, time.UTC))
	putPhoto(t, db, "fraction", time.Date(2026, 7, 1, 12, 0, 5, 250_000_000, time.FixedZone("", 8*3600)))
	putPhoto(t, db, "uploaded", time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))
	if _, err := db.conn.Exec(`UPDATE photos SET taken_at = NULL, created_at = '2026-07-01 12:00:03' WHERE id = 'uploaded'`); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"second", "fraction", "uploaded"} {
		p, err := db.GetPhoto(id)
		if err != nil || p == nil {
			t.Fatalf("GetPhoto(%s) = %v, %v", id, p, err)
		}
		at := p.CreatedAt
		if p.TakenAt != nil {
			at = *p.TakenAt
		}
		wire, err := time.Parse(time.RFC3339, at.UTC().Format(time.RFC3339Nano))
		if err != nil {
			t.Fatal(err)
		}
		var equal, below int
		if err := db.conn.QueryRow(`SELECT `+timelineKey+` = ?, `+timelineKey+` < ? FROM photos WHERE id = ?`,
			utcArg(&wire), utcArg(&wire), id).Scan(&equal, &below); err != nil {
			t.Fatalf("compare %s: %v", id, err)
		}
		if equal != 1 || below != 0 {
			t.Errorf("%s: sort key = cursor %v, sort key < cursor %v; want equal", id, equal == 1, below == 1)
		}
	}
}

// Rows that share a second list in one fixed order, id breaking the tie, and
// a capture time and an upload time of the same instant tie with each other.
func TestTimelineOrderBreaksTiesByID(t *testing.T) {
	db := openUTCTestDB(t)
	at := time.Date(2026, 7, 1, 12, 0, 1, 0, time.UTC)
	for _, id := range []string{"b", "d", "a"} {
		putPhoto(t, db, id, at)
	}
	putPhoto(t, db, "c", at)
	if _, err := db.conn.Exec(`UPDATE photos SET taken_at = NULL, created_at = '2026-07-01 12:00:01' WHERE id = 'c'`); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatalf("ListPhotos() error = %v", err)
	}
	var got string
	for _, p := range list {
		got += p.ID
	}
	if got != "dcba" {
		t.Errorf("order = %s, want dcba", got)
	}
}
