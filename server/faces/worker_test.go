package faces

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/util/exiftest"
)

// oneFace is an image result with one embedded face.
func oneFace(emb []float32) ImageFaces {
	return ImageFaces{OK: true, Width: 1080, Height: 810, Faces: []Detected{faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, emb)}}
}

// facesCharged is how many photos have been charged a failed attempt.
func facesCharged(t *testing.T, x *Index) int {
	t.Helper()
	var n int
	if err := x.DB().QueryRow(`SELECT count(*) FROM face_analysis WHERE attempts > 0`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// countsOf is detection progress over lib.
func countsOf(t *testing.T, x *Index, lib *fakeLibrary) Counts {
	t.Helper()
	in := map[string]bool{}
	for _, p := range lib.photos {
		in[p.ID] = true
	}
	c, err := x.Counts(pipelineNow, in)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// recordingAssigner is the grouper as the worker sees it.
type recordingAssigner struct {
	mu    sync.Mutex
	calls [][]string
	err   error
}

func (a *recordingAssigner) AssignNew(photoIDs []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, append([]string(nil), photoIDs...))
	return a.err
}

// Every item is read from its 1080 preview, photos and videos alike, newest
// first; the second pass finds nothing left.
func TestWorkerReadsEveryItemsPreviewNewestFirst(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	lib.add("old", "image/heic", now.AddDate(-1, 0, 0))
	lib.add("clip", "video/quicktime", now)
	files := newFakeFiles(t)
	files.addPreview(t, "old")
	files.addPreview(t, "clip")
	eng := &fakeEngine{results: map[string]ImageFaces{"old.jpg": oneFace(vecOf(1)), "clip.jpg": oneFace(vecOf(2))}}
	w := NewWorker(x, lib, files, eng)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v; want 2", n, err)
	}
	preview := filepath.Join(files.root, "thumbnails", "preview")
	if want := [][]string{{filepath.Join(preview, "clip.jpg"), filepath.Join(preview, "old.jpg")}}; !reflect.DeepEqual(eng.runs, want) {
		t.Fatalf("runs = %v, want the newer item's preview, then the older one's", eng.runs)
	}
	if c := countsOf(t, x, lib); c.Done != 2 || c.Faces != 2 {
		t.Fatalf("Counts = %+v, want 2 done with 2 faces", c)
	}
	if a, _ := analysisOf(t, x, "old"); a.pipeline != pipelineNow {
		t.Fatalf("pipeline = %q, want %q", a.pipeline, pipelineNow)
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 || eng.calls != 1 {
		t.Fatalf("second RunOnce read %d more in %d runs; want nothing left", n, eng.calls)
	}
}

// The thumbnail worker makes previews later: an item backed up within the
// last day waits for its preview uncharged, photo or video; an older one
// whose preview is still missing is charged, so it cannot wait forever.
func TestWorkerWaitsADayForAPreview(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC) // far from the real clock on purpose
	lib.add("fresh-photo", "image/heic", clock).CreatedAt = clock.Add(-23 * time.Hour)
	lib.add("fresh-clip", "video/quicktime", clock.Add(-time.Minute)).CreatedAt = clock.Add(-23 * time.Hour)
	lib.add("stale-photo", "image/jpeg", clock.Add(-2*time.Minute)).CreatedAt = clock.Add(-25 * time.Hour)
	lib.add("stale-clip", "video/mp4", clock.Add(-3*time.Minute)).CreatedAt = clock.Add(-25 * time.Hour)
	files := newFakeFiles(t)
	eng := &fakeEngine{defaultOK: true}
	w := NewWorker(x, lib, files, eng)
	w.now = func() time.Time { return clock }
	if n, err := w.RunOnce(context.Background()); err != nil || n != 2 || eng.calls != 0 {
		t.Fatalf("RunOnce without previews = %d, %v, %d runs; want only the two stale items charged", n, err, eng.calls)
	}
	for _, id := range []string{"fresh-photo", "fresh-clip"} {
		if _, ok := analysisOf(t, x, id); ok {
			t.Errorf("%s was charged while its preview is still coming", id)
		}
	}
	for _, id := range []string{"stale-photo", "stale-clip"} {
		if a, _ := analysisOf(t, x, id); a.attempts != 1 || a.reason != "预览图不存在" {
			t.Errorf("%s = %+v; want 1 attempt, 预览图不存在", id, a)
		}
	}
	files.addPreview(t, "fresh-photo")
	files.addPreview(t, "fresh-clip")
	if n, err := w.RunOnce(context.Background()); err != nil || n != 2 || eng.calls != 1 {
		t.Fatalf("RunOnce with the previews = %d, %v, %d runs; want both read in one run", n, err, eng.calls)
	}
}

// A batch of one file whose run fails is that file's own failure: it is
// charged, cools down and is given up on after three attempts.
func TestWorkerChargesALoneFileThatCrashesTheRecognizer(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	lib.add("lone", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
	files := newFakeFiles(t)
	files.addPreview(t, "lone")
	eng := &fakeEngine{crash: map[string]bool{"lone.jpg": true}}
	w := NewWorker(x, lib, files, eng)
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	for i := 1; i <= 3; i++ {
		if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
			t.Fatalf("RunOnce #%d = %d, %v; want the lone file charged", i, n, err)
		}
		if a, _ := analysisOf(t, x, "lone"); a.attempts != i || !strings.Contains(a.reason, "segmentation fault") {
			t.Fatalf("after run #%d = %+v", i, a)
		}
		clock = clock.Add(61 * time.Minute)
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 || eng.calls != 3 {
		t.Fatalf("RunOnce after three failures = %d with %d runs; want it given up", n, eng.calls)
	}
	if c := countsOf(t, x, lib); c.Failed != 1 || w.Broken() {
		t.Fatalf("Counts = %+v, Broken %v; want 1 failed and a working recognizer", c, w.Broken())
	}
}

// When a batch run fails, each file is tried on its own: the good ones are
// read, and only a file whose own run fails, or that it cannot read, is
// charged; a file the helper says nothing about is charged with the
// recognizer's silence.
func TestWorkerRetriesEachFileAloneWhenABatchRunFails(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	for i, id := range []string{"good", "crash", "unreadable", "silent", "blank"} {
		lib.add(id, "image/heic", now.Add(-time.Duration(i)*time.Hour))
	}
	files := newFakeFiles(t)
	for _, p := range lib.photos {
		files.addPreview(t, p.ID)
	}
	eng := &fakeEngine{
		results: map[string]ImageFaces{"good.jpg": oneFace(vecOf(1)), "unreadable.jpg": {OK: false, Error: "cannot read image"}, "blank.jpg": {OK: false}},
		crash:   map[string]bool{"crash.jpg": true},
	}
	if n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background()); err != nil || n != 5 {
		t.Fatalf("RunOnce = %d, %v; want 5, nil", n, err)
	}
	if eng.calls != 6 {
		t.Fatalf("recognizer ran %d times, want 6 (the batch, then each file alone): %v", eng.calls, eng.runs)
	}
	if a, _ := analysisOf(t, x, "good"); a.status != "done" || a.attempts != 0 {
		t.Errorf("good = %+v; want it read", a)
	}
	for id, reason := range map[string]string{"unreadable": "cannot read image", "silent": "人物识别工具没有返回结果", "blank": "人物识别工具没有返回结果"} {
		if a, _ := analysisOf(t, x, id); a.status != "failed" || a.attempts != 1 || a.reason != reason {
			t.Errorf("%s = %+v; want 1 attempt, reason %q", id, a, reason)
		}
	}
	if a, _ := analysisOf(t, x, "crash"); a.attempts != 1 || !strings.Contains(a.reason, "segmentation fault") {
		t.Errorf("crash = %+v; want 1 attempt for its own crash", a)
	}
}

// A recognizer that fails on every run, even one file at a time, is broken
// itself: no photo is charged, the error comes back so Run waits, and the
// status can say so until a run works again.
func TestWorkerChargesNobodyWhenTheRecognizerIsBroken(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	lib.add("p1", "image/heic", now)
	lib.add("p2", "image/heic", now.Add(-time.Hour))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	files.addPreview(t, "p2")
	eng := &fakeEngine{err: errors.New("rwc-vision: exit status 3: rwc-vision: cannot load face model: no such model")}
	w := NewWorker(x, lib, files, eng)
	n, err := w.RunOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "face recognizer failed on every file") || n != 0 {
		t.Fatalf("RunOnce = %d, %v; want 0 and the recognizer's error", n, err)
	}
	if got := facesCharged(t, x); got != 0 || eng.calls != 3 || !w.Broken() {
		t.Fatalf("%d charged, %d runs, Broken %v; want none charged, 3 runs, broken", got, eng.calls, w.Broken())
	}
	eng.err, eng.defaultOK = nil, true
	if n, err := w.RunOnce(context.Background()); err != nil || n != 2 || w.Broken() {
		t.Fatalf("RunOnce once it works = %d, %v, Broken %v; want 2 read and not broken", n, err, w.Broken())
	}
}

// Unplugging the drive while the node runs leaves Available() true, but the
// originals folder is gone: nothing is read and nothing charged.
func TestWorkerWaitsForTheDrive(t *testing.T) {
	for name, gone := range map[string]func(f *fakeFiles){
		"data dir unavailable at start": func(f *fakeFiles) { f.unavailable = true },
		"drive unplugged at runtime":    func(f *fakeFiles) { f.unplug(t) },
	} {
		x := openTestFaceIndex(t)
		lib := &fakeLibrary{}
		lib.add("p1", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
		files := newFakeFiles(t)
		files.addPreview(t, "p1")
		gone(files)
		eng := &fakeEngine{defaultOK: true}
		if _, err := NewWorker(x, lib, files, eng).RunOnce(context.Background()); !errors.Is(err, library.ErrStorageUnavailable) || eng.calls != 0 || facesCharged(t, x) != 0 {
			t.Errorf("%s: RunOnce = %v with %d runs, %d charged; want ErrStorageUnavailable and nothing read", name, err, eng.calls, facesCharged(t, x))
		}
	}
}

// The drive going away in the middle of a batch stops the pass without
// charging anything further.
func TestWorkerStopsWhenTheDriveGoesMidBatch(t *testing.T) {
	setup := func(t *testing.T) (*Index, *fakeLibrary, *fakeFiles) {
		x := openTestFaceIndex(t)
		lib := &fakeLibrary{}
		now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
		lib.add("p1", "image/heic", now)
		lib.add("p2", "image/heic", now.Add(-time.Hour))
		files := newFakeFiles(t)
		files.addPreview(t, "p1")
		files.addPreview(t, "p2")
		return x, lib, files
	}
	t.Run("while the recognizer runs", func(t *testing.T) {
		x, lib, files := setup(t)
		eng := &fakeEngine{err: errors.New("rwc-vision: exit status 1: cannot read")}
		eng.hook = func([]string) { files.unplug(t) }
		n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background())
		if !errors.Is(err, library.ErrStorageUnavailable) || n != 0 || facesCharged(t, x) != 0 || eng.calls != 1 {
			t.Fatalf("RunOnce = %d, %v, %d charged, %d runs; want ErrStorageUnavailable, none charged, no retry", n, err, facesCharged(t, x), eng.calls)
		}
	})
	t.Run("while the results are recorded", func(t *testing.T) {
		x, lib, files := setup(t)
		eng := &fakeEngine{results: map[string]ImageFaces{"p1.jpg": {OK: false, Error: "cannot read image"}, "p2.jpg": {OK: false, Error: "cannot read image"}}}
		eng.hook = func([]string) { files.unplug(t) }
		n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background())
		if !errors.Is(err, library.ErrStorageUnavailable) || n != 0 || facesCharged(t, x) != 0 {
			t.Fatalf("RunOnce = %d, %v with %d charged; want ErrStorageUnavailable and none charged", n, err, facesCharged(t, x))
		}
	})
	t.Run("while a missing preview is looked up", func(t *testing.T) {
		x := openTestFaceIndex(t)
		lib := &fakeLibrary{}
		lib.add("stale", "video/quicktime", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
		files := newFakeFiles(t)
		files.onLookup = func() { files.unplug(t) }
		eng := &fakeEngine{defaultOK: true}
		n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background())
		if !errors.Is(err, library.ErrStorageUnavailable) || n != 0 || facesCharged(t, x) != 0 || eng.calls != 0 {
			t.Fatalf("RunOnce = %d, %v with %d charged; want ErrStorageUnavailable and none charged", n, err, facesCharged(t, x))
		}
	})
}

// A photo that failed is not tried again for an hour, so a bad spell cannot
// use up its three attempts within seconds.
func TestWorkerWaitsAnHourBeforeRetryingAFailure(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	lib.add("bad", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
	files := newFakeFiles(t)
	files.addPreview(t, "bad")
	eng := &fakeEngine{results: map[string]ImageFaces{"bad.jpg": {OK: false, Error: "cannot read image"}}}
	w := NewWorker(x, lib, files, eng)
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("first RunOnce = %d, %v; want the failure counted", n, err)
	}
	clock = clock.Add(59 * time.Minute)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 0 || eng.calls != 1 {
		t.Fatalf("RunOnce 59 minutes later = %d, %v with %d runs; want no retry yet", n, err, eng.calls)
	}
	clock = clock.Add(2 * time.Minute)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 || eng.calls != 2 {
		t.Fatalf("RunOnce 61 minutes later = %d, %v with %d runs; want the retry", n, err, eng.calls)
	}
	if a, _ := analysisOf(t, x, "bad"); a.attempts != 2 {
		t.Fatalf("attempts = %d, want 2", a.attempts)
	}
}

// A batch run has 10 minutes, each one-file retry after it 2.
func TestWorkerGivesBatchAndRetryRunsTheirDeadlines(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	lib.add("good", "image/heic", now)
	lib.add("bad", "image/heic", now.Add(-time.Hour))
	files := newFakeFiles(t)
	files.addPreview(t, "good")
	files.addPreview(t, "bad")
	eng := &fakeEngine{defaultOK: true, crash: map[string]bool{"bad.jpg": true}}
	if n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background()); err != nil || n != 2 || len(eng.left) != 3 {
		t.Fatalf("RunOnce = %d, %v with %d runs; want 2 in 3 runs", n, err, len(eng.left))
	}
	if l := eng.left[0]; l <= 9*time.Minute || l > 10*time.Minute {
		t.Fatalf("the batch run had %v left; want 10 minutes", l)
	}
	for _, l := range eng.left[1:] {
		if l <= time.Minute || l > 2*time.Minute {
			t.Fatalf("a one-file retry had %v left; want 2 minutes", l)
		}
	}
}

// Runs that overrun their deadline fail as a whole, so (as with any
// recognizer that fails on every file) nobody is charged.
func TestWorkerChargesNobodyForRunsThatTimeOut(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	lib.add("p1", "image/heic", now)
	lib.add("p2", "image/heic", now.Add(-time.Hour))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	files.addPreview(t, "p2")
	eng := &fakeEngine{hang: map[string]bool{"p1.jpg": true, "p2.jpg": true}}
	w := NewWorker(x, lib, files, eng)
	w.runTimeout, w.retryTimeout = 20*time.Millisecond, 20*time.Millisecond
	start := time.Now()
	n, err := w.RunOnce(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || n != 0 || facesCharged(t, x) != 0 {
		t.Fatalf("RunOnce = %d, %v with %d charged; want 0, the deadline error, none charged", n, err, facesCharged(t, x))
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("RunOnce took %v; each run should stop at its deadline", took)
	}
}

// After faces are found in a photo shot with the front camera (EXIF
// LensModel), the photo is marked: "我" is looked for there. Only images with
// a face are read, at most 256 KiB of the original each, and "front" is
// matched in any case.
func TestWorkerReadsTheFrontCameraOfImagesWithFaces(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	front := exiftest.Fields{DateTimeOriginal: "2026:09:20 18:00:00", LensModel: "iPhone 15 Pro front TrueDepth camera 2.69mm f/1.9"}
	back := exiftest.Fields{DateTimeOriginal: "2026:09:20 18:00:00", LensModel: "iPhone 15 Pro back triple camera 6.765mm f/1.78"}
	capitalFront := exiftest.Fields{DateTimeOriginal: "2026:09:20 18:00:00", LensModel: "iPad Pro (11-inch) Front Camera 2.71mm f/2.2"}
	// Shaped like exiftest.HEIC, but its metadata boxes run past 256 KiB, so
	// the lens tag lies beyond what the worker reads (ExtractExif alone would
	// scan 1 MiB and find it).
	farHEIC := bytes.Join([][]byte{
		[]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00heicmif1"),
		bytes.Repeat([]byte{0x11}, 300<<10),
		[]byte("\x00\x00\x00\x06Exif\x00\x00"),
		exiftest.TIFF(front),
		bytes.Repeat([]byte{0x22}, 512),
	}, nil)
	files := newFakeFiles(t)
	for i, item := range []struct {
		id, mime, ext string
		original      []byte
	}{
		{"selfie", "image/heic", ".HEIC", exiftest.HEIC(front)},
		{"back", "image/jpeg", ".jpg", append(exiftest.JPEG(back), bytes.Repeat([]byte{0x33}, 1<<20)...)},
		{"nolens", "image/jpeg", ".jpg", exiftest.JPEG(exiftest.Fields{DateTimeOriginal: "2026:09:20 18:00:00"})},
		{"empty", "image/heic", ".HEIC", exiftest.HEIC(front)},
		{"clip", "video/quicktime", ".MOV", exiftest.HEIC(front)},
		{"lost", "image/jpeg", ".jpg", nil},
		{"far", "image/heic", ".HEIC", farHEIC},
		{"ipad", "image/heic", ".HEIC", exiftest.HEIC(capitalFront)},
	} {
		lib.add(item.id, item.mime, now.Add(-time.Duration(i)*time.Minute))
		files.addPreview(t, item.id)
		if item.original != nil {
			files.addOriginal(t, item.id, item.ext, item.original)
		}
	}
	files.missing["lost"] = true
	eng := &fakeEngine{results: map[string]ImageFaces{
		"selfie.jpg": oneFace(vecOf(1)), "back.jpg": oneFace(vecOf(2)), "nolens.jpg": oneFace(vecOf(3)),
		"empty.jpg": {OK: true, Width: 1080, Height: 810}, "clip.jpg": oneFace(vecOf(4)), "lost.jpg": oneFace(vecOf(5)),
		"far.jpg": oneFace(vecOf(6)), "ipad.jpg": oneFace(vecOf(7)),
	}}
	if n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background()); err != nil || n != 8 {
		t.Fatalf("RunOnce = %d, %v; want 8", n, err)
	}
	for id, want := range map[string]int{"selfie": 1, "back": 0, "nolens": -1, "empty": -1, "clip": -1, "lost": -1, "far": -1, "ipad": 1} {
		if a, _ := analysisOf(t, x, id); a.front != want || a.status != "done" || a.attempts != 0 {
			t.Errorf("%s = %+v; want done, uncharged, front_camera %d (-1 = NULL)", id, a, want)
		}
	}
}

// Faces saved in a pass go to the grouper; its failures are logged, never
// charged to the photos. Each helper run that works hands over its own
// photos: after a batch run fails, each one-file retry that works is a call
// of its own.
func TestWorkerHandsSavedPhotosToTheAssigner(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	lib.add("a", "image/heic", now)
	lib.add("b", "image/heic", now.Add(-time.Hour))
	lib.add("c", "image/heic", now.Add(-2*time.Hour))
	files := newFakeFiles(t)
	for _, p := range lib.photos {
		files.addPreview(t, p.ID)
	}
	eng := &fakeEngine{results: map[string]ImageFaces{"a.jpg": oneFace(vecOf(1)), "b.jpg": {OK: true, Width: 1080, Height: 810}, "c.jpg": {OK: false, Error: "cannot read image"}}}
	assigner := &recordingAssigner{err: errors.New("grouping: index busy")}
	w := NewWorker(x, lib, files, eng)
	w.SetAssigner(assigner)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	if n, err := w.RunOnce(context.Background()); err != nil || n != 3 {
		t.Fatalf("RunOnce = %d, %v; want 3", n, err)
	}
	if want := [][]string{{"a", "b"}}; !reflect.DeepEqual(assigner.calls, want) {
		t.Fatalf("AssignNew calls = %v, want %v", assigner.calls, want)
	}
	if !strings.Contains(logged.String(), "faces: assign: grouping: index busy") {
		t.Fatalf("log = %q; want the assign error", logged.String())
	}
	if got := facesCharged(t, x); got != 1 {
		t.Fatalf("%d photos charged; want only c", got)
	}

	crashing := &fakeEngine{results: map[string]ImageFaces{"a.jpg": oneFace(vecOf(1)), "b.jpg": {OK: true, Width: 1080, Height: 810}}, crash: map[string]bool{"c.jpg": true}}
	retried := &recordingAssigner{}
	w2 := NewWorker(openTestFaceIndex(t), lib, files, crashing)
	w2.SetAssigner(retried)
	if n, err := w2.RunOnce(context.Background()); err != nil || n != 3 || crashing.calls != 4 {
		t.Fatalf("RunOnce after a failed batch run = %d, %v in %d runs; want 3 in 4 (the batch, then each file alone)", n, err, crashing.calls)
	}
	if want := [][]string{{"a"}, {"b"}}; !reflect.DeepEqual(retried.calls, want) {
		t.Fatalf("AssignNew calls after the one-file retries = %v, want %v (one per run that worked)", retried.calls, want)
	}
}

// The backlog is every library item not settled yet, counted on each pass
// (the grouper waits for it to drain).
func TestWorkerBacklogCountsUnsettledItems(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	files := newFakeFiles(t)
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 120; i++ {
		id := fmt.Sprintf("p%03d", i)
		lib.add(id, "image/heic", now.Add(-time.Duration(i)*time.Minute))
		files.addPreview(t, id)
	}
	w := NewWorker(x, lib, files, &fakeEngine{defaultOK: true})
	if w.Backlog() != 0 {
		t.Fatalf("Backlog before any pass = %d", w.Backlog())
	}
	for _, want := range []int{120, 70, 20, 0} {
		if _, err := w.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := w.Backlog(); got != want {
			t.Fatalf("Backlog = %d, want %d", got, want)
		}
	}
}

// A photo deleted from the library loses its faces on the next pass.
func TestWorkerForgetsDeletedPhotos(t *testing.T) {
	x := openTestFaceIndex(t)
	mustSaveFaces(t, x, "deleted", faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, vecOf(1)))
	if _, err := NewWorker(x, &fakeLibrary{}, newFakeFiles(t), &fakeEngine{}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := analysisOf(t, x, "deleted"); ok || faceRowCount(t, x.DB(), "faces") != 0 || metaOf(t, x, "removed_since_cluster") != "1" {
		t.Fatal("a deleted photo's faces were kept")
	}
}

// The first AuraFace pipeline ordered the eyes by image x, which mirrored
// faces rolled past 90°. Its photos are detected again: their face rows and
// those faces' assignments are replaced, though the model is the same.
func TestWorkerRedetectsPhotosOfTheMirroringAlignment(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	old, err := x.SaveFaces("p1", "apple-vision-r3|auraface-v1|arcface5-112", ModelAuraFaceV1, oneFace(vecOf(1)), time.Unix(1_780_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.DB().Exec(`INSERT INTO face_assign (face_id, cluster_id, ident, how, score) VALUES (?, ?, 'g-1', 'core', 0.9)`, old[0], old[0]); err != nil {
		t.Fatal(err)
	}
	eng := &fakeEngine{results: map[string]ImageFaces{"p1.jpg": oneFace(vecOf(2))}}
	if n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background()); err != nil || n != 1 || eng.calls != 1 {
		t.Fatalf("RunOnce = %d, %v with %d runs; want p1 detected again", n, err, eng.calls)
	}
	if a, _ := analysisOf(t, x, "p1"); a.pipeline != pipelineNow {
		t.Fatalf("pipeline = %q, want %q", a.pipeline, pipelineNow)
	}
	var faces, oldFaces, oldAssign int
	if err := x.DB().QueryRow(`SELECT (SELECT count(*) FROM faces WHERE photo_id = 'p1'), (SELECT count(*) FROM faces WHERE face_id = ?),
		(SELECT count(*) FROM face_assign WHERE face_id = ?)`, old[0], old[0]).Scan(&faces, &oldFaces, &oldAssign); err != nil {
		t.Fatal(err)
	}
	if faces != 1 || oldFaces != 0 || oldAssign != 0 {
		t.Fatalf("p1 has %d faces, the old face %d rows and %d assignments; want 1 new face and nothing of the old one", faces, oldFaces, oldAssign)
	}
}

// A new model or engine detects every photo again.
func TestWorkerRedetectsPhotosOfAnOlderPipeline(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	if _, err := x.SaveFaces("p1", "apple-vision-r3|auraface-v0|arcface5-112", "auraface-v0", oneFace(vecOf(1)), time.Unix(1_780_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	eng := &fakeEngine{results: map[string]ImageFaces{"p1.jpg": oneFace(vecOf(2))}}
	if n, err := NewWorker(x, lib, files, eng).RunOnce(context.Background()); err != nil || n != 1 || eng.calls != 1 {
		t.Fatalf("RunOnce = %d, %v with %d runs; want p1 detected again", n, err, eng.calls)
	}
	if a, _ := analysisOf(t, x, "p1"); a.pipeline != pipelineNow {
		t.Fatalf("pipeline = %q, want %q", a.pipeline, pipelineNow)
	}
	var space string
	if err := x.DB().QueryRow(`SELECT space FROM faces WHERE photo_id = 'p1'`).Scan(&space); err != nil || space != ModelAuraFaceV1 {
		t.Fatalf("space = %q, %v; want only the new model's face", space, err)
	}
}

// A cancelled context surfaces as an error but must not count as a failed
// attempt: the run was aborted, not a bad read.
func TestWorkerCancelledContextDoesNotCountAsFailure(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := NewWorker(x, lib, files, &fakeEngine{defaultOK: true}).RunOnce(ctx); n != 0 || !errors.Is(err, context.Canceled) || facesCharged(t, x) != 0 {
		t.Fatalf("RunOnce with a cancelled context = %d, %v; want 0, context.Canceled, none charged", n, err)
	}
}

// Run reads the whole library batch after batch and returns promptly when
// cancelled.
func TestWorkerRunReadsTheWholeLibrary(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	files := newFakeFiles(t)
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 120; i++ {
		id := fmt.Sprintf("p%03d", i)
		lib.add(id, "image/heic", now.Add(-time.Duration(i)*time.Minute))
		files.addPreview(t, id)
	}
	eng := &fakeEngine{defaultOK: true}
	w := NewWorker(x, lib, files, eng)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx, time.Hour); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for countsOf(t, x, lib).Done < 120 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if c := countsOf(t, x, lib); c.Done != 120 || eng.calls != 3 {
		t.Fatalf("done %d in %d runs; want 120 in 3", c.Done, eng.calls)
	}
}

// Deleting the face index stops the worker: a helper run in flight is
// cancelled, nobody is charged, and Stop returns once Run has.
func TestWorkerStopCancelsTheRunInFlight(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	lib.add("p1", "image/heic", now)
	lib.add("p2", "image/heic", now.Add(-time.Hour))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	files.addPreview(t, "p2")
	started := make(chan struct{})
	var once sync.Once
	eng := &fakeEngine{hang: map[string]bool{"p1.jpg": true}, hook: func([]string) { once.Do(func() { close(started) }) }}
	w := NewWorker(x, lib, files, eng)
	done := make(chan struct{})
	go func() { w.Run(context.Background(), time.Hour); close(done) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the recognizer never ran")
	}
	stopped := make(chan struct{})
	go func() { w.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return")
	}
	// Run's own done channel, closed as Run returns; the test's done is
	// closed a moment later, by the goroutine above.
	w.mu.Lock()
	runDone := w.done
	w.mu.Unlock()
	select {
	case <-runDone:
	default:
		t.Fatal("Stop returned before Run did")
	}
	<-done
	if got := facesCharged(t, x); got != 0 || eng.detectCalls() != 1 {
		t.Fatalf("%d charged after %d runs; want none charged and no retry", got, eng.detectCalls())
	}
	again := make(chan struct{})
	go func() { w.Run(context.Background(), time.Hour); close(again) }()
	select {
	case <-again:
	case <-time.After(time.Second):
		t.Fatal("Run after Stop did not return at once")
	}
	if eng.detectCalls() != 1 {
		t.Fatalf("Run after Stop ran the recognizer (%d runs)", eng.detectCalls())
	}
}

// Stop on a worker that never ran returns at once, and Run never starts.
func TestWorkerStopBeforeRun(t *testing.T) {
	x := openTestFaceIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/heic", time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC))
	files := newFakeFiles(t)
	files.addPreview(t, "p1")
	eng := &fakeEngine{defaultOK: true}
	w := NewWorker(x, lib, files, eng)
	w.Stop()
	done := make(chan struct{})
	go func() { w.Run(context.Background(), time.Hour); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run after Stop did not return at once")
	}
	if eng.detectCalls() != 0 {
		t.Fatalf("the recognizer ran %d times after Stop", eng.detectCalls())
	}
}
