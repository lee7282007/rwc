package grouping

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func calibNear(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// Nearest rank on integers: P30 of 10 values is the 3rd, P10 the 1st.
func TestQuantilesAreNearestRank(t *testing.T) {
	var xs []float64
	for i := 10; i >= 1; i-- {
		xs = append(xs, float64(i))
	}
	q := QuantilesOf(xs)
	want := Quantiles{N: 10, P10: 1, P30: 3, P50: 5, P90: 9, P99: 10, P995: 10, P999: 10, Max: 10}
	if q != want {
		t.Errorf("quantiles of 1..10 = %+v, want %+v", q, want)
	}
	if q := QuantilesOf(nil); q != (Quantiles{}) {
		t.Errorf("no values give %+v, want zero", q)
	}
	if xs[0] != 10 {
		t.Errorf("QuantilesOf sorted its input in place")
	}
}

// Item 15: same-photo quantiles cover exactly the pairs of core faces of one
// photo: three faces in photo a (3 pairs), two in b (1 pair), one alone in
// c, and an attach face in a that is left out.
func TestSamePhotoPairsCountsExactlyTheSamePhotoPairs(t *testing.T) {
	var s synthSpace
	fam := s.family()
	at := func(id int64, photo string, c []float64) Face { return synthCore(id, photo, s.face(c, 0.81)) }
	i1, i2, i3 := s.identity(fam, 0.2), s.identity(fam, 0.4), s.identity(fam, 0.6)
	faces := []Face{
		at(1, "a", i1), at(2, "a", i2), at(3, "a", i3),
		at(4, "b", i1), at(5, "b", i3),
		at(6, "c", i2),
	}
	faces = append(faces, synthAttach(7, "a", s.face(i1, 0.81)))
	// cos(Ii, Ij) = β-products: i1·i2 = √(0.2·0.4), i1·i3 = √(0.2·0.6), i2·i3 = √(0.4·0.6); faces scale by 0.81.
	c12, c13, c23 := 0.81*math.Sqrt(0.08), 0.81*math.Sqrt(0.12), 0.81*math.Sqrt(0.24)
	q := SamePhotoPairs(faces, ParamsAuraFaceV1)
	if q.N != 4 {
		t.Fatalf("N = %d, want 4 pairs", q.N)
	}
	// Sorted: c12, c13 (twice: a and b), c23.
	if !calibNear(q.P10, c12) || !calibNear(q.P50, c13) || !calibNear(q.Max, c23) {
		t.Errorf("quantiles %+v, want P10 %.4f, P50 %.4f, Max %.4f", q, c12, c13, c23)
	}
}

// BurstPairs takes core faces of a burst member and its representative whose
// boxes overlap (IoU >= 0.5), and nothing else.
func TestBurstPairsTakeOverlappingFacesOfBurstSiblings(t *testing.T) {
	var s synthSpace
	c, other := s.identity(nil, 0), s.identity(nil, 0)
	left := Box{X: 0.1, Y: 0.2, W: 0.2, H: 0.2}
	right := Box{X: 0.6, Y: 0.2, W: 0.2, H: 0.2}
	face := func(id int64, photo string, b Box, v []float32) Face {
		f := synthCore(id, photo, v)
		f.Box = b
		return f
	}
	rep, member := synthPhotoID("burst-0"), synthPhotoID("burst-1")
	faces := []Face{
		face(1, "burst-0", left, s.face(c, 0.9)),
		face(2, "burst-0", right, s.face(other, 0.9)),
		face(3, "burst-1", Box{X: 0.12, Y: 0.2, W: 0.2, H: 0.2}, s.face(c, 0.9)),
		face(4, "burst-1", Box{X: 0.3, Y: 0.6, W: 0.2, H: 0.2}, s.face(other, 0.9)),
		face(5, "single", left, s.face(c, 0.9)),
	}
	burstRep := map[string]string{rep: rep, member: rep}
	q := BurstPairs(faces, burstRep, ParamsAuraFaceV1)
	if q.N != 1 || !calibNear(q.Max, 0.9) {
		t.Errorf("quantiles %+v, want one pair at 0.90 (faces 1 and 3)", q)
	}
}

// BurstPairList is the pairs behind BurstPairs, each with the lower quality
// and the lower raw norm of its two faces; BurstPairs is their quantiles.
func TestBurstPairListCarriesTheLowerQualityAndNorm(t *testing.T) {
	var s synthSpace
	c, other := s.identity(nil, 0), s.identity(nil, 0)
	left := Box{X: 0.1, Y: 0.2, W: 0.2, H: 0.2}
	right := Box{X: 0.6, Y: 0.2, W: 0.2, H: 0.2}
	face := func(id int64, photo string, b Box, q, norm float64, v []float32) Face {
		f := synthCore(id, photo, v)
		f.Box, f.Quality, f.Norm = b, q, norm
		return f
	}
	rep, member := synthPhotoID("burst-0"), synthPhotoID("burst-1")
	faces := []Face{
		face(1, "burst-0", left, 0.50, 20, s.face(c, 0.81)),
		face(2, "burst-0", right, 0.70, 25, s.face(other, 0.64)),
		face(3, "burst-1", Box{X: 0.12, Y: 0.2, W: 0.2, H: 0.2}, 0.38, 14, s.face(c, 0.81)),
		face(4, "burst-1", Box{X: 0.62, Y: 0.2, W: 0.2, H: 0.2}, 0.45, 30, s.face(other, 0.64)),
	}
	burstRep := map[string]string{rep: rep, member: rep}
	pairs := BurstPairList(faces, burstRep, ParamsAuraFaceV1)
	slices.SortFunc(pairs, func(a, b BurstPair) int { return cmp.Compare(a.Cos, b.Cos) })
	if len(pairs) != 2 {
		t.Fatalf("pairs %+v, want 2 (faces 1–3 and 2–4)", pairs)
	}
	if p := pairs[0]; !calibNear(p.Cos, 0.64) || p.MinQuality != 0.45 || p.MinNorm != 25 {
		t.Errorf("pair 2–4 = %+v, want cos 0.64, lower quality 0.45, lower norm 25", p)
	}
	if p := pairs[1]; !calibNear(p.Cos, 0.81) || p.MinQuality != 0.38 || p.MinNorm != 14 {
		t.Errorf("pair 1–3 = %+v, want cos 0.81, lower quality 0.38, lower norm 14", p)
	}
	if q := BurstPairs(faces, burstRep, ParamsAuraFaceV1); q.N != 2 || !calibNear(q.P10, 0.64) || !calibNear(q.Max, 0.81) {
		t.Errorf("BurstPairs %+v, want the two pairs' quantiles", q)
	}
}

// SamePhotoByMoment takes the photos keep admits (here: lens data), and
// counts a burst once. Moment m: its representative m-0 and member m-1 hold
// the same two people (cos 0.70 and 0.72). Moment k: its representative k-0
// holds one face, members k-1 and k-2 hold a pair each (0.30 and 0.35), so
// the smaller photo id stands for k. Photo solo holds three people (pairs
// c12 < c13 < c23). Photo bare has no lens data: its 0.90 pair is left out.
func TestSamePhotoByMomentKeepsLensPhotosAndCountsAMomentOnce(t *testing.T) {
	var s synthSpace
	fam := s.family()
	i1, i2, i3 := s.identity(fam, 0.2), s.identity(fam, 0.4), s.identity(fam, 0.6)
	c12, c13, c23 := 0.81*math.Sqrt(0.08), 0.81*math.Sqrt(0.12), 0.81*math.Sqrt(0.24)
	// Two faces at an exact cosine: √ρ·x + √(1−ρ)·e_u against x itself.
	exact := func(cos float64) ([]float32, []float32) {
		x := s.identity(nil, 0)
		return s.face(x, cos*cos), synthF32(x)
	}
	var faces []Face
	add := func(photo, moment string, vs ...[]float32) {
		for _, v := range vs {
			f := synthCore(int64(len(faces)+1), photo, v)
			f.Moment = synthPhotoID(moment)
			faces = append(faces, f)
		}
	}
	m0a, m0b := exact(0.70)
	m1a, m1b := exact(0.72)
	add("m-0", "m-0", m0a, m0b)
	add("m-1", "m-0", m1a, m1b)
	k1a, k1b := exact(0.30)
	k2a, k2b := exact(0.35)
	add("k-0", "k-0", s.face(s.identity(nil, 0), 0.9))
	add("k-1", "k-0", k1a, k1b)
	add("k-2", "k-0", k2a, k2b)
	add("solo", "solo", s.face(i1, 0.81), s.face(i2, 0.81), s.face(i3, 0.81))
	b1, b2 := exact(0.90)
	add("bare", "bare", b1, b2)
	lens := map[string]bool{}
	for _, tag := range []string{"m-0", "m-1", "k-0", "k-1", "k-2", "solo"} {
		lens[synthPhotoID(tag)] = true
	}
	got := SamePhotoByMoment(faces, ParamsAuraFaceV1, func(photo string) bool { return lens[photo] })

	sorted := func(xs ...float64) []float64 { slices.Sort(xs); return xs }
	check := func(name string, q Quantiles, want []float64) {
		t.Helper()
		if q.N != len(want) || !calibNear(q.P10, want[0]) || !calibNear(q.Max, want[len(want)-1]) || !calibNear(q.P50, want[(len(want)+1)/2-1]) {
			t.Errorf("%s = %+v, want the quantiles of %v", name, q, want)
		}
	}
	kPair := 0.30
	if synthPhotoID("k-2") < synthPhotoID("k-1") {
		kPair = 0.35
	}
	check("All", got.All, sorted(0.70, 0.72, 0.30, 0.35, c12, c13, c23))
	check("OnePhoto", got.OnePhoto, sorted(0.70, kPair, c12, c13, c23))
	check("MaxPerMoment", got.MaxPerMoment, sorted(0.72, 0.35, c23))
	if all := SamePhotoByMoment(faces, ParamsAuraFaceV1, func(string) bool { return true }); all.All.N != 8 || !calibNear(all.All.Max, 0.90) {
		t.Errorf("keep-all All = %+v, want 8 pairs up to 0.90", all.All)
	}
}

// The impurity curve also counts faces: at 0.45 the impure cluster of A and B
// holds 8 of the 14 faces in visible clusters (C's 6 are pure), though it is
// 1 of 2 visible clusters. D's two faces (support 2) are in no visible
// cluster and count nowhere.
func TestImpurityCurveCountsFaces(t *testing.T) {
	var s synthSpace
	fam := s.family()
	a, b := s.identity(fam, 0.6), s.identity(fam, 0.6)
	var faces []Face
	for k := 0; k < 4; k++ {
		photo := "p" + string(rune('0'+k))
		faces = append(faces, synthCore(int64(1+k), photo, s.face(a, 0.8)), synthCore(int64(11+k), photo, s.face(b, 0.8)))
	}
	faces = append(faces, s.faces(s.identity(nil, 0), 0.8, 21, 6, "c")...)
	faces = append(faces, s.faces(s.identity(nil, 0), 0.8, 31, 2, "d")...)
	rows := ImpurityCurve(faces, ParamsAuraFaceV1, []float64{0.55, 0.45}, 2)
	if r := rows[0]; r.Visible != 3 || r.Impure != 0 || r.VisibleFaces != 14 || r.ImpureFaces != 0 || r.ImpureFaceShare != 0 {
		t.Errorf("0.55: %+v, want 3 visible pure clusters holding 14 faces", r)
	}
	if r := rows[1]; r.Visible != 2 || r.Impure != 1 || r.VisibleFaces != 14 || r.ImpureFaces != 8 || !calibNear(r.ImpureFaceShare, 8.0/14) || !calibNear(r.ImpureShare, 0.5) {
		t.Errorf("0.45: %+v, want 1 of 2 visible clusters impure, 8 of 14 faces", r)
	}
}

// Item 15: the impurity curve, run without the same-photo cannot-link. A and
// B (4 faces each, cos 0.80 inside) always appear together (photos p0–p3)
// and have cross cosine 0.48: at 0.55 and 0.65 they are two pure clusters,
// at 0.45 and 0.40 one impure cluster, which the cannot-link would block.
func TestImpurityCurveRisesAsTheThresholdFalls(t *testing.T) {
	var s synthSpace
	fam := s.family()
	a, b := s.identity(fam, 0.6), s.identity(fam, 0.6)
	var faces []Face
	for k := 0; k < 4; k++ {
		photo := "p" + string(rune('0'+k))
		faces = append(faces, synthCore(int64(1+k), photo, s.face(a, 0.8)), synthCore(int64(11+k), photo, s.face(b, 0.8)))
	}
	rows := ImpurityCurve(faces, ParamsAuraFaceV1, []float64{0.65, 0.55, 0.45, 0.40}, 2)
	if len(rows) != 4 {
		t.Fatalf("%d rows, want 4", len(rows))
	}
	wantImpure := []int{0, 0, 1, 1}
	wantVisible := []int{2, 2, 1, 1}
	for i, r := range rows {
		if r.Impure != wantImpure[i] || r.Visible != wantVisible[i] {
			t.Errorf("threshold %.2f: impure %d of %d visible, want %d of %d", r.Threshold, r.Impure, r.Visible, wantImpure[i], wantVisible[i])
		}
		if i > 0 && r.Impure < rows[i-1].Impure {
			t.Errorf("impure fell from %d to %d as the threshold fell to %.2f", rows[i-1].Impure, r.Impure, r.Threshold)
		}
	}
	if rows[2].Blocked == 0 || rows[1].Blocked != 0 {
		t.Errorf("blocked %d at 0.45 and %d at 0.55, want > 0 and 0", rows[2].Blocked, rows[1].Blocked)
	}
	if !reflect.DeepEqual(rows[1].Top, []int{4, 4}) || !reflect.DeepEqual(rows[2].Top, []int{8}) {
		t.Errorf("top sizes %v and %v, want [4 4] and [8]", rows[1].Top, rows[2].Top)
	}
	if rows[2].ImpureShare != 1 || rows[1].ImpureShare != 0 || rows[1].SingletonShare != 0 {
		t.Errorf("rows %+v / %+v: want impure share 1 at 0.45, 0 at 0.55, no singletons", rows[2], rows[1])
	}
}

// The nearest-neighbour histogram uses each core face's best cosine to
// another moment: faces 1 and 2 share a burst moment (cos 0.90 between
// them), so their best is face 3 at 0.64, bin floor(1.64·20) = 32. Face 4
// is at 0.3·√0.9 ≈ 0.285 to faces 1 and 2: bin 25. The attach face (0.90 to
// faces 1 and 2) is left out.
func TestNNHistogramSkipsTheSameMoment(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	burst := synthPhotoID("burst-0")
	f1, f2 := synthCore(1, "burst-0", s.face(c, 0.9)), synthCore(2, "burst-1", s.face(c, 0.9))
	f2.Moment = burst
	f3 := synthCore(3, "solo", s.face(c, 0.64*0.64/0.9))
	f4 := synthCore(4, "other", synthF32(s.blend([]float64{0.3}, c)))
	side := synthAttach(5, "side", s.face(c, 0.9))
	bins := NNHistogram([]Face{f1, f2, f3, f4, side}, ParamsAuraFaceV1, 3)
	want := make([]int, 40)
	want[32], want[25] = 3, 1
	if !reflect.DeepEqual(bins, want) {
		t.Errorf("bins %v, want 3 in bin 32 and 1 in bin 25", bins)
	}
}

// TierReport: CoreShare is core over faces with an embedding; quality
// quantiles skip unknown quality; width quantiles take every embedded face.
func TestTierReportCountsTiersAndQuantiles(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	var faces []Face
	for i := 1; i <= 10; i++ {
		f := synthCore(int64(i), "t", s.face(c, 0.8))
		f.Quality = float64(i) / 10 // 0.1 … 1.0
		f.WidthPx = float64(30 + 10*i)
		faces = append(faces, f)
	}
	unknown := synthCore(11, "t", s.face(c, 0.8))
	unknown.Quality = -1
	blank := synthCore(12, "t", nil)
	faces = append(faces, unknown, blank)
	tc := TierReport(faces, calibratedP1Params())
	// Core: quality >= 0.30 and width >= 64 → i = 4…10 (7 faces). Ignored:
	// i = 1 (0.1 < 0.15) and the blank face. Attach: i = 2, 3 and unknown.
	if tc.Core != 7 || tc.Attach != 3 || tc.Ignored != 2 {
		t.Errorf("tiers %d/%d/%d, want 7 core, 3 attach, 2 ignored", tc.Core, tc.Attach, tc.Ignored)
	}
	if !calibNear(tc.CoreShare, 7.0/11) || tc.Embedded != 11 {
		t.Errorf("CoreShare = %v of %d embedded, want 7/11 of 11", tc.CoreShare, tc.Embedded)
	}
	if tc.Quality.N != 10 || !calibNear(tc.Quality.P30, 0.3) || !calibNear(tc.Quality.P10, 0.1) {
		t.Errorf("quality %+v, want 10 values with P10 0.1 and P30 0.3", tc.Quality)
	}
	// Widths 40…130 and the unknown-quality face's 120: the 4th of 11 is 70.
	if tc.Width.N != 11 || tc.Width.P30 != 70 || tc.Width.Max != 130 {
		t.Errorf("width %+v, want 11 values, P30 70, max 130", tc.Width)
	}
	if empty := TierReport(nil, calibratedP1Params()); empty.CoreShare != 0 {
		t.Errorf("no faces: CoreShare %v, want 0", empty.CoreShare)
	}
}

// Item 15: leave-one-out takes the face out of its own cluster first. Four
// faces of P (pairwise 0.40) score (S − f)·f/(n − 1) = 0.40, not
// S·f/n = 0.55: pending at link 0.50, right at 0.35. A wrongly named
// cluster makes the answer wrong, and a face's own pin never names its own
// cluster.
func TestLeaveOneOutRemovesTheFacesOwnContribution(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := s.faces(c, 0.4, 1, 4, "p")
	var pins []Pin
	sum := make([]float64, Dim)
	for _, f := range faces {
		pins = append(pins, Pin{FaceID: f.ID, PersonID: synthP})
		AddTo(sum, f.Vec)
	}
	res := Result{Clusters: []Cluster{{ID: 1, Faces: []int64{1, 2, 3, 4}, Sum: sum}}}
	rows := LeaveOneOut(faces, pins, res, calibratedP1Params(), []float64{0.50, 0.35}, []float64{0.08})
	want := []LOOResult{{Link: 0.50, Margin: 0.08, Pending: 4}, {Link: 0.35, Margin: 0.08, Right: 4}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows %+v, want %+v", rows, want)
	}
	// Face 1 is pinned to Q instead: its cluster is still P by the other
	// three pins, so face 1 is wrong; the others stay right.
	pins[0].PersonID = synthQ
	rows = LeaveOneOut(faces, pins, res, calibratedP1Params(), []float64{0.35}, []float64{0.08})
	if want := []LOOResult{{Link: 0.35, Margin: 0.08, Right: 3, Wrong: 1}}; !reflect.DeepEqual(rows, want) {
		t.Errorf("one face of Q in P's cluster: %+v, want %+v", rows, want)
	}
	// One P pin, one Q pin and two unpinned faces: without its own pin, face
	// 1 (P) sees a cluster of Q and is wrong; counting it would tie P and Q
	// and name the cluster P (id asc). Face 2 (Q) sees P and is wrong too.
	pins = []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 2, PersonID: synthQ}}
	rows = LeaveOneOut(faces, pins, res, calibratedP1Params(), []float64{0.35}, []float64{0.08})
	if want := []LOOResult{{Link: 0.35, Margin: 0.08, Wrong: 2}}; !reflect.DeepEqual(rows, want) {
		t.Errorf("one P and one Q pin: %+v, want %+v", rows, want)
	}
}

// looResult is res's clusters given by their faces, with sums from faces.
func looResult(faces []Face, groups ...[]int64) Result {
	vec := map[int64][]float32{}
	for _, f := range faces {
		vec[f.ID] = f.Vec
	}
	var res Result
	for _, g := range groups {
		c := Cluster{ID: slices.Min(g), Faces: slices.Sorted(slices.Values(g)), Sum: make([]float64, Dim)}
		for _, id := range c.Faces {
			AddTo(c.Sum, vec[id])
		}
		res.Clusters = append(res.Clusters, c)
	}
	return res
}

// LeaveOneOut scores with p's scorer (contract D38). Own cluster: two looks
// of 5 + 5 core faces pinned to P (within a look cos 0.90, across 0.62);
// without itself a face's top-5 is (4·0.90 + 0.62)/5 = 0.844 and its cluster
// mean (4·0.90 + 5·0.62)/9 = 0.744, so at link 0.80 every face is Right at the
// candidate and Pending at p1. Another cluster: P's face f has cos 0.74 to
// its 4 other faces and Q (unpinned) has 5 faces at cos 0.70 to f and 5 at
// 0.10, so Q's top-5 is 0.70 and its cluster mean 0.40. At link 0.55 and
// margin 0.05, f is Pending at the candidate (0.74 − 0.70) and Right at p1.
func TestLeaveOneOutUsesTheScorerOfP(t *testing.T) {
	var s synthSpace
	c, e1, e2 := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	var faces []Face
	var pins []Pin
	for k := 0; k < 5; k++ {
		faces = append(faces,
			synthCore(int64(1+k), fmt.Sprintf("l1-%d", k), synthF32(s.blend([]float64{math.Sqrt(0.62), math.Sqrt(0.28)}, c, e1))),
			synthCore(int64(11+k), fmt.Sprintf("l2-%d", k), synthF32(s.blend([]float64{math.Sqrt(0.62), math.Sqrt(0.28)}, c, e2))))
	}
	for _, f := range faces {
		pins = append(pins, Pin{FaceID: f.ID, PersonID: synthP})
	}
	res := looResult(faces, []int64{1, 2, 3, 4, 5, 11, 12, 13, 14, 15})
	for _, set := range []struct {
		name string
		p    Params
		want LOOResult
	}{
		{"candidate", ParamsAuraFaceV1P2, LOOResult{Link: 0.80, Margin: 0.05, Right: 10}},
		{"p1", calibratedP1Params(), LOOResult{Link: 0.80, Margin: 0.05, Pending: 10}},
	} {
		if rows := LeaveOneOut(faces, pins, res, set.p, []float64{0.80}, []float64{0.05}); !reflect.DeepEqual(rows, []LOOResult{set.want}) {
			t.Errorf("two looks, %s: rows %+v, want %+v", set.name, rows, set.want)
		}
	}

	f := s.blend([]float64{1}, s.identity(nil, 0))
	faces = []Face{synthCore(21, "f", synthF32(f))}
	pins = []Pin{{FaceID: 21, PersonID: synthP}}
	for k := 0; k < 4; k++ {
		faces = append(faces, synthCore(int64(22+k), fmt.Sprintf("p-%d", k), synthF32(s.blend([]float64{0.74}, f))))
		pins = append(pins, Pin{FaceID: int64(22 + k), PersonID: synthP})
	}
	for k := 0; k < 5; k++ {
		faces = append(faces,
			synthCore(int64(31+k), fmt.Sprintf("q-near-%d", k), synthF32(s.blend([]float64{0.70}, f))),
			synthCore(int64(41+k), fmt.Sprintf("q-far-%d", k), synthF32(s.blend([]float64{0.10}, f))))
	}
	res = looResult(faces, []int64{21, 22, 23, 24, 25}, []int64{31, 32, 33, 34, 35, 41, 42, 43, 44, 45})
	// P's other faces: own (0.74 + 3·0.5476)/4 = 0.596 (both scorers), Q
	// 0.74·0.70 = 0.518 by top-5 and 0.74·0.40 = 0.296 by cluster mean: Right.
	for _, set := range []struct {
		name string
		p    Params
		want LOOResult
	}{
		{"candidate", ParamsAuraFaceV1P2, LOOResult{Link: 0.55, Margin: 0.05, Right: 4, Pending: 1}},
		{"p1", calibratedP1Params(), LOOResult{Link: 0.55, Margin: 0.05, Right: 5}},
	} {
		if rows := LeaveOneOut(faces, pins, res, set.p, []float64{0.55}, []float64{0.05}); !reflect.DeepEqual(rows, []LOOResult{set.want}) {
			t.Errorf("the runner-up cluster, %s: rows %+v, want %+v", set.name, rows, set.want)
		}
	}
}

// LeaveOneOut's runner-up skips split siblings (D38), judged once on res's
// clusters as given. A1 (faces 1–5) and A2 (faces 11–15) are a sibling pair
// (TestAttachRunnerUpSkipsSplitSiblings' vectors); face 6 joins A1 with cos
// 0.70 to A1's faces and 0.68 to A2's. A1's faces are pinned to P. A1 with
// face 6 is linked (25·0.46 + 5·0.68)/30 ≈ 0.497 to A2, so the two are
// siblings unless they share a core photo or are two persons. Face 6, without
// itself, scores 0.70 against A1 and 0.68 against A2: Right only when A2 is
// skipped. A1's other faces score about 0.84 against A1 and are always Right.
// Siblings are eligible clusters (§2 of the p2 brief): an A2 of 2 core faces
// is still scored, as every cluster is, but is no sibling. Core photos are
// compared sorted: in the late case A1's face 5 and A2's face 11 share a photo
// whose id sorts before every other, so in face order it is A1's 5th photo
// and A2's 1st, and a merge walk over the photos unsorted would miss it.
func TestLeaveOneOutRunnerUpSkipsSplitSiblings(t *testing.T) {
	p := ParamsAuraFaceV1P2
	noSplit := p
	noSplit.SplitLink = 0
	for _, c := range []struct {
		name          string
		cooccur, late bool
		a2Pin         string
		a2            []int64
		p             Params
		right         int
	}{
		{"siblings", false, false, "", []int64{11, 12, 13, 14, 15}, p, 6},
		{"A2 shares a core photo with A1", true, false, "", []int64{11, 12, 13, 14, 15}, p, 5},
		{"A2 shares a core photo with A1, late in face order", false, true, "", []int64{11, 12, 13, 14, 15}, p, 5},
		{"A2 pinned to another person", false, false, synthQ, []int64{11, 12, 13, 14, 15}, p, 5},
		{"SplitLink 0", false, false, "", []int64{11, 12, 13, 14, 15}, noSplit, 5},
		{"A2 has 2 core faces", false, false, "", []int64{11, 12}, p, 5},
	} {
		sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
		if c.cooccur {
			sp.faces[5].PhotoID, sp.faces[5].Moment = sp.faces[0].PhotoID, sp.faces[0].Moment
		}
		if c.late {
			sp.faces[4].PhotoID, sp.faces[4].Moment = "0-shared", "0-shared"
			sp.faces[5].PhotoID, sp.faces[5].Moment = "0-shared", "0-shared"
		}
		six := sp.probe(6, 0.6, 0.70, 0.68)
		six.YawDeg = 0
		faces := append(slices.Clone(sp.faces), six)
		if c.late {
			var a1, a2 []string // the core photos in face order
			for _, f := range faces {
				if f.ID < 11 {
					a1 = append(a1, f.PhotoID)
				} else {
					a2 = append(a2, f.PhotoID)
				}
			}
			if slices.IsSorted(a1) || !sortedDisjoint(a1, a2) {
				t.Fatalf("%s: fixture: unsorted, the shared photo must be out of order and missed (A1 %v, A2 %v)", c.name, a1, a2)
			}
		}
		var pins []Pin
		for _, id := range []int64{1, 2, 3, 4, 5, 6} {
			pins = append(pins, Pin{FaceID: id, PersonID: synthP})
		}
		if c.a2Pin != "" {
			for _, id := range []int64{11, 12, 13, 14, 15} {
				pins = append(pins, Pin{FaceID: id, PersonID: c.a2Pin})
			}
		}
		res := looResult(faces, []int64{1, 2, 3, 4, 5, 6}, c.a2)
		if link := sumLink(res.Clusters[0].Sum, 6, res.Clusters[1].Sum, float64(len(c.a2))); math.Abs(link-0.4967) > 1e-3 {
			t.Fatalf("%s: fixture: link %v, want 0.497", c.name, link)
		}
		want := LOOResult{Link: p.AcceptLink, Margin: p.AcceptMargin, Right: c.right, Pending: 6 - c.right}
		if c.a2Pin != "" {
			want.Right += 5 // A2's own faces: about 0.84 against A2, 0.46 against A1
		}
		rows := LeaveOneOut(faces, pins, res, c.p, []float64{p.AcceptLink}, []float64{p.AcceptMargin})
		if !reflect.DeepEqual(rows, []LOOResult{want}) {
			t.Errorf("%s: rows %+v, want %+v", c.name, rows, want)
		}
	}
}

// LeaveOneOut's runner-up skips the siblings of a best cluster that comes
// after them (TestAttachRunnerUpSkipsTheSiblingsOfALaterBest's vectors). The
// pinned faces are in A2 now: face 16 joins A2 with cos 0.70 to A2's faces and
// 0.68 to A1's, A2's faces 11–16 are pinned to P, and A1 is unpinned. A1 comes
// first (ID 1) and A2 (ID 11) is best for every pinned face. Face 16, without
// itself, scores 0.70 against A2 and 0.68 against A1: Right only when the
// relation is kept both ways and looked up for A2. With SplitLink 0, A1 counts
// (margin 0.02) and face 16 is Pending. A2's other faces score about 0.82
// against A2 and 0.46 against A1, and are always Right.
func TestLeaveOneOutRunnerUpSkipsTheSiblingsOfALaterBest(t *testing.T) {
	p := ParamsAuraFaceV1P2
	noSplit := p
	noSplit.SplitLink = 0
	for _, c := range []struct {
		name  string
		p     Params
		right int
	}{
		{"siblings", p, 6},
		{"SplitLink 0", noSplit, 5},
	} {
		sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
		f := sp.probe(16, 0.6, 0.68, 0.70)
		f.YawDeg = 0
		faces := append(slices.Clone(sp.faces), f)
		var pins []Pin
		for _, id := range []int64{11, 12, 13, 14, 15, 16} {
			pins = append(pins, Pin{FaceID: id, PersonID: synthP})
		}
		res := looResult(faces, []int64{1, 2, 3, 4, 5}, []int64{11, 12, 13, 14, 15, 16})
		if link := sumLink(res.Clusters[0].Sum, 5, res.Clusters[1].Sum, 6); math.Abs(link-0.4967) > 1e-3 {
			t.Fatalf("%s: fixture: link %v, want 0.497", c.name, link)
		}
		if toA1, toA2 := meanCos(sp.faces[:5], f.Vec), meanCos(sp.faces[5:], f.Vec); math.Abs(toA1-0.68) > 1e-5 || math.Abs(toA2-0.70) > 1e-5 {
			t.Fatalf("%s: fixture: face 16 scores %v (A1) and %v (A2), want 0.68 and 0.70", c.name, toA1, toA2)
		}
		want := LOOResult{Link: p.AcceptLink, Margin: p.AcceptMargin, Right: c.right, Pending: 6 - c.right}
		rows := LeaveOneOut(faces, pins, res, c.p, []float64{p.AcceptLink}, []float64{p.AcceptMargin})
		if !reflect.DeepEqual(rows, []LOOResult{want}) {
			t.Errorf("%s: rows %+v, want %+v", c.name, rows, want)
		}
	}
}

// LeaveOneOut names a pinned face's own cluster without that face's pin for
// that face only: the faces after it see the cluster's own name again. At p1,
// A1 (faces 1–5, cos 0.87 inside) and A2 (faces 11–15, 0.85 inside) are 0.46
// apart. Face 1 is A1's only pin (P) and A2's faces are all pinned to P, so
// both clusters are P's. Face 1 sees A1 unnamed (#1) at 0.87 over A2 (P) at
// 0.46, margin 0.41: Wrong. Each A2 face sees A2 at 0.85 and A1, P again, as
// the same person: runner-up 0, Right. Were A1 still unnamed after face 1,
// every A2 face would have runner-up 0.46 and margin 0.39 < 0.40: Pending.
// Clusters of one pin are common among real labels.
func TestLeaveOneOutNamesTheOwnClusterWithoutTheFacesPinForThatFaceOnly(t *testing.T) {
	sp := newSiblingPair(uniformR(0.46))
	pins := []Pin{{FaceID: 1, PersonID: synthP}}
	for _, id := range []int64{11, 12, 13, 14, 15} {
		pins = append(pins, Pin{FaceID: id, PersonID: synthP})
	}
	res := looResult(sp.faces, []int64{1, 2, 3, 4, 5}, []int64{11, 12, 13, 14, 15})
	if link := sumLink(res.Clusters[0].Sum, 5, res.Clusters[1].Sum, 5); math.Abs(link-0.46) > 1e-5 {
		t.Fatalf("fixture: link %v, want 0.46", link)
	}
	rows := LeaveOneOut(sp.faces, pins, res, calibratedP1Params(), []float64{0.50}, []float64{0.40})
	if want := []LOOResult{{Link: 0.50, Margin: 0.40, Right: 5, Wrong: 1}}; !reflect.DeepEqual(rows, want) {
		t.Errorf("rows %+v, want %+v", rows, want)
	}
}

// looDigest is a SHA-256 over LeaveOneOut's rows: links, margins and counts.
func looDigest(rows []LOOResult) string {
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%.2f %.2f %d %d %d\n", r.Link, r.Margin, r.Right, r.Wrong, r.Pending)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
}

// looP1World is a seeded library and its Run at p1 with pins: a third of the
// faces of the 20 most frequent identities are pinned to their identity's
// person (identities 0 and 1 share one), and one face in 31 of them to the
// next identity's person instead.
func looP1World(t *testing.T) ([]Face, []Pin, Result) {
	t.Helper()
	w := synthLibrary(20261004, 3000, 60)
	person := func(id int) string { return fmt.Sprintf("%08x-0000-4000-8000-%012x", max(id, 1), max(id, 1)) }
	var pins []Pin
	for _, f := range w.Faces {
		switch id := w.Identity[f.ID]; {
		case id < 20 && f.ID%31 == 0:
			pins = append(pins, Pin{FaceID: f.ID, PersonID: person(id + 1)})
		case id < 20 && f.ID%3 == 0:
			pins = append(pins, Pin{FaceID: f.ID, PersonID: person(id)})
		}
	}
	return w.Faces, pins, runAt(t, w.Faces, pins, calibratedP1Params(), 4)
}

// Characterization of Stage C at p1 (contract D38): LeaveOneOut's rows at
// calibratedP1Params() over a seeded library with pins, on facecalib's grid.
// The digest was taken on HEAD 9a230418's LeaveOneOut (the cluster mean and
// the plain runner-up; its signature had no Params), before it gained p: at
// p1 the new code must give HEAD's counts.
func TestLeaveOneOutAtP1IsUnchanged(t *testing.T) {
	faces, pins, res := looP1World(t)
	var links []float64
	for i := 0; i <= 30; i++ {
		links = append(links, math.Round((0.40+0.01*float64(i))*100)/100)
	}
	margins := []float64{0.03, 0.05, 0.08, 0.10, 0.12}
	rows := LeaveOneOut(faces, pins, res, calibratedP1Params(), links, margins)
	const want = "2e214c48da40164876a2a2f8ff2509216253eef58a9a8d821e9b19e05a4f1d77"
	if got := looDigest(rows); got != want {
		t.Errorf("LeaveOneOut digest %s, want %s (first rows %+v)", got, want, rows[:3])
	}
}

// ---- Gate A after the repeat (the p2 brief §6.2–§6.3) ----

// BlockBootstrap resamples whole blocks. With blocks of 3, 1 and 2 values,
// every resample of 3 blocks holds 3 to 9 values (a value-level resample
// always holds 6). All three draws are the 1-value block, or all the 3-value
// block, in 1/27 of the resamples each, so the 50th and the 1950th of 2000
// resample lengths (nearest-rank 2.5% and 97.5%) are 3 and 9. The same seed
// gives the same interval; no blocks give (0, 0).
func TestBlockBootstrapIsDeterministicAndResamplesBlocks(t *testing.T) {
	blocks := [][]float64{{0, 0, 0}, {1}, {2, 2}}
	count := func(xs []float64) float64 { return float64(len(xs)) }
	if lo, hi := BlockBootstrap(blocks, count, 2000, 20261007); lo != 3 || hi != 9 {
		t.Errorf("resample lengths: interval [%v, %v], want [3, 9] (whole blocks)", lo, hi)
	}
	mean := func(xs []float64) float64 {
		var s float64
		for _, x := range xs {
			s += x
		}
		return s / float64(len(xs))
	}
	values := [][]float64{{0.1, 0.9}, {0.4}, {0.2, 0.3, 0.8}, {0.7}, {0.5, 0.6}}
	lo1, hi1 := BlockBootstrap(values, mean, 2000, 7)
	lo2, hi2 := BlockBootstrap(values, mean, 2000, 7)
	if lo1 != lo2 || hi1 != hi2 || !(lo1 < hi1) {
		t.Errorf("seed 7 twice: [%v, %v] and [%v, %v], want the same non-empty interval", lo1, hi1, lo2, hi2)
	}
	if lo, hi := BlockBootstrap(nil, mean, 2000, 7); lo != 0 || hi != 0 {
		t.Errorf("no blocks: [%v, %v], want [0, 0]", lo, hi)
	}
}

// The impostor level (Appendix A rule 3): P99 from 1000 pairs, the 11th
// highest from 200 to 999, thin evidence below 200. LevelOf applies the
// same rule to a resample of any size.
func TestImpostorLevelPicksP99Or11thHighest(t *testing.T) {
	desc := func(n int) []float64 { // n/1000 down to 1/1000
		xs := make([]float64, n)
		for i := range xs {
			xs[i] = float64(n-i) / 1000
		}
		return xs
	}
	if lv, how, ok := ImpostorLevel(desc(199)); ok {
		t.Errorf("199 values: level %v (%s), want thin evidence", lv, how)
	}
	for _, c := range []struct {
		n    int
		how  string
		want float64
	}{
		{200, "11th highest", 0.190},
		{999, "11th highest", 0.989},
		{1000, "P99", 0.990}, // nearest rank 990 of 1000
	} {
		lv, how, ok := ImpostorLevel(desc(c.n))
		if !ok || how != c.how || lv != c.want {
			t.Errorf("%d values: level %v (%s, ok %v), want %v (%s)", c.n, lv, how, ok, c.want, c.how)
		}
		if got := LevelOf(desc(c.n), how); got != lv {
			t.Errorf("%d values: LevelOf(%s) = %v, want ImpostorLevel's %v", c.n, how, got, lv)
		}
	}
	for _, c := range []struct {
		name string
		xs   []float64
		how  string
		want float64
	}{
		{"11th highest of 3", []float64{0.3, 0.1, 0.2}, "11th highest", 0.1},
		{"11th highest of 11", desc(11), "11th highest", 0.001},
		{"11th highest of 12", desc(12), "11th highest", 0.002},
		{"11th highest of none", nil, "11th highest", 0},
		{"P99 of none", nil, "P99", 0},
	} {
		if got := LevelOf(c.xs, c.how); got != c.want {
			t.Errorf("%s: LevelOf = %v, want %v", c.name, got, c.want)
		}
	}
}

// The Wilson 95% upper bound (z = 1.96) of rule 3's T_v. With no violating
// face, 381 faces are the fewest that bring it to 1% or below.
func TestWilsonUpper(t *testing.T) {
	if got := WilsonUpper(0, 0); got != 1 {
		t.Errorf("WilsonUpper(0, 0) = %v, want 1", got)
	}
	if got := WilsonUpper(6, 4711); math.Abs(got-0.0027761) > 1e-7 {
		t.Errorf("WilsonUpper(6, 4711) = %v, want 0.0027761", got)
	}
	if got := WilsonUpper(0, 380); !(got > 0.01) {
		t.Errorf("WilsonUpper(0, 380) = %v, want above 0.01", got)
	}
	if got := WilsonUpper(0, 381); !(got <= 0.01) {
		t.Errorf("WilsonUpper(0, 381) = %v, want at most 0.01", got)
	}
	if got := WilsonUpper(1, 610); math.Abs(got-0.009227) > 1e-6 {
		t.Errorf("WilsonUpper(1, 610) = %v, want 0.009227", got)
	}
}

// Violating faces (rule 3's T_v): in a visible cluster of the free run, every
// core member that shares its photo with another member counts, all c of a
// photo with c >= 2. A's five faces are alone in their photos and two more
// A faces share one photo (cos 0.8): at 0.55 the free run holds all seven in
// one visible cluster, 2 of them violating. In TestImpurityCurveCountsFaces's
// library, the impure cluster of A and B at 0.45 holds 8 faces of 4 shared
// photos, all violating; at 0.55 none.
func TestImpurityCurveCountsViolatingFaces(t *testing.T) {
	var s synthSpace
	a := s.identity(nil, 0)
	faces := append(s.faces(a, 0.8, 1, 5, "a"), synthCore(6, "twin", s.face(a, 0.8)), synthCore(7, "twin", s.face(a, 0.8)))
	for name, curve := range map[string]func([]Face, Params, []float64, int) []ImpurityRow{"ImpurityCurve": ImpurityCurve, "ViolatingCurve": ViolatingCurve} {
		if r := curve(faces, ParamsAuraFaceV1P2, []float64{0.55}, 2)[0]; r.Visible != 1 || r.VisibleFaces != 7 || r.Violating != 2 {
			t.Errorf("%s, two of a photo: %+v, want 1 visible cluster of 7 faces, 2 violating", name, r)
		}
	}

	var s2 synthSpace
	fam := s2.family()
	pa, pb := s2.identity(fam, 0.6), s2.identity(fam, 0.6)
	faces = nil
	for k := 0; k < 4; k++ {
		photo := "p" + string(rune('0'+k))
		faces = append(faces, synthCore(int64(1+k), photo, s2.face(pa, 0.8)), synthCore(int64(11+k), photo, s2.face(pb, 0.8)))
	}
	faces = append(faces, s2.faces(s2.identity(nil, 0), 0.8, 21, 6, "c")...)
	rows := ImpurityCurve(faces, ParamsAuraFaceV1P2, []float64{0.55, 0.45}, 2)
	if rows[0].Violating != 0 || rows[1].Violating != 8 {
		t.Errorf("violating %d at 0.55 and %d at 0.45, want 0 and 8", rows[0].Violating, rows[1].Violating)
	}
}

// ViolatingCurve is ImpurityCurve without the cannot-link runs: every row
// field for field, Top included, except Blocked, which stays 0. At 0.45 the
// cannot-link blocks the merge of A and B (TestImpurityCurveRisesAsTheThresholdFalls).
func TestViolatingCurveIsImpurityCurveWithoutBlocked(t *testing.T) {
	var s synthSpace
	fam := s.family()
	a, b := s.identity(fam, 0.6), s.identity(fam, 0.6)
	var faces []Face
	for k := 0; k < 4; k++ {
		photo := "p" + string(rune('0'+k))
		faces = append(faces, synthCore(int64(1+k), photo, s.face(a, 0.8)), synthCore(int64(11+k), photo, s.face(b, 0.8)))
	}
	faces = append(faces, s.faces(s.identity(nil, 0), 0.8, 21, 6, "c")...)
	ts := []float64{0.65, 0.55, 0.45, 0.40}
	want := ImpurityCurve(faces, ParamsAuraFaceV1P2, ts, 2)
	if want[2].Blocked == 0 {
		t.Fatalf("fixture: ImpurityCurve blocks nothing at 0.45: %+v", want[2])
	}
	got := ViolatingCurve(faces, ParamsAuraFaceV1P2, ts, 3)
	for i := range want {
		want[i].Blocked = 0
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ViolatingCurve\n%+v\nwant ImpurityCurve with Blocked 0\n%+v", got, want)
	}
}

// at is f with box b, and with the moment of the photo tagged moment
// (a burst member's moment is its representative) unless moment is "".
func at(f Face, b Box, moment string) Face {
	f.Box = b
	if moment != "" {
		f.Moment = synthPhotoID(moment)
	}
	return f
}

// burstReps maps each member tag to its representative tag, both ways as
// the main database's BurstReps does (a representative maps to itself).
func burstReps(members map[string]string) map[string]string {
	out := map[string]string{}
	for m, r := range members {
		out[synthPhotoID(m)], out[synthPhotoID(r)] = synthPhotoID(r), synthPhotoID(r)
	}
	return out
}

var (
	calibBox = Box{X: 0.3, Y: 0.3, W: 0.2, H: 0.2}
	calibFar = Box{X: 0.7, Y: 0.6, W: 0.2, H: 0.2}
)

// Burst siblings missed (rule 2, information only): over burst matches
// (a face of a member photo and a face of its representative's photo, IoU
// >= 0.5, both non-ignored, both orders), those whose other face is in a shown
// cluster, and of them the ones with no identity. Four bursts against a
// pinless run with a shown cluster S and a hidden cluster H:
//  1. rep face r1 in S; the member photo holds m1 on the same box, in no
//     cluster, and m1x on another box (no match);
//  2. rep face r2 in H; member m2 on the same box, in no cluster;
//  3. rep face r3 in S; member m3 on the same box, ignored (30 px);
//  4. rep face r4 in S; member m4 on the same box, attached to S.
//
// (m1 → r1) counts with no identity, (m4 → r4) and (r4 → m4) count with one.
func TestBurstSiblingsMissedCountsShownMatchesWithNoIdentity(t *testing.T) {
	var s synthSpace
	p := ParamsAuraFaceV1P2
	cS, cH := s.identity(nil, 0), s.identity(nil, 0)
	faces := s.faces(cS, 0.8, 1, 5, "s")
	r1 := at(synthCore(11, "rep-1", s.face(cS, 0.8)), calibBox, "")
	r2 := at(synthCore(12, "rep-2", s.face(cH, 0.8)), calibBox, "")
	r3 := at(synthCore(14, "rep-3", s.face(cS, 0.8)), calibBox, "")
	r4 := at(synthCore(15, "rep-4", s.face(cS, 0.8)), calibBox, "")
	m1 := at(synthAttach(21, "mem-1", s.face(s.identity(nil, 0), 0.8)), calibBox, "rep-1")
	m1x := at(synthAttach(22, "mem-1", s.face(s.identity(nil, 0), 0.8)), calibFar, "rep-1")
	m2 := at(synthAttach(23, "mem-2", s.face(s.identity(nil, 0), 0.8)), calibBox, "rep-2")
	m3 := at(synthCore(24, "mem-3", s.face(cS, 0.8)), calibBox, "rep-3")
	m3.WidthPx = 30
	m4 := at(synthAttach(25, "mem-4", s.face(cS, 0.8)), calibBox, "rep-4")
	faces = append(faces, r1, r2, synthCore(13, "h", s.face(cH, 0.8)), r3, r4, m1, m1x, m2, m3, m4)
	burstRep := burstReps(map[string]string{"mem-1": "rep-1", "mem-2": "rep-2", "mem-3": "rep-3", "mem-4": "rep-4"})
	res := runAt(t, faces, nil, p, 1)

	sc, hc := synthClusterOf(res, 11), synthClusterOf(res, 12)
	switch {
	case sc == nil || sc.Support < p.MinSupport || clusterIDOf(res, 14) != sc.ID || clusterIDOf(res, 15) != sc.ID:
		t.Fatalf("fixture: r1, r3, r4 are not in one shown cluster: %v", synthGroups(res))
	case hc == nil || hc.Support >= p.MinSupport || clusterIDOf(res, 13) != hc.ID:
		t.Fatalf("fixture: r2 is not in a hidden cluster: %v", synthGroups(res))
	case !slices.Contains(sc.Attached, 25):
		t.Fatalf("fixture: m4 is not attached to S: %v", synthGroups(res))
	case clusterIDOf(res, 21) != 0 || clusterIDOf(res, 22) != 0 || clusterIDOf(res, 23) != 0 || res.Tiers[24] != TierIgnored:
		t.Fatalf("fixture: m1, m1x, m2 in a cluster or m3 not ignored: %v", synthGroups(res))
	}
	if n, none := BurstSiblingsMissed(faces, burstRep, res, p); n != 3 || none != 1 {
		t.Errorf("BurstSiblingsMissed = %d, %d; want 3 matches with a shown other face, 1 of them with no identity", n, none)
	}
}

// A face recurs when non-ignored faces of at least 2 other moments are at
// cos in [0.55, 0.95). Each trio is three faces of one centre at the given
// pairwise cosine, one per photo. B's faces are three photos but two moments
// (a burst), so none of them recurs. C's c1 and c2 are near-duplicates (0.96)
// and c3 is at 0.70 to both: only c3 recurs. D's d3 is ignored, so d1 and d2
// do not recur, and d3 never does. A's third face is attach-tier and counts.
func TestRecurringNeedsTwoOtherMoments(t *testing.T) {
	var s synthSpace
	var faces []Face
	var want []int64
	id := int64(0)
	add := func(f Face, recurs bool) {
		faces = append(faces, f)
		if recurs {
			want = append(want, f.ID)
		}
	}
	trio := func(tag string, x float64, recurs bool) {
		c := s.identity(nil, 0)
		for k := 0; k < 3; k++ {
			id++
			add(synthCore(id, fmt.Sprintf("%s-%d", tag, k), s.face(c, x)), recurs)
		}
	}
	trio("in-low", 0.56, true)
	trio("out-low", 0.54, false)
	trio("in-high", 0.94, true)
	trio("out-high", 0.96, false)
	a := s.identity(nil, 0)
	add(synthCore(101, "a-0", s.face(a, 0.7)), true)
	add(synthCore(102, "a-1", s.face(a, 0.7)), true)
	add(synthAttach(103, "a-2", s.face(a, 0.7)), true)
	b := s.identity(nil, 0)
	add(synthCore(111, "b-0", s.face(b, 0.7)), false)
	add(at(synthCore(112, "b-1", s.face(b, 0.7)), Box{}, "b-0"), false)
	add(synthCore(113, "b-2", s.face(b, 0.7)), false)
	c := s.identity(nil, 0)
	add(synthCore(121, "c-0", s.face(c, 0.96)), false)
	add(synthCore(122, "c-1", s.face(c, 0.96)), false)
	add(synthCore(123, "c-2", s.face(c, 0.49/0.96)), true)
	d := s.identity(nil, 0)
	add(synthCore(131, "d-0", s.face(d, 0.7)), false)
	add(synthCore(132, "d-1", s.face(d, 0.7)), false)
	d3 := synthCore(133, "d-2", s.face(d, 0.7))
	d3.WidthPx = 30
	add(d3, false)
	slices.Sort(want)
	for _, workers := range []int{1, 4} {
		got := slices.Sorted(maps.Keys(Recurring(faces, ParamsAuraFaceV1P2, workers)))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%d workers: recurring %v, want %v", workers, got, want)
		}
	}
}

// attachCheckLibrary is a pinless library of crafted burst siblings for
// AttachCheck at the candidate (faces alone in their photos unless stated;
// every member photo's face sits on its representative face's box):
//   - A1 (1–5) and A2 (11–15), split siblings (link SplitLink + 0.01); the
//     member photo of A2's face 11 holds attach face 101 at 0.70 to A1 and
//     0.68 to A2: Sibling;
//   - P (201–207); the member of 201 holds attach 211 (P's look): Right; the
//     member of 202 holds attach 212 (P's look) and P's core 207 on another
//     box, so 212 is no case (P holds another face of its photo);
//   - Q (301–305) and R (311–316, and 707); the member of 301 holds attach 321
//     (R's look): Wrong; the member of 302 holds attach 322 (R's look) and R's
//     core 316 on another box: pass 2b refuses 322 into R, the new-photo rule
//     does not;
//   - N (401–405); the member of 401 holds attach 411 (no one's look): None;
//     the member of 402 holds core 412 (no one's look, a cluster of its own):
//     Pending, while (402 → 412) is no case (412's cluster is not eligible);
//   - K (501–503); the member of 501 holds attach 511: no case, as K keeps 2
//     core faces once the moment is left out;
//   - C (601–607); the member photo of 601 holds C's core 607: two core
//     positives, both Right;
//   - D (701–705); the member photo of 701 holds core 707 (R's look, in R): two
//     core positives, both Wrong.
func attachCheckLibrary() ([]Face, map[string]string, *siblingPair) {
	sp := newSiblingPair(uniformR(ParamsAuraFaceV1P2.SplitLink + 0.01))
	s := &sp.s
	var faces []Face
	for _, f := range sp.faces {
		faces = append(faces, at(f, calibBox, ""))
	}
	sib := at(sp.probe(101, 0.6, 0.70, 0.68), calibBox, "a2-0")
	sib.PhotoID = synthPhotoID("sib-m")
	faces = append(faces, sib)
	members := map[string]string{"sib-m": "a2-0"}
	group := func(first int64, n int, tag string, c []float64) {
		for k := 0; k < n; k++ {
			faces = append(faces, at(synthCore(first+int64(k), fmt.Sprintf("%s-%d", tag, k), s.face(c, 0.8)), calibBox, ""))
		}
	}
	member := func(f Face, photo, rep string, b Box) {
		f = at(f, b, rep)
		f.PhotoID = synthPhotoID(photo)
		faces = append(faces, f)
		members[photo] = rep
	}
	cP, cQ, cR, cN, cK, cC, cD := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	group(201, 6, "p", cP)
	member(synthAttach(211, "", s.face(cP, 0.8)), "p-m", "p-0", calibBox)
	member(synthAttach(212, "", s.face(cP, 0.8)), "p-x", "p-1", calibBox)
	member(synthCore(207, "", s.face(cP, 0.8)), "p-x", "p-1", calibFar)
	group(301, 5, "q", cQ)
	group(311, 5, "r", cR)
	member(synthAttach(321, "", s.face(cR, 0.8)), "q-m", "q-0", calibBox)
	member(synthAttach(322, "", s.face(cR, 0.8)), "q-m2", "q-1", calibBox)
	member(synthCore(316, "", s.face(cR, 0.8)), "q-m2", "q-1", calibFar)
	group(401, 5, "n", cN)
	member(synthAttach(411, "", s.face(s.identity(nil, 0), 0.8)), "n-m", "n-0", calibBox)
	member(synthCore(412, "", s.face(s.identity(nil, 0), 0.8)), "n-p", "n-1", calibBox)
	group(501, 3, "k", cK)
	member(synthAttach(511, "", s.face(cK, 0.8)), "k-m", "k-0", calibBox)
	group(601, 6, "c", cC)
	member(synthCore(607, "", s.face(cC, 0.8)), "c-m", "c-0", calibBox)
	group(701, 5, "d", cD)
	member(synthCore(707, "", s.face(cR, 0.8)), "d-m", "d-0", calibBox)
	return faces, burstReps(members), sp
}

// AttachCheck replays pass 2b and the new-photo rule on certain positives,
// leave-moment-out (the p2 brief §6.3): Right, Sibling, Wrong and None/
// Pending, the cases it skips, and pass 2b's refusal, which only the pass 2b
// rule has.
func TestAttachCheckOutcomes(t *testing.T) {
	p := ParamsAuraFaceV1P2
	faces, burstRep, _ := attachCheckLibrary()
	res := runAt(t, faces, nil, p, 1)
	for id, want := range map[int64]int64{
		1: 1, 5: 1, 11: 11, 15: 11, 201: 201, 207: 201, 301: 301, 311: 311, 316: 311, 707: 311,
		401: 401, 412: 412, 501: 501, 503: 501, 601: 601, 607: 601, 701: 701, 705: 701,
	} {
		if got := clusterIDOf(res, id); got != want {
			t.Fatalf("fixture: face %d in cluster %d, want %d: %v", id, got, want, synthGroups(res))
		}
	}
	want := AttachCheckResult{
		Attach2b:  CheckCounts{N: 5, Right: 1, Sibling: 1, Wrong: 1, None: 2},
		CoreNew:   CheckCounts{N: 5, Right: 2, Wrong: 2, None: 1},
		AttachNew: CheckCounts{N: 5, Right: 1, Sibling: 1, Wrong: 2, None: 1},
	}
	for _, workers := range []int{1, 3} {
		if got := AttachCheck(faces, burstRep, res, p, workers); got != want {
			t.Errorf("%d workers: AttachCheck = %+v\nwant %+v", workers, got, want)
		}
	}
}

// Leave-moment-out (§2 of the p2 brief): every core face of the moment
// leaves every cluster, with its vector, its part of the sum and its photo.
// In attachCheckLibrary, moment p-1 holds P's 202 (photo p-1) and 207 (photo
// p-x): P keeps 5 core faces and 5 photos, its sum is theirs, and no other
// cluster is touched. Moment d-0 touches D (701) and R (707).
func TestLeaveMomentOutTakesTheMomentsCoreFacesOut(t *testing.T) {
	p := ParamsAuraFaceV1P2
	faces, _, _ := attachCheckLibrary()
	res := runAt(t, faces, nil, p, 1)
	v := newCalibView(faces, res, p)
	vec, photo := map[int64][]float32{}, map[int64]string{}
	for _, f := range faces {
		vec[f.ID], photo[f.ID] = f.Vec, f.PhotoID
	}
	check := func(moment string, kept map[int64][]int64) {
		t.Helper()
		red := v.leaveOut(synthPhotoID(moment))
		if len(red) != len(kept) {
			t.Fatalf("%s: %d clusters touched, want %d", moment, len(red), len(kept))
		}
		for id, ids := range kept {
			r, ok := red[v.pos[id]]
			if !ok {
				t.Fatalf("%s: cluster %d untouched", moment, id)
			}
			sum := make([]float64, Dim)
			var photos []string
			for _, f := range ids {
				AddTo(sum, vec[f])
				photos = append(photos, photo[f])
			}
			slices.Sort(photos)
			if len(r.core) != len(ids) || !reflect.DeepEqual(r.photos, photos) {
				t.Errorf("%s: cluster %d keeps %d core faces and photos %d, want %d and %d", moment, id, len(r.core), len(r.photos), len(ids), len(photos))
			}
			for d := range sum {
				if math.Abs(sum[d]-r.sum[d]) > 1e-9 {
					t.Errorf("%s: cluster %d: sum[%d] = %v, want %v (the kept faces' sum)", moment, id, d, r.sum[d], sum[d])
					break
				}
			}
		}
	}
	check("p-1", map[int64][]int64{201: {201, 203, 204, 205, 206}})
	check("d-0", map[int64][]int64{701: {702, 703, 704, 705}, 311: {311, 312, 313, 314, 315, 316}})
	if red := v.leaveOut(synthPhotoID("no such moment")); len(red) != 0 {
		t.Errorf("an unknown moment touches %d clusters", len(red))
	}
}

// Split siblings are judged in the leave-moment-out view. A1 and A2 (link
// SplitLink + 0.01) share one core photo, a1-0, holding A1's face 1 and A2's
// face 11 on two boxes, so in res they are no siblings. The burst member of
// a1-0 holds an attach face on 11's box at 0.70 to A1 and 0.68 to A2. With
// the moment a1-0 left out the two clusters no longer share a photo: they are
// siblings, the runner-up is 0, and the face goes to A1, T's sibling. Judged
// on res, the runner-up would be 0.68 and the face None.
func TestAttachCheckJudgesSiblingsInTheView(t *testing.T) {
	p := ParamsAuraFaceV1P2
	sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
	var faces []Face
	for _, f := range sp.faces {
		faces = append(faces, at(f, calibBox, ""))
	}
	faces[5].PhotoID, faces[5].Moment, faces[5].Box = faces[0].PhotoID, faces[0].Moment, calibFar // face 11 into a1-0
	f := at(sp.probe(31, 0.6, 0.70, 0.68), calibFar, "a1-0")
	f.PhotoID = synthPhotoID("a1-m")
	faces = append(faces, f)
	res := runAt(t, faces, nil, p, 1)
	sp.checkApart(t, "shared photo", res)
	got := AttachCheck(faces, burstReps(map[string]string{"a1-m": "a1-0"}), res, p, 2)
	if want := (CheckCounts{N: 1, Sibling: 1}); got.Attach2b != want || got.AttachNew != want {
		t.Errorf("AttachCheck = %+v, want %+v in both attach classes (siblings once a1-0 is left out)", got, want)
	}
}

// With nothing left out, AttachCheck's decision for a face is the Model's
// and pass 2b's, cluster for cluster (the p2 brief §6.3 item 5): the sibling
// pair at SplitLink ± 0.01 and "mean below, one pair above" (§4.5), and a
// tie. In the tie, X1 (1–5) and X2 (11–15) are siblings of one look on
// separate axes, so the face scores them exactly alike: all three take the
// smaller key, X1.
func TestAttachCheckMatchesTheProductionRules(t *testing.T) {
	p := ParamsAuraFaceV1P2
	sl := p.SplitLink
	meanBelow := make([]float64, 5)
	meanBelow[0] = (sl + 0.02) / math.Sqrt(0.47)
	for j := 1; j < 5; j++ {
		meanBelow[j] = (5*(sl-0.01) - (sl + 0.02)) / (4 * math.Sqrt(0.47))
	}
	type world struct {
		name  string
		faces []Face
		att   Face
		want  int64
	}
	var worlds []world
	for _, c := range []struct {
		name string
		r    []float64
		want int64
	}{
		{"sibling (link SplitLink + 0.01)", uniformR(sl + 0.01), 1},
		{"not a sibling (link SplitLink - 0.01)", uniformR(sl - 0.01), 0},
		{"mean below, one pair above", meanBelow, 0},
	} {
		sp := newSiblingPair(c.r)
		worlds = append(worlds, world{c.name, sp.faces, sp.probe(31, 0.6, 0.70, 0.68), c.want})
	}
	var s synthSpace
	cX, e1, e2 := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	alpha, beta := math.Sqrt(0.46), math.Sqrt(0.40)
	var tie []Face
	for k := 0; k < 5; k++ {
		tie = append(tie,
			synthCore(int64(1+k), fmt.Sprintf("x1-%d", k), synthF32(s.blend([]float64{alpha, beta}, cX, e1))),
			synthCore(int64(11+k), fmt.Sprintf("x2-%d", k), synthF32(s.blend([]float64{alpha, beta}, cX, e2))))
	}
	w1 := (0.70 - 0.6*alpha) / beta
	worlds = append(worlds, world{"a tie", tie, synthAttach(31, "tie", synthF32(s.blend([]float64{0.6, w1, w1}, cX, e1, e2))), 1})

	if x1, x2 := Dot(worlds[3].att.Vec, tie[0].Vec), Dot(worlds[3].att.Vec, tie[1].Vec); x1 != x2 {
		t.Fatalf("a tie: fixture: the face scores X1 at %v and X2 at %v", x1, x2)
	}
	for _, w := range worlds {
		faces := append(slices.Clone(w.faces), w.att)
		res := runAt(t, faces, nil, p, 1)
		var core [][]int64
		for _, c := range res.Clusters {
			core = append(core, c.Faces)
		}
		if !reflect.DeepEqual(core, [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}}) {
			t.Fatalf("%s: fixture: core groups %v", w.name, core)
		}
		cv := newCalibView(faces, res, p)
		id, s1, s2 := cv.judge(w.att.Vec, "")
		view := int64(0)
		if s1 >= p.AttachLink && s1-s2 >= p.AttachMargin {
			view = id
		}
		keyOf := map[int64]string{}
		for j, c := range cv.cl {
			keyOf[c.id] = cv.keys[j]
		}
		m := NewModel(res.Clusters, keyOf, p)
		key, mcl, ms1, ms2 := m.Score(w.att.Vec, nil)
		model := int64(0)
		if d := m.AssignPhoto([]Face{w.att}, nil, nil)[0]; d.Accepted {
			model = d.Cluster
		}
		if key != keyOf[id] || mcl != id || ms1 != s1 || ms2 != s2 {
			t.Errorf("%s: Model.Score = %d %v %v, AttachCheck's view %d %v %v", w.name, mcl, ms1, ms2, id, s1, s2)
		}
		if pass2b := clusterIDOf(res, 31); view != w.want || model != w.want || pass2b != w.want {
			t.Errorf("%s: AttachCheck %d, Model %d, pass 2b %d; want %d", w.name, view, model, pass2b, w.want)
		}
	}
}

// outsiderResult is a hand-built pinless result: each group is a cluster's
// core faces, then after a 0 its attached faces, with the given support. Sums
// are summed from the core faces; tiers are ClassifyTier's under p.
func outsiderResult(faces []Face, p Params, groups []struct {
	ids     []int64
	support int
}) Result {
	vec := map[int64][]float32{}
	res := Result{Tiers: map[int64]Tier{}}
	for _, f := range faces {
		vec[f.ID] = f.Vec
		res.Tiers[f.ID] = ClassifyTier(f, p)
	}
	for _, g := range groups {
		i := slices.Index(g.ids, 0)
		core, att := g.ids, []int64(nil)
		if i >= 0 {
			core, att = g.ids[:i], g.ids[i+1:]
		}
		c := Cluster{ID: slices.Min(core), Faces: slices.Sorted(slices.Values(core)), Attached: slices.Sorted(slices.Values(att)),
			Sum: make([]float64, Dim), Support: g.support}
		for _, id := range c.Faces {
			AddTo(c.Sum, vec[id])
		}
		res.Clusters = append(res.Clusters, c)
	}
	slices.SortFunc(res.Clusters, func(a, b Cluster) int { return cmp.Compare(a.ID, b.ID) })
	return res
}

// Outsiders under a hand-built result at the candidate (the p2 brief §6.3
// item 6). X1 (1–6) and X2 (11–17) are look-alikes (cos 0.72 across, 0.80
// within). g (7) and g2 (8), attached to X1 at 0.594 to its faces, share
// photos with X2's f (16, a lens photo) and f2 (17, no lens data), at 0.467:
// X1 is contaminated, as f has 6 members of X1 at 0.72. C (21–25, gC 26
// attached) mirrors it with photo Q's hQ (27), which is ignored (30 px), so
// C is not. D (31–35) holds core z (36) at 0.52 and attached w (37) at 0.50
// to the others: isolated. E (41–44, support 4) and H (51–55, support 2)
// hold isolated faces too but are too small or hidden. M (61–66) and N (71–75,
// h2 76 attached) share lens photo L2 through h1 (66, at 0.52 to N) and h2.
// Lens photo L3 holds C's 21, D's 31 and an ignored k (81, C's look). T2
// (91–100) is two looks, five faces each; u (101, in U 101–104) shares lens
// photo L4 with T2's 96, at 0.66 to T2's first look and 0.10 to its second.
// Known pairs: f → X1, g → X2, h1 → N, h2 → M, 21 → D, 31 → C, u → T2, 96 →
// U. f scores X1 at 0.72 under every rule; h1 scores N at 0.52, which only
// pass 2a's 0.50 takes; u scores T2 at 0.66 by top-5 but 0.38 by the cluster
// mean, which only pass 2a uses.
func TestOutsidersContaminationIsolationKnown(t *testing.T) {
	var s synthSpace
	p := ParamsAuraFaceV1P2
	a, b := math.Sqrt(0.72), math.Sqrt(0.08)
	cX, dX1, dX2 := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	cC, dC1, dC2 := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	cD, cE, cH, cM, cN := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	v := func(w []float64, dirs ...[]float64) []float32 { return synthF32(s.blend(w, dirs...)) }
	var faces []Face
	add := func(f Face, photo string) {
		if photo != "" {
			f.PhotoID, f.Moment = synthPhotoID(photo), synthPhotoID(photo)
		}
		faces = append(faces, f)
	}
	for k := int64(1); k <= 6; k++ {
		add(synthCore(k, fmt.Sprintf("x1-%d", k), v([]float64{a, b}, cX, dX1)), "")
	}
	add(synthAttach(7, "", v([]float64{0.55, 0.45}, cX, dX1)), "fg")
	add(synthAttach(8, "", v([]float64{0.55, 0.45}, cX, dX1)), "fg2")
	for k := int64(11); k <= 15; k++ {
		add(synthCore(k, fmt.Sprintf("x2-%d", k), v([]float64{a, b}, cX, dX2)), "")
	}
	add(synthCore(16, "", v([]float64{a, b}, cX, dX2)), "fg")
	add(synthCore(17, "", v([]float64{a, b}, cX, dX2)), "fg2")
	add(synthCore(21, "", v([]float64{a, b}, cC, dC1)), "l3")
	for k := int64(22); k <= 25; k++ {
		add(synthCore(k, fmt.Sprintf("c-%d", k), v([]float64{a, b}, cC, dC1)), "")
	}
	add(synthAttach(26, "", v([]float64{0.55, 0.45}, cC, dC1)), "q")
	hQ := synthCore(27, "", v([]float64{a, b}, cC, dC2))
	hQ.WidthPx = 30
	add(hQ, "q")
	add(synthCore(31, "", s.face(cD, 0.8)), "l3")
	for k := int64(32); k <= 35; k++ {
		add(synthCore(k, fmt.Sprintf("d-%d", k), s.face(cD, 0.8)), "")
	}
	add(synthCore(36, "z", v([]float64{0.52 / math.Sqrt(0.8)}, cD)), "")
	add(synthAttach(37, "w", v([]float64{0.50 / math.Sqrt(0.8)}, cD)), "")
	for k := int64(41); k <= 43; k++ {
		add(synthCore(k, fmt.Sprintf("e-%d", k), s.face(cE, 0.8)), "")
	}
	add(synthCore(44, "e-odd", s.face(s.identity(nil, 0), 0.8)), "")
	for k := int64(51); k <= 54; k++ {
		add(synthCore(k, fmt.Sprintf("h-%d", k), s.face(cH, 0.8)), "")
	}
	add(synthCore(55, "h-odd", s.face(s.identity(nil, 0), 0.8)), "")
	for k := int64(61); k <= 65; k++ {
		add(synthCore(k, fmt.Sprintf("m-%d", k), s.face(cM, 0.8)), "")
	}
	add(synthCore(66, "", v([]float64{0.75, 0.52 / math.Sqrt(0.8)}, cM, cN)), "l2")
	for k := int64(71); k <= 75; k++ {
		add(synthCore(k, fmt.Sprintf("n-%d", k), s.face(cN, 0.8)), "")
	}
	add(synthAttach(76, "", v([]float64{0.70}, cN)), "l2")
	k := synthCore(81, "", v([]float64{a, b}, cC, dC1))
	k.WidthPx = 30
	add(k, "l3")
	dNear, dFar, cU := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	for k := int64(91); k <= 95; k++ {
		add(synthCore(k, fmt.Sprintf("t2-%d", k), v([]float64{0.9}, dNear)), "")
	}
	add(synthCore(96, "", v([]float64{0.9}, dFar)), "l4")
	for k := int64(97); k <= 100; k++ {
		add(synthCore(k, fmt.Sprintf("t2-%d", k), v([]float64{0.9}, dFar)), "")
	}
	add(synthCore(101, "", v([]float64{0.66 / 0.9, 0.1 / 0.9, 0.6}, dNear, dFar, cU)), "l4")
	for k := int64(102); k <= 104; k++ {
		add(synthCore(k, fmt.Sprintf("u-%d", k), v([]float64{0.9}, cU)), "")
	}
	vec := map[int64][]float32{}
	for _, f := range faces {
		vec[f.ID] = f.Vec
	}
	for _, c := range []struct {
		a, b int64
		want float64
	}{{1, 16, 0.72}, {1, 2, 0.80}, {7, 1, 0.594}, {7, 16, 0.467}, {66, 71, 0.52}, {66, 61, 0.671}, {66, 76, 0.407}, {76, 71, 0.626}, {36, 31, 0.52}, {37, 31, 0.50}, {101, 91, 0.66}, {101, 96, 0.10}} {
		if d := float64(Dot(vec[c.a], vec[c.b])); math.Abs(d-c.want) > 1e-3 {
			t.Fatalf("fixture: cos(%d, %d) = %.4f, want %.3f", c.a, c.b, d, c.want)
		}
	}

	res := outsiderResult(faces, p, []struct {
		ids     []int64
		support int
	}{
		{[]int64{1, 2, 3, 4, 5, 6, 0, 7, 8}, 8},
		{[]int64{11, 12, 13, 14, 15, 16, 17}, 7},
		{[]int64{21, 22, 23, 24, 25, 0, 26}, 6},
		{[]int64{31, 32, 33, 34, 35, 36, 0, 37}, 7},
		{[]int64{41, 42, 43, 44}, 4},
		{[]int64{51, 52, 53, 54, 55}, 2},
		{[]int64{61, 62, 63, 64, 65, 66}, 6},
		{[]int64{71, 72, 73, 74, 75, 0, 76}, 6},
		{[]int64{91, 92, 93, 94, 95, 96, 97, 98, 99, 100}, 10},
		{[]int64{101, 102, 103, 104}, 4},
	})
	lens := map[string]bool{synthPhotoID("fg"): true, synthPhotoID("l2"): true, synthPhotoID("l3"): true, synthPhotoID("l4"): true}
	want := OutsiderCounts{Contaminated: 1, GroupFaces: 50, IsolatedCore: 1, IsolatedAttached: 1,
		KnownPairs: 8, Known2a: 2, Known2b: 2, KnownNewCore: 2, KnownNewAttach: 2}
	for _, workers := range []int{1, 3} {
		if got := Outsiders(faces, res, p, func(photo string) bool { return lens[photo] }, workers); got != want {
			t.Errorf("%d workers: Outsiders = %+v\nwant %+v", workers, got, want)
		}
	}
}

// Collisions runs every pass without a same-photo check and counts, over
// visible clusters, what attached faces add to a photo beyond its core
// faces. A (1–5, and 6 and 7 in one photo "twin") is visible: attach face 11
// shares A's photo a-0 (excess 1), 12 is alone (none), and 13 shares "twin"
// with two core faces (3 members, 2 core: excess 1). H (21–23, two of them
// one moment) is hidden, so its attached 24 in 23's photo counts nowhere.
func TestCollisionsCountsAttachedExcessOnly(t *testing.T) {
	var s synthSpace
	p := ParamsAuraFaceV1P2
	cA, cH := s.identity(nil, 0), s.identity(nil, 0)
	faces := s.faces(cA, 0.8, 1, 5, "a")
	faces = append(faces, synthCore(6, "twin", s.face(cA, 0.8)), synthCore(7, "twin", s.face(cA, 0.8)),
		synthAttach(11, "a-0", s.face(cA, 0.8)), synthAttach(12, "b", s.face(cA, 0.8)), synthAttach(13, "twin", s.face(cA, 0.8)),
		synthCore(21, "h-0", s.face(cH, 0.8)), at(synthCore(22, "h-1", s.face(cH, 0.8)), Box{}, "h-0"), synthCore(23, "h-2", s.face(cH, 0.8)),
		synthAttach(24, "h-2", s.face(cH, 0.8)))
	for _, workers := range []int{1, 4} {
		if attached, collisions := Collisions(faces, p, workers); attached != 3 || collisions != 2 {
			t.Errorf("%d workers: Collisions = %d attached, %d collisions; want 3 and 2", workers, attached, collisions)
		}
	}
	if res := runAt(t, faces, nil, p, 1); res.Stats.AttachRefused == 0 {
		t.Errorf("fixture: Run refuses no attach face (stats %+v)", res.Stats)
	}
}

// The free run (Collisions) drops every same-photo check and keeps the rest,
// at p1 here, whose pass 2a links at 0.40: pass 1 puts A's two faces of photo
// "twin" (6, 7) together; pass 2a merges the small S (11, 12: 0.45 to A's
// faces) though its 11 shares A's photo a-0; and pass 2b attaches z (21) to A
// though A holds a-1. Run does none of these.
func TestFreeRunHasNoSamePhotoChecks(t *testing.T) {
	var s synthSpace
	p := calibratedP1Params()
	cA, dS := s.identity(nil, 0), s.identity(nil, 0)
	faces := s.faces(cA, 0.8, 1, 5, "a")
	sm := func(id int64, photo string) Face {
		return synthCore(id, photo, synthF32(s.blend([]float64{0.45 / math.Sqrt(0.8), math.Sqrt(0.8 - 0.45*0.45/0.8)}, cA, dS)))
	}
	faces = append(faces, synthCore(6, "twin", s.face(cA, 0.8)), synthCore(7, "twin", s.face(cA, 0.8)),
		sm(11, "a-0"), sm(12, "s-1"), synthAttach(21, "a-1", s.face(cA, 0.8)))
	free, err := run(faces, nil, p, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := synthGroups(free); !reflect.DeepEqual(got, [][]int64{{1, 2, 3, 4, 5, 6, 7, 11, 12, 21}}) {
		t.Errorf("free run: groups %v, want one: A with 6, 7, S and z", got)
	}
	strict := runAt(t, faces, nil, p, 1)
	if synthTogether(strict, 6, 7) || synthTogether(strict, 1, 11) || synthTogether(strict, 1, 21) {
		t.Errorf("Run: groups %v, want 6 and 7 apart, S apart from A and z refused", synthGroups(strict))
	}
}

// samePhotoMomentLibrary is TestSamePhotoByMomentKeepsLensPhotosAndCountsAMomentOnce's
// library, its lens photos, and the pair cosines it is built on.
func samePhotoMomentLibrary() (faces []Face, lens map[string]bool, kPair float64, solo []float64) {
	var s synthSpace
	fam := s.family()
	i1, i2, i3 := s.identity(fam, 0.2), s.identity(fam, 0.4), s.identity(fam, 0.6)
	exact := func(cos float64) ([]float32, []float32) {
		x := s.identity(nil, 0)
		return s.face(x, cos*cos), synthF32(x)
	}
	add := func(photo, moment string, vs ...[]float32) {
		for _, v := range vs {
			f := synthCore(int64(len(faces)+1), photo, v)
			f.Moment = synthPhotoID(moment)
			faces = append(faces, f)
		}
	}
	m0a, m0b := exact(0.70)
	m1a, m1b := exact(0.72)
	add("m-0", "m-0", m0a, m0b)
	add("m-1", "m-0", m1a, m1b)
	k1a, k1b := exact(0.30)
	k2a, k2b := exact(0.35)
	add("k-0", "k-0", s.face(s.identity(nil, 0), 0.9))
	add("k-1", "k-0", k1a, k1b)
	add("k-2", "k-0", k2a, k2b)
	add("solo", "solo", s.face(i1, 0.81), s.face(i2, 0.81), s.face(i3, 0.81))
	b1, b2 := exact(0.90)
	add("bare", "bare", b1, b2)
	lens = map[string]bool{}
	for _, tag := range []string{"m-0", "m-1", "k-0", "k-1", "k-2", "solo"} {
		lens[synthPhotoID(tag)] = true
	}
	kPair = 0.30
	if synthPhotoID("k-2") < synthPhotoID("k-1") {
		kPair = 0.35
	}
	return faces, lens, kPair, []float64{0.81 * math.Sqrt(0.08), 0.81 * math.Sqrt(0.12), 0.81 * math.Sqrt(0.24)}
}

// SamePhotoMoments is SamePhotoByMoment's OnePhoto set kept by moment, in
// moment id order: moment m's representative photo (0.70), moment k's
// smaller photo id, and photo solo's three pairs; the photo without lens data
// is left out. Concatenated, it is OnePhoto.
func TestSamePhotoMomentsConcatIsOnePhoto(t *testing.T) {
	faces, lens, kPair, solo := samePhotoMomentLibrary()
	keep := func(photo string) bool { return lens[photo] }
	blocks := SamePhotoMoments(faces, ParamsAuraFaceV1P2, keep)
	byMoment := map[string][]float64{synthPhotoID("m-0"): {0.70}, synthPhotoID("k-0"): {kPair}, synthPhotoID("solo"): solo}
	moments := slices.Sorted(maps.Keys(byMoment))
	if len(blocks) != len(moments) {
		t.Fatalf("%d blocks, want %d (one per moment with lens data)", len(blocks), len(moments))
	}
	var all []float64
	for i, m := range moments {
		got := slices.Sorted(slices.Values(blocks[i]))
		want := byMoment[m]
		if len(got) != len(want) {
			t.Fatalf("block %d: %v, want %v", i, got, want)
		}
		for j := range got {
			if !calibNear(got[j], want[j]) {
				t.Errorf("block %d: %v, want %v (moments in id order)", i, got, want)
				break
			}
		}
		all = append(all, blocks[i]...)
	}
	if got, want := QuantilesOf(all), SamePhotoByMoment(faces, ParamsAuraFaceV1P2, keep).OnePhoto; got != want {
		t.Errorf("concatenated blocks %+v, want OnePhoto %+v", got, want)
	}
}

// BurstPairList numbers each pair's burst by the rank of its representative's
// id among the representatives that have a pair, in id order. Burst b2's
// member face sits on another box, so b2 has no pair and no number; b16 has
// two pairs (two faces in each photo). b1's and b16's representatives sort
// the other way round from their members, so a number by member photo shows.
func TestBurstPairListNumbersBurstsInIdOrder(t *testing.T) {
	var s synthSpace
	var faces []Face
	id := int64(0)
	add := func(photo, moment string, b Box, c []float64) {
		id++
		faces = append(faces, at(synthCore(id, photo, s.face(c, 0.9)), b, moment))
	}
	left, right := Box{X: 0.1, Y: 0.2, W: 0.2, H: 0.2}, Box{X: 0.6, Y: 0.2, W: 0.2, H: 0.2}
	for _, tag := range []string{"b1", "b2", "b16"} {
		c, d := s.identity(nil, 0), s.identity(nil, 0)
		add(tag+"-rep", "", left, c)
		switch tag {
		case "b2":
			add(tag+"-mem", tag+"-rep", right, c)
		case "b16":
			add(tag+"-rep", "", right, d)
			add(tag+"-mem", tag+"-rep", left, c)
			add(tag+"-mem", tag+"-rep", right, d)
		default:
			add(tag+"-mem", tag+"-rep", left, c)
		}
	}
	if (synthPhotoID("b1-rep") < synthPhotoID("b16-rep")) == (synthPhotoID("b1-mem") < synthPhotoID("b16-mem")) {
		t.Fatal("fixture: b1 and b16 sort alike by representative and by member")
	}
	burstRep := burstReps(map[string]string{"b1-mem": "b1-rep", "b2-mem": "b2-rep", "b16-mem": "b16-rep"})
	ranked := []string{synthPhotoID("b1-rep"), synthPhotoID("b16-rep")}
	slices.Sort(ranked)
	want := map[int]int{slices.Index(ranked, synthPhotoID("b1-rep")): 1, slices.Index(ranked, synthPhotoID("b16-rep")): 2}
	got := map[int]int{}
	for _, bp := range BurstPairList(faces, burstRep, ParamsAuraFaceV1P2) {
		got[bp.Burst]++
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pairs per burst number %v, want %v (b1 one pair, b16 two, b2 none; numbered in representative id order)", got, want)
	}
}

// judge is AttachCheck's decision for one face with the core faces of moment
// left out (none for ""), nothing excluded: the best cluster's ID (0 for
// none), s1 and s2.
func (v *calibView) judge(vec []float32, moment string) (id int64, s1, s2 float64) {
	best, s1, s2, _ := v.decide(vec, v.leaveOut(moment), -1, v.scratch())
	if best < 0 {
		return 0, 0, 0
	}
	return v.cl[best].id, s1, s2
}
