package grouping

import (
	"crypto/sha256"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// runDigest is a SHA-256 over a canonical text of a Run result: every tier in
// face-id order, each cluster in ID order with its ID, Faces, Attached and
// Support, and the counts Core, Attach, Ignored, Clusters, Visible, Blocked,
// Pass2Merges and Attached. It holds no float (membership is robust to
// arm64/amd64 rounding) and none of the fields D38 added.
func runDigest(res Result) string {
	var b strings.Builder
	ids := make([]int64, 0, len(res.Tiers))
	for id := range res.Tiers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		fmt.Fprintf(&b, "t %d %d\n", id, res.Tiers[id])
	}
	for _, c := range res.Clusters {
		fmt.Fprintf(&b, "c %d f %v a %v s %d\n", c.ID, c.Faces, c.Attached, c.Support)
	}
	st := res.Stats
	fmt.Fprintf(&b, "n %d %d %d %d %d %d %d %d\n",
		st.Core, st.Attach, st.Ignored, st.Clusters, st.Visible, st.Blocked, st.Pass2Merges, st.Attached)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
}

// synthDeterminismPins is TestRunIsDeterministic's pin pattern: identity 0's
// faces with id%4 == 0 are pinned to synthP, the others with id%7 == 0 are
// is_not synthP.
func synthDeterminismPins(w synthWorld) []Pin {
	var pins []Pin
	for _, f := range w.Faces {
		switch {
		case w.Identity[f.ID] == 0 && f.ID%4 == 0:
			pins = append(pins, Pin{FaceID: f.ID, PersonID: synthP})
		case w.Identity[f.ID] == 0 && f.ID%7 == 0:
			pins = append(pins, Pin{FaceID: f.ID, IsNot: []string{synthP}})
		}
	}
	return pins
}

// Characterization of p1 (contract D38). The digests were taken at HEAD
// 9a230418, before cluster.go changed for the p2 candidate: the node built
// from HEAD runs p1 with the new pass 2b (AttachTopK 0, SplitLink 0) until
// Gate A's GO, so its clusters must stay exactly HEAD's. In seed 3's library
// the pinned person keeps two eligible clusters, and skipping the best
// identity's other cluster as runner-up decides attachments there: of eight
// 3000-face libraries it is the one whose result changes when that cluster
// counts (TestAttachRunnerUpSkipsTheBestPersonsOtherClusters is the direct case).
func TestRunAtP1IsUnchanged(t *testing.T) {
	for _, c := range []struct {
		seed              uint64
		faces, identities int
		want              string
	}{
		{20261004, 3000, 60, "fb626f4c570fc9e9283779ff8277b89287f1cb57c1c470c4b38b26c26dab7743"},
		{5, 600, 30, "8f8b89de0dcac35f1721b7c576c644b3ae3ef955c249af21f0d11b32ef65fbd0"},
		{3, 3000, 60, "0511df720f0ef67ceafb724c79f288f9b035267d62705562e79fe553eee3cedc"},
	} {
		w := synthLibrary(c.seed, c.faces, c.identities)
		pins := synthDeterminismPins(w)
		for _, workers := range []int{1, 4} {
			res, err := Run(w.Faces, pins, calibratedP1Params(), workers)
			if err != nil {
				t.Fatal(err)
			}
			if got := runDigest(res); got != c.want {
				t.Errorf("seed %d, %d workers: digest %s, want %s (stats %+v)", c.seed, workers, got, c.want, res.Stats)
			}
		}
	}
}

// runAt runs Run at p on workers, failing the test on error.
func runAt(t *testing.T, faces []Face, pins []Pin, p Params, workers int) Result {
	t.Helper()
	res, err := Run(faces, pins, p, workers)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return res
}

// clusterIDOf is the ID of the cluster holding face id, 0 for none.
func clusterIDOf(res Result, id int64) int64 {
	if c := synthClusterOf(res, id); c != nil {
		return c.ID
	}
	return 0
}

// D38's top-k score: one cluster of two looks (5 + 5 core faces, within a
// look cos 0.90, across 0.62: one cluster in pass 1 at StrictLink 0.50, 0.55
// and 0.60). The attach face is at 0.6959 to look 1 and 0.3150 to look 2: its
// top-5 is 0.696 and clears AttachLink, while the cluster mean, 0.5055, is
// below it (and below the fallback's 0.60).
func TestAttachScoresTheTopKCoreFaces(t *testing.T) {
	var s synthSpace
	c, e1, e2 := s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)
	var faces []Face
	for k := 0; k < 5; k++ {
		faces = append(faces,
			synthCore(int64(1+k), fmt.Sprintf("m1-%d", k), synthF32(s.blend([]float64{math.Sqrt(0.62), math.Sqrt(0.28)}, c, e1))),
			synthCore(int64(11+k), fmt.Sprintf("m2-%d", k), synthF32(s.blend([]float64{math.Sqrt(0.62), math.Sqrt(0.28)}, c, e2))))
	}
	att := synthAttach(31, "x", synthF32(s.blend([]float64{0.40, 0.72}, c, e1)))
	if d := Dot(att.Vec, faces[0].Vec); math.Abs(float64(d)-0.6959) > 1e-4 {
		t.Fatalf("fixture: cos(attach, look 1) = %v, want 0.6959", d)
	}
	vecOf := map[int64][]float32{}
	var corePhotos []string
	for _, f := range faces {
		vecOf[f.ID] = f.Vec
		corePhotos = append(corePhotos, f.PhotoID)
	}
	slices.Sort(corePhotos)
	faces = append(faces, att)
	p := ParamsAuraFaceV1P2
	for _, workers := range []int{1, 4} {
		res := runAt(t, faces, nil, p, workers)
		if len(res.Clusters) != 1 || len(res.Clusters[0].Faces) != 10 {
			t.Fatalf("%d workers: fixture: groups %v, want one cluster of the 10 core faces", workers, synthGroups(res))
		}
		cl := res.Clusters[0]
		if !reflect.DeepEqual(cl.Attached, []int64{31}) {
			t.Errorf("%d workers: Attached = %v, want [31] (top-5 0.696 >= AttachLink %.2f)", workers, cl.Attached, p.AttachLink)
		}
		if len(cl.CoreVecs) != 10 || len(cl.CorePhotos) != 10 {
			t.Fatalf("%d workers: %d CoreVecs and %d CorePhotos, want 10 each", workers, len(cl.CoreVecs), len(cl.CorePhotos))
		}
		// CorePhotos feed sortedDisjoint (split siblings), so they must be
		// sorted; CoreVecs[k] is the vector of Faces[k].
		if !reflect.DeepEqual(cl.CorePhotos, corePhotos) {
			t.Errorf("%d workers: CorePhotos are not the core faces' photos, sorted (sorted: %v)", workers, slices.IsSorted(cl.CorePhotos))
		}
		for k, id := range cl.Faces {
			if !reflect.DeepEqual(cl.CoreVecs[k], vecOf[id]) {
				t.Errorf("%d workers: CoreVecs[%d] is not the vector of Faces[%d] (face %d)", workers, k, k, id)
				break
			}
		}
	}
	mean := p
	mean.AttachTopK = 0
	if res := runAt(t, faces, nil, mean, 1); clusterIDOf(res, 31) != 0 {
		t.Errorf("AttachTopK 0: face 31 attached, want none (the cluster mean 0.5055 < AttachLink %.2f)", mean.AttachLink)
	}
}

// With fewer than AttachTopK core faces the score is the mean of all of
// them. C3 is 3 core faces at pairwise 0.75 (one shown, eligible cluster); x
// has cosines (a+0.11, a+0.01, a-0.09) to them, mean a+0.01, and attaches; y
// has (a+0.09, a-0.01, a-0.11), mean a-0.01, and does not (a = AttachLink).
// Dividing by AttachTopK, padding with the best cosine or taking the top 1
// would get one of them wrong. A face with cosine t_i to C3's face i is
// 0.45/√0.75·c + Σ (t_i-0.45)/0.5·e_i + private.
func TestAttachScoresASmallClusterByAllItsCoreFaces(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	e := [][]float64{s.identity(nil, 0), s.identity(nil, 0), s.identity(nil, 0)}
	var faces []Face
	for i := range e {
		faces = append(faces, synthCore(int64(1+i), fmt.Sprintf("c3-%d", i), synthF32(s.blend([]float64{math.Sqrt(0.75), math.Sqrt(0.25)}, c, e[i]))))
	}
	p := ParamsAuraFaceV1P2
	a := p.AttachLink
	probe := func(id int64, t1, t2, t3 float64) Face {
		w := []float64{0.45 / math.Sqrt(0.75), (t1 - 0.45) / 0.5, (t2 - 0.45) / 0.5, (t3 - 0.45) / 0.5}
		return synthAttach(id, fmt.Sprintf("probe-%d", id), synthF32(s.blend(w, c, e[0], e[1], e[2])))
	}
	x, y := probe(31, a+0.11, a+0.01, a-0.09), probe(32, a+0.09, a-0.01, a-0.11)
	if d := Dot(x.Vec, faces[2].Vec); math.Abs(float64(d)-(a-0.09)) > 1e-5 {
		t.Fatalf("fixture: cos(x, C3 face 3) = %v, want %v", d, a-0.09)
	}
	for _, workers := range []int{1, 4} {
		res := runAt(t, append(slices.Clone(faces), x, y), nil, p, workers)
		if len(res.Clusters) != 1 || !reflect.DeepEqual(res.Clusters[0].Faces, []int64{1, 2, 3}) || res.Stats.Visible != 1 {
			t.Fatalf("%d workers: fixture: groups %v (%d shown), want one shown cluster of faces 1–3", workers, synthGroups(res), res.Stats.Visible)
		}
		if got := res.Clusters[0].Attached; !reflect.DeepEqual(got, []int64{31}) {
			t.Errorf("%d workers: Attached = %v, want [31]: x (mean a+0.01) attaches, y (mean a-0.01) does not", workers, got)
		}
	}
}

// siblingPair is two big clusters of one look, A1 (faces 1–5) and A2 (faces
// 11–15), each face alone in its photo. A1's faces are √0.47·c + √0.40·e1 +
// private; A2's face j is r_j·c + √0.40·e2 + private. An A1 face has cosine
// √0.47·r_j to A2's face j, so the link is √0.47·mean(r). Every cross cosine
// is at most 0.47 (< StrictLink - 0.01), so pass 1 keeps A1 and A2 apart, and
// both are big, so pass 2a never merges them.
type siblingPair struct {
	s         synthSpace
	c, e1, e2 []float64
	r         []float64
	faces     []Face
}

func newSiblingPair(r []float64) *siblingPair {
	sp := &siblingPair{r: r}
	sp.c, sp.e1, sp.e2 = sp.s.identity(nil, 0), sp.s.identity(nil, 0), sp.s.identity(nil, 0)
	for k := 0; k < 5; k++ {
		v := sp.s.blend([]float64{math.Sqrt(0.47), math.Sqrt(0.40)}, sp.c, sp.e1)
		sp.faces = append(sp.faces, synthCore(int64(1+k), fmt.Sprintf("a1-%d", k), synthF32(v)))
	}
	for k, rj := range r {
		v := sp.s.blend([]float64{rj, math.Sqrt(0.40)}, sp.c, sp.e2)
		sp.faces = append(sp.faces, synthCore(int64(11+k), fmt.Sprintf("a2-%d", k), synthF32(v)))
	}
	return sp
}

// uniformR is r_j for a uniform cross cosine link (A1 and A2 at that link).
func uniformR(link float64) []float64 {
	r := make([]float64, 5)
	for j := range r {
		r[j] = link / math.Sqrt(0.47)
	}
	return r
}

// probe is an attach face alone in its photo, w0·c + w1·e1 + w2·e2 +
// private, scoring toA1 against A1 and toA2 against A2 (5 core faces: the
// top-5 is the mean, as the cluster mean is).
func (sp *siblingPair) probe(id int64, w0, toA1, toA2 float64) Face {
	var mean float64
	for _, x := range sp.r {
		mean += x / float64(len(sp.r))
	}
	w := []float64{w0, (toA1 - w0*math.Sqrt(0.47)) / math.Sqrt(0.40), (toA2 - w0*mean) / math.Sqrt(0.40)}
	return synthAttach(id, fmt.Sprintf("probe-%d", id), synthF32(sp.s.blend(w, sp.c, sp.e1, sp.e2)))
}

// checkApart fails the test unless A1 and A2 are two clusters of their 5 core faces.
func (sp *siblingPair) checkApart(t *testing.T, name string, res Result) {
	t.Helper()
	var core [][]int64
	for _, c := range res.Clusters {
		core = append(core, c.Faces)
	}
	if want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}}; !reflect.DeepEqual(core, want) {
		t.Fatalf("%s: fixture: core groups %v, want %v", name, core, want)
	}
}

// The runner-up skips the best cluster's split siblings (D38). The attach
// face scores 0.70 against A1 and 0.68 against A2: against a plain runner-up
// its margin 0.02 is below AttachMargin, so it attaches only when A2 is a
// split sibling of A1: linked >= SplitLink (the mean pairwise cosine, never
// the highest pair), no shared core photo, and not two different persons.
func TestAttachRunnerUpSkipsSplitSiblings(t *testing.T) {
	p := ParamsAuraFaceV1P2
	sl := p.SplitLink
	meanBelow := make([]float64, 5)
	meanBelow[0] = (sl + 0.02) / math.Sqrt(0.47)
	for j := 1; j < 5; j++ {
		meanBelow[j] = (5*(sl-0.01) - (sl + 0.02)) / (4 * math.Sqrt(0.47))
	}
	noSplit := p
	noSplit.SplitLink = 0
	for _, c := range []struct {
		name     string
		r        []float64
		cooccur  bool
		pins     []Pin
		p        Params
		wantJoin int64 // the cluster the face joins, 0 for none
	}{
		{"sibling (link SplitLink + 0.01)", uniformR(sl + 0.01), false, nil, p, 1},
		{"not a sibling (link SplitLink - 0.01)", uniformR(sl - 0.01), false, nil, p, 0},
		{"mean below, one pair above", meanBelow, false, nil, p, 0},
		{"co-occur", uniformR(sl + 0.01), true, nil, p, 0},
		{"two persons", uniformR(sl + 0.01), false, []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 11, PersonID: synthQ}}, p, 0},
		{"SplitLink 0", uniformR(sl + 0.01), false, nil, noSplit, 0},
	} {
		sp := newSiblingPair(c.r)
		if c.cooccur {
			sp.faces[5].PhotoID, sp.faces[5].Moment = sp.faces[0].PhotoID, sp.faces[0].Moment
		}
		att := sp.probe(31, 0.6, 0.70, 0.68)
		if d := Dot(att.Vec, sp.faces[0].Vec); math.Abs(float64(d)-0.70) > 1e-5 {
			t.Fatalf("%s: fixture: cos(face, A1) = %v, want 0.70", c.name, d)
		}
		for _, workers := range []int{1, 4} {
			res := runAt(t, append(slices.Clone(sp.faces), att), c.pins, c.p, workers)
			sp.checkApart(t, c.name, res)
			if got := clusterIDOf(res, 31); got != c.wantJoin {
				t.Errorf("%s, %d workers: the face joined cluster %d, want %d", c.name, workers, got, c.wantJoin)
			}
		}
	}
}

// Split siblings are judged on the core photos, once, before any face is
// attached. A1 and A2 are siblings (link SplitLink + 0.01); f1 shares photo
// Q with an A1 core face and scores 0.75 against A2 and 0.60 against A1, so
// it is applied first and attaches to A2, after which both clusters hold Q.
// f2 (0.70 against A1, 0.68 against A2) still skips its sibling A2 and joins
// A1. Re-judging siblings after f1, or scoring each face after the previous
// one is applied, would leave f2 with nothing. The Model rebuilt from the
// run's membership judges the same: its CorePhotos hold core photos only, and
// Q is only an attached photo of A2, so A1 and A2 stay siblings and f2's
// runner-up is 0.
func TestAttachJudgesSiblingsBeforeAnyAttachment(t *testing.T) {
	p := ParamsAuraFaceV1P2
	sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
	f1 := sp.probe(31, 0.6, 0.60, 0.75)
	f1.PhotoID, f1.Moment = sp.faces[0].PhotoID, sp.faces[0].Moment
	f2 := sp.probe(32, 0.6, 0.70, 0.68)
	if d := Dot(f1.Vec, sp.faces[5].Vec); math.Abs(float64(d)-0.75) > 1e-5 {
		t.Fatalf("fixture: cos(f1, A2) = %v, want 0.75", d)
	}
	for _, workers := range []int{1, 4} {
		res := runAt(t, append(slices.Clone(sp.faces), f1, f2), nil, p, workers)
		sp.checkApart(t, "siblings before attachment", res)
		if got := clusterIDOf(res, 31); got != 11 {
			t.Errorf("%d workers: f1 is in cluster %d, want A2 (11)", workers, got)
		}
		if got := clusterIDOf(res, 32); got != 1 {
			t.Errorf("%d workers: f2 is in cluster %d, want A1 (1): siblings are judged before any attachment", workers, got)
		}
		core, attached, vecs, photoOf := modelInputs(append(slices.Clone(sp.faces), f1, f2), res)
		m := NewModel(RebuildClusters(core, attached, vecs, photoOf), map[int64]string{1: "g-1", 11: "g-2"}, p)
		if key, cl, _, s2 := m.Score(f2.Vec, nil); key != "g-1" || cl != 1 || s2 != 0 {
			t.Errorf("%d workers: the Model scores f2 %q in %d with runner-up %v, want g-1 in A1 (1) with 0", workers, key, cl, s2)
		}
	}
}

// The runner-up skips the best cluster's siblings when the best is not the
// first eligible cluster: here A2 is best (0.70) and its sibling A1 (0.68)
// comes before it, so the face joins A2 only if the relation is kept both ways
// and looked up for A2. With SplitLink 0, A1 counts: margin 0.02, no join.
func TestAttachRunnerUpSkipsTheSiblingsOfALaterBest(t *testing.T) {
	p := ParamsAuraFaceV1P2
	noSplit := p
	noSplit.SplitLink = 0
	for _, c := range []struct {
		name string
		p    Params
		want int64
	}{
		{"siblings", p, 11},
		{"SplitLink 0", noSplit, 0},
	} {
		sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
		att := sp.probe(31, 0.6, 0.68, 0.70)
		if d := Dot(att.Vec, sp.faces[5].Vec); math.Abs(float64(d)-0.70) > 1e-5 {
			t.Fatalf("%s: fixture: cos(face, A2) = %v, want 0.70", c.name, d)
		}
		for _, workers := range []int{1, 4} {
			res := runAt(t, append(slices.Clone(sp.faces), att), nil, c.p, workers)
			sp.checkApart(t, c.name, res)
			if got := clusterIDOf(res, 31); got != c.want {
				t.Errorf("%s, %d workers: the face joined cluster %d, want %d", c.name, workers, got, c.want)
			}
		}
	}
}

// The runner-up skips every sibling of the best cluster, not only the first.
// A1 has two siblings: A2 and A3 (faces 21–25, built as A2 on an axis e3 of
// its own), both linked SplitLink + 0.01 to A1. The face scores 0.70 against
// A1 and 0.68 against A2 and A3, so it joins A1 only when both are skipped.
// When A3 shares a core photo with A1 it is no sibling, and its 0.68 leaves a
// margin of 0.02 < AttachMargin.
func TestAttachRunnerUpSkipsEverySiblingOfTheBest(t *testing.T) {
	p := ParamsAuraFaceV1P2
	for _, c := range []struct {
		name    string
		cooccur bool
		want    int64
	}{
		{"A2 and A3 siblings of A1", false, 1},
		{"A3 shares a photo with A1", true, 0},
	} {
		sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
		e3 := sp.s.identity(nil, 0)
		faces := slices.Clone(sp.faces)
		for k, rj := range sp.r {
			v := sp.s.blend([]float64{rj, math.Sqrt(0.40)}, sp.c, e3)
			faces = append(faces, synthCore(int64(21+k), fmt.Sprintf("a3-%d", k), synthF32(v)))
		}
		if c.cooccur {
			faces[10].PhotoID, faces[10].Moment = faces[0].PhotoID, faces[0].Moment
		}
		w0, rj := 0.6, sp.r[0]
		w1, w23 := (0.70-w0*math.Sqrt(0.47))/math.Sqrt(0.40), (0.68-w0*rj)/math.Sqrt(0.40)
		att := synthAttach(31, "probe-31", synthF32(sp.s.blend([]float64{w0, w1, w23, w23}, sp.c, sp.e1, sp.e2, e3)))
		for _, x := range []struct {
			i    int
			want float64
		}{{0, 0.70}, {5, 0.68}, {10, 0.68}} {
			if d := Dot(att.Vec, faces[x.i].Vec); math.Abs(float64(d)-x.want) > 1e-5 {
				t.Fatalf("%s: fixture: cos(face, face %d) = %v, want %v", c.name, faces[x.i].ID, d, x.want)
			}
		}
		for _, workers := range []int{1, 4} {
			res := runAt(t, append(slices.Clone(faces), att), nil, p, workers)
			var core [][]int64
			for _, cl := range res.Clusters {
				core = append(core, cl.Faces)
			}
			if want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}, {21, 22, 23, 24, 25}}; !reflect.DeepEqual(core, want) {
				t.Fatalf("%s: fixture: core groups %v, want %v", c.name, core, want)
			}
			if got := clusterIDOf(res, 31); got != c.want {
				t.Errorf("%s, %d workers: the face joined cluster %d, want %d", c.name, workers, got, c.want)
			}
		}
	}
}

// The runner-up is another identity's: a person's other clusters never count
// against its best one (p1 had this from its per-identity best and rank). A1
// and A2 are both pinned to P (faces 1 and 11), share no photo and are linked
// SplitLink - 0.01, so they are no split siblings at the candidate either. The
// unpinned face scores 0.70 against A1 and 0.68 against A2 and joins A1, at p1
// and at the candidate. Unpinned, A2 is another identity: margin 0.02 is below
// AttachMargin in both sets.
func TestAttachRunnerUpSkipsTheBestPersonsOtherClusters(t *testing.T) {
	pinned := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 11, PersonID: synthP}}
	for _, set := range []struct {
		name string
		p    Params
	}{
		{"p1", calibratedP1Params()},
		{"p2", ParamsAuraFaceV1P2},
	} {
		for _, c := range []struct {
			name string
			pins []Pin
			want int64
		}{
			{"both pinned to P", pinned, 1},
			{"unpinned", nil, 0},
		} {
			name := set.name + ", " + c.name
			sp := newSiblingPair(uniformR(ParamsAuraFaceV1P2.SplitLink - 0.01))
			att := sp.probe(31, 0.6, 0.70, 0.68)
			if d := Dot(att.Vec, sp.faces[5].Vec); math.Abs(float64(d)-0.68) > 1e-5 {
				t.Fatalf("%s: fixture: cos(face, A2) = %v, want 0.68", name, d)
			}
			for _, workers := range []int{1, 4} {
				res := runAt(t, append(slices.Clone(sp.faces), att), c.pins, set.p, workers)
				sp.checkApart(t, name, res)
				if got := clusterIDOf(res, 31); got != c.want {
					t.Errorf("%s, %d workers: the face joined cluster %d, want %d", name, workers, got, c.want)
				}
			}
		}
	}
}

// An exact tie for the best cluster goes to the smaller identity key (p1's
// rank order). A1 and A2 are built alike on e1 and e2 (every cross cosine
// 0.47: split siblings), and the face is symmetric in them, so it scores
// exactly the same against both; the sibling is skipped as runner-up and the
// face joins the tie's winner. With face 1 pinned to P, A1's key "p-…" sorts
// after A2's "#5" and the face joins A2, the later cluster; with face 11
// pinned instead it joins A1.
func TestAttachBreaksAScoreTieByTheSmallerKey(t *testing.T) {
	p := ParamsAuraFaceV1P2
	r := make([]float64, 5)
	for j := range r {
		r[j] = math.Sqrt(0.47)
	}
	for _, c := range []struct {
		name         string
		pinned, want int64
	}{
		{"A1 pinned", 1, 11},
		{"A2 pinned", 11, 1},
	} {
		sp := newSiblingPair(r)
		w := (0.70 - 0.6*math.Sqrt(0.47)) / math.Sqrt(0.40)
		att := synthAttach(31, "probe-31", synthF32(sp.s.blend([]float64{0.6, w, w}, sp.c, sp.e1, sp.e2)))
		var a1, a2 [][]float32
		for k := 0; k < 5; k++ {
			a1, a2 = append(a1, sp.faces[k].Vec), append(a2, sp.faces[5+k].Vec)
		}
		buf := make([]float64, 0, p.AttachTopK)
		if s1, s2 := faceScore(att.Vec, nil, 5, a1, p, buf), faceScore(att.Vec, nil, 5, a2, p, buf); s1 != s2 || math.Abs(s1-0.70) > 1e-5 {
			t.Fatalf("%s: fixture: scores %v (A1) and %v (A2), want an exact tie at 0.70", c.name, s1, s2)
		}
		for _, workers := range []int{1, 4} {
			res := runAt(t, append(slices.Clone(sp.faces), att), []Pin{{FaceID: c.pinned, PersonID: synthP}}, p, workers)
			sp.checkApart(t, c.name, res)
			if got := clusterIDOf(res, 31); got != c.want {
				t.Errorf("%s, %d workers: the face joined cluster %d, want %d", c.name, workers, got, c.want)
			}
		}
	}
}

// Both sides of AttachLink and AttachMargin at the candidate. A1 and A2 are
// linked above SplitLink but share a core photo, so they are not split
// siblings and the runner-up counts.
func TestAttachP2LinkEdges(t *testing.T) {
	p := ParamsAuraFaceV1P2
	sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
	sp.faces[5].PhotoID, sp.faces[5].Moment = sp.faces[0].PhotoID, sp.faces[0].Moment
	s1 := p.AttachLink + 0.15
	for _, c := range []struct {
		name       string
		w0, a1, a2 float64
		want       int64
	}{
		{"s1 AttachLink + 0.01, runner-up 0", 0, p.AttachLink + 0.01, 0, 1},
		{"s1 AttachLink - 0.01, runner-up 0", 0, p.AttachLink - 0.01, 0, 0},
		{"margin AttachMargin + 0.01", 0.6, s1, s1 - p.AttachMargin - 0.01, 1},
		{"margin AttachMargin - 0.01", 0.6, s1, s1 - p.AttachMargin + 0.01, 0},
	} {
		att := sp.probe(31, c.w0, c.a1, c.a2)
		if d := Dot(att.Vec, sp.faces[6].Vec); math.Abs(float64(d)-c.a2) > 1e-5 {
			t.Fatalf("%s: fixture: cos(face, A2) = %v, want %v", c.name, d, c.a2)
		}
		res := runAt(t, append(slices.Clone(sp.faces), att), nil, p, 1)
		sp.checkApart(t, c.name, res)
		if got := clusterIDOf(res, 31); got != c.want {
			t.Errorf("%s: the face joined cluster %d, want %d", c.name, got, c.want)
		}
	}
}

// Stats count pass 2b's candidates and the ones refused because the
// identity already has a face in the photo: two attach faces of one photo,
// both best for A, give 2 candidates, 1 refusal and 1 attached face.
func TestAttachCountsCandidatesAndRefusals(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := append(s.faces(c, 0.7, 1, 5, "a"), synthAttach(8, "x", s.face(c, 0.6)), synthAttach(9, "x", s.face(c, 0.8)))
	res := runAt(t, faces, nil, ParamsAuraFaceV1P2, 1)
	if res.Stats.AttachCandidates != 2 || res.Stats.AttachRefused != 1 || res.Stats.Attached != 1 {
		t.Errorf("stats %+v: want AttachCandidates 2, AttachRefused 1, Attached 1", res.Stats)
	}
	if cl := synthClusterOf(res, 1); cl == nil || !reflect.DeepEqual(cl.Attached, []int64{9}) {
		t.Errorf("groups %v, want face 9 (the higher score) attached to faces 1–5", synthGroups(res))
	}
}

// The candidate on the seeded synthetic libraries: precision stays at the
// contract's bar. LooseLink 0.50 = StrictLink leaves pass 2a almost inert, so
// per-mode recall falls to about 0.52–0.55 at the user's 0.55/0.05, where the
// regression floor was 0.50 (p2 brief §0.2, deviation 3). At the conservative
// fallback's 0.60/0.08 the three seeds give 0.5076, 0.4978 and 0.5261, so the
// floor is 0.48: the user's answer A to the p2 brief's §9 floor question, on
// 2026-10-08 (contract §13.1).
func TestRunP2KeepsPrecisionOnASeededLibrary(t *testing.T) {
	for _, seed := range []uint64{20261004, 7, 99} {
		w := synthLibrary(seed, 3000, 60)
		res := runAt(t, w.Faces, nil, ParamsAuraFaceV1P2, 4)
		precision, recall, idRecall := synthPairScores(w, res)
		t.Logf("seed %d: %d clusters (%d shown), pass-2 merges %d, attach candidates %d, refused %d, attached %d: precision %.4f recall %.4f (identity %.4f)",
			seed, res.Stats.Clusters, res.Stats.Visible, res.Stats.Pass2Merges, res.Stats.AttachCandidates, res.Stats.AttachRefused, res.Stats.Attached, precision, recall, idRecall)
		if precision < 0.995 || recall < 0.48 {
			t.Errorf("seed %d: precision %.4f (want >= 0.995), recall %.4f (want >= 0.48)", seed, precision, recall)
		}
		if res.Stats.AttachCandidates < res.Stats.Attached {
			t.Errorf("seed %d: %d attach candidates < %d attached", seed, res.Stats.AttachCandidates, res.Stats.Attached)
		}
	}
}

// The top-k scorer and the split-aware runner-up keep the contract's recall
// bar at p1's LooseLink: the candidate's lower synthetic recall is LooseLink's
// alone.
func TestRunTopKScorerKeepsRecallAtP1LooseLink(t *testing.T) {
	p := ParamsAuraFaceV1P2
	p.LooseLink = calibratedP1Params().LooseLink
	for _, seed := range []uint64{20261004, 7, 99} {
		w := synthLibrary(seed, 3000, 60)
		res := runAt(t, w.Faces, nil, p, 4)
		precision, recall, idRecall := synthPairScores(w, res)
		t.Logf("seed %d: pass-2 merges %d, attached %d: precision %.4f recall %.4f (identity %.4f)",
			seed, res.Stats.Pass2Merges, res.Stats.Attached, precision, recall, idRecall)
		if precision < 0.995 || recall < 0.80 {
			t.Errorf("seed %d: precision %.4f (want >= 0.995), recall %.4f (want >= 0.80)", seed, precision, recall)
		}
	}
}
