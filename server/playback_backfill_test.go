package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/transcode"
)

// fakeRenditions stands in for the transcode worker.
type fakeRenditions struct {
	ready  map[string]bool
	queued map[string]int
}

func (f *fakeRenditions) Ready(id string) bool { return f.ready[id] }

func (f *fakeRenditions) EnqueueWait(job transcode.Job) { f.queued[job.PhotoID]++ }

// Until the fixtakenzone backfill runs, the library mixes taken_at text in
// UTC with text in New York time, and SQLite orders it as text. The startup
// backfill paged by capture time, so on such rows it repeated a page and
// stopped early: on a copy of the live library it reached 1,352 of 1,603
// videos, and none of the imported (New York) clips was queued. It must
// visit every video exactly once, whatever zone its time is stored in.
func TestBackfillPlaybackRenditionsQueuesEveryVideoOnMixedZoneRows(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dataDir := t.TempDir()
	store, err := storage.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	month := filepath.Join(dataDir, "originals", "2026", "07")
	if err := os.MkdirAll(month, 0755); err != nil {
		t.Fatal(err)
	}
	insert := func(id, mime, takenAt, clientAsset string) {
		t.Helper()
		if _, err := db.SQL().Exec(`INSERT INTO photos (id, filename, mime_type, size, taken_at, checksum, device_id, client_asset_id)
			VALUES (?, ?, ?, 1, ?, ?, 'd1', ?)`, id, id+".mov", mime, takenAt, "sum-"+id, clientAsset); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(month, id+".mov"), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// A phone video stored in UTC, then a burst of 249 imported clips just
	// before it on the clock, stored in New York time (so 4 h later as
	// instants): more than one 200-row page.
	insert("phone", "video/quicktime", "2026-07-30 12:00:00 +0000 UTC", "")
	want := map[string]bool{"phone": true}
	base := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	for k := 1; k <= 249; k++ {
		id := fmt.Sprintf("import-%03d", k)
		insert(id, "video/mp4", base.Add(-time.Duration(k)*time.Second).Format("2006-01-02 15:04:05")+" -0400 EDT", "")
		want[id] = true
	}
	insert("still", "image/jpeg", "2026-07-30 11:00:00 +0000 UTC", "")             // not a video
	insert("motion", "video/quicktime", "2026-07-30 10:00:00 +0000 UTC", "a#live") // a Live Photo's motion clip

	q := &fakeRenditions{ready: map[string]bool{"import-007": true}, queued: map[string]int{}}
	delete(want, "import-007") // already has its rendition
	backfillPlaybackRenditions(db, store, q)

	for id := range want {
		if q.queued[id] != 1 {
			t.Errorf("video %s queued %d times, want once", id, q.queued[id])
		}
	}
	for id, n := range q.queued {
		if !want[id] {
			t.Errorf("%s queued %d times, want never", id, n)
		}
	}
	if len(q.queued) != len(want) {
		t.Errorf("queued %d videos, want %d", len(q.queued), len(want))
	}
}
