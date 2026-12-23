package grouping

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
)

// assignWorld is a Model over four clusters of faces at ρ 0.64, so a new
// vector v scores 0.8·cos(v, centre) against each (contract §12.7):
//
//	cluster  1: core faces 1–3 of A, key p-<synthP>
//	cluster 41: core faces 41–43 of A's second mode A2, key p-<synthP>
//	cluster 21: core faces 21–23 of B, key g-2
//	cluster 31: core faces 31–32 of C, key g-3 (2 core faces: never a candidate)
type assignWorld struct {
	s           synthSpace
	a, a2, b, c []float64
	clusters    []Cluster
	model       *Model
	nextFace    int64
}

func newAssignWorld(t *testing.T) *assignWorld {
	t.Helper()
	w := &assignWorld{nextFace: 100}
	w.a, w.a2, w.b, w.c = w.s.identity(nil, 0), w.s.identity(nil, 0), w.s.identity(nil, 0), w.s.identity(nil, 0)
	mk := func(id int64, centre []float64, n int) Cluster {
		c := Cluster{ID: id, Sum: make([]float64, Dim)}
		for k := 0; k < n; k++ {
			c.Faces = append(c.Faces, id+int64(k))
			AddTo(c.Sum, w.s.face(centre, 0.64))
		}
		return c
	}
	w.clusters = []Cluster{mk(1, w.a, 3), mk(21, w.b, 3), mk(31, w.c, 2), mk(41, w.a2, 3)}
	keyOf := map[int64]string{1: PersonKey(synthP), 21: "g-2", 31: "g-3", 41: PersonKey(synthP)}
	w.model = NewModel(w.clusters, keyOf, calibratedP1Params())
	return w
}

// face is a new core face in photo "new" scoring score[i] against centre[i].
func (w *assignWorld) face(scores []float64, centres ...[]float64) Face {
	weights := make([]float64, len(scores))
	for i, s := range scores {
		weights[i] = s / 0.8
	}
	w.nextFace++
	return synthCore(w.nextFace, "new", synthF32(w.s.blend(weights, centres...)))
}

func assignNear(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// Item 8: accept at s1 = 0.50 with s2 = 0.30.
func TestAssignPhotoAcceptsAClearBestIdentity(t *testing.T) {
	w := newAssignWorld(t)
	f := w.face([]float64{0.50, 0.30}, w.a, w.b)
	d := w.model.AssignPhoto([]Face{f}, nil, nil)
	if len(d) != 1 || !d[0].Accepted || d[0].Key != PersonKey(synthP) || d[0].Cluster != 1 || d[0].FaceID != f.ID {
		t.Fatalf("decision %+v, want face %d accepted into p-A cluster 1", d, f.ID)
	}
	if !assignNear(d[0].Score, 0.50) || !assignNear(d[0].Runner, 0.30) {
		t.Errorf("Score %v Runner %v, want 0.50 and 0.30", d[0].Score, d[0].Runner)
	}
}

// Item 8: pending at s1 = 0.50 with s2 = 0.46 (margin 0.04 < 0.08).
func TestAssignPhotoLeavesAnUnclearFacePending(t *testing.T) {
	w := newAssignWorld(t)
	f := w.face([]float64{0.50, 0.46}, w.a, w.b)
	d := w.model.AssignPhoto([]Face{f}, nil, nil)[0]
	if d.Accepted || d.Key != "" || d.Cluster != 0 {
		t.Fatalf("decision %+v, want pending with no key or cluster", d)
	}
	if !assignNear(d.Score, 0.50) || !assignNear(d.Runner, 0.46) {
		t.Errorf("Score %v Runner %v, want 0.50 and 0.46", d.Score, d.Runner)
	}
}

// Item 8: an identity already in the photo, or one the face is_not, is not a
// candidate; the face then goes to the runner-up B (0.46, nothing behind it).
func TestAssignPhotoExcludesPresentAndIsNotIdentities(t *testing.T) {
	w := newAssignWorld(t)
	f := w.face([]float64{0.50, 0.46}, w.a, w.b)
	for name, d := range map[string]Decision{
		"present": w.model.AssignPhoto([]Face{f}, map[string]bool{PersonKey(synthP): true}, nil)[0],
		"is_not":  w.model.AssignPhoto([]Face{f}, nil, map[int64][]string{f.ID: {synthP}})[0],
	} {
		if !d.Accepted || d.Key != "g-2" || d.Cluster != 21 || !assignNear(d.Score, 0.46) || d.Runner != 0 {
			t.Errorf("%s: decision %+v, want accepted into g-2 at 0.46 with runner 0", name, d)
		}
	}
	if d := w.model.AssignPhoto([]Face{f}, map[string]bool{PersonKey(synthP): false}, nil)[0]; d.Accepted {
		t.Errorf("present[p-A] = false still excluded A: %+v", d)
	}
}

// Item 8: an identity whose clusters all have < MinCoreForAccept core faces
// is not a candidate.
func TestAssignPhotoSkipsIdentitiesWithTooFewCoreFaces(t *testing.T) {
	w := newAssignWorld(t)
	f := w.face([]float64{0.60, 0.30}, w.c, w.a)
	d := w.model.AssignPhoto([]Face{f}, nil, nil)[0]
	if d.Accepted || !assignNear(d.Score, 0.30) {
		t.Fatalf("decision %+v, want pending with score 0.30 (C's 2-face cluster skipped)", d)
	}
}

// Item 8: two new faces of one photo whose best identity is A: only the
// higher-scoring one takes A, whatever their order. On an exact tie (one
// vector, two faces) the lower face id takes it.
func TestAssignPhotoGivesAnIdentityOneFacePerPhoto(t *testing.T) {
	w := newAssignWorld(t)
	low := w.face([]float64{0.50}, w.a)
	high := w.face([]float64{0.60}, w.a)
	d := w.model.AssignPhoto([]Face{low, high}, nil, nil)
	if d[0].FaceID != low.ID || d[1].FaceID != high.ID {
		t.Fatalf("decisions are not in input order: %+v", d)
	}
	if d[0].Accepted || !d[1].Accepted || d[1].Key != PersonKey(synthP) {
		t.Errorf("decisions %+v, want only the 0.60 face accepted into p-A", d)
	}
	tie := w.face([]float64{0.55}, w.a)
	twin := tie
	twin.ID = tie.ID + 1
	d = w.model.AssignPhoto([]Face{twin, tie}, nil, nil)
	if d[0].Score != d[1].Score || d[0].Accepted || !d[1].Accepted || d[1].FaceID != tie.ID {
		t.Errorf("an exact tie: decisions %+v, want only face %d (the lower id) accepted", d, tie.ID)
	}
}

// Attach-tier faces need AcceptLinkAt (0.47); core faces AcceptLink (0.42).
// Ignored faces get a zero decision.
func TestAssignPhotoThresholdsByTier(t *testing.T) {
	w := newAssignWorld(t)
	core := w.face([]float64{0.45}, w.a)
	side := w.face([]float64{0.45}, w.a)
	side.YawDeg = 45
	tiny := w.face([]float64{0.70}, w.b)
	tiny.WidthPx = 30
	d := w.model.AssignPhoto([]Face{core}, nil, nil)[0]
	if !d.Accepted {
		t.Errorf("core face at 0.45: %+v, want accepted", d)
	}
	d = w.model.AssignPhoto([]Face{side}, nil, nil)[0]
	if d.Accepted || !assignNear(d.Score, 0.45) {
		t.Errorf("attach face at 0.45: %+v, want pending", d)
	}
	d = w.model.AssignPhoto([]Face{tiny}, nil, nil)[0]
	if d != (Decision{FaceID: tiny.ID}) {
		t.Errorf("ignored face: %+v, want a zero decision", d)
	}
}

// Score is the max over an identity's clusters, naming the cluster.
func TestModelScoreTakesTheBestClusterOfAnIdentity(t *testing.T) {
	w := newAssignWorld(t)
	f := w.face([]float64{0.20, 0.55, 0.10}, w.a, w.a2, w.b)
	key, cluster, s1, s2 := w.model.Score(f.Vec, nil)
	if key != PersonKey(synthP) || cluster != 41 || !assignNear(s1, 0.55) || !assignNear(s2, 0.10) {
		t.Errorf("Score = %q, %d, %v, %v; want p-A, 41, 0.55, 0.10", key, cluster, s1, s2)
	}
	if key, _, _, _ := w.model.Score(f.Vec, map[string]bool{PersonKey(synthP): true, "g-2": true}); key != "" {
		t.Errorf("everything excluded: best %q, want none", key)
	}
	if key, _, _, _ := (*Model)(nil).Score(f.Vec, nil); key != "" {
		t.Errorf("a nil Model scored %q", key)
	}
}

// RebuildClusters recomputes Sum in id order from stored members, dropping
// faces without a vector and clusters with no core face left. CoreVecs are
// the kept core faces' vectors in Faces order, and CorePhotos their sorted
// distinct photos (an empty photo skipped; attached faces' photos never).
func TestRebuildClustersFromStoredMembers(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	vecs := map[int64][]float32{}
	for _, id := range []int64{1, 2, 3, 4, 5, 8} {
		vecs[id] = s.face(c, 0.7)
	}
	photoOf := map[int64]string{1: "ph-b", 2: "ph-a", 3: "ph-b", 4: "ph-c", 5: "", 8: "ph-d", 99: "ph-e"}
	got := RebuildClusters(
		map[int64][]int64{1: {3, 1, 2}, 5: {5, 99}, 77: {77}},
		map[int64][]int64{1: {8, 4}, 5: {98}},
		vecs, photoOf)
	if len(got) != 2 {
		t.Fatalf("got %d clusters, want 2: %+v", len(got), got)
	}
	if got[0].ID != 1 || !reflect.DeepEqual(got[0].Faces, []int64{1, 2, 3}) || !reflect.DeepEqual(got[0].Attached, []int64{4, 8}) {
		t.Errorf("cluster 1 = %+v, want faces [1 2 3], attached [4 8]", got[0])
	}
	if got[1].ID != 5 || !reflect.DeepEqual(got[1].Faces, []int64{5}) || got[1].Attached != nil {
		t.Errorf("cluster 5 = %+v, want faces [5], no attached", got[1])
	}
	if want := [][]float32{vecs[1], vecs[2], vecs[3]}; !reflect.DeepEqual(got[0].CoreVecs, want) {
		t.Errorf("cluster 1: CoreVecs are not the vectors of faces 1, 2, 3 in order (%d vectors)", len(got[0].CoreVecs))
	}
	if want := []string{"ph-a", "ph-b"}; !reflect.DeepEqual(got[0].CorePhotos, want) {
		t.Errorf("cluster 1: CorePhotos %q, want %q", got[0].CorePhotos, want)
	}
	if len(got[1].CoreVecs) != 1 || len(got[1].CorePhotos) != 0 {
		t.Errorf("cluster 5: %d CoreVecs and CorePhotos %q, want 1 vector and no photo (face 5's is empty)", len(got[1].CoreVecs), got[1].CorePhotos)
	}
	want := make([]float64, Dim)
	for _, id := range []int64{1, 2, 3} {
		AddTo(want, vecs[id])
	}
	if !reflect.DeepEqual(got[0].Sum, want) {
		t.Errorf("cluster 1 Sum differs from Σ faces 1–3 in id order")
	}
	m := NewModel(got, map[int64]string{1: "g-9"}, calibratedP1Params())
	if key, cl, _, _ := m.Score(vecs[1], nil); key != "g-9" || cl != 1 {
		t.Errorf("a Model over rebuilt clusters scores %q in %d, want g-9 in 1", key, cl)
	}
}

// D38 at the Model: a new face scores a cluster by the mean of its
// min(AttachTopK, n) best cosines to the core faces at the candidate, and by
// the cluster mean at p1. Three clusters of three keys: two looks of 5 + 5
// core faces (TestAttachScoresTheTopKCoreFaces' recipe: top-5 0.6959, cluster
// mean 0.5055), exactly 5 core faces at pairwise 0.7, and exactly 3 (C3 of
// TestAttachScoresASmallClusterByAllItsCoreFaces). Each probe scores its own
// cluster clearly best. As a one-face photo at a = AcceptLink, C3's x (mean
// a+0.01) is accepted and y (mean a-0.01) is not.
func TestModelScoresTheTopKCoreFaces(t *testing.T) {
	var s synthSpace
	p := ParamsAuraFaceV1P2
	a := p.AcceptLink
	core, vecs, photoOf := map[int64][]int64{}, map[int64][]float32{}, map[int64]string{}
	add := func(cluster, id int64, v []float64) {
		core[cluster] = append(core[cluster], id)
		vecs[id], photoOf[id] = synthF32(v), synthPhotoID(fmt.Sprintf("m-%d", id))
	}
	c, e1, e2 := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	for k := 0; k < 5; k++ {
		add(1, int64(1+k), s.blend([]float64{math.Sqrt(0.62), math.Sqrt(0.28)}, c, e1))
		add(1, int64(11+k), s.blend([]float64{math.Sqrt(0.62), math.Sqrt(0.28)}, c, e2))
	}
	c5 := s.identity(nil, 0)
	for k := 0; k < 5; k++ {
		add(21, int64(21+k), s.blend([]float64{math.Sqrt(0.7)}, c5))
	}
	c3 := s.identity(nil, 0)
	e := [][]float64{s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)}
	for i := range e {
		add(31, int64(31+i), s.blend([]float64{math.Sqrt(0.75), math.Sqrt(0.25)}, c3, e[i]))
	}
	c3Probe := func(id int64, t1, t2, t3 float64) Face {
		w := []float64{0.45 / math.Sqrt(0.75), (t1 - 0.45) / 0.5, (t2 - 0.45) / 0.5, (t3 - 0.45) / 0.5}
		return synthCore(id, fmt.Sprintf("probe-%d", id), synthF32(s.blend(w, c3, e[0], e[1], e[2])))
	}
	x, y := c3Probe(91, a+0.11, a+0.01, a-0.09), c3Probe(92, a+0.09, a-0.01, a-0.11)
	clusters := RebuildClusters(core, nil, vecs, photoOf)
	keyOf := map[int64]string{1: "g-1", 21: "g-2", 31: "g-3"}
	byID := map[int64]Cluster{}
	for _, cl := range clusters {
		byID[cl.ID] = cl
	}
	// topK is the mean of the min(k, n) highest cosines, summed highest first.
	topK := func(v []float32, cl Cluster, k int) float64 {
		var cos []float64
		for _, id := range cl.Faces {
			cos = append(cos, float64(Dot(v, vecs[id])))
		}
		slices.Sort(cos)
		slices.Reverse(cos)
		cos = cos[:min(k, len(cos))]
		var sum float64
		for _, x := range cos {
			sum += x
		}
		return sum / float64(len(cos))
	}
	probes := []struct {
		name    string
		v       []float32
		cluster int64
	}{
		{"two looks (10 core faces)", synthF32(s.blend([]float64{0.40, 0.72}, c, e1)), 1},
		{"5 core faces", synthF32(s.blend([]float64{0.8}, c5)), 21},
		{"3 core faces, x", x.Vec, 31},
		{"3 core faces, y", y.Vec, 31},
	}
	if got, want := topK(probes[0].v, byID[1], 5), 0.6959; math.Abs(got-want) > 1e-4 {
		t.Fatalf("fixture: two looks: top-5 %v, want %v", got, want)
	}
	if got, want := topK(x.Vec, byID[31], 5), a+0.01; math.Abs(got-want) > 1e-5 {
		t.Fatalf("fixture: x: mean of C3's 3 cosines %v, want %v", got, want)
	}
	for _, set := range []struct {
		name string
		p    Params
	}{{"candidate", p}, {"p1", calibratedP1Params()}} {
		m := NewModel(clusters, keyOf, set.p)
		for _, pr := range probes {
			cl := byID[pr.cluster]
			want := topK(pr.v, cl, set.p.AttachTopK)
			if set.p.AttachTopK == 0 {
				want = DotF64(pr.v, cl.Sum) / float64(len(cl.Faces))
			}
			key, got, s1, _ := m.Score(pr.v, nil)
			if key != keyOf[pr.cluster] || got != pr.cluster || math.Abs(s1-want) > 1e-9 {
				t.Errorf("%s, %s: Score = %q %d %.6f, want %q %d %.6f", set.name, pr.name, key, got, s1, keyOf[pr.cluster], pr.cluster, want)
			}
		}
	}
	m := NewModel(clusters, keyOf, p)
	for _, c := range []struct {
		name string
		f    Face
		want bool
	}{{"x", x, true}, {"y", y, false}} {
		if d := m.AssignPhoto([]Face{c.f}, nil, nil)[0]; d.Accepted != c.want || (c.want && d.Key != "g-3") {
			t.Errorf("%s at AcceptLink %.2f: decision %+v, want accepted %v into g-3", c.name, a, d, c.want)
		}
	}
}
