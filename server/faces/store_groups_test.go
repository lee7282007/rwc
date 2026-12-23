package faces

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
)

// gpIndex is a fresh face index in a temp state dir.
func gpIndex(t *testing.T) *Index {
	t.Helper()
	idx, err := OpenIndex(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	return idx
}

// gpPhotoID is a photo id in the node's format (a lowercase uuid v4).
func gpPhotoID(n int) string {
	return fmt.Sprintf("%08x-5c1e-4a7b-9d2f-%012x", 0x3b9a0000+n, 0x51e2a0000000+n)
}

// gpVec is the contract §13.1 basis builder: √rho·e_ident + √(1−rho)·e_private.
// Two faces of one identity have cos rho; faces of different identities 0.
func gpVec(ident, private int, rho float64) []float32 {
	return gpMix(map[int]float64{ident: math.Sqrt(rho), private: math.Sqrt(1 - rho)})
}

// gpMix is the unit vector with the given coordinates (the rest 0), built in
// float64 (axes in order, so it is the same on every run) and converted to float32.
func gpMix(at map[int]float64) []float32 {
	axes := make([]int, 0, len(at))
	for i := range at {
		axes = append(axes, i)
	}
	sort.Ints(axes)
	var n float64
	for _, i := range axes {
		n += at[i] * at[i]
	}
	v := make([]float32, EmbeddingDim)
	for _, i := range axes {
		v[i] = float32(at[i] / math.Sqrt(n))
	}
	return v
}

// gpDetected is one detected face as the helper reports it: a clear frontal
// face (quality 0.62) whose box is 0.12 of a 1080-px preview wide (130 px,
// core tier), with five landmarks inside the box.
func gpDetected(x, y float64, vec []float32) Detected {
	b := grouping.Box{X: x, Y: y, W: 0.12, H: 0.16}
	return Detected{
		Box: b,
		Landmarks: [][2]float64{
			{x + 0.035, y + 0.06}, {x + 0.085, y + 0.06}, {x + 0.06, y + 0.09},
			{x + 0.04, y + 0.12}, {x + 0.08, y + 0.12},
		},
		Confidence: 0.98, Quality: 0.62, Roll: 1.5, Yaw: -4, Pitch: 3, Norm: 21.7, Embedding: vec,
	}
}

// gpSaveSpace stores dets as photoID's faces in space, as the worker does.
func gpSaveSpace(t *testing.T, idx *Index, photoID, space string, dets ...Detected) []int64 {
	t.Helper()
	ids, err := idx.SaveFaces(photoID, DefaultInfo.Pipeline(), space,
		ImageFaces{OK: true, Width: 1080, Height: 810, Faces: dets}, time.Date(2026, 10, 4, 3, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func gpSave(t *testing.T, idx *Index, photoID string, dets ...Detected) []int64 {
	t.Helper()
	return gpSaveSpace(t, idx, photoID, ModelAuraFaceV1, dets...)
}

// gpAssign reads face_assign by face id.
func gpAssign(t *testing.T, idx *Index) map[int64]AssignRow {
	t.Helper()
	rows, err := idx.Assignments()
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[int64]AssignRow, len(rows))
	for _, a := range rows {
		out[a.FaceID] = a
	}
	return out
}

func gpMeta(t *testing.T, idx *Index, key string) string {
	t.Helper()
	v, err := idx.Meta(key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenIndexReadOnlyReadsButNeverWrites(t *testing.T) {
	state := t.TempDir()
	idx, err := OpenIndex(state)
	if err != nil {
		t.Fatal(err)
	}
	gpSave(t, idx, gpPhotoID(1), gpDetected(0.2, 0.3, gpVec(0, 100, 0.7)))
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, IndexFile)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	ro, err := OpenIndexReadOnly(path)
	if err != nil {
		t.Fatalf("OpenIndexReadOnly: %v", err)
	}
	faces, err := ro.ClusterInput(ModelAuraFaceV1)
	if err != nil || len(faces) != 1 || faces[0].Vec == nil {
		t.Fatalf("ClusterInput = %d faces, %v; want 1 face with a vector", len(faces), err)
	}
	if v, err := ro.Meta("new_since_cluster"); err != nil || v != "1" {
		t.Fatalf("Meta(new_since_cluster) = %q, %v", v, err)
	}
	if err := ro.SetMeta("clustered_at", "1"); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("SetMeta on a read-only index = %v; want a readonly error", err)
	}
	if err := ro.WriteAssign([]AssignRow{{FaceID: faces[0].FaceID, How: "pending"}}); err == nil {
		t.Fatal("WriteAssign on a read-only index succeeded")
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("faces_index.db changed: size %d → %d, mtime %v → %v", before.Size(), after.Size(), before.ModTime(), after.ModTime())
	}
}

func TestOpenIndexReadOnlyRefusesAMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), IndexFile)
	if x, err := OpenIndexReadOnly(path); err == nil {
		x.Close()
		t.Fatal("OpenIndexReadOnly opened an index that does not exist")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("OpenIndexReadOnly created %s (stat err %v)", path, err)
	}
}

// ClusterInput carries vectors of the asked space only; PhotoFaces decodes
// every face's vector and says its space; Boxes keeps the photo order given.
func TestFaceReadsDecodeTheirSpace(t *testing.T) {
	idx := gpIndex(t)
	want := gpVec(0, 100, 0.7)
	a := gpSave(t, idx, gpPhotoID(1), gpDetected(0.1, 0.2, want), gpDetected(0.6, 0.2, gpVec(1, 101, 0.7)))
	b := gpSaveSpace(t, idx, gpPhotoID(2), "other-v2", gpDetected(0.3, 0.3, gpVec(0, 102, 0.7)))

	faces, err := idx.ClusterInput(ModelAuraFaceV1)
	if err != nil || len(faces) != 3 {
		t.Fatalf("ClusterInput = %d faces, %v; want all 3", len(faces), err)
	}
	if faces[0].FaceID != a[0] || faces[0].PhotoID != gpPhotoID(1) || faces[0].Space != ModelAuraFaceV1 {
		t.Fatalf("first face = %+v", faces[0])
	}
	if faces[0].WidthPx < 129 || faces[0].WidthPx > 130 || faces[0].Quality != 0.62 || faces[0].Yaw != -4 || faces[0].Pitch != 3 {
		t.Fatalf("first face's measures = %+v", faces[0])
	}
	if c := grouping.Dot(faces[0].Vec, want); c < 0.999 {
		t.Fatalf("decoded vector cos %.5f with the saved one; want >= 0.999", c)
	}
	if n := grouping.Dot(faces[0].Vec, faces[0].Vec); math.Abs(float64(n)-1) > 1e-5 {
		t.Fatalf("decoded vector is not unit length: |v|² = %v", n)
	}
	if faces[2].FaceID != b[0] || faces[2].Vec != nil {
		t.Fatalf("a face of another space must come without a vector: %+v", faces[2])
	}

	got, err := idx.PhotoFaces([]string{gpPhotoID(2), gpPhotoID(1), gpPhotoID(2)})
	if err != nil || len(got) != 3 {
		t.Fatalf("PhotoFaces = %d faces, %v; want 3 (duplicate id read once)", len(got), err)
	}
	if got[0].FaceID != b[0] || got[0].Space != "other-v2" || got[0].Vec == nil || got[1].FaceID != a[0] || got[2].FaceID != a[1] {
		t.Fatalf("PhotoFaces order or vectors wrong: %d %q %v, %d, %d", got[0].FaceID, got[0].Space, got[0].Vec != nil, got[1].FaceID, got[2].FaceID)
	}

	dets, err := idx.Boxes([]string{gpPhotoID(2), gpPhotoID(1)})
	if err != nil || len(dets) != 3 || dets[0].FaceID != b[0] || dets[1].FaceID != a[0] {
		t.Fatalf("Boxes = %+v, %v", dets, err)
	}
	if bx := dets[1].Box; math.Abs(bx.X-0.1)+math.Abs(bx.Y-0.2)+math.Abs(bx.W-0.12)+math.Abs(bx.H-0.16) > 1e-9 {
		t.Fatalf("Boxes box = %+v; want the saved (0.1, 0.2, 0.12, 0.16)", bx)
	}
}

func TestWriteClusteringReplacesGroupsAndFreesOrphanedRows(t *testing.T) {
	idx := gpIndex(t)
	f1 := gpSave(t, idx, gpPhotoID(1), gpDetected(0.1, 0.2, gpVec(0, 100, 0.7)), gpDetected(0.6, 0.2, gpVec(1, 101, 0.7)))
	f3 := gpSave(t, idx, gpPhotoID(2), gpDetected(0.3, 0.3, gpVec(0, 102, 0.7)))
	f4 := gpSave(t, idx, gpPhotoID(3), gpDetected(0.3, 0.3, gpVec(2, 103, 0.7)))
	a, b, c, d := f1[0], f1[1], f3[0], f4[0]
	if v := gpMeta(t, idx, "new_since_cluster"); v != "4" {
		t.Fatalf("new_since_cluster before the run = %q, want 4", v)
	}

	gen := idx.Gen()
	err := idx.WriteClustering(ClusterWrite{
		Groups: []GroupRow{
			{ClusterID: a, GroupID: 1, Core: 2, Support: 2, Cover: c, Exemplars: []int64{c, a}},
			{ClusterID: b, GroupID: 2, Core: 1, Support: 1, Cover: b, Exemplars: []int64{b}},
		},
		Assign: []AssignRow{
			{FaceID: a, ClusterID: a, Ident: "g-1", How: "core", Score: 0.85},
			{FaceID: b, ClusterID: b, Ident: "g-2", How: "core", Score: 1},
			{FaceID: c, ClusterID: a, Ident: "g-1", How: "core", Score: 0.85},
			{FaceID: d, How: "none"},
			{FaceID: 999, ClusterID: a, Ident: "g-1", How: "core"}, // no such face
		},
		Meta: map[string]string{"clustered_at": "1790000000", "params_version": "auraface-v1/p1", "group_seq": "3", "eligible_at_cluster": "4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if idx.Gen() == gen {
		t.Fatal("Gen did not move after WriteClustering")
	}
	groups, err := idx.Groups()
	if err != nil || len(groups) != 2 || groups[0].ClusterID != a || groups[0].GroupID != 1 || groups[0].Cover != c ||
		len(groups[0].Exemplars) != 2 || groups[0].Exemplars[0] != c || groups[1].Support != 1 {
		t.Fatalf("Groups = %+v, %v", groups, err)
	}
	rows := gpAssign(t, idx)
	if len(rows) != 4 {
		t.Fatalf("face_assign has %d rows, want 4 (the missing face skipped)", len(rows))
	}
	if r := rows[c]; r.ClusterID != a || r.Ident != "g-1" || r.How != "core" || r.Score != 0.85 {
		t.Fatalf("row of a member = %+v", r)
	}
	if r := rows[d]; r.ClusterID != 0 || r.How != "none" {
		t.Fatalf("row of a loose face = %+v", r)
	}
	for k, want := range map[string]string{"new_since_cluster": "0", "removed_since_cluster": "0", "clustered_at": "1790000000", "group_seq": "3"} {
		if v := gpMeta(t, idx, k); v != want {
			t.Fatalf("meta %s = %q, want %q", k, v, want)
		}
	}

	// The second run lists only face a: cluster b is gone, so b's row goes
	// back to the pending pool; c keeps its row, its cluster survived.
	if err := idx.WriteClustering(ClusterWrite{
		Groups:    []GroupRow{{ClusterID: a, GroupID: 1, Core: 2, Support: 2, Cover: c, Exemplars: []int64{c, a}}},
		Assign:    []AssignRow{{FaceID: a, ClusterID: a, Ident: "g-1", How: "core", Score: 0.9}},
		Redirects: map[int64]int64{2: 1},
		Meta:      map[string]string{"clustered_at": "1790003600"},
	}); err != nil {
		t.Fatal(err)
	}
	rows = gpAssign(t, idx)
	if r := rows[b]; r.ClusterID != 0 || r.Ident != "" || r.How != "pending" || r.PendingSince != 1790003600 {
		t.Fatalf("row whose cluster vanished = %+v; want pending since the run", r)
	}
	if r := rows[c]; r.ClusterID != a || r.Ident != "g-1" || r.How != "core" {
		t.Fatalf("unlisted row whose cluster survived = %+v", r)
	}

	// A later run retires group 1 into 3: the chain 2→1 is rewritten to 2→3.
	if err := idx.WriteClustering(ClusterWrite{
		Groups:    []GroupRow{{ClusterID: c, GroupID: 3, Core: 1, Support: 1}},
		Redirects: map[int64]int64{1: 3},
		Meta:      map[string]string{"clustered_at": "1790007200"},
	}); err != nil {
		t.Fatal(err)
	}
	red, err := idx.Redirects()
	if err != nil || len(red) != 2 || red[1] != 3 || red[2] != 3 {
		t.Fatalf("Redirects = %v, %v; want 1→3 and 2→3", red, err)
	}
}

// WriteIdentities names a cluster and re-labels faces; a face's cluster and
// score stay, and a face without a row gets one.
func TestWriteIdentitiesKeepsClusterAndScore(t *testing.T) {
	idx := gpIndex(t)
	ids := gpSave(t, idx, gpPhotoID(1), gpDetected(0.1, 0.2, gpVec(0, 100, 0.7)), gpDetected(0.6, 0.2, gpVec(1, 101, 0.7)))
	a, loose := ids[0], ids[1]
	if err := idx.WriteClustering(ClusterWrite{
		Groups: []GroupRow{{ClusterID: a, GroupID: 7, Core: 1, Support: 1}},
		Assign: []AssignRow{{FaceID: a, ClusterID: a, Ident: "g-7", How: "core", Score: 0.83}},
		Meta:   map[string]string{"clustered_at": "1790000000"},
	}); err != nil {
		t.Fatal(err)
	}
	const person = "0b7c9e52-4d1f-4f6a-8e3b-2a9d5c71f0e4"
	if err := idx.WriteIdentities(map[int64]string{a: person}, map[int64]AssignRow{
		a:     {FaceID: a, Ident: "p-" + person, How: "pin"},
		loose: {FaceID: loose, Ident: "p-" + person, How: "pin"},
	}); err != nil {
		t.Fatal(err)
	}
	groups, err := idx.Groups()
	if err != nil || len(groups) != 1 || groups[0].PersonID != person || groups[0].GroupID != 7 {
		t.Fatalf("Groups = %+v, %v", groups, err)
	}
	rows := gpAssign(t, idx)
	if r := rows[a]; r.ClusterID != a || r.Score != 0.83 || r.Ident != "p-"+person || r.How != "pin" {
		t.Fatalf("named member = %+v; want its cluster and score kept", r)
	}
	if r := rows[loose]; r.ClusterID != 0 || r.Ident != "p-"+person || r.How != "pin" {
		t.Fatalf("new row = %+v", r)
	}
}

func TestIdentFacesAndFrontCamera(t *testing.T) {
	idx := gpIndex(t)
	ids := gpSave(t, idx, gpPhotoID(1), gpDetected(0.1, 0.2, gpVec(0, 100, 0.7)), gpDetected(0.6, 0.2, gpVec(1, 101, 0.7)))
	gpSave(t, idx, gpPhotoID(2), gpDetected(0.3, 0.3, gpVec(0, 102, 0.7)))
	gpSave(t, idx, gpPhotoID(3), gpDetected(0.3, 0.3, gpVec(0, 103, 0.7)))
	if err := idx.WriteAssign([]AssignRow{{FaceID: ids[0], ClusterID: ids[0], Ident: "g-4", How: "core"}}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SetFrontCamera(gpPhotoID(1), true); err != nil {
		t.Fatal(err)
	}
	if err := idx.SetFrontCamera(gpPhotoID(2), false); err != nil {
		t.Fatal(err)
	}
	faces, err := idx.IdentFaces()
	if err != nil || len(faces) != 4 {
		t.Fatalf("IdentFaces = %d faces, %v", len(faces), err)
	}
	if f := faces[0]; f.FaceID != ids[0] || f.PhotoID != gpPhotoID(1) || f.ClusterID != ids[0] || f.Ident != "g-4" || f.How != "core" || f.Quality != 0.62 {
		t.Fatalf("assigned face = %+v", f)
	}
	if f := faces[1]; f.ClusterID != 0 || f.Ident != "" || f.How != "" || f.Box.X != 0.6 {
		t.Fatalf("face without a row = %+v", f)
	}
	front, err := idx.FrontCamera()
	if err != nil || len(front) != 2 || !front[gpPhotoID(1)] || front[gpPhotoID(2)] {
		t.Fatalf("FrontCamera = %v, %v; want photo 1 front, photo 2 not, photo 3 unknown", front, err)
	}
}

// FaceShapes reads every face's stored five points, raw norm and the size
// of the preview its photo was read at, by face id. A face stored without
// landmarks comes with none.
func TestFaceShapesReadTheStoredPointsNormAndPreviewSize(t *testing.T) {
	idx := gpIndex(t)
	bare := gpDetected(0.6, 0.2, nil)
	bare.Landmarks, bare.Norm = nil, 0
	a := gpSave(t, idx, gpPhotoID(1), gpDetected(0.1, 0.2, gpVec(0, 100, 0.7)), bare)
	if _, err := idx.SaveFaces(gpPhotoID(2), DefaultInfo.Pipeline(), ModelAuraFaceV1,
		ImageFaces{OK: true, Width: 810, Height: 1080, Faces: []Detected{gpDetected(0.3, 0.3, gpVec(0, 101, 0.7))}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := idx.FaceShapes()
	if err != nil || len(got) != 3 {
		t.Fatalf("FaceShapes = %d faces, %v; want 3", len(got), err)
	}
	want := gpDetected(0.1, 0.2, nil).Landmarks
	if f := got[0]; f.FaceID != a[0] || f.Norm != 21.7 || f.Width != 1080 || f.Height != 810 || len(f.Landmarks) != 5 {
		t.Fatalf("first face = %+v", f)
	}
	for i, p := range got[0].Landmarks {
		if math.Abs(p[0]-want[i][0]) > 1e-12 || math.Abs(p[1]-want[i][1]) > 1e-12 {
			t.Fatalf("landmark %d = %v, want %v", i, p, want[i])
		}
	}
	if f := got[1]; f.FaceID != a[1] || f.Landmarks != nil || f.Norm != 0 || f.Width != 1080 {
		t.Fatalf("face stored without landmarks = %+v", f)
	}
	if f := got[2]; f.Width != 810 || f.Height != 1080 {
		t.Fatalf("portrait preview's face = %+v, want 810×1080", f)
	}
}

func TestGroupingCountsReadsMetaPendingAndShownGroups(t *testing.T) {
	idx := gpIndex(t)
	a := gpSave(t, idx, gpPhotoID(1), gpDetected(0.1, 0.2, gpVec(0, 100, 0.7)), gpDetected(0.6, 0.2, nil))
	b := gpSave(t, idx, gpPhotoID(2), gpDetected(0.3, 0.3, gpVec(0, 101, 0.7)))
	gpSaveSpace(t, idx, gpPhotoID(3), "other-v2", gpDetected(0.3, 0.3, gpVec(0, 102, 0.7)))
	if err := idx.WriteClustering(ClusterWrite{
		Groups: []GroupRow{{ClusterID: a[0], GroupID: 1, Core: 3, Support: 3}, {ClusterID: b[0], GroupID: 2, Core: 2, Support: 2}},
		Meta:   map[string]string{"clustered_at": "1790000000", "params_version": "auraface-v1/p1", "eligible_at_cluster": "2"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := idx.WriteAssign([]AssignRow{
		{FaceID: a[1], How: "pending", PendingSince: 1790000500},
		{FaceID: b[0], How: "pending", PendingSince: 1790000100},
	}); err != nil {
		t.Fatal(err)
	}
	if err := idx.SetMeta("new_since_cluster", "12"); err != nil {
		t.Fatal(err)
	}
	if err := idx.SetMeta("removed_since_cluster", "3"); err != nil {
		t.Fatal(err)
	}
	got, err := idx.GroupingCounts(ModelAuraFaceV1, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := GroupingCounts{Eligible: 2, Pending: 2, OldestPending: 1790000100, NewSince: 12, RemovedSince: 3,
		EligibleAtCluster: 2, ClusteredAt: 1790000000, ParamsVersion: "auraface-v1/p1", Visible: 1}
	if got != want {
		t.Fatalf("GroupingCounts =\n %+v\nwant\n %+v", got, want)
	}
	empty, err := gpIndex(t).GroupingCounts(ModelAuraFaceV1, 3)
	if err != nil || empty != (GroupingCounts{}) {
		t.Fatalf("GroupingCounts of an empty index = %+v, %v", empty, err)
	}
}
