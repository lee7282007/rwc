package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// portraitJPEG is a JPEG stored 40x20 and tagged EXIF orientation 6
// ("turn a quarter clockwise"), as a phone shooting in portrait writes it.
func portraitJPEG(t *testing.T) []byte {
	t.Helper()
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 40, 20)), nil); err != nil {
		t.Fatal(err)
	}
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	for _, v := range []any{uint16(42), uint32(8), uint16(1), uint16(0x0112), uint16(3), uint32(1), uint16(6), uint16(0), uint32(0)} {
		binary.Write(&tiff, binary.BigEndian, v)
	}
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	seg := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(payload)+2))
	out := append(append(append([]byte{}, raw.Bytes()[:2]...), seg...), payload...)
	return append(out, raw.Bytes()[2:]...)
}

// addSidewaysPhoto stores a portrait photo whose thumbnails the old code
// made lying on their side (40x20).
func addSidewaysPhoto(t *testing.T, db *database.DB, store *storage.Storage, id string) {
	t.Helper()
	taken := time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC)
	if err := db.CreatePhoto(&model.Photo{ID: id, Filename: id + ".jpg", MimeType: "image/jpeg", Size: 1, Checksum: id, TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveOriginal(id, ".jpg", &taken, bytes.NewReader(portraitJPEG(t))); err != nil {
		t.Fatal(err)
	}
	var old bytes.Buffer
	if err := jpeg.Encode(&old, image.NewRGBA(image.Rect(0, 0, 40, 20)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tier := range thumbnail.Tiers {
		if _, err := store.SaveThumbnail(id, tier.Name, old.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetThumbReady(id); err != nil {
		t.Fatal(err)
	}
}

// On a node the orientation repair remakes a preview the old code left on
// its side, and that photo's face analysis stops counting as done, so the
// face worker reads the upright preview. It is recorded as done.
func TestOrientationRepairOnANode(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	defer func(d, g time.Duration) { orientationRepairDelay, orientationRepairGrace = d, g }(orientationRepairDelay, orientationRepairGrace)
	orientationRepairDelay, orientationRepairGrace = 0, 0
	addSidewaysPhoto(t, db, store, "p2")
	rt := startTestFaces(t, cfg, db, store) // no helper on PATH: nothing reads faces meanwhile
	r := faces.ImageFaces{OK: true, Width: 1080, Height: 540, Faces: []faces.Detected{{Box: grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, Quality: 0.52}}}
	if _, err := rt.idx.SaveFaces("p2", faces.DefaultInfo.Pipeline(), faces.ModelAuraFaceV1, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	worker := thumbnail.NewWorker(store, db, 10)
	worker.Start()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startOrientationRepair(ctx, db, store, worker, rt)
	waitForFaces(t, "the orientation repair", func() bool {
		v, _ := db.Meta(thumbnail.OrientationRepairKey)
		return bytes.Contains([]byte(v), []byte(`"done":true`))
	})

	f, err := os.Open(store.ThumbnailPath("p2", "preview"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if c, err := jpeg.DecodeConfig(f); err != nil || c.Width != 20 || c.Height != 40 {
		t.Fatalf("preview = %dx%d, %v; want 20x40", c.Width, c.Height, err)
	}
	index := filepath.Join(cfg.StateDir(), faces.IndexFile)
	if n := faceIndexCount(t, index, `SELECT count(*) FROM face_analysis WHERE photo_id = 'p2' AND pipeline = ''`); n != 1 {
		t.Fatalf("p2's face analysis still counts as done (%d rows marked for re-detection)", n)
	}
}

// Without a face index the re-detection is an error, so the repair keeps it
// for a later start instead of finishing without it.
func TestRedetectWithoutAFaceIndex(t *testing.T) {
	var rt *facesRuntime
	if _, err := rt.redetect([]string{"p1"}); err == nil {
		t.Fatal("redetect on a nil runtime = nil error, want one")
	}
}
