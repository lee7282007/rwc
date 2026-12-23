package library

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/vision"
)

// Photos are read from the original, videos from the preview frame, newest
// first; the text becomes searchable.
func TestOCRWorkerReadsPhotosAndVideos(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	now := time.Date(2026, 9, 20, 10, 0, 0, 0, time.Local)
	lib.add("old", "image/jpeg", now.AddDate(-1, 0, 0), nil, nil)
	lib.add("clip", "video/mp4", now, nil, nil)
	files := newFakeFiles(t)
	files.addPreview(t, "clip")
	an := &fakeAnalyzer{findings: map[string]vision.Findings{
		"old.jpg":  {OK: true, Text: []string{"清水寺", "拝観券 大人 400円"}, Labels: []vision.Label{{ID: "temple", Confidence: 0.8}}},
		"clip.jpg": {OK: true, Text: []string{"产品发布会"}},
	}}
	w := NewOCRWorker(x, lib, files, an)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	batch := an.calls[0]
	if len(batch) != 2 || !strings.HasSuffix(batch[0], filepath.Join("thumbnails", "preview", "clip.jpg")) ||
		!strings.HasSuffix(batch[1], filepath.Join("originals", "old.jpg")) {
		t.Fatalf("batch = %v, want the video's preview then the photo's original", batch)
	}
	a, ok, err := x.Analysis("old")
	if err != nil || !ok || a.Text != "清水寺\n拝観券 大人 400円" || a.Source != "original" || a.Labels[0].ID != "temple" {
		t.Fatalf("Analysis(old) = %+v, %v, %v", a, ok, err)
	}
	if a, _, _ := x.Analysis("clip"); a.Source != "preview" {
		t.Fatalf("video source = %q, want preview", a.Source)
	}
	for kw, want := range map[string]string{"清水寺": "old", "temple": "old", "发布会": "clip"} {
		ids, err := x.SearchText(kw)
		if err != nil || len(ids) != 1 || !ids[want] {
			t.Fatalf("SearchText(%q) = %v, %v; want %s", kw, ids, err, want)
		}
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 || len(an.calls) != 1 {
		t.Fatalf("second RunOnce read %d more with %d calls; want nothing left", n, len(an.calls))
	}
}

// Each failure is charged; after three, spread over hours, the photo is
// given up on until the node restarts and resets the failed ones.
func TestOCRWorkerCountsMissingOriginalsAndGivesUpAfterThreeFailuresUntilReset(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("gone", "image/jpeg", time.Now(), nil, nil)
	lib.add("bad", "image/jpeg", time.Now().Add(-time.Hour), nil, nil)
	files := newFakeFiles(t)
	files.missing["gone"] = true
	w := NewOCRWorker(x, lib, files, &fakeAnalyzer{findings: map[string]vision.Findings{"bad.jpg": {OK: false, Error: "cannot read image"}}})
	clock := time.Now()
	w.now = func() time.Time { return clock }
	for i := 0; i < 3; i++ {
		if n, err := w.RunOnce(context.Background()); err != nil || n != 2 {
			t.Fatalf("RunOnce #%d = %d, %v; want both charged", i+1, n, err)
		}
		clock = clock.Add(61 * time.Minute)
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 {
		t.Fatalf("RunOnce after three failures read %d, want 0", n)
	}
	if done, failed, _ := x.AnalysisCounts(); done != 0 || failed != 2 {
		t.Fatalf("AnalysisCounts = %d done, %d failed; want 0, 2", done, failed)
	}
	if err := x.ResetFailedAnalysis(); err != nil {
		t.Fatal(err)
	}
	if _, failed, _ := x.AnalysisCounts(); failed != 0 {
		t.Fatalf("failed after reset = %d, want 0", failed)
	}
	if n, _ := w.RunOnce(context.Background()); n != 2 {
		t.Fatalf("RunOnce after reset = %d, want both tried again", n)
	}
}

func TestOCRWorkerWaitsForStorage(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("p", "image/jpeg", time.Now(), nil, nil)
	files := newFakeFiles(t)
	files.unavailable = true
	an := &fakeAnalyzer{}
	if _, err := NewOCRWorker(x, lib, files, an).RunOnce(context.Background()); !errors.Is(err, ErrStorageUnavailable) || len(an.calls) != 0 {
		t.Fatalf("RunOnce = %v with %d calls; want ErrStorageUnavailable and no reading", err, len(an.calls))
	}
}

// A recognizer that fails on every run, even one file at a time, is broken
// itself: no photo is charged, and RunOnce returns the error so Run logs it
// and waits instead of using up the library's attempts.
func TestOCRWorkerChargesNobodyWhenTheRecognizerIsBroken(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/jpeg", time.Now(), nil, nil)
	lib.add("p2", "image/jpeg", time.Now().Add(-time.Hour), nil, nil)
	files := newFakeFiles(t)
	an := &fakeAnalyzer{err: errors.New("rwc-vision: exit status 1: boom")}
	w := NewOCRWorker(x, lib, files, an)
	n, err := w.RunOnce(context.Background())
	if err == nil || errors.Is(err, ErrStorageUnavailable) || n != 0 {
		t.Fatalf("RunOnce = %d, %v; want 0 and the recognizer's error", n, err)
	}
	if got := charged(t, x); got != 0 {
		t.Fatalf("%d photos charged; a broken recognizer must charge nobody", got)
	}
	if len(an.calls) != 3 {
		t.Fatalf("recognizer ran %d times, want 3 (the batch, then each file alone): %v", len(an.calls), an.calls)
	}
}

// When a batch run fails, each file is tried on its own: the good ones are
// read, and only the file whose own run fails, or that it cannot read, is
// charged.
func TestOCRWorkerRetriesEachFileAloneWhenABatchRunFails(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	now := time.Now()
	lib.add("good", "image/jpeg", now, nil, nil)
	lib.add("crash", "image/jpeg", now.Add(-time.Hour), nil, nil)
	lib.add("unreadable", "image/jpeg", now.Add(-2*time.Hour), nil, nil)
	an := &fakeAnalyzer{
		findings: map[string]vision.Findings{
			"good.jpg":       {OK: true, Text: []string{"收据"}},
			"unreadable.jpg": {OK: false, Error: "cannot read image"},
		},
		crash: map[string]bool{"crash.jpg": true},
	}
	w := NewOCRWorker(x, lib, newFakeFiles(t), an)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 3 {
		t.Fatalf("RunOnce = %d, %v; want 3, nil", n, err)
	}
	if len(an.calls) != 4 {
		t.Fatalf("recognizer ran %d times, want 4 (the batch, then each file alone): %v", len(an.calls), an.calls)
	}
	if a, ok, _ := x.Analysis("good"); !ok || a.Text != "收据" {
		t.Fatalf("good = %+v, %v; want it read", a, ok)
	}
	for id, want := range map[string]int{"good": 0, "crash": 1, "unreadable": 1} {
		if got := attempts(t, x, id); got != want {
			t.Errorf("%s charged %d attempts, want %d", id, got, want)
		}
	}
}

// Unplugging the drive while the node runs leaves Available() true, but the
// originals folder is gone: nothing is read and nothing charged.
func TestOCRWorkerWaitsWhenTheDriveIsUnpluggedAtRuntime(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("p", "image/jpeg", time.Now(), nil, nil)
	files := newFakeFiles(t)
	files.unplug(t)
	an := &fakeAnalyzer{defaultOK: true}
	if _, err := NewOCRWorker(x, lib, files, an).RunOnce(context.Background()); !errors.Is(err, ErrStorageUnavailable) || len(an.calls) != 0 {
		t.Fatalf("RunOnce = %v with %d calls; want ErrStorageUnavailable and no reading", err, len(an.calls))
	}
	if _, failed, _ := x.AnalysisCounts(); failed != 0 || charged(t, x) != 0 {
		t.Fatalf("failed = %d, charged = %d; an unplugged drive must charge nobody", failed, charged(t, x))
	}
}

// The drive going away in the middle of a batch stops the pass without
// charging anything further.
func TestOCRWorkerStopsWhenTheDriveGoesMidBatch(t *testing.T) {
	newLib := func() *fakeLibrary {
		lib := &fakeLibrary{}
		lib.add("p1", "image/jpeg", time.Now(), nil, nil)
		lib.add("p2", "image/jpeg", time.Now().Add(-time.Hour), nil, nil)
		return lib
	}
	t.Run("while the recognizer runs", func(t *testing.T) {
		x := testIndex(t)
		files := newFakeFiles(t)
		an := &fakeAnalyzer{defaultOK: true, hook: func(context.Context, []string) error {
			files.unplug(t)
			return errors.New("rwc-vision: exit status 1: cannot read")
		}}
		n, err := NewOCRWorker(x, newLib(), files, an).RunOnce(context.Background())
		if !errors.Is(err, ErrStorageUnavailable) || n != 0 {
			t.Fatalf("RunOnce = %d, %v; want 0, ErrStorageUnavailable", n, err)
		}
		if got := charged(t, x); got != 0 {
			t.Fatalf("%d photos charged after the drive went away", got)
		}
		if len(an.calls) != 1 {
			t.Fatalf("recognizer ran %d times, want 1 (no retry once the drive is gone)", len(an.calls))
		}
	})
	t.Run("while originals are looked up", func(t *testing.T) {
		x := testIndex(t)
		files := newFakeFiles(t)
		lookups := 0
		files.onLookup = func() {
			if lookups++; lookups == 2 {
				files.unplug(t)
			}
		}
		an := &fakeAnalyzer{defaultOK: true}
		n, err := NewOCRWorker(x, newLib(), files, an).RunOnce(context.Background())
		if !errors.Is(err, ErrStorageUnavailable) || n != 0 {
			t.Fatalf("RunOnce = %d, %v; want 0, ErrStorageUnavailable", n, err)
		}
		if got := charged(t, x); got != 0 || len(an.calls) != 0 {
			t.Fatalf("%d photos charged, %d recognizer runs; want none after the drive went away", got, len(an.calls))
		}
	})
}

// Run reads the whole library batch after batch and returns promptly when
// cancelled; with the drive gone it neither reads nor charges anything, and
// still returns on cancel.
func TestOCRWorkerRun(t *testing.T) {
	run := func(t *testing.T, w *OCRWorker, until func() bool) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { w.Run(ctx, 5*time.Millisecond); close(done) }()
		deadline := time.Now().Add(5 * time.Second)
		for !until() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not return after cancel")
		}
	}
	newLib := func() *fakeLibrary {
		lib := &fakeLibrary{}
		now := time.Now()
		for i := 0; i < 120; i++ {
			lib.add(fmt.Sprintf("p%03d", i), "image/jpeg", now.Add(-time.Duration(i)*time.Minute), nil, nil)
		}
		return lib
	}
	t.Run("reads every photo", func(t *testing.T) {
		x := testIndex(t)
		an := &fakeAnalyzer{defaultOK: true}
		run(t, NewOCRWorker(x, newLib(), newFakeFiles(t), an), func() bool {
			done, _, _ := x.AnalysisCounts()
			return done == 120
		})
		if done, failed, _ := x.AnalysisCounts(); done != 120 || failed != 0 || len(an.calls) != 3 {
			t.Fatalf("done %d, failed %d in %d runs; want 120, 0 in 3", done, failed, len(an.calls))
		}
	})
	t.Run("drive gone", func(t *testing.T) {
		x := testIndex(t)
		files := newFakeFiles(t)
		files.unplug(t)
		an := &fakeAnalyzer{defaultOK: true}
		start := time.Now()
		run(t, NewOCRWorker(x, newLib(), files, an), func() bool { return time.Since(start) > 100*time.Millisecond })
		if len(an.calls) != 0 || charged(t, x) != 0 {
			t.Fatalf("%d recognizer runs, %d photos charged with the drive gone; want none", len(an.calls), charged(t, x))
		}
	})
}

// A video is read from its 1080 preview, which the thumbnail worker makes
// later. A video backed up within the last day waits for it, uncharged; an
// older one whose preview is still missing is charged, so it cannot stay
// pending forever.
func TestOCRWorkerWaitsADayForAVideosPreview(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.Local) // far from the real clock on purpose
	lib.add("fresh", "video/mp4", clock, nil, nil).CreatedAt = clock.Add(-23 * time.Hour)
	lib.add("stale", "video/mp4", clock.Add(-time.Minute), nil, nil).CreatedAt = clock.Add(-25 * time.Hour)
	files := newFakeFiles(t)
	an := &fakeAnalyzer{findings: map[string]vision.Findings{"fresh.jpg": {OK: true, Text: []string{"字幕"}}}}
	w := NewOCRWorker(x, lib, files, an)
	w.now = func() time.Time { return clock }
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 || len(an.calls) != 0 {
		t.Fatalf("RunOnce without previews = %d, %v, %d runs; want only the stale video counted", n, err, len(an.calls))
	}
	if got := attempts(t, x, "fresh"); got != 0 {
		t.Fatalf("fresh video charged %d attempts while its preview is still coming", got)
	}
	if got, why := attempts(t, x, "stale"), reason(t, x, "stale"); got != 1 || why != "预览图不存在" {
		t.Fatalf("stale video = %d attempts, reason %q; want 1, 预览图不存在", got, why)
	}
	files.addPreview(t, "fresh")
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce with the preview = %d, %v; want 1", n, err)
	}
	if a, ok, _ := x.Analysis("fresh"); !ok || a.Text != "字幕" {
		t.Fatalf("fresh = %+v, %v; want it read from the preview", a, ok)
	}
}

// A missing preview while the drive goes away is the drive, not the video:
// nothing is charged.
func TestOCRWorkerDoesNotChargeAMissingPreviewWhenTheDriveGoes(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("stale", "video/mp4", time.Now(), nil, nil).CreatedAt = time.Now().AddDate(0, 0, -7)
	files := newFakeFiles(t)
	files.onLookup = func() { files.unplug(t) }
	n, err := NewOCRWorker(x, lib, files, &fakeAnalyzer{defaultOK: true}).RunOnce(context.Background())
	if !errors.Is(err, ErrStorageUnavailable) || n != 0 || charged(t, x) != 0 {
		t.Fatalf("RunOnce = %d, %v with %d charged; want 0, ErrStorageUnavailable, none", n, err, charged(t, x))
	}
}

// A batch of one file whose run fails is that file's own failure: it is
// charged, cools down and is given up on after three attempts.
func TestOCRWorkerChargesALoneFileThatCrashesTheRecognizer(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("lone", "image/jpeg", time.Now(), nil, nil)
	an := &fakeAnalyzer{crash: map[string]bool{"lone.jpg": true}}
	w := NewOCRWorker(x, lib, newFakeFiles(t), an)
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.Local)
	w.now = func() time.Time { return clock }
	for i := 1; i <= 3; i++ {
		if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
			t.Fatalf("RunOnce #%d = %d, %v; want the lone file charged", i, n, err)
		}
		if got := attempts(t, x, "lone"); got != i {
			t.Fatalf("attempts after run #%d = %d", i, got)
		}
		clock = clock.Add(61 * time.Minute)
	}
	if n, _ := w.RunOnce(context.Background()); n != 0 || len(an.calls) != 3 {
		t.Fatalf("RunOnce after three failures = %d with %d runs; want it given up", n, len(an.calls))
	}
	if _, failed, _ := x.AnalysisCounts(); failed != 1 || !strings.Contains(reason(t, x, "lone"), "segmentation fault") {
		t.Fatalf("failed = %d, reason %q", failed, reason(t, x, "lone"))
	}
}

// After a batch run fails, each one-file retry has its own short deadline,
// while the batch run keeps the long one.
func TestOCRWorkerGivesEachOneFileRetryAShortDeadline(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("good", "image/jpeg", time.Now(), nil, nil)
	lib.add("hangs", "image/jpeg", time.Now().Add(-time.Hour), nil, nil)
	var batchLeft time.Duration
	an := &fakeAnalyzer{defaultOK: true, hook: func(ctx context.Context, paths []string) error {
		if len(paths) > 1 {
			if d, ok := ctx.Deadline(); ok {
				batchLeft = time.Until(d)
			}
			return errors.New("rwc-vision: signal: killed")
		}
		if filepath.Base(paths[0]) == "hangs.jpg" {
			return untilDeadline(ctx)
		}
		return nil
	}}
	w := NewOCRWorker(x, lib, newFakeFiles(t), an)
	w.retryTimeout = 20 * time.Millisecond
	start := time.Now()
	n, err := w.RunOnce(context.Background())
	took := time.Since(start)
	if err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v; want 2, nil", n, err)
	}
	if took > 500*time.Millisecond {
		t.Fatalf("RunOnce took %v; the one-file retry should stop at its own deadline", took)
	}
	if batchLeft < 29*time.Minute {
		t.Fatalf("batch run had %v left; want the 30-minute deadline", batchLeft)
	}
	if _, ok, _ := x.Analysis("good"); !ok {
		t.Fatal("good was not read")
	}
	if got, why := attempts(t, x, "hangs"), reason(t, x, "hangs"); got != 1 || !strings.Contains(why, "deadline exceeded") {
		t.Fatalf("hangs = %d attempts, reason %q; want 1, deadline exceeded", got, why)
	}
}

// A cancelled context surfaces as an error from RunOnce but must not count as
// a failed attempt: the run was aborted, not a bad read.
func TestOCRWorkerCancelledContextDoesNotCountAsFailure(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/jpeg", time.Now(), nil, nil)
	files := newFakeFiles(t)
	an := &fakeAnalyzer{err: errors.New("boom")}
	w := NewOCRWorker(x, lib, files, an)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := w.RunOnce(ctx); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce with a cancelled context = %d, %v; want 0, context.Canceled", n, err)
	}
	if done, failed, _ := x.AnalysisCounts(); done != 0 || failed != 0 {
		t.Fatalf("AnalysisCounts = %d done, %d failed; want 0, 0", done, failed)
	}
}

// A photo deleted from the library drops out of the index.
func TestOCRWorkerForgetsDeletedPhotos(t *testing.T) {
	x := testIndex(t)
	if err := x.SaveAnalysis("deleted", Analysis{Text: "发票", Source: "original"}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewOCRWorker(x, &fakeLibrary{}, newFakeFiles(t), &fakeAnalyzer{}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := x.Analysis("deleted"); ok {
		t.Fatal("a deleted photo's analysis was kept")
	}
	if ids, _ := x.SearchText("发票"); len(ids) != 0 {
		t.Fatalf("SearchText still finds a deleted photo: %v", ids)
	}
}

// A photo that failed is not tried again for an hour, so a bad spell cannot
// use up its three attempts within seconds.
func TestOCRWorkerWaitsAnHourBeforeRetryingAFailure(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("bad", "image/jpeg", time.Now(), nil, nil)
	an := &fakeAnalyzer{findings: map[string]vision.Findings{"bad.jpg": {OK: false, Error: "cannot read image"}}}
	w := NewOCRWorker(x, lib, newFakeFiles(t), an)
	clock := time.Date(2030, 1, 2, 10, 0, 0, 0, time.Local) // far from the real clock on purpose
	w.now = func() time.Time { return clock }
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("first RunOnce = %d, %v; want the failure counted", n, err)
	}
	clock = clock.Add(59 * time.Minute)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 0 || len(an.calls) != 1 {
		t.Fatalf("RunOnce 59 minutes later = %d, %v with %d runs; want no retry yet", n, err, len(an.calls))
	}
	clock = clock.Add(2 * time.Minute)
	if n, err := w.RunOnce(context.Background()); err != nil || n != 1 || len(an.calls) != 2 {
		t.Fatalf("RunOnce 61 minutes later = %d, %v with %d runs; want the retry", n, err, len(an.calls))
	}
	if got := attempts(t, x, "bad"); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
}

// untilDeadline blocks a helper run until its context ends, or fails it after
// a second: a run that nothing stops.
func untilDeadline(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return errors.New("helper run had no deadline")
	}
}

// Each recognizer run has a deadline; runs that overrun it fail as a whole,
// so (as with any recognizer that fails on every file) nobody is charged.
func TestOCRWorkerGivesEachRecognizerRunADeadline(t *testing.T) {
	x := testIndex(t)
	lib := &fakeLibrary{}
	lib.add("p1", "image/jpeg", time.Now(), nil, nil)
	lib.add("p2", "image/jpeg", time.Now().Add(-time.Hour), nil, nil)
	an := &fakeAnalyzer{hook: func(ctx context.Context, _ []string) error { return untilDeadline(ctx) }}
	w := NewOCRWorker(x, lib, newFakeFiles(t), an)
	w.runTimeout = 20 * time.Millisecond
	w.retryTimeout = 20 * time.Millisecond
	start := time.Now()
	n, err := w.RunOnce(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || n != 0 {
		t.Fatalf("RunOnce = %d, %v; want 0 and the deadline error", n, err)
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("RunOnce took %v; each run should stop at its deadline", took)
	}
	if got := charged(t, x); got != 0 {
		t.Fatalf("%d photos charged for runs that timed out", got)
	}
}
