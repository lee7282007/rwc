package grouping

import (
	"crypto/sha256"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// modelInputs is a Run result as the grouper's Load sees it: core and
// attached members by cluster ID, and every face's vector and photo.
func modelInputs(faces []Face, res Result) (core, attached map[int64][]int64, vecs map[int64][]float32, photoOf map[int64]string) {
	core, attached = map[int64][]int64{}, map[int64][]int64{}
	vecs, photoOf = map[int64][]float32{}, map[int64]string{}
	for _, f := range faces {
		if len(f.Vec) == Dim {
			vecs[f.ID] = f.Vec
		}
		photoOf[f.ID] = f.PhotoID
	}
	for _, c := range res.Clusters {
		core[c.ID] = slices.Clone(c.Faces)
		attached[c.ID] = slices.Clone(c.Attached)
	}
	return core, attached, vecs, photoOf
}

// p1Reference is HEAD 9a230418's Model.Score, written out: over the clusters
// with a key, >= MinCoreForAccept core faces and a len-Dim Sum, each
// identity's best cluster by dot(v, Sum)/n (the lower ID on a tie), the best
// identity by (score desc, key asc), and the runner-up identity's score,
// floored at 0.
func p1Reference(clusters []Cluster, keyOf map[int64]string, p Params, v []float32) (key string, cluster int64, s1, s2 float64) {
	type best struct {
		s  float64
		id int64
	}
	per := map[string]best{}
	for _, c := range clusters {
		k := keyOf[c.ID]
		if k == "" || len(c.Faces) < p.MinCoreForAccept || len(c.Sum) != Dim {
			continue
		}
		s := DotF64(v, c.Sum) / float64(len(c.Faces))
		if b, ok := per[k]; !ok || s > b.s || (s == b.s && c.ID < b.id) {
			per[k] = best{s: s, id: c.ID}
		}
	}
	keys := make([]string, 0, len(per))
	for k := range per {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if key == "" || per[k].s > s1 {
			key, cluster, s1 = k, per[k].id, per[k].s
		}
	}
	for _, k := range keys {
		if k != key && per[k].s > s2 {
			s2 = per[k].s
		}
	}
	return key, cluster, s1, s2
}

// Characterization of the Model at p1 (contract D38). The digest was taken on
// area 1's code (daf63e54), whose Model was still HEAD 9a230418's, before
// assign.go changed, and 9a230418's own code gives it too (with the
// 3-argument RebuildClusters): the node built from HEAD places new photos'
// faces at p1 with the new Model (AttachTopK 0, SplitLink 0) until Gate A's
// GO, so its decisions must stay HEAD's. The clusters are a Run at p1 rebuilt
// as Load rebuilds them; every seventh cluster is one person's, so an
// identity holds several clusters. The
// probes are 200 faces of another library (seed 11) and 200 new faces of the
// clustered one. The digest holds each probe's key and cluster, and per photo
// of 4 probes each Decision's face, cluster, key and verdict: no float, so it
// is robust to arm64/amd64 rounding. The scores are checked against HEAD's
// formula (p1Reference) within 1e-9 instead.
func TestModelAtP1IsUnchanged(t *testing.T) {
	p := calibratedP1Params()
	lib := synthLibrary(20261004, 3000, 60)
	res := runAt(t, lib.Faces, nil, p, 4)
	core, attached, vecs, photoOf := modelInputs(lib.Faces, res)
	clusters := RebuildClusters(core, attached, vecs, photoOf)
	keyOf := map[int64]string{}
	for i, c := range clusters {
		keyOf[c.ID] = GroupKey(int64(i + 1))
		if i%7 == 3 {
			keyOf[c.ID] = PersonKey(synthP)
		}
	}
	m := NewModel(clusters, keyOf, p)

	other := synthLibrary(11, 200, 60).Faces[:200]
	bigger := synthLibrary(20261004, 3400, 60).Faces
	for i, f := range lib.Faces {
		if g := bigger[i]; g.ID != f.ID || g.PhotoID != f.PhotoID || !slices.Equal(g.Vec, f.Vec) {
			t.Fatalf("fixture: the 3400-face library does not start with the 3000-face one (face %d)", f.ID)
		}
	}
	more := bigger[len(lib.Faces):]
	probes := append(slices.Clone(other), more[:200]...)
	for i := range probes {
		probes[i].ID = int64(100001 + i)
	}
	var b strings.Builder
	accepted := 0
	for _, f := range probes {
		key, cl, s1, s2 := m.Score(f.Vec, nil)
		rk, rc, r1, r2 := p1Reference(clusters, keyOf, p, f.Vec)
		if key != rk || cl != rc || math.Abs(s1-r1) > 1e-9 || math.Abs(s2-r2) > 1e-9 {
			t.Fatalf("face %d: Score = %q %d %.12f %.12f, HEAD's formula %q %d %.12f %.12f", f.ID, key, cl, s1, s2, rk, rc, r1, r2)
		}
		fmt.Fprintf(&b, "s %d %s %d\n", f.ID, key, cl)
	}
	for i := 0; i < len(probes); i += 4 {
		for _, d := range m.AssignPhoto(probes[i:i+4], nil, nil) {
			fmt.Fprintf(&b, "d %d %d %s %t\n", d.FaceID, d.Cluster, d.Key, d.Accepted)
			if d.Accepted {
				accepted++
			}
		}
	}
	const want = "5fe396f76dc0f050cc1a4f2c34158c68ae3a43b830253075c76f0fd22b6390c5"
	got := fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
	t.Logf("%d clusters, %d probes, %d accepted", len(clusters), len(probes), accepted)
	if got != want {
		t.Errorf("Model digest %s, want %s", got, want)
	}
}

// pairModel is a Model over a sibling pair's two clusters, A1 (ID 1, faces
// 1–5) and A2 (ID 11, faces 11 on, one per r_j), rebuilt as Load rebuilds
// them, with keys key1 and key2.
func pairModel(sp *siblingPair, key1, key2 string, p Params) *Model {
	a1, a2 := Cluster{ID: 1}, Cluster{ID: 11}
	for _, f := range sp.faces[:5] {
		a1.Faces = append(a1.Faces, f.ID)
	}
	for _, f := range sp.faces[5:] {
		a2.Faces = append(a2.Faces, f.ID)
	}
	core, attached, vecs, photoOf := modelInputs(sp.faces, Result{Clusters: []Cluster{a1, a2}})
	return NewModel(RebuildClusters(core, attached, vecs, photoOf), map[int64]string{1: key1, 11: key2}, p)
}

// meanCos is the mean of v's cosines to faces: the top-5 of a cluster of at
// most 5 core faces.
func meanCos(faces []Face, v []float32) float64 {
	var s float64
	for _, f := range faces {
		s += float64(Dot(v, f.Vec))
	}
	return s / float64(len(faces))
}

// pairTop5 is v's top-5 against A2 (at most 5 core faces): the mean of its cosines to them.
func pairTop5(sp *siblingPair, v []float32) float64 { return meanCos(sp.faces[5:], v) }

// The Model's runner-up skips the best cluster's split siblings (D38), as
// pass 2b's does (TestAttachRunnerUpSkipsSplitSiblings, the same vectors). A
// new core face scores 0.70 against A1 and 0.68 against A2: s2 is 0 only when
// A2 is a split sibling of A1, linked >= SplitLink by the mean pairwise
// cosine of their core faces, with no shared core photo, and not two
// different persons; and only then is the face accepted at AcceptLink and
// AcceptMargin. The link is dot(SumA1, SumA2)/(nA1·nA2), so with A2 of 4 core
// faces (IDs 11–14) and A1 of 5 it divides by 5·4: dividing by 5·5 drops
// SplitLink + 0.01 to 0.368, and by 4·4 lifts SplitLink - 0.01 to 0.55.
func TestModelRunnerUpSkipsSplitSiblings(t *testing.T) {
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
		name       string
		r          []float64
		cooccur    bool
		key1, key2 string
		p          Params
		sibling    bool
	}{
		{"sibling (link SplitLink + 0.01)", uniformR(sl + 0.01), false, "g-1", "g-2", p, true},
		{"not a sibling (link SplitLink - 0.01)", uniformR(sl - 0.01), false, "g-1", "g-2", p, false},
		{"mean below, one pair above", meanBelow, false, "g-1", "g-2", p, false},
		{"co-occur", uniformR(sl + 0.01), true, "g-1", "g-2", p, false},
		{"two persons", uniformR(sl + 0.01), false, PersonKey(synthP), PersonKey(synthQ), p, false},
		{"SplitLink 0", uniformR(sl + 0.01), false, "g-1", "g-2", noSplit, false},
		{"A2 of 4 core faces, link SplitLink + 0.01", uniformR(sl + 0.01)[:4], false, "g-1", "g-2", p, true},
		{"A2 of 4 core faces, link SplitLink - 0.01", uniformR(sl - 0.01)[:4], false, "g-1", "g-2", p, false},
	} {
		sp := newSiblingPair(c.r)
		var link, mr float64 // the mean pairwise cosine of A1 and A2, and mean(r)
		for _, a := range sp.faces[:5] {
			link += meanCos(sp.faces[5:], a.Vec) / 5
		}
		for _, x := range c.r {
			mr += x / float64(len(c.r))
		}
		if math.Abs(link-math.Sqrt(0.47)*mr) > 1e-5 {
			t.Fatalf("%s: fixture: A1–A2 link %v, want √0.47·mean(r) = %v", c.name, link, math.Sqrt(0.47)*mr)
		}
		if c.cooccur {
			sp.faces[5].PhotoID, sp.faces[5].Moment = sp.faces[0].PhotoID, sp.faces[0].Moment
		}
		f := sp.probe(31, 0.6, 0.70, 0.68)
		f.YawDeg = 0 // a core face: AcceptLink
		top2 := pairTop5(sp, f.Vec)
		if math.Abs(float64(Dot(f.Vec, sp.faces[0].Vec))-0.70) > 1e-5 || math.Abs(top2-0.68) > 1e-5 {
			t.Fatalf("%s: fixture: the face scores %v (A1) and %v (A2), want 0.70 and 0.68", c.name, Dot(f.Vec, sp.faces[0].Vec), top2)
		}
		m := pairModel(sp, c.key1, c.key2, c.p)
		wantS2 := top2
		if c.sibling {
			wantS2 = 0
		}
		key, cl, s1, s2 := m.Score(f.Vec, nil)
		if key != c.key1 || cl != 1 || math.Abs(s1-0.70) > 1e-5 || math.Abs(s2-wantS2) > 1e-9 {
			t.Errorf("%s: Score = %q %d %.6f %.9f, want %q 1 0.70 %.9f", c.name, key, cl, s1, s2, c.key1, wantS2)
		}
		if d := m.AssignPhoto([]Face{f}, nil, nil)[0]; d.Accepted != c.sibling {
			t.Errorf("%s: decision %+v, want accepted %v", c.name, d, c.sibling)
		}
	}
}

// The Model's runner-up skips the siblings of a best cluster that comes after
// them, as pass 2b's does (TestAttachRunnerUpSkipsTheSiblingsOfALaterBest, the
// same vectors). A new core face scores 0.68 against A1 and 0.70 against A2,
// so A2 (ID 11) is best and its sibling A1 comes first: s2 is 0 and the face
// is accepted only when the relation is kept both ways and looked up for A2.
// With SplitLink 0, A1 counts: s2 0.68, margin 0.02 < AcceptMargin.
func TestModelRunnerUpSkipsTheSiblingsOfALaterBest(t *testing.T) {
	p := ParamsAuraFaceV1P2
	noSplit := p
	noSplit.SplitLink = 0
	for _, c := range []struct {
		name    string
		p       Params
		sibling bool
	}{
		{"siblings", p, true},
		{"SplitLink 0", noSplit, false},
	} {
		sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
		f := sp.probe(31, 0.6, 0.68, 0.70)
		f.YawDeg = 0 // a core face: AcceptLink
		top1, top2 := meanCos(sp.faces[:5], f.Vec), pairTop5(sp, f.Vec)
		if math.Abs(top1-0.68) > 1e-5 || math.Abs(top2-0.70) > 1e-5 {
			t.Fatalf("%s: fixture: the face scores %v (A1) and %v (A2), want 0.68 and 0.70", c.name, top1, top2)
		}
		m := pairModel(sp, "g-1", "g-2", c.p)
		wantS2 := top1
		if c.sibling {
			wantS2 = 0
		}
		key, cl, s1, s2 := m.Score(f.Vec, nil)
		if key != "g-2" || cl != 11 || math.Abs(s1-top2) > 1e-9 || math.Abs(s2-wantS2) > 1e-9 {
			t.Errorf("%s: Score = %q %d %.9f %.9f, want \"g-2\" 11 %.9f %.9f", c.name, key, cl, s1, s2, top2, wantS2)
		}
		d := m.AssignPhoto([]Face{f}, nil, nil)[0]
		if d.Accepted != c.sibling || (c.sibling && (d.Key != "g-2" || d.Cluster != 11)) {
			t.Errorf("%s: decision %+v, want accepted %v (g-2 in 11)", c.name, d, c.sibling)
		}
	}
}

// Both sides of AcceptLink (a core face), AcceptLinkAt (an attach-tier face)
// and AcceptMargin at the candidate. A1 and A2 are linked above SplitLink but
// share a core photo, so they are not split siblings and the runner-up counts.
func TestAssignPhotoP2Edges(t *testing.T) {
	p := ParamsAuraFaceV1P2
	sp := newSiblingPair(uniformR(p.SplitLink + 0.01))
	sp.faces[5].PhotoID, sp.faces[5].Moment = sp.faces[0].PhotoID, sp.faces[0].Moment
	m := pairModel(sp, "g-1", "g-2", p)
	s1 := p.AcceptLink + 0.15
	for _, c := range []struct {
		name       string
		attach     bool
		w0, a1, a2 float64
		want       bool
	}{
		{"core, s1 AcceptLink + 0.01", false, 0, p.AcceptLink + 0.01, 0, true},
		{"core, s1 AcceptLink - 0.01", false, 0, p.AcceptLink - 0.01, 0, false},
		{"attach, s1 AcceptLinkAt + 0.01", true, 0, p.AcceptLinkAt + 0.01, 0, true},
		{"attach, s1 AcceptLinkAt - 0.01", true, 0, p.AcceptLinkAt - 0.01, 0, false},
		{"margin AcceptMargin + 0.01", false, 0.6, s1, s1 - p.AcceptMargin - 0.01, true},
		{"margin AcceptMargin - 0.01", false, 0.6, s1, s1 - p.AcceptMargin + 0.01, false},
	} {
		f := sp.probe(31, c.w0, c.a1, c.a2)
		if !c.attach {
			f.YawDeg = 0
		}
		if tier := ClassifyTier(f, p); (tier == TierAttach) != c.attach {
			t.Fatalf("%s: fixture: tier %d", c.name, tier)
		}
		d := m.AssignPhoto([]Face{f}, nil, nil)[0]
		if d.Accepted != c.want || math.Abs(d.Score-c.a1) > 1e-5 || math.Abs(d.Runner-c.a2) > 1e-5 {
			t.Errorf("%s: decision %+v, want accepted %v at %.2f over %.2f", c.name, d, c.want, c.a1, c.a2)
		}
	}
}

// At the candidate a cluster scores by its core vectors, so NewModel keeps a
// cluster only with one per core face (CoreVecs); at p1 its Sum is enough.
func TestNewModelNeedsCoreVectorsForTopK(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := s.faces(c, 0.7, 1, 3, "k")
	sum := make([]float64, Dim)
	var vecs [][]float32
	for _, f := range faces {
		AddTo(sum, f.Vec)
		vecs = append(vecs, f.Vec)
	}
	probe := s.face(c, 0.7)
	for _, cs := range []struct {
		name string
		core [][]float32
		p    Params
		want string
	}{
		{"candidate, no CoreVecs", nil, ParamsAuraFaceV1P2, ""},
		{"candidate, fewer CoreVecs than Faces", vecs[:2], ParamsAuraFaceV1P2, ""},
		{"candidate, CoreVecs", vecs, ParamsAuraFaceV1P2, "g-1"},
		{"p1, no CoreVecs", nil, calibratedP1Params(), "g-1"},
	} {
		m := NewModel([]Cluster{{ID: 1, Faces: []int64{1, 2, 3}, Sum: sum, CoreVecs: cs.core}}, map[int64]string{1: "g-1"}, cs.p)
		if key, _, s1, _ := m.Score(probe, nil); key != cs.want || (key != "" && math.Abs(s1-0.70) > 1e-5) {
			t.Errorf("%s: Score = %q %.4f, want %q", cs.name, key, s1, cs.want)
		}
	}
}
