package faces

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
)

// avatarEngine is an Engine that records what each run read: the files'
// names, bytes and modes while Detect ran.
type avatarEngine struct {
	mu      sync.Mutex
	results map[string]ImageFaces // by file name, "ct<id>"
	err     error                 // fails every run of more than one file
	block   bool                  // Detect waits for ctx to end
	runs    [][]string            // file names, per run
	seen    map[string][]byte
	modes   map[string]os.FileMode
	dirs    map[string]bool
}

func newAvatarEngine() *avatarEngine {
	return &avatarEngine{results: map[string]ImageFaces{}, seen: map[string][]byte{},
		modes: map[string]os.FileMode{}, dirs: map[string]bool{}}
}

func (e *avatarEngine) Info() EngineInfo                { return DefaultInfo }
func (e *avatarEngine) Check(ctx context.Context) error { return nil }
func (e *avatarEngine) Detect(ctx context.Context, paths []string) (map[string]ImageFaces, error) {
	e.mu.Lock()
	var names []string
	for _, p := range paths {
		name := filepath.Base(p)
		names = append(names, name)
		e.dirs[filepath.Dir(p)] = true
		if b, err := os.ReadFile(p); err == nil {
			e.seen[name] = b
		}
		if st, err := os.Stat(p); err == nil {
			e.modes[name] = st.Mode().Perm()
		}
	}
	e.runs = append(e.runs, names)
	block, err := e.block, e.err
	e.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil && len(paths) > 1 {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]ImageFaces{}
	for _, p := range paths {
		if r, ok := e.results[filepath.Base(p)]; ok {
			out[p] = r
		}
	}
	return out, nil
}

func (e *avatarEngine) runCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.runs)
}

// avatarJPEG is a contact thumbnail as iOS sends it: a small JPEG.
func avatarJPEG(t *testing.T, gray uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 132, 132))
	for i := range img.Pix {
		img.Pix[i] = gray
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// avatarFix is the avatar worker's world: the main database with phone
// contacts, a face index, and a recording engine.
type avatarFix struct {
	*pickerFix
	idx    *Index
	engine *avatarEngine
	tmp    string
	worker *AvatarWorker
}

func newAvatarFix(t *testing.T) *avatarFix {
	t.Helper()
	idx, err := OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	f := &avatarFix{pickerFix: newPickerFix(t), idx: idx, engine: newAvatarEngine(), tmp: filepath.Join(t.TempDir(), "faces-tmp")}
	f.worker = NewAvatarWorker(idx, f.users, f.engine, "u1", f.tmp)
	f.worker.now = func() time.Time { return pickerNow }
	return f
}

func (f *avatarFix) rows(t *testing.T) map[int64]AvatarFace {
	t.Helper()
	all, err := f.idx.AvatarFaces()
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]AvatarFace{}
	for _, a := range all {
		out[a.ContactID] = a
	}
	return out
}

// avatarVec is a unit vector on basis vector i.
func avatarVec(i int) []float32 {
	v := make([]float32, EmbeddingDim)
	v[i] = 1
	return v
}

func avatarCos(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

func avatarFileName(id int64) string { return "ct" + strconv.FormatInt(id, 10) }

// avatarStatuses is each row's status, for failure messages.
func avatarStatuses(rows map[int64]AvatarFace) map[int64]string {
	out := map[int64]string{}
	for id, r := range rows {
		out[id] = r.Status
	}
	return out
}

func TestAvatarWorkerEmbedsContactAvatarsThroughTempFiles(t *testing.T) {
	f := newAvatarFix(t)
	mom, dad := avatarJPEG(t, 90), avatarJPEG(t, 160)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", mom),
		pickerContactItem(pickerUUID2, "王建国", "+86 139 0013 9000", dad),
		pickerContactItem(pickerUUID3, "李雷", "+86 137 0013 7000", nil))
	momID, dadID := f.id(t, "王秀兰"), f.id(t, "王建国")
	// Mom's avatar: a face too narrow to use (26 px < MinWidthPx 40), two
	// usable ones (53 px first, then the one to keep: 66 px, the widest with
	// an embedding), and the widest face, which has no embedding.
	f.engine.results[avatarFileName(momID)] = ImageFaces{OK: true, Width: 132, Height: 132, Faces: []Detected{
		{Box: grouping.Box{X: 0.05, Y: 0.1, W: 0.2, H: 0.2}, Quality: 0.6, Embedding: avatarVec(1)},
		{Box: grouping.Box{X: 0.1, Y: 0.6, W: 0.4, H: 0.3}, Quality: 0.8, Embedding: avatarVec(5)},
		{Box: grouping.Box{X: 0.3, Y: 0.2, W: 0.5, H: 0.5}, Quality: 0.7, Embedding: avatarVec(2)},
		{Box: grouping.Box{X: 0.0, Y: 0.0, W: 0.9, H: 0.9}, Quality: 0.2},
	}}
	// Dad's: a face without an embedding, and one too narrow (26 px).
	f.engine.results[avatarFileName(dadID)] = ImageFaces{OK: true, Width: 132, Height: 132, Faces: []Detected{
		{Box: grouping.Box{X: 0.2, Y: 0.2, W: 0.6, H: 0.6}, Quality: 0.5},
		{Box: grouping.Box{X: 0.7, Y: 0.1, W: 0.2, H: 0.2}, Quality: 0.6, Embedding: avatarVec(4)},
	}}

	n, err := f.worker.RunOnce(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v; want 2 avatars (李雷 has none)", n, err)
	}
	if len(f.engine.runs) != 1 || !slices.Equal(f.engine.runs[0], []string{avatarFileName(momID), avatarFileName(dadID)}) {
		t.Fatalf("engine runs = %v, want one run of %s and %s", f.engine.runs, avatarFileName(momID), avatarFileName(dadID))
	}
	if !f.engine.dirs[f.tmp] || len(f.engine.dirs) != 1 {
		t.Fatalf("engine read from %v, want only %s", f.engine.dirs, f.tmp)
	}
	if !bytes.Equal(f.engine.seen[avatarFileName(momID)], mom) || !bytes.Equal(f.engine.seen[avatarFileName(dadID)], dad) {
		t.Fatal("the temp files did not hold the avatars' bytes")
	}
	if m := f.engine.modes[avatarFileName(momID)]; m != 0o600 {
		t.Fatalf("temp file mode = %v, want 0600", m)
	}
	if left, _ := os.ReadDir(f.tmp); len(left) != 0 {
		t.Fatalf("temp files left behind: %d", len(left))
	}
	rows := f.rows(t)
	if len(rows) != 2 {
		t.Fatalf("avatar rows = %v, want mom and dad", avatarStatuses(rows))
	}
	got := rows[momID]
	if got.Status != "face" || len(got.Vec) != EmbeddingDim || avatarCos(got.Vec, avatarVec(2)) < 0.999 ||
		got.Pipeline != DefaultInfo.Pipeline() || got.AnalyzedAt != pickerNow.Unix() || got.Fingerprint == "" {
		t.Fatalf("mom's row: status %q, cos %.3f with the 66 px face, pipeline %q, analyzed %d; want face, 1, %q, %d",
			got.Status, avatarCos(got.Vec, avatarVec(2)), got.Pipeline, got.AnalyzedAt, DefaultInfo.Pipeline(), pickerNow.Unix())
	}
	if d := rows[dadID]; d.Status != "noface" || d.Vec != nil {
		t.Fatalf("dad's row: status %q, embedding %v; want noface without one", d.Status, d.Vec != nil)
	}
}

func TestAvatarWorkerSkipsUnchangedAvatarsAndRedoesChangedOnes(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)),
		pickerContactItem(pickerUUID2, "王建国", "+86 139 0013 9000", avatarJPEG(t, 160)))
	momID, dadID := f.id(t, "王秀兰"), f.id(t, "王建国")
	// Mom's avatar has a face and dad's none: both rows are done, not failed.
	f.engine.results[avatarFileName(momID)] = ImageFaces{OK: true, Width: 132, Height: 132, Faces: []Detected{
		{Box: grouping.Box{X: 0.3, Y: 0.2, W: 0.5, H: 0.5}, Quality: 0.7, Embedding: avatarVec(2)},
	}}
	f.engine.results[avatarFileName(dadID)] = ImageFaces{OK: true, Width: 132, Height: 132}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("first RunOnce = %d, %v", n, err)
	}
	if rows := f.rows(t); rows[momID].Status != "face" || rows[dadID].Status != "noface" {
		t.Fatalf("rows = %v, want mom face and dad noface", avatarStatuses(rows))
	}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 0 || f.engine.runCount() != 1 {
		t.Fatalf("second RunOnce = %d, %v, %d engine runs; want nothing to do", n, err, f.engine.runCount())
	}
	// A day later: only a failed avatar is tried again, never a face or a noface.
	f.worker.now = func() time.Time { return pickerNow.Add(25 * time.Hour) }
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 0 || f.engine.runCount() != 1 {
		t.Fatalf("RunOnce 25 h later = %d, %v, %d engine runs; want nothing to do", n, err, f.engine.runCount())
	}
	// Dad's row from another pipeline (another model or alignment): redone.
	old := f.rows(t)[dadID]
	old.Pipeline = "other|model|align"
	if err := f.idx.SaveAvatarFace(old); err != nil {
		t.Fatal(err)
	}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce after dad's row changed pipeline = %d, %v; want 1", n, err)
	}
	if last := f.engine.runs[len(f.engine.runs)-1]; !slices.Equal(last, []string{avatarFileName(dadID)}) {
		t.Fatalf("last engine run = %v, want only dad's avatar", last)
	}
	if d := f.rows(t)[dadID]; d.Status != "noface" || d.Pipeline != DefaultInfo.Pipeline() {
		t.Fatalf("dad's row = %q from %q, want noface from %q", d.Status, d.Pipeline, DefaultInfo.Pipeline())
	}
	// A new picture for mom: a new fingerprint.
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 200)))
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce after mom's new avatar = %d, %v; want 1", n, err)
	}
	if last := f.engine.runs[len(f.engine.runs)-1]; !slices.Equal(last, []string{avatarFileName(momID)}) {
		t.Fatalf("last engine run = %v, want only mom's avatar", last)
	}
	// Mom's picture removed: her row goes.
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", nil))
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 0 {
		t.Fatalf("RunOnce after mom's avatar was removed = %d, %v", n, err)
	}
	if rows := f.rows(t); len(rows) != 1 {
		t.Fatalf("avatar rows = %v, want only dad's", avatarStatuses(rows))
	} else if _, ok := rows[momID]; ok {
		t.Fatal("mom's row survived her avatar's removal")
	}
}

func TestAvatarWorkerRetriesAFailedAvatarAfterADay(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)))
	momID := f.id(t, "王秀兰")
	f.engine.results[avatarFileName(momID)] = ImageFaces{OK: false, Error: "cannot read image"}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 1 || f.rows(t)[momID].Status != "failed" {
		t.Fatalf("RunOnce = %d, %v, rows %v; want mom failed", n, err, avatarStatuses(f.rows(t)))
	}
	f.worker.now = func() time.Time { return pickerNow.Add(23 * time.Hour) }
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 0 {
		t.Fatalf("RunOnce 23 h later = %d, %v; want the failure left alone", n, err)
	}
	f.worker.now = func() time.Time { return pickerNow.Add(25 * time.Hour) }
	f.engine.results[avatarFileName(momID)] = ImageFaces{OK: true, Width: 132, Height: 132}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 1 || f.rows(t)[momID].Status != "noface" {
		t.Fatalf("RunOnce 25 h later = %d, %v, rows %v; want mom retried (noface)", n, err, avatarStatuses(f.rows(t)))
	}
}

func TestAvatarWorkerRetriesAFailedRunOneAvatarAtATime(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)),
		pickerContactItem(pickerUUID2, "王建国", "+86 139 0013 9000", avatarJPEG(t, 160)))
	momID, dadID := f.id(t, "王秀兰"), f.id(t, "王建国")
	f.engine.err = errors.New("rwc-vision: signal: killed")
	f.engine.results[avatarFileName(momID)] = ImageFaces{OK: true, Width: 132, Height: 132, Faces: []Detected{
		{Box: grouping.Box{X: 0.3, Y: 0.2, W: 0.5, H: 0.5}, Embedding: avatarVec(3)},
	}}
	// Dad's avatar makes the engine give no answer at all.
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	want := [][]string{{avatarFileName(momID), avatarFileName(dadID)}, {avatarFileName(momID)}, {avatarFileName(dadID)}}
	if len(f.engine.runs) != 3 || !slices.Equal(f.engine.runs[1], want[1]) || !slices.Equal(f.engine.runs[2], want[2]) {
		t.Fatalf("engine runs = %v, want %v", f.engine.runs, want)
	}
	rows := f.rows(t)
	if rows[momID].Status != "face" || rows[dadID].Status != "failed" {
		t.Fatalf("rows = %v, want mom face and dad failed", avatarStatuses(rows))
	}
}

func TestAvatarWorkerStoresNothingWhenCancelled(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)))
	f.engine.block = true
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if n, err := f.worker.RunOnce(ctx); !errors.Is(err, context.DeadlineExceeded) || n != 0 {
		t.Fatalf("RunOnce = %d, %v; want the context's error", n, err)
	}
	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("rows after a cancelled run = %v, want none", avatarStatuses(rows))
	}
	if left, _ := os.ReadDir(f.tmp); len(left) != 0 {
		t.Fatalf("temp files left behind: %d", len(left))
	}
}

func TestAvatarWorkerStopCancelsARunAndRunNeverStartsAgain(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)))
	f.engine.block = true
	returned := make(chan struct{})
	go func() {
		f.worker.Run(context.Background(), time.Hour, func() int { return 0 })
		close(returned)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for f.engine.runCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Run never reached the engine")
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.worker.Stop()
	// Stop waited for Run: the channel Run closes as it returns is closed.
	// (returned is closed a moment later, by the goroutine above.)
	f.worker.mu.Lock()
	done := f.worker.done
	f.worker.mu.Unlock()
	select {
	case <-done:
	default:
		t.Fatal("Stop returned before Run did")
	}
	<-returned
	f.worker.Run(context.Background(), time.Millisecond, func() int { return 0 }) // returns at once
	if n := f.engine.runCount(); n != 1 {
		t.Fatalf("engine runs = %d, want 1: Run must not start after Stop", n)
	}
	// A worker stopped before it ever ran (DeleteIndex while startFaces still
	// waits for the self-test) never runs either.
	fresh := NewAvatarWorker(f.idx, f.users, f.engine, "u1", f.tmp)
	fresh.Stop()
	ran := make(chan struct{})
	go func() {
		fresh.Run(context.Background(), time.Millisecond, func() int { return 0 })
		close(ran)
	}()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run after Stop is still running: it started a pass")
	}
	if n := f.engine.runCount(); n != 1 {
		t.Fatalf("engine runs = %d, want 1: a worker stopped before Run must never run", n)
	}
	var nilWorker *AvatarWorker
	nilWorker.Stop()
	nilWorker.Run(context.Background(), time.Millisecond, nil)
}

func TestAvatarWorkerWaitsForThePhotoBacklog(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)))
	var backlog atomic.Int64
	backlog.Store(120)
	ctx, cancel := context.WithCancel(context.Background())
	returned := make(chan struct{})
	go func() {
		f.worker.Run(ctx, 10*time.Millisecond, func() int { return int(backlog.Load()) })
		close(returned)
	}()
	time.Sleep(100 * time.Millisecond)
	if n := f.engine.runCount(); n != 0 {
		t.Fatalf("engine ran %d times while photos were waiting", n)
	}
	backlog.Store(0)
	deadline := time.Now().Add(5 * time.Second)
	for len(f.rows(t)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the avatar was never embedded once the backlog was empty")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-returned
}

func TestDeleteIndexStopsTheAvatarWorker(t *testing.T) {
	f := newAvatarFix(t)
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 90)))
	momID := f.id(t, "王秀兰")
	// A row from mom's older picture: the run below redoes her avatar, and the
	// delete must wipe the row.
	if err := f.idx.SaveAvatarFace(AvatarFace{ContactID: momID, Fingerprint: "an older picture", Pipeline: DefaultInfo.Pipeline(),
		Status: "face", Vec: avatarVec(2), AnalyzedAt: pickerNow.Add(-time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	f.engine.block = true
	runDone := func() chan struct{} { // closed once Run has returned
		f.worker.mu.Lock()
		defer f.worker.mu.Unlock()
		return f.worker.done
	}
	// D13 step 1: the avatar worker has stopped before the snapshot stops
	// (and so before the grouper stops and the index is wiped).
	svc := NewService(ServiceConfig{Index: f.idx, Owner: "u1", Info: DefaultInfo, Enabled: true,
		StateDir: t.TempDir(), Avatars: f.worker, StopSnapshot: func() {
			select {
			case <-runDone():
			default:
				t.Error("StopSnapshot ran before the avatar worker had stopped")
			}
		}})
	returned := make(chan struct{})
	go func() {
		f.worker.Run(context.Background(), time.Hour, func() int { return 0 })
		close(returned)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for f.engine.runCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Run never reached the engine")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := svc.DeleteIndex(context.Background()); err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}
	select {
	case <-runDone():
	default:
		t.Fatal("DeleteIndex returned while the avatar worker was still running")
	}
	<-returned
	if rows := f.rows(t); len(rows) != 0 {
		t.Fatalf("avatar rows after DeleteIndex = %v, want none", avatarStatuses(rows))
	}
}

func TestAvatarFaceRowsRoundTrip(t *testing.T) {
	f := newAvatarFix(t)
	v := make([]float32, EmbeddingDim)
	for i := range v {
		v[i] = float32(math.Sin(float64(i)))
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(norm))
	}
	if err := f.idx.SaveAvatarFace(AvatarFace{ContactID: 12, Fingerprint: "fp1", Pipeline: DefaultInfo.Pipeline(), Status: "face", Vec: v, AnalyzedAt: 100}); err != nil {
		t.Fatal(err)
	}
	if err := f.idx.SaveAvatarFace(AvatarFace{ContactID: 7, Fingerprint: "fp2", Pipeline: DefaultInfo.Pipeline(), Status: "noface", Vec: v, AnalyzedAt: 101}); err != nil {
		t.Fatal(err)
	}
	gen := f.idx.Gen()
	// Row 12 was a face and now failed. Like row 7's noface above, the save
	// carries a Vec, which only a "face" row may store.
	if err := f.idx.SaveAvatarFace(AvatarFace{ContactID: 12, Fingerprint: "fp3", Pipeline: "other|model|align", Status: "failed", Vec: v, AnalyzedAt: 102}); err != nil {
		t.Fatal(err)
	}
	if f.idx.Gen() == gen {
		t.Fatal("SaveAvatarFace did not move Gen")
	}
	all, err := f.idx.AvatarFaces()
	if err != nil || len(all) != 2 || all[0].ContactID != 7 || all[1].ContactID != 12 {
		t.Fatalf("AvatarFaces = %d rows, %v; want rows 7 and 12 by contact id", len(all), err)
	}
	if all[0].Vec != nil || all[1].Vec != nil || all[1].Status != "failed" || all[1].Fingerprint != "fp3" ||
		all[1].Pipeline != "other|model|align" || all[1].AnalyzedAt != 102 {
		t.Fatalf("rows: %s %q %v, %s %q %v; want noface and failed (fp3, 102), neither with an embedding",
			all[0].Status, all[0].Fingerprint, all[0].Vec != nil, all[1].Status, all[1].Fingerprint, all[1].Vec != nil)
	}
	// AvatarFaces decodes "face" rows only, so read the column itself.
	stored := func() int {
		t.Helper()
		var n int
		if err := f.idx.DB().QueryRow(`SELECT count(*) FROM avatar_faces WHERE embedding IS NOT NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := stored(); n != 0 {
		t.Fatalf("%d noface or failed rows store an embedding, want 0: the column is for status face only", n)
	}
	if err := f.idx.SaveAvatarFace(AvatarFace{ContactID: 12, Fingerprint: "fp4", Pipeline: DefaultInfo.Pipeline(), Status: "face", Vec: v, AnalyzedAt: 103}); err != nil {
		t.Fatal(err)
	}
	if n := stored(); n != 1 {
		t.Fatalf("%d rows store an embedding after row 12 became a face again, want 1", n)
	}
	all, _ = f.idx.AvatarFaces()
	if c := avatarCos(all[1].Vec, v); c < 0.9999 {
		t.Fatalf("embedding round trip cos = %v, want ≥ 0.9999 (half precision)", c)
	}
	if err := f.idx.ForgetAvatars(map[int64]bool{12: true}); err != nil {
		t.Fatal(err)
	}
	if all, _ := f.idx.AvatarFaces(); len(all) != 1 || all[0].ContactID != 12 {
		t.Fatalf("after ForgetAvatars: %d rows, want only 12", len(all))
	}
}

// suggestVec is a unit vector with weight √w on each basis vector i of w
// (the weights sum to 1), as the contract's exact basis builder (§13.1).
func suggestVec(w map[int]float64) []float32 {
	v := make([]float32, EmbeddingDim)
	for i, x := range w {
		v[i] = float32(math.Sqrt(x))
	}
	return v
}

// Person A is in the four oldest of seven photos and person B in the other
// three, one face each: 0.8 of the person's direction and 0.2 of the photo's
// own, so A's faces have cosine 0.8 with each other and 0 with B's. A
// contact avatar of weight w on A's direction scores √w·√0.8 for A.
func TestDetailSuggestsContactsWhoseAvatarLooksLikeThePerson(t *testing.T) {
	f := newAvatarFix(t)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	home := func() *time.Location { return shanghai }
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("3b9e6c2a-1f4d-4e8b-a7c5-%012d", i)
		taken := time.Date(2026, 9, 1+i, 10, 0, 0, 0, time.UTC)
		if err := f.db.CreatePhoto(&model.Photo{ID: id, Filename: fmt.Sprintf("IMG_%04d.HEIC", 4100+i), MimeType: "image/heic",
			Size: 2_048_000, Checksum: id, DeviceID: "dev-iphone-15", TakenAt: &taken}); err != nil {
			t.Fatal(err)
		}
		person := 0
		if i >= 4 {
			person = 1
		}
		r := ImageFaces{OK: true, Width: 810, Height: 1080, Faces: []Detected{{
			Box: grouping.Box{X: 0.3, Y: 0.25, W: 0.2, H: 0.15}, Confidence: 0.99, Quality: 0.82, Norm: 21.5,
			Embedding: suggestVec(map[int]float64{person: 0.8, 100 + i: 0.2}),
		}}}
		if _, err := f.idx.SaveFaces(id, DefaultInfo.Pipeline(), ModelAuraFaceV1, r, pickerNow); err != nil {
			t.Fatal(err)
		}
	}
	g := NewGrouper(GrouperConfig{Index: f.idx, Library: f.db, Pins: UsersPins{Users: f.users}, Owner: "u1",
		Params: grouping.ParamsAuraFaceV1, Space: ModelAuraFaceV1, Home: home, Workers: 1})
	if _, err := g.Recluster(context.Background()); err != nil {
		t.Fatalf("Recluster: %v", err)
	}
	keyA, _, _ := g.ScoreVec(suggestVec(map[int]float64{0: 1}))
	keyB, _, _ := g.ScoreVec(suggestVec(map[int]float64{1: 1}))
	if keyA == "" || keyB == "" || keyA == keyB {
		t.Fatalf("identity keys %q and %q, want two groups", keyA, keyB)
	}
	svc := NewService(ServiceConfig{Index: f.idx, Library: f.db, Owner: "u1", Home: home, Info: DefaultInfo,
		Enabled: true, StateDir: t.TempDir(), Grouper: g, Users: f.users})

	// Saved in this order, so the contact ids (1 to 6) are not the score
	// order: a list left in id order (AvatarFaces' order) shows 刘洋 before
	// 韩梅梅 and 张伟.
	f.save(t,
		pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", avatarJPEG(t, 40)),
		pickerContactItem(pickerUUID2, "王建国", "+86 139 0013 9000", avatarJPEG(t, 80)),
		pickerContactItem(pickerUUID3, "李雷", "+86 137 0013 7000", avatarJPEG(t, 120)),
		pickerContactItem(pickerUUID6, "刘洋", "+86 134 0013 4000", avatarJPEG(t, 240)),
		pickerContactItem(pickerUUID5, "张伟", "+86 135 0013 5000", avatarJPEG(t, 200)),
		pickerContactItem(pickerUUID4, "韩梅梅", "+86 136 0013 6000", avatarJPEG(t, 160)))
	vecs := map[string][]float32{
		"王秀兰": suggestVec(map[int]float64{0: 0.7, 300: 0.3}),           // A 0.75
		"韩梅梅": suggestVec(map[int]float64{0: 0.5, 301: 0.5}),           // A 0.63
		"张伟":  suggestVec(map[int]float64{0: 0.38, 302: 0.62}),         // A 0.55
		"刘洋":  suggestVec(map[int]float64{0: 0.32, 303: 0.68}),         // A 0.51
		"王建国": suggestVec(map[int]float64{1: 0.2, 304: 0.8}),           // B 0.40 < AvatarLink 0.45, A 0: margin 0.40
		"李雷":  suggestVec(map[int]float64{0: 0.45, 1: 0.45, 305: 0.1}), // A 0.60 = B 0.60: no margin
	}
	ref := map[string]string{}
	for name, v := range vecs {
		id := f.id(t, name)
		ref[name] = strconv.FormatInt(id, 10)
		if err := f.idx.SaveAvatarFace(AvatarFace{ContactID: id, Fingerprint: "fp-" + ref[name],
			Pipeline: DefaultInfo.Pipeline(), Status: "face", Vec: v, AnalyzedAt: pickerNow.Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	names := func(key string) []string {
		t.Helper()
		d, err := svc.Detail("u1", key)
		if err != nil {
			t.Fatalf("Detail(%s): %v", key, err)
		}
		if d.Suggestions == nil {
			t.Fatalf("Detail(%s).Suggestions is nil, want a list", key)
		}
		out := []string{}
		for _, s := range d.Suggestions {
			if s.Kind != "phone_contact" || s.Ref != ref[s.Name] {
				t.Fatalf("suggestion %+v, want phone_contact %s", s, ref[s.Name])
			}
			out = append(out, s.Name)
		}
		return out
	}

	// The three best for A, best first; none for B.
	if got := names(keyA); !slices.Equal(got, []string{"王秀兰", "韩梅梅", "张伟"}) {
		t.Fatalf("A's suggestions = %v, want 王秀兰 韩梅梅 张伟", got)
	}
	// 王建国 points at B with a wide margin, but under AvatarLink.
	if got := names(keyB); len(got) != 0 {
		t.Fatalf("B's suggestions = %v, want none", got)
	}
	// A contact linked to anyone (here B) is never suggested.
	if _, err := svc.Link("u1", keyB, LinkRef{Kind: "phone_contact", Ref: ref["韩梅梅"]}); err != nil {
		t.Fatalf("Link(B, 韩梅梅): %v", err)
	}
	if got := names(keyA); !slices.Equal(got, []string{"王秀兰", "张伟", "刘洋"}) {
		t.Fatalf("A's suggestions after 韩梅梅 was linked to B = %v, want 王秀兰 张伟 刘洋", got)
	}
	// A person with a phone contact already gets none.
	if _, err := svc.Link("u1", keyA, LinkRef{Kind: "phone_contact", Ref: ref["王建国"]}); err != nil {
		t.Fatalf("Link(A, 王建国): %v", err)
	}
	if got := names(keyA); len(got) != 0 {
		t.Fatalf("A's suggestions once linked = %v, want none", got)
	}
}

// A run sends at most 20 avatars (avatarBatch) to the engine: a phone with 21
// pictured contacts takes two passes, and the second sends only the avatar
// the first left out.
func TestAvatarWorkerSendsAtMostTwentyAvatarsARun(t *testing.T) {
	f := newAvatarFix(t)
	names := []string{"王芳", "李娜", "张敏", "刘洋", "陈静", "杨帆", "赵磊", "黄丽", "周杰", "吴婷", "徐亮",
		"孙悦", "马超", "朱琳", "胡斌", "郭峰", "何欣", "高翔", "林涛", "罗佳", "郑爽"}
	for i, name := range names {
		uuid := fmt.Sprintf("5E7A9C1B-3D5F-4B8A-9C2E-%012X", 0x4A6C8E0B2D40+i)
		f.save(t, pickerContactItem(uuid, name, fmt.Sprintf("+86 139 1000 %04d", 2000+i), avatarJPEG(t, uint8(30+10*i))))
	}
	avatars, err := f.users.ContactAvatars("u1")
	if err != nil || len(avatars) != 21 {
		t.Fatalf("ContactAvatars = %d, %v; want 21", len(avatars), err)
	}
	for _, c := range avatars {
		f.engine.results[avatarFileName(c.ID)] = ImageFaces{OK: true, Width: 132, Height: 132}
	}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 20 {
		t.Fatalf("first RunOnce = %d, %v; want 20", n, err)
	}
	if len(f.engine.runs) != 1 || len(f.engine.runs[0]) != 20 {
		t.Fatalf("engine runs = %v, want one run of 20 files", f.engine.runs)
	}
	sent := map[string]bool{}
	for _, name := range f.engine.runs[0] {
		sent[name] = true
	}
	var rest []string
	for _, c := range avatars {
		if !sent[avatarFileName(c.ID)] {
			rest = append(rest, avatarFileName(c.ID))
		}
	}
	if len(rest) != 1 {
		t.Fatalf("the first run sent %d different avatars, want 20 of the 21", 21-len(rest))
	}
	if n, err := f.worker.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("second RunOnce = %d, %v; want 1", n, err)
	}
	if len(f.engine.runs) != 2 || !slices.Equal(f.engine.runs[1], rest) {
		t.Fatalf("engine runs after the first = %v, want one run of %s alone", f.engine.runs[1:], rest[0])
	}
	if rows := f.rows(t); len(rows) != 21 {
		t.Fatalf("avatar rows = %d, want 21", len(rows))
	}
}
