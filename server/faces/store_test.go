package faces

import (
	"database/sql"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/vision"
)

// pipelineNow is the pipeline the store tests save under.
var pipelineNow = DefaultInfo.Pipeline()

// faceAt is a detected face at box with emb (nil: none), as the engine reports it.
func faceAt(box grouping.Box, emb []float32) Detected {
	d := Detected{Box: box, Confidence: 0.99, Quality: 0.52, Roll: -3.1, Yaw: 8.4, Pitch: -2, Norm: 20.1, Embedding: emb}
	if emb != nil {
		d.Landmarks = [][2]float64{{0.44, 0.27}, {0.5, 0.27}, {0.47, 0.31}, {0.45, 0.34}, {0.49, 0.34}}
	}
	return d
}

// mustSaveFaces saves faces for photoID read from a 1080x810 preview.
func mustSaveFaces(t *testing.T, x *Index, photoID string, faces ...Detected) []int64 {
	t.Helper()
	ids, err := x.SaveFaces(photoID, pipelineNow, ModelAuraFaceV1, ImageFaces{OK: true, Width: 1080, Height: 810, Faces: faces}, time.Unix(1_790_000_000, 0))
	if err != nil {
		t.Fatalf("SaveFaces(%s): %v", photoID, err)
	}
	return ids
}

// storedFaceRow is one faces row as stored.
type storedFaceRow struct {
	photoID   string
	box       grouping.Box
	landmarks string
	widthPx   float64
	space     string
	embedding []byte
}

func readStoredFace(t *testing.T, x *Index, id int64) (storedFaceRow, bool) {
	t.Helper()
	var r storedFaceRow
	err := x.DB().QueryRow(`SELECT photo_id, x, y, w, h, landmarks, width_px, space, embedding FROM faces WHERE face_id = ?`, id).
		Scan(&r.photoID, &r.box.X, &r.box.Y, &r.box.W, &r.box.H, &r.landmarks, &r.widthPx, &r.space, &r.embedding)
	if err == sql.ErrNoRows {
		return r, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, true
}

// analysisRow is a photo's face_analysis row; front is -1 for NULL.
type analysisRow struct {
	status, pipeline, reason string
	faces, attempts          int
	at                       int64
	front                    int
}

// analysisOf reads a photo's face_analysis row; false when it has none.
func analysisOf(t *testing.T, x *Index, photoID string) (analysisRow, bool) {
	t.Helper()
	var a analysisRow
	var front sql.NullInt64
	err := x.DB().QueryRow(`SELECT status, pipeline, face_count, attempts, reason, analyzed_at, front_camera FROM face_analysis WHERE photo_id = ?`, photoID).
		Scan(&a.status, &a.pipeline, &a.faces, &a.attempts, &a.reason, &a.at, &front)
	if err == sql.ErrNoRows {
		return a, false
	}
	if err != nil {
		t.Fatal(err)
	}
	a.front = -1
	if front.Valid {
		a.front = int(front.Int64)
	}
	return a, true
}

// metaOf is a face_meta value, "" when absent.
func metaOf(t *testing.T, x *Index, key string) string {
	t.Helper()
	v, err := x.Meta(key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSaveFacesReplacesThePhotosFacesAndTheirAssignments(t *testing.T) {
	x := openTestFaceIndex(t)
	first := mustSaveFaces(t, x, "p1", faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, vecOf(1)), faceAt(grouping.Box{X: 0.1, Y: 0.5, W: 0.05, H: 0.07}, nil))
	other := mustSaveFaces(t, x, "p2", faceAt(grouping.Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}, vecOf(2)))
	for _, id := range append(append([]int64{}, first...), other...) {
		if _, err := x.DB().Exec(`INSERT INTO face_assign (face_id, cluster_id, ident, how) VALUES (?, ?, 'g-7', 'core')`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	gen := x.Gen()
	again, err := x.SaveFaces("p1", pipelineNow, ModelAuraFaceV1,
		ImageFaces{OK: true, Width: 1080, Height: 1440, Faces: []Detected{faceAt(grouping.Box{X: 0.42, Y: 0.23, W: 0.12, H: 0.16}, vecOf(3))}},
		time.Unix(1_790_003_600, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 || again[0] <= other[0] {
		t.Fatalf("new ids = %v; want one id above every earlier one (%v, %v)", again, first, other)
	}
	for _, id := range first {
		if _, ok := readStoredFace(t, x, id); ok {
			t.Errorf("face %d of the earlier detection is still stored", id)
		}
		var n int
		if err := x.DB().QueryRow(`SELECT count(*) FROM face_assign WHERE face_id = ?`, id).Scan(&n); err != nil || n != 0 {
			t.Errorf("face %d still has %d assignment rows (%v)", id, n, err)
		}
	}
	if _, ok := readStoredFace(t, x, other[0]); !ok || faceRowCount(t, x.DB(), "face_assign") != 1 {
		t.Fatal("another photo's face or its assignment went too")
	}
	a, ok := analysisOf(t, x, "p1")
	if !ok || a.status != "done" || a.pipeline != pipelineNow || a.faces != 1 || a.at != 1_790_003_600 || a.attempts != 0 || a.reason != "" {
		t.Fatalf("analysis = %+v, %v", a, ok)
	}
	var w, h int
	if err := x.DB().QueryRow(`SELECT width, height FROM face_analysis WHERE photo_id = 'p1'`).Scan(&w, &h); err != nil || w != 1080 || h != 1440 {
		t.Fatalf("analysis size = %dx%d, %v; want 1080x1440", w, h, err)
	}
	if x.Gen() == gen {
		t.Fatal("Gen did not move")
	}
}

// Vision reports boxes that reach past the frame; the store keeps only the
// part inside it, so every box, label and crop stays within [0,1].
func TestSaveFacesClampsBoxesToTheFrame(t *testing.T) {
	x := openTestFaceIndex(t)
	ids := mustSaveFaces(t, x, "p1",
		faceAt(grouping.Box{X: -0.02, Y: 0.95, W: 0.10, H: 0.10}, vecOf(1)),
		faceAt(grouping.Box{X: 1.01, Y: 0.40, W: 0.05, H: 0.05}, vecOf(2)),
		faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, nil))
	if len(ids) != 3 || ids[0] == 0 || ids[1] != 0 || ids[2] == 0 {
		t.Fatalf("ids = %v; want the face outside the frame unsaved (0)", ids)
	}
	f, _ := readStoredFace(t, x, ids[0])
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if !near(f.box.X, 0) || !near(f.box.Y, 0.95) || !near(f.box.W, 0.08) || !near(f.box.H, 0.05) {
		t.Fatalf("stored box = %+v, want (0, 0.95, 0.08, 0.05)", f.box)
	}
	if !near(f.widthPx, 0.08*1080) {
		t.Fatalf("width_px = %v, want %v (the clamped width in pixels)", f.widthPx, 0.08*1080)
	}
	if a, _ := analysisOf(t, x, "p1"); a.faces != 2 {
		t.Fatalf("face_count = %d, want 2 (only the stored faces)", a.faces)
	}
}

func TestSaveFacesStoresHalfFloatEmbeddingsOfTheSpace(t *testing.T) {
	x := openTestFaceIndex(t)
	v := make([]float32, EmbeddingDim)
	for i := range v {
		v[i] = float32(math.Sin(float64(i)))
	}
	vision.Normalize(v)
	ids := mustSaveFaces(t, x, "p1", faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, v), faceAt(grouping.Box{X: 0.1, Y: 0.5, W: 0.05, H: 0.07}, nil))
	f, _ := readStoredFace(t, x, ids[0])
	if len(f.embedding) != 2*EmbeddingDim || f.space != ModelAuraFaceV1 {
		t.Fatalf("embedding = %d bytes in space %q; want %d bytes in %q", len(f.embedding), f.space, 2*EmbeddingDim, ModelAuraFaceV1)
	}
	got, err := vision.DecodeHalf(f.embedding)
	want, _ := vision.DecodeHalf(vision.EncodeHalf(v))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("stored embedding is not the half encoding of the face's (%v)", err)
	}
	if f.landmarks != "[[0.44,0.27],[0.5,0.27],[0.47,0.31],[0.45,0.34],[0.49,0.34]]" {
		t.Fatalf("landmarks = %s", f.landmarks)
	}
	g, _ := readStoredFace(t, x, ids[1])
	if g.embedding != nil || g.space != "" || g.landmarks != "[]" {
		t.Fatalf("face without an embedding = %d bytes, space %q, landmarks %s; want NULL, \"\", []", len(g.embedding), g.space, g.landmarks)
	}
}

// The grouper re-clusters after enough new faces; SaveFaces counts the faces
// that can be grouped.
func TestSaveFacesCountsNewEmbeddedFaces(t *testing.T) {
	x := openTestFaceIndex(t)
	mustSaveFaces(t, x, "p1", faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, vecOf(1)), faceAt(grouping.Box{X: 0.1, Y: 0.5, W: 0.05, H: 0.07}, nil))
	if got := metaOf(t, x, "new_since_cluster"); got != "1" {
		t.Fatalf("new_since_cluster = %q, want 1", got)
	}
	mustSaveFaces(t, x, "p2", faceAt(grouping.Box{X: 0.2, Y: 0.2, W: 0.1, H: 0.1}, vecOf(2)), faceAt(grouping.Box{X: 0.6, Y: 0.2, W: 0.1, H: 0.1}, vecOf(3)))
	if got := metaOf(t, x, "new_since_cluster"); got != "3" {
		t.Fatalf("new_since_cluster = %q, want 3", got)
	}
}

func TestFailFacesChargesAnAttemptAndSetFrontCameraMarksTheLens(t *testing.T) {
	x := openTestFaceIndex(t)
	at := time.Unix(1_790_000_000, 0)
	for i := 1; i <= 2; i++ {
		if err := x.FailFaces("p1", "预览图不存在", at); err != nil {
			t.Fatal(err)
		}
	}
	if a, _ := analysisOf(t, x, "p1"); a.status != "failed" || a.attempts != 2 || a.reason != "预览图不存在" || a.at != at.Unix() {
		t.Fatalf("after two failures = %+v", a)
	}
	mustSaveFaces(t, x, "p2", faceAt(grouping.Box{X: 0.41, Y: 0.22, W: 0.12, H: 0.16}, vecOf(1)))
	if a, _ := analysisOf(t, x, "p2"); a.front != -1 {
		t.Fatalf("front_camera before the lens was read = %d, want NULL", a.front)
	}
	for _, front := range []bool{true, false} {
		if err := x.SetFrontCamera("p2", front); err != nil {
			t.Fatal(err)
		}
		want := 0
		if front {
			want = 1
		}
		if a, _ := analysisOf(t, x, "p2"); a.front != want {
			t.Fatalf("front_camera = %d, want %d", a.front, want)
		}
	}
}

// A photo is settled when detected by the current pipeline, given up on, or
// cooling down after a failure; a detection by an older pipeline is not: another
// model, or the first AuraFace pipeline, whose eye order mirrored rolled faces.
func TestSettledFacesFollowsThePipelineAndTheCoolDown(t *testing.T) {
	x := openTestFaceIndex(t)
	cutoff := time.Unix(1_790_000_000, 0)
	for _, q := range []string{
		`INSERT INTO face_analysis (photo_id, status, pipeline, analyzed_at) VALUES ('done-now', 'done', 'apple-vision-r3|auraface-v1|arcface5-112-r2', 1780000000)`,
		`INSERT INTO face_analysis (photo_id, status, pipeline, analyzed_at) VALUES ('done-old', 'done', 'apple-vision-r3|auraface-v0|arcface5-112', 1780000000)`,
		`INSERT INTO face_analysis (photo_id, status, pipeline, analyzed_at) VALUES ('done-mirrored', 'done', 'apple-vision-r3|auraface-v1|arcface5-112', 1780000000)`,
		`INSERT INTO face_analysis (photo_id, status, attempts, analyzed_at) VALUES ('given-up', 'failed', 3, 1780000000)`,
		`INSERT INTO face_analysis (photo_id, status, attempts, analyzed_at) VALUES ('cooling', 'failed', 1, 1790000001)`,
		`INSERT INTO face_analysis (photo_id, status, attempts, analyzed_at) VALUES ('retry', 'failed', 1, 1789999999)`,
	} {
		if _, err := x.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := x.settledFaces(pipelineNow, cutoff)
	want := map[string]bool{"done-now": true, "given-up": true, "cooling": true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("settledFaces = %v, %v; want %v", got, err, want)
	}
	if err := x.ResetFailedFaces(); err != nil {
		t.Fatal(err)
	}
	if got, _ := x.settledFaces(pipelineNow, cutoff); got["given-up"] {
		t.Fatal("a photo given up on stays settled after ResetFailedFaces")
	}
}

// Redetect makes photos whose preview was remade unsettled at once: done by
// no pipeline, out of any cool-down, with no attempt charged. Their faces
// and assignments stay until the new read replaces them, and the index keeps
// its rows, so it is never taken for an empty one to restore.
func TestRedetectUnsettlesThePhotosAtOnce(t *testing.T) {
	x := openTestFaceIndex(t)
	read := time.Unix(1_790_000_000, 0)
	stale := mustSaveFaces(t, x, "stale", faceAt(grouping.Box{X: 0.2, Y: 0.2, W: 0.1, H: 0.1}, vecOf(1)))
	mustSaveFaces(t, x, "kept", faceAt(grouping.Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}, vecOf(2)))
	for range 3 {
		if err := x.FailFaces("given-up", "人物识别工具没有返回结果", read); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.DB().Exec(`INSERT INTO face_assign (face_id, ident, how) VALUES (?, 'g-1', 'core')`, stale[0]); err != nil {
		t.Fatal(err)
	}
	cutoff := read.Add(-time.Minute) // every row was read after it: all cooling down
	gen := x.Gen()

	n, err := x.Redetect([]string{"stale", "given-up", "never-read"})
	if err != nil || n != 2 {
		t.Fatalf("Redetect = %d, %v; want the 2 analysed photos", n, err)
	}
	got, err := x.settledFaces(pipelineNow, cutoff)
	if err != nil || !reflect.DeepEqual(got, map[string]bool{"kept": true}) {
		t.Fatalf("settledFaces after Redetect = %v, %v; want only kept", got, err)
	}
	if a, ok := analysisOf(t, x, "given-up"); !ok || a.attempts != 0 {
		t.Errorf("given-up's row = %+v, %v; want kept with no attempts charged", a, ok)
	}
	if _, ok := readStoredFace(t, x, stale[0]); !ok || faceRowCount(t, x.DB(), "face_assign") != 1 {
		t.Error("stale's face or its assignment went before the new read")
	}
	if c, err := x.Counts(pipelineNow, map[string]bool{"stale": true, "kept": true, "given-up": true}); err != nil || c.Done != 1 || c.Failed != 0 {
		t.Errorf("Counts = %+v, %v; want only kept done", c, err)
	}
	if ok, err := x.Restorable(); err != nil || ok {
		t.Errorf("Restorable = %v, %v; want false (the index is not empty)", ok, err)
	}
	if x.Gen() == gen {
		t.Error("Gen did not move")
	}
	if n, err := x.Redetect(nil); err != nil || n != 0 {
		t.Errorf("Redetect(nil) = %d, %v", n, err)
	}
}

// AnalysisStates tells facecalib, photo by photo, whether its faces come from
// a finished read by the current pipeline, are still to be read (by another
// pipeline, by none since Redetect, or failed with tries left), or were given
// up on. Apart from the cool-down it is settledFaces' own rule.
func TestAnalysisStatesTellWhatTheWorkerStillReads(t *testing.T) {
	x := openTestFaceIndex(t)
	for _, q := range []string{
		`INSERT INTO face_analysis (photo_id, status, pipeline) VALUES ('now', 'done', 'apple-vision-r3|auraface-v1|arcface5-112-r2')`,
		`INSERT INTO face_analysis (photo_id, status, pipeline) VALUES ('mirrored', 'done', 'apple-vision-r3|auraface-v1|arcface5-112')`,
		`INSERT INTO face_analysis (photo_id, status, pipeline) VALUES ('redo', 'done', '')`,
		`INSERT INTO face_analysis (photo_id, status, attempts) VALUES ('retry', 'failed', 2)`,
		`INSERT INTO face_analysis (photo_id, status, pipeline, attempts) VALUES ('failed-now', 'failed', 'apple-vision-r3|auraface-v1|arcface5-112-r2', 1)`,
		`INSERT INTO face_analysis (photo_id, status, attempts) VALUES ('given-up', 'failed', 3)`,
		`INSERT INTO face_analysis (photo_id, status, pipeline, attempts) VALUES ('given-up-old', 'failed', 'apple-vision-r3|auraface-v1|arcface5-112', 3)`,
	} {
		if _, err := x.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := x.AnalysisStates(pipelineNow)
	want := map[string]AnalysisState{
		"now": AnalysisCurrent, "mirrored": AnalysisToRead, "redo": AnalysisToRead, "retry": AnalysisToRead,
		"failed-now": AnalysisToRead, "given-up": AnalysisGivenUp, "given-up-old": AnalysisGivenUp,
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("AnalysisStates = %v, %v; want %v", got, err, want)
	}
	settled, err := x.settledFaces(pipelineNow, time.Unix(0, 0)) // no row cools down
	if err != nil {
		t.Fatal(err)
	}
	for id, st := range got {
		if settled[id] == (st == AnalysisToRead) {
			t.Errorf("%s: state %v, but settledFaces says settled=%v", id, st, settled[id])
		}
	}
}

// Faces of a photo deleted from the library go with it, and the grouper
// learns how many went.
func TestForgetFacesDropsPhotosThatLeftTheLibrary(t *testing.T) {
	x := openTestFaceIndex(t)
	gone := mustSaveFaces(t, x, "p1", faceAt(grouping.Box{X: 0.2, Y: 0.2, W: 0.1, H: 0.1}, vecOf(1)), faceAt(grouping.Box{X: 0.6, Y: 0.2, W: 0.1, H: 0.1}, vecOf(2)))
	kept := mustSaveFaces(t, x, "p2", faceAt(grouping.Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}, vecOf(3)))
	if err := x.FailFaces("p3", "预览图不存在", time.Unix(1_790_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	for _, id := range append(append([]int64{}, gone...), kept...) {
		if _, err := x.DB().Exec(`INSERT INTO face_assign (face_id, ident, how) VALUES (?, 'g-1', 'pending')`, id); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := x.forgetFaces(map[string]bool{"p2": true})
	if err != nil || removed != 2 {
		t.Fatalf("forgetFaces = %d, %v; want the 2 faces of p1", removed, err)
	}
	for _, id := range []string{"p1", "p3"} {
		if _, ok := analysisOf(t, x, id); ok {
			t.Errorf("%s's analysis row is still there", id)
		}
	}
	if faceRowCount(t, x.DB(), "faces") != 1 || faceRowCount(t, x.DB(), "face_assign") != 1 {
		t.Fatalf("faces %d, assignments %d; want only p2's", faceRowCount(t, x.DB(), "faces"), faceRowCount(t, x.DB(), "face_assign"))
	}
	if got := metaOf(t, x, "removed_since_cluster"); got != "2" {
		t.Fatalf("removed_since_cluster = %q, want 2", got)
	}
	if removed, err := x.forgetFaces(map[string]bool{"p2": true}); err != nil || removed != 0 || metaOf(t, x, "removed_since_cluster") != "2" {
		t.Fatalf("a second forgetFaces = %d, %v, meta %q; want nothing more", removed, err, metaOf(t, x, "removed_since_cluster"))
	}
}

func TestCountsCountsTheLibrarysPhotos(t *testing.T) {
	x := openTestFaceIndex(t)
	mustSaveFaces(t, x, "p1", faceAt(grouping.Box{X: 0.2, Y: 0.2, W: 0.1, H: 0.1}, vecOf(1)), faceAt(grouping.Box{X: 0.6, Y: 0.2, W: 0.1, H: 0.1}, nil))
	mustSaveFaces(t, x, "p2")
	mustSaveFaces(t, x, "deleted", faceAt(grouping.Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}, vecOf(3)))
	if _, err := x.SaveFaces("p3", "apple-vision-r3|auraface-v0|arcface5-112", "auraface-v0",
		ImageFaces{OK: true, Width: 1080, Height: 810, Faces: []Detected{faceAt(grouping.Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}, vecOf(4))}}, time.Unix(1_780_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_790_000_000, 0)
	for i := 0; i < 3; i++ {
		if err := x.FailFaces("p4", "cannot read image", at); err != nil {
			t.Fatal(err)
		}
	}
	if err := x.FailFaces("p5", "cannot read image", at); err != nil {
		t.Fatal(err)
	}
	inLibrary := map[string]bool{"p1": true, "p2": true, "p3": true, "p4": true, "p5": true}
	got, err := x.Counts(pipelineNow, inLibrary)
	if want := (Counts{Done: 2, Failed: 1, Faces: 3}); err != nil || got != want {
		t.Fatalf("Counts = %+v, %v; want %+v", got, err, want)
	}
}
