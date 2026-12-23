package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/lee7282007/rwc/server/vision"
)

// Photos given up on (three failed attempts) get their attempts back at
// every start, so a bad day never loses a photo's faces for good.
func TestStartFacesGivesFailedPhotosAnotherTry(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	index := filepath.Join(cfg.StateDir(), "faces_index.db")
	idx, err := faces.OpenIndex(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := idx.FailFaces("p1", "cannot read image", time.Unix(1_790_000_000+int64(i)*3600, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	if n := faceIndexCount(t, index, `SELECT attempts FROM face_analysis WHERE photo_id = 'p1'`); n != 3 {
		t.Fatalf("p1 has %d attempts before the start, want 3", n)
	}
	startTestFaces(t, cfg, db, store)
	if n := faceIndexCount(t, index, `SELECT attempts FROM face_analysis WHERE photo_id = 'p1'`); n != 0 {
		t.Fatalf("p1 has %d attempts after the start, want 0", n)
	}
}

// The worker, like the snapshot, starts only after the restore phase: on a
// new Mac it must not fill the empty index while the drive's copy waits to
// be restored into it (the copy would then be refused, and every photo
// detected again).
func TestStartFacesDetectsNothingBeforeTheRestorePhaseEnds(t *testing.T) {
	cfg, db, _ := faceNodeFixture(t)
	// The restore phase waits for cfg.DataDir, which is not there yet; the
	// photo files the worker would read are elsewhere and readable.
	cfg.DataDir = filepath.Join(t.TempDir(), "My Passport", "rwc")
	store, err := storage.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ref := facePatternEmbedding(t)
	installFakeFaceHelper(t, ref, ref, true)
	// The first run of a new executable is slow on macOS (it is scanned
	// first, for seconds while other new programs start). Run the helper once
	// here, so that a worker that did not wait would read p1 well within 2 s.
	if out, err := exec.Command(vision.Find(), "faces-selftest").CombinedOutput(); err != nil {
		t.Fatalf("fake helper: %v: %s", err, out)
	}
	addTestPreview(t, store, "p1")
	startTestFaces(t, cfg, db, store)
	time.Sleep(2 * time.Second)
	if n := faceIndexCount(t, filepath.Join(cfg.StateDir(), "faces_index.db"), `SELECT count(*) FROM face_analysis`); n != 0 {
		t.Fatalf("%d photos detected while the restore phase still waits for the drive", n)
	}
}

// The node hands its worker to the service: when the helper passes its
// self-test but then fails on every photo, the status says the recognizer
// is broken (and deleting the index stops that worker first, D13).
func TestStartFacesHandsItsWorkerToTheService(t *testing.T) {
	cfg, db, store := faceNodeFixture(t)
	// A second photo, so the batch run fails and then each photo alone (a
	// lone photo's failed run is charged to that photo instead).
	taken := time.Date(2026, 9, 28, 14, 31, 12, 0, time.UTC)
	if err := db.CreatePhoto(&model.Photo{ID: "p2", Filename: "IMG_4822.HEIC", MimeType: "image/heic", Size: 2_390_016, Checksum: "60303ae22b998861", DeviceID: "d1", TakenAt: &taken, OwnerUserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	// A helper whose self-test passes and whose every other run fails
	// (shell built-ins only, like installFakeFaceHelper's).
	dir := t.TempDir()
	selfTest := base64.StdEncoding.EncodeToString(vision.EncodeHalf(facePatternEmbedding(t)))
	script := `#!/bin/sh
case "$1" in
faces-selftest)
  echo '{"ok":true,"error":null,"model":"auraface-v1","align_ok":true,"norm":9.32,"embedding":"` + selfTest + `"}'
  ;;
*)
  echo "rwc-vision: cannot load face model" >&2
  exit 1
  ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "rwc-vision"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, vision.FaceModelName), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// Pay macOS's slow first run of the new script here, outside the wait.
	if out, err := exec.Command(filepath.Join(dir, "rwc-vision"), "faces-selftest").CombinedOutput(); err != nil {
		t.Fatalf("fake helper: %v: %s", err, out)
	}
	addTestPreview(t, store, "p1")
	addTestPreview(t, store, "p2")
	rt := startTestFaces(t, cfg, db, store)
	waitForFaces(t, "the broken worker named", func() bool {
		return reflect.DeepEqual(rt.service().Status().Waiting, []string{"人物识别工具出错，详见节点日志"})
	})
}
