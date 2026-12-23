package burst

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

func tinyJPEG(t *testing.T, seed uint8, shift int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8((x+shift)*3 + y*2 + int(seed)*40)})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func noiseJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 48))
	v := uint32(7)
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			v = v*1103515245 + 12345
			img.SetGray(x, y, color.Gray{Y: uint8(v >> 16)})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The whole point: a burst uploaded in full, before the phone collapsed
// bursts, comes back grouped after a backfill.
func TestBackfillGroupsAStoredBurst(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := storage.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	add := func(id, device string, at time.Time, thumb []byte) {
		t.Helper()
		if err := db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".jpg", MimeType: "image/jpeg",
			Size: 1, Checksum: id, DeviceID: device, TakenAt: &at}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.SaveThumbnail(id, "tiny", thumb); err != nil {
			t.Fatal(err)
		}
		if err := db.SetThumbReady(id); err != nil {
			t.Fatal(err)
		}
	}
	// Three frames a second apart, the middle one shifted by a pixel.
	add("b1", "phone", base, tinyJPEG(t, 1, 0))
	add("b2", "phone", base.Add(time.Second), tinyJPEG(t, 1, 1))
	add("b3", "phone", base.Add(2*time.Second), tinyJPEG(t, 1, 0))
	// Same second, different scene: not a burst.
	add("other", "phone", base.Add(3*time.Second), noiseJPEG(t))
	// Identical frame from another device at the same time: never merged.
	add("relative", "tablet", base.Add(time.Second), tinyJPEG(t, 1, 0))
	// No thumbnail yet: skipped, picked up next time.
	if err := db.CreatePhoto(&model.Photo{ID: "pending", Filename: "p.jpg", MimeType: "image/jpeg",
		Size: 1, Checksum: "pending", DeviceID: "phone"}); err != nil {
		t.Fatal(err)
	}

	NewIndexer(db, store).Backfill()

	page := []*model.Photo{{ID: "b1"}, {ID: "b2"}, {ID: "b3"}, {ID: "other"}, {ID: "relative"}, {ID: "pending"}}
	if err := db.AttachBursts(page); err != nil {
		t.Fatal(err)
	}
	rep := page[0].BurstRepID
	if rep == "" {
		t.Fatal("b1 was not grouped")
	}
	for _, p := range page[:3] {
		if p.BurstRepID != rep {
			t.Errorf("%s has representative %q, want %q", p.ID, p.BurstRepID, rep)
		}
	}
	for _, p := range page {
		if p.ID == rep && p.BurstCount != 3 {
			t.Errorf("representative %s count = %d, want 3", p.ID, p.BurstCount)
		}
	}
	for _, p := range page[3:] {
		if p.BurstRepID != "" {
			t.Errorf("%s was pulled into the burst", p.ID)
		}
	}

	// A second run has nothing to sign and changes nothing.
	todo, err := db.ListImagesWithoutSignature()
	if err != nil {
		t.Fatal(err)
	}
	if len(todo) != 0 {
		t.Errorf("still unsigned after backfill: %d", len(todo))
	}
}

// A live upload goes through Enqueue and joins the grouping after the
// debounce, without a restart.
func TestEnqueueRegroupsAfterDelay(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := storage.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	for i, id := range []string{"n1", "n2"} {
		at := base.Add(time.Duration(i) * time.Second)
		if err := db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".jpg", MimeType: "image/jpeg",
			Size: 1, Checksum: id, DeviceID: "phone", TakenAt: &at}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.SaveThumbnail(id, "tiny", tinyJPEG(t, 2, 0)); err != nil {
			t.Fatal(err)
		}
	}
	ix := NewIndexer(db, store)
	ix.RegroupDelay = 20 * time.Millisecond
	ix.Enqueue("n1")
	ix.Enqueue("n2")

	deadline := time.Now().Add(2 * time.Second)
	for {
		page := []*model.Photo{{ID: "n1"}}
		if err := db.AttachBursts(page); err != nil {
			t.Fatal(err)
		}
		if page[0].BurstRepID != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("n1 never joined a burst")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
