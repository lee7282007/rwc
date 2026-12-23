package thumbnail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/storage"
)

// repairLib is a small library on disk with a started thumbnail worker, and
// a record of what the repair asked of it and of the face index.
type repairLib struct {
	t     *testing.T
	w     *Worker
	store *storage.Storage
	db    *database.DB

	mu        sync.Mutex
	signed    []string   // AfterProcess calls
	enqueued  []string   // jobs the repair queued
	redetects [][]string // Redetect calls
}

func newRepairLib(t *testing.T) *repairLib {
	w, store, db := newTestWorker(t)
	l := &repairLib{t: t, w: w, store: store, db: db}
	w.AfterProcess = func(id string) {
		l.mu.Lock()
		l.signed = append(l.signed, id)
		l.mu.Unlock()
	}
	w.Start()
	return l
}

// repair is an OrientationRepair over the library with no rests.
func (l *repairLib) repair() *OrientationRepair {
	return &OrientationRepair{
		DB:    l.db,
		Files: l.store,
		Enqueue: func(j Job) {
			l.mu.Lock()
			l.enqueued = append(l.enqueued, j.PhotoID)
			l.mu.Unlock()
			l.w.EnqueueWait(j)
		},
		Redetect: func(ids []string) (int, error) {
			l.mu.Lock()
			l.redetects = append(l.redetects, append([]string(nil), ids...))
			l.mu.Unlock()
			return len(ids), nil
		},
		Retry:    10 * time.Millisecond,
		PageSize: 3,
	}
}

// add records a photo in the database.
func (l *repairLib) add(id, filename, mime string) {
	l.t.Helper()
	if err := l.db.CreatePhoto(&model.Photo{ID: id, Filename: filename, MimeType: mime, Size: 1, Checksum: id, HasThumb: true}); err != nil {
		l.t.Fatalf("CreatePhoto(%s): %v", id, err)
	}
	if err := l.db.SetThumbReady(id); err != nil {
		l.t.Fatal(err)
	}
}

// originalPath is where the photo's original is stored.
func (l *repairLib) originalPath(id, ext string) string {
	dir := filepath.Join(l.store.OriginalsDir(), "2026", "07")
	if err := os.MkdirAll(dir, 0755); err != nil {
		l.t.Fatal(err)
	}
	return filepath.Join(dir, id+ext)
}

// jpegPhoto adds a JPEG photo stored w x h with the EXIF orientation tag.
func (l *repairLib) jpegPhoto(id string, w, h, orientation int) {
	l.t.Helper()
	l.add(id, id+".jpg", "image/jpeg")
	writeJPEGWithOrientation(l.t, l.originalPath(id, ".jpg"), w, h, orientation)
}

// oldThumbnails writes all three tiers as the old pipeline did: w x h, as
// stored, with no turn applied.
func (l *repairLib) oldThumbnails(id string, w, h int) {
	l.t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		l.t.Fatal(err)
	}
	for _, tier := range Tiers {
		if _, err := l.store.SaveThumbnail(id, tier.Name, buf.Bytes()); err != nil {
			l.t.Fatal(err)
		}
	}
}

func (l *repairLib) preview(id string) []byte {
	l.t.Helper()
	b, err := os.ReadFile(l.store.ThumbnailPath(id, "preview"))
	if err != nil {
		l.t.Fatalf("read %s's preview: %v", id, err)
	}
	return b
}

func (l *repairLib) previewSize(id string) (int, int) {
	return imageSize(l.t, l.store.ThumbnailPath(id, "preview"))
}

func sorted(ids []string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	return out
}

func (l *repairLib) snapshot() (signed, enqueued []string, redetects [][]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return sorted(l.signed), sorted(l.enqueued), append([][]string(nil), l.redetects...)
}

func (l *repairLib) state() repairState {
	l.t.Helper()
	v, err := l.db.Meta(OrientationRepairKey)
	if err != nil {
		l.t.Fatal(err)
	}
	var st repairState
	if v != "" {
		if err := json.Unmarshal([]byte(v), &st); err != nil {
			l.t.Fatal(err)
		}
	}
	return st
}

// runWithin runs the repair and fails the test if it has not returned in time.
func runWithin(t *testing.T, r *OrientationRepair, ctx context.Context, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("Run did not return within %s", d)
	}
}

// stdLibrary is a library with every kind of photo the repair meets. It
// returns the photos whose previews must be remade.
func stdLibrary(l *repairLib) []string {
	l.jpegPhoto("a-portrait-old", 40, 20, 6) // tagged "turn a quarter", preview never turned
	l.oldThumbnails("a-portrait-old", 40, 20)
	l.jpegPhoto("b-portrait-new", 40, 20, 6) // made by the current code: upright
	l.oldThumbnails("b-portrait-new", 20, 40)
	l.jpegPhoto("c-untagged", 40, 20, 1)
	l.oldThumbnails("c-untagged", 40, 20)
	l.jpegPhoto("d-turned-left-old", 40, 20, 8)
	l.oldThumbnails("d-turned-left-old", 40, 20)
	l.jpegPhoto("e-upside-down", 40, 20, 3) // a half turn: the aspect cannot tell
	l.oldThumbnails("e-upside-down", 40, 20)
	l.jpegPhoto("f-square-portrait", 30, 30, 6) // square: the aspect cannot tell
	l.oldThumbnails("f-square-portrait", 30, 30)
	l.jpegPhoto("g-portrait-no-preview", 40, 20, 6)

	l.add("h-png", "h-png.png", "image/png")
	f, err := os.Create(l.originalPath("h-png", ".png"))
	if err != nil {
		l.t.Fatal(err)
	}
	png.Encode(f, image.NewRGBA(image.Rect(0, 0, 40, 20)))
	f.Close()
	l.oldThumbnails("h-png", 40, 20)

	l.add("i-clip", "i-clip.mov", "video/quicktime")
	l.add("j-orphan", "j-orphan.jpg", "image/jpeg") // a row without its file
	l.add("k-garbage", "k-garbage.jpg", "image/jpeg")
	if err := os.WriteFile(l.originalPath("k-garbage", ".jpg"), []byte("not an image"), 0644); err != nil {
		l.t.Fatal(err)
	}
	l.oldThumbnails("k-garbage", 40, 20)
	return []string{"a-portrait-old", "d-turned-left-old", "e-upside-down", "f-square-portrait", "g-portrait-no-preview"}
}

// The repair remakes every preview that is not upright, and only those:
// all three tiers, signed for bursts again, and their faces read again.
// Previews the turn could not have changed, or that are already upright,
// are left byte for byte.
func TestOrientationRepairRemakesOnlyPreviewsThatAreNotUpright(t *testing.T) {
	l := newRepairLib(t)
	want := stdLibrary(l)
	kept := map[string][]byte{}
	for _, id := range []string{"b-portrait-new", "c-untagged", "h-png", "k-garbage"} {
		kept[id] = l.preview(id)
	}

	runWithin(t, l.repair(), context.Background(), 20*time.Second)

	signed, enqueued, redetects := l.snapshot()
	if !reflect.DeepEqual(enqueued, want) {
		t.Errorf("remade %v, want %v", enqueued, want)
	}
	if !reflect.DeepEqual(signed, want) {
		t.Errorf("signed for bursts again: %v, want %v", signed, want)
	}
	if len(redetects) != 1 || !reflect.DeepEqual(sorted(redetects[0]), want) {
		t.Errorf("Redetect calls %v, want one with %v", redetects, want)
	}
	for _, id := range []string{"a-portrait-old", "d-turned-left-old", "g-portrait-no-preview"} {
		if w, h := l.previewSize(id); w != 20 || h != 40 {
			t.Errorf("%s's preview is %dx%d, want 20x40", id, w, h)
		}
		for _, tier := range Tiers {
			if w, h := imageSize(t, l.store.ThumbnailPath(id, tier.Name)); w > h {
				t.Errorf("%s's %s tier is %dx%d, still lying on its side", id, tier.Name, w, h)
			}
		}
	}
	// The half turn is applied: the original's bottom-right corner (red and
	// green high in the test gradient) is now top-left.
	img, err := jpeg.Decode(bytes.NewReader(l.preview("e-upside-down")))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, _, _ := img.At(0, 0).RGBA(); r>>8 < 100 || g>>8 < 100 {
		t.Errorf("upside-down preview's top-left = %v, want the original's bottom-right", color.RGBAModel.Convert(img.At(0, 0)))
	}
	for id, before := range kept {
		if !bytes.Equal(l.preview(id), before) {
			t.Errorf("%s's preview was rewritten", id)
		}
	}
	st := l.state()
	if !st.Done || st.Remade != len(want) || st.Failed != 0 || st.Unreadable != 1 || st.Checked != 8 || st.Redetected != len(want) || len(st.Redo) != 0 {
		t.Errorf("state = %+v; want done, %d remade, 1 unreadable, 8 checked", st, len(want))
	}
}

// Once done, the repair never runs again: no header is read, nothing is
// queued and no face is read again.
func TestOrientationRepairRunsOnce(t *testing.T) {
	l := newRepairLib(t)
	stdLibrary(l)
	runWithin(t, l.repair(), context.Background(), 20*time.Second)
	_, before, _ := l.snapshot()

	l.oldThumbnails("a-portrait-old", 40, 20) // even a preview gone stale again
	runWithin(t, l.repair(), context.Background(), 5*time.Second)
	_, after, redetects := l.snapshot()
	if len(after) != len(before) || len(redetects) != 1 {
		t.Errorf("a second Run queued %d more and called Redetect %d time(s); want nothing", len(after)-len(before), len(redetects))
	}
}

// Stopped part-way (the node quits), the repair picks up where it was on
// the next start, and the photos remade before the stop still have their
// faces read again at the end.
func TestOrientationRepairResumesAfterAStop(t *testing.T) {
	l := newRepairLib(t)
	want := stdLibrary(l)
	ctx, stop := context.WithCancel(context.Background())
	r := l.repair()
	inner := r.Enqueue
	r.Enqueue = func(j Job) {
		done := j.Done
		j.Done = func(err error) { done(err); stop() } // quit right after the first remake
		inner(j)
	}
	r.PageSize = 2
	runWithin(t, r, ctx, 10*time.Second)
	_, first, redetects := l.snapshot()
	if len(first) != 1 || len(redetects) != 0 || l.state().Done {
		t.Fatalf("after the stop: queued %v, Redetect calls %d, done %v; want 1 queued, none, not done", first, len(redetects), l.state().Done)
	}

	r = l.repair()
	r.PageSize = 2
	runWithin(t, r, context.Background(), 20*time.Second)
	_, all, redetects := l.snapshot()
	if len(redetects) != 1 || !reflect.DeepEqual(sorted(redetects[0]), want) {
		t.Errorf("Redetect calls %v, want one with %v", redetects, want)
	}
	if got := sorted(all); len(got) < len(want) || len(got) > len(want)+1 {
		t.Errorf("queued in all %v, want each of %v once (one may repeat)", got, want)
	}
	for _, id := range []string{"a-portrait-old", "d-turned-left-old", "g-portrait-no-preview"} {
		if w, h := l.previewSize(id); w != 20 || h != 40 {
			t.Errorf("%s's preview is %dx%d, want 20x40", id, w, h)
		}
	}
	if !l.state().Done {
		t.Error("not done after the second run")
	}
}

// With the data drive missing the repair waits, reading nothing and
// queueing nothing, and starts once the drive is back.
func TestOrientationRepairWaitsForTheDataDrive(t *testing.T) {
	l := newRepairLib(t)
	want := stdLibrary(l)
	originals := l.store.OriginalsDir()
	if err := os.Rename(originals, originals+".unplugged"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { l.repair().Run(context.Background()); close(done) }()
	time.Sleep(150 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("Run finished without the data drive")
	default:
	}
	if _, enqueued, _ := l.snapshot(); len(enqueued) != 0 || l.state().Done {
		t.Fatalf("queued %v without the data drive", enqueued)
	}

	if err := os.Rename(originals+".unplugged", originals); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not finish after the drive came back")
	}
	if _, enqueued, _ := l.snapshot(); !reflect.DeepEqual(enqueued, want) {
		t.Errorf("remade %v, want %v", enqueued, want)
	}
}

// A drive that is not mounted can leave an empty originals folder behind:
// on Linux or Docker the node makes it again, on the bare mountpoint, at
// startup. With images listed and not one original found, the repair waits
// as for a missing drive instead of finishing with nothing checked.
func TestOrientationRepairWaitsWhenTheOriginalsFolderIsEmpty(t *testing.T) {
	l := newRepairLib(t)
	want := stdLibrary(l)
	originals := l.store.OriginalsDir()
	if err := os.Rename(originals, originals+".unmounted"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(originals, 0755); err != nil { // the bare mountpoint
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { l.repair().Run(context.Background()); close(done) }()
	time.Sleep(150 * time.Millisecond)
	select {
	case <-done:
		t.Fatalf("Run finished with an empty originals folder: state %+v", l.state())
	default:
	}
	if _, enqueued, _ := l.snapshot(); len(enqueued) != 0 || l.state().Done {
		t.Fatalf("queued %v with an empty originals folder", enqueued)
	}

	if err := os.Remove(originals); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(originals+".unmounted", originals); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not finish after the drive was mounted")
	}
	if _, enqueued, _ := l.snapshot(); !reflect.DeepEqual(enqueued, want) {
		t.Errorf("remade %v, want %v", enqueued, want)
	}
}

// A new node, with no photo yet and so no original, finishes the repair at
// once: an empty originals folder alone is not a missing drive.
func TestOrientationRepairFinishesOnAnEmptyLibrary(t *testing.T) {
	l := newRepairLib(t)
	l.add("a-clip", "a-clip.mov", "video/quicktime") // a row, but no image
	runWithin(t, l.repair(), context.Background(), 5*time.Second)
	if st := l.state(); !st.Done || st.Checked != 0 {
		t.Errorf("state = %+v; want done, nothing checked", st)
	}
}

// hookedFiles is the library's files with a hook on ThumbnailPath, which
// the repair asks for right after it has read a tagged original's header.
type hookedFiles struct {
	RepairFiles
	afterHeader func()
}

func (f hookedFiles) ThumbnailPath(id, size string) string {
	f.afterHeader()
	return f.RepairFiles.ThumbnailPath(id, size)
}

// unplugOnce takes the originals folder away the first time it is called,
// as pulling the data drive does, and puts it back d later. back is closed
// once the folder is back; it is nil while the drive was never pulled.
// It may be called from the repair's goroutine.
type unplugOnce struct {
	l    *repairLib
	d    time.Duration
	once sync.Once
	back chan struct{}
	err  error // set before back is closed
}

func (u *unplugOnce) pull() {
	u.once.Do(func() {
		originals := u.l.store.OriginalsDir()
		u.back = make(chan struct{})
		if err := os.Rename(originals, originals+".unplugged"); err != nil {
			u.err = err
			close(u.back)
			return
		}
		time.AfterFunc(u.d, func() {
			u.err = os.Rename(originals+".unplugged", originals)
			close(u.back)
		})
	})
}

// wait blocks until the drive is back. Call it after Run has returned.
func (u *unplugOnce) wait(t *testing.T) {
	t.Helper()
	if u.back == nil {
		t.Fatal("the drive was never pulled")
	}
	<-u.back
	if u.err != nil {
		t.Fatalf("unplug or plug back: %v", u.err)
	}
}

// checkRepairedAfterUnplug: the stale photos' previews are upright, none
// was written off as unreadable or failed, and the repair is done.
func checkRepairedAfterUnplug(t *testing.T, l *repairLib, stale []string, checked int) {
	t.Helper()
	for _, id := range stale {
		if w, h := l.previewSize(id); w != 20 || h != 40 {
			t.Errorf("%s's preview is %dx%d, want 20x40", id, w, h)
		}
	}
	st := l.state()
	if !st.Done || st.Remade != len(stale) || st.Unreadable != 0 || st.Failed != 0 || st.Checked != checked {
		t.Errorf("state = %+v; want done, %d remade, %d checked, none unreadable or failed", st, len(stale), checked)
	}
	if _, _, redetects := l.snapshot(); len(redetects) != 1 || !reflect.DeepEqual(sorted(redetects[0]), stale) {
		t.Errorf("Redetect calls %v, want one with %v", redetects, stale)
	}
}

// The data drive pulled between two header reads of a page: the photos
// after that cannot be read, but they are not written off as unreadable.
// Once the drive is back the page is checked again, and the stale preview
// later on it is remade.
func TestOrientationRepairRechecksAPageTheDriveLeftBetweenReads(t *testing.T) {
	l := newRepairLib(t)
	l.jpegPhoto("a-portrait-new", 40, 20, 6) // upright already: read, nothing to remake
	l.oldThumbnails("a-portrait-new", 20, 40)
	l.jpegPhoto("b-portrait-old", 40, 20, 6) // on its side, later on the same page
	l.oldThumbnails("b-portrait-old", 40, 20)
	l.jpegPhoto("c-untagged", 40, 20, 1)
	l.oldThumbnails("c-untagged", 40, 20)
	r := l.repair()
	drive := &unplugOnce{l: l, d: 200 * time.Millisecond}
	r.Files = hookedFiles{RepairFiles: l.store, afterHeader: drive.pull}

	runWithin(t, r, context.Background(), 20*time.Second)
	drive.wait(t)

	checkRepairedAfterUnplug(t, l, []string{"b-portrait-old"}, 3)
	if _, enqueued, _ := l.snapshot(); !reflect.DeepEqual(enqueued, []string{"b-portrait-old"}) {
		t.Errorf("queued %v, want [b-portrait-old]", enqueued)
	}
}

// The data drive pulled while a preview is being remade: that remake, and
// the next one on the page, are not written off as failed. Once the drive is
// back the page is checked again and both previews are remade.
func TestOrientationRepairRemakesAgainAfterTheDriveLeftDuringARemake(t *testing.T) {
	l := newRepairLib(t)
	l.jpegPhoto("a-portrait-old", 40, 20, 6)
	l.oldThumbnails("a-portrait-old", 40, 20)
	l.jpegPhoto("b-portrait-old", 40, 20, 8)
	l.oldThumbnails("b-portrait-old", 40, 20)
	r := l.repair()
	drive := &unplugOnce{l: l, d: 200 * time.Millisecond}
	inner := r.Enqueue
	r.Enqueue = func(j Job) {
		drive.pull() // the worker then cannot read the original
		inner(j)
	}

	runWithin(t, r, context.Background(), 20*time.Second)
	drive.wait(t)

	stale := []string{"a-portrait-old", "b-portrait-old"}
	checkRepairedAfterUnplug(t, l, stale, 2)
	if _, enqueued, _ := l.snapshot(); !reflect.DeepEqual(enqueued, []string{"a-portrait-old", "a-portrait-old", "b-portrait-old"}) {
		t.Errorf("queued %v, want a-portrait-old twice (before and after the drive left), then b-portrait-old", enqueued)
	}
}

// The faces of remade photos are read again only Grace after the last
// remake, when no face batch can still be reading an old preview.
func TestOrientationRepairRedetectsAfterTheGrace(t *testing.T) {
	l := newRepairLib(t)
	stdLibrary(l)
	r := l.repair()
	r.Grace = 300 * time.Millisecond
	var mu sync.Mutex
	var lastDone, redetectAt time.Time
	inner := r.Enqueue
	r.Enqueue = func(j Job) {
		done := j.Done
		j.Done = func(err error) {
			mu.Lock()
			lastDone = time.Now()
			mu.Unlock()
			done(err)
		}
		inner(j)
	}
	redetect := r.Redetect
	r.Redetect = func(ids []string) (int, error) {
		mu.Lock()
		redetectAt = time.Now()
		mu.Unlock()
		return redetect(ids)
	}
	runWithin(t, r, context.Background(), 20*time.Second)
	mu.Lock()
	defer mu.Unlock()
	if gap := redetectAt.Sub(lastDone); redetectAt.IsZero() || gap < 280*time.Millisecond {
		t.Errorf("Redetect came %s after the last remake, want at least the 300ms grace", gap)
	}
}

// When the face index cannot take the re-detection, the repair tries again;
// stopped meanwhile, the next start only redoes that last step.
func TestOrientationRepairRetriesFaceRedetection(t *testing.T) {
	l := newRepairLib(t)
	want := stdLibrary(l)
	ctx, stop := context.WithCancel(context.Background())
	r := l.repair()
	failures := 0
	r.Redetect = func(ids []string) (int, error) {
		failures++
		if failures == 2 {
			stop()
		}
		return 0, errors.New("face index unavailable")
	}
	runWithin(t, r, ctx, 20*time.Second)
	if failures < 2 || l.state().Done || !l.state().ScanDone {
		t.Fatalf("after %d failed re-detection(s): state %+v; want scanned, not done", failures, l.state())
	}
	_, before, _ := l.snapshot()

	runWithin(t, l.repair(), context.Background(), 5*time.Second)
	_, after, redetects := l.snapshot()
	if len(after) != len(before) {
		t.Errorf("the second run queued %d preview(s); want none, the scan was finished", len(after)-len(before))
	}
	if len(redetects) != 1 || !reflect.DeepEqual(sorted(redetects[0]), want) || !l.state().Done {
		t.Errorf("Redetect calls %v, done %v; want one with %v, done", redetects, l.state().Done, want)
	}
}

// The repair rests after each header read, so the data drive (an external
// hard disk) keeps serving backups and the app.
func TestOrientationRepairRestsAfterEachHeaderRead(t *testing.T) {
	l := newRepairLib(t)
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		l.jpegPhoto(id, 40, 20, 1)
	}
	r := l.repair()
	r.Pause = 50 * time.Millisecond
	start := time.Now()
	runWithin(t, r, context.Background(), 10*time.Second)
	if took := time.Since(start); took < 200*time.Millisecond {
		t.Errorf("4 header reads took %s, want at least 4 x 50ms of rest", took)
	}
}

// On a slow disk the rest grows with the read: it lasts at least as long as
// the read took, so the repair keeps the disk busy at most about half the
// time, whatever Pause is.
func TestOrientationRepairRestsAsLongAsEachReadTook(t *testing.T) {
	l := newRepairLib(t)
	for _, id := range []string{"p1", "p2", "p3"} {
		l.jpegPhoto(id, 40, 20, 6)
		l.oldThumbnails(id, 20, 40) // upright already: nothing to remake
	}
	const read = 100 * time.Millisecond
	r := l.repair()
	r.Pause = time.Millisecond
	r.Files = hookedFiles{RepairFiles: l.store, afterHeader: func() { time.Sleep(read) }}
	start := time.Now()
	runWithin(t, r, context.Background(), 10*time.Second)
	if took, want := time.Since(start), 3*2*read; took < want {
		t.Errorf("3 header reads of %s each took %s in all, want at least %s: each read, then a rest as long", read, took, want)
	}
	if _, enqueued, _ := l.snapshot(); len(enqueued) != 0 {
		t.Errorf("queued %v, want nothing", enqueued)
	}
}

// A HEIC as an iPhone stores a portrait photo, previewed by the old code
// lying on its side, is remade upright.
func TestOrientationRepairTurnsAnOldHEICPreview(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("HEIC decodes through sips, on macOS only")
	}
	if _, err := exec.LookPath("sips"); err != nil {
		t.Skip("sips not available")
	}
	l := newRepairLib(t)
	src := filepath.Join(t.TempDir(), "src.jpg")
	writeJPEGWithOrientation(t, src, 40, 20, 6)
	l.add("heic", "heic.HEIC", "image/heic")
	if out, err := exec.Command("sips", "-s", "format", "heic", src, "--out", l.originalPath("heic", ".HEIC")).CombinedOutput(); err != nil {
		t.Skipf("sips cannot produce heic here: %v (%s)", err, out)
	}
	l.oldThumbnails("heic", 40, 20)
	runWithin(t, l.repair(), context.Background(), 20*time.Second)
	if w, h := l.previewSize("heic"); w != 20 || h != 40 {
		t.Errorf("HEIC preview is %dx%d, want 20x40", w, h)
	}
}

func TestNeedsRemake(t *testing.T) {
	cases := []struct {
		name   string
		h      SourceHeader
		pw, ph int
		want   bool
	}{
		{"untagged", SourceHeader{4032, 3024, 1}, 1080, 810, false},
		{"untagged, whatever the preview", SourceHeader{4032, 3024, 1}, 810, 1080, false},
		{"quarter turn, preview never turned", SourceHeader{4032, 3024, 6}, 1080, 810, true},
		{"quarter turn, preview upright", SourceHeader{4032, 3024, 6}, 810, 1080, false},
		{"other quarter turn, never turned", SourceHeader{4032, 3024, 8}, 1080, 810, true},
		{"transpose, upright", SourceHeader{4032, 3024, 5}, 810, 1080, false},
		{"transverse, never turned", SourceHeader{4032, 3024, 7}, 1080, 810, true},
		{"half turn", SourceHeader{4032, 3024, 3}, 1080, 810, true},
		{"mirror", SourceHeader{4032, 3024, 2}, 1080, 810, true},
		{"mirror top-bottom", SourceHeader{4032, 3024, 4}, 1080, 810, true},
		{"square, quarter turn", SourceHeader{3024, 3024, 6}, 1080, 1080, true},
		{"nearly square, quarter turn", SourceHeader{3024, 3000, 6}, 1080, 1071, true},
		{"square preview of a long original", SourceHeader{4032, 3024, 6}, 1080, 1080, true},
	}
	for _, c := range cases {
		if got := needsRemake(c.h, c.pw, c.ph); got != c.want {
			t.Errorf("%s: needsRemake = %v, want %v", c.name, got, c.want)
		}
	}
}
