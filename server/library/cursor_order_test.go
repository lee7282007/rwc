package library

import (
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
)

// Photos taken in the same second page in one order everywhere: the photo
// timeline (database.ListPhotos: time, then id, both descending), faces'
// newerFirst (the same) and search_photos, also one photo per page through
// the cursor, without repeating or skipping one of the second.
func TestSameSecondPhotosPageLikeTheTimeline(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	shot := time.Date(2025, 4, 3, 1, 21, 7, 0, time.UTC)
	for _, p := range []struct {
		id string
		at time.Time
	}{
		{"p-b", shot}, {"p-a", shot}, {"p-c", shot}, {"p-old", shot.Add(-time.Hour)}, {"p-new", shot.Add(time.Hour)},
	} {
		at := p.at
		if err := db.CreatePhoto(&model.Photo{ID: p.id, Filename: p.id + ".jpg", MimeType: "image/jpeg", Size: 1,
			Checksum: p.id, DeviceID: "d1", TakenAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	const want = "p-new,p-c,p-b,p-a,p-old"

	timeline, err := db.ListPhotos("", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	var tl []string
	for _, p := range timeline {
		tl = append(tl, p.ID)
	}
	if got := strings.Join(tl, ","); got != want {
		t.Fatalf("timeline order = %s, want %s", got, want)
	}

	s := NewService(testIndex(t), db, newFakeFiles(t), "owner-1")
	page, err := s.Search(Query{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(page); got != want {
		t.Errorf("search_photos order = %s, want the timeline's %s", got, want)
	}

	var paged []string
	next := ""
	for i := 0; i < 10; i++ {
		page, err := s.Search(Query{Limit: 1, After: next})
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, ids(page))
		if next = page.Next; next == "" {
			break
		}
	}
	if got := strings.Join(paged, ","); got != want {
		t.Errorf("one photo per page = %s, want %s", got, want)
	}
}
