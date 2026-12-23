package grouping

import (
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// synthClusterOf is the cluster holding face id (core or attached), or nil.
func synthClusterOf(res Result, id int64) *Cluster {
	for i := range res.Clusters {
		c := &res.Clusters[i]
		if slices.Contains(c.Faces, id) || slices.Contains(c.Attached, id) {
			return c
		}
	}
	return nil
}

// synthTogether reports whether faces a and b are in one cluster.
func synthTogether(res Result, a, b int64) bool {
	c := synthClusterOf(res, a)
	return c != nil && c == synthClusterOf(res, b)
}

// synthGroups is res's clusters as face-id lists (core then attached).
func synthGroups(res Result) [][]int64 {
	var out [][]int64
	for _, c := range res.Clusters {
		out = append(out, append(slices.Clone(c.Faces), c.Attached...))
	}
	return out
}

// synthRun runs Run with p1 parameters on one worker, failing the test on error.
func synthRun(t *testing.T, faces []Face, pins []Pin) Result {
	t.Helper()
	res, err := Run(faces, pins, calibratedP1Params(), 1)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return res
}

// Cluster facts §10.3 item 1: one identity at ρ = 0.70 is one cluster; two
// identities of one family (cross cosine β·ρ = 0.35) stay apart.
func TestRunStrictPassKeepsAnIdentityAndSplitsRelatives(t *testing.T) {
	var s synthSpace
	fam := s.family()
	a, b := s.identity(fam, 0.5), s.identity(fam, 0.5)
	faces := append(s.faces(a, 0.70, 1, 5, "a"), s.faces(b, 0.70, 11, 5, "b")...)
	res := synthRun(t, faces, nil)
	want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}}
	if got := synthGroups(res); !reflect.DeepEqual(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
	if res.Stats.Core != 10 || res.Stats.Clusters != 2 || res.Stats.Visible != 2 || res.Stats.Pass2Merges != 0 {
		t.Errorf("stats %+v, want 10 core faces in 2 visible clusters and no pass-2 merge", res.Stats)
	}
	c := res.Clusters[0]
	if c.ID != 1 || c.Support != 5 || len(c.Sum) != Dim || c.Exemplars != nil {
		t.Errorf("cluster 1 = id %d, support %d, sum len %d, exemplars %v; want id 1, support 5, len %d, nil",
			c.ID, c.Support, len(c.Sum), c.Exemplars, Dim)
	}
	var want0 float64
	for _, f := range faces[:5] {
		want0 += float64(f.Vec[0])
	}
	if math.Abs(c.Sum[0]-want0) > 1e-9 {
		t.Errorf("Sum[0] = %v, want Σ of the members' first values %v", c.Sum[0], want0)
	}
}

// Item 2: two faces of one photo (cosine 0.90) never share a cluster, even
// through a chain A–B–C with A and C in that photo, both at 0.80 with B.
func TestRunNeverJoinsTwoFacesOfOnePhoto(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := []Face{
		synthCore(1, "x", s.face(c, 0.9)),
		synthCore(2, "y", s.face(c, 0.64/0.9)),
		synthCore(3, "x", s.face(c, 0.9)),
	}
	if d := Dot(faces[0].Vec, faces[2].Vec); math.Abs(float64(d)-0.9) > 1e-6 {
		t.Fatalf("fixture: cos(A,C) = %v, want 0.90", d)
	}
	if d := Dot(faces[0].Vec, faces[1].Vec); math.Abs(float64(d)-0.8) > 1e-6 {
		t.Fatalf("fixture: cos(A,B) = %v, want 0.80", d)
	}
	res := synthRun(t, faces, nil)
	if synthTogether(res, 1, 3) {
		t.Fatalf("faces 1 and 3 of photo x share a cluster: %v", synthGroups(res))
	}
	if res.Stats.Blocked == 0 {
		t.Errorf("Stats.Blocked = 0, want the refused A∪B + C merge counted")
	}
	if want := [][]int64{{1, 2}, {3}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("groups %v, want %v", synthGroups(res), want)
	}
}

// Item 3: a bridge face at 0.60 to both of two unrelated identities joins at
// most one of them, and the two never merge (average link, not single link).
func TestRunAverageLinkResistsABridgeFace(t *testing.T) {
	var s synthSpace
	ci, cj := s.identity(nil, 0), s.identity(nil, 0)
	faces := append(s.faces(ci, 0.75, 1, 5, "i"), s.faces(cj, 0.75, 11, 5, "j")...)
	alpha := 0.6 / math.Sqrt(0.75)
	bridge := synthCore(21, "bridge", synthF32(s.blend([]float64{alpha, alpha}, ci, cj)))
	faces = append(faces, bridge)
	if d := Dot(bridge.Vec, faces[0].Vec); math.Abs(float64(d)-0.6) > 1e-6 {
		t.Fatalf("fixture: bridge cosine %v, want 0.60", d)
	}
	res := synthRun(t, faces, nil)
	if synthTogether(res, 1, 11) {
		t.Fatalf("the two identities merged through the bridge: %v", synthGroups(res))
	}
	for _, id := range []int64{2, 3, 4, 5} {
		if !synthTogether(res, 1, id) || !synthTogether(res, 11, id+10) {
			t.Fatalf("an identity was split: %v", synthGroups(res))
		}
	}
	if synthTogether(res, 21, 1) && synthTogether(res, 21, 11) {
		t.Errorf("the bridge joined both identities: %v", synthGroups(res))
	}
}

// Pass 1 re-scores a merged cluster's neighbours and skips stale links: x is
// at 0.62 to face 1 but 0.25 to face 2, so once 1 and 2 merge (0.80) its
// link to them is the mean 0.435 < StrictLink, and its old 0.62 link to
// face 1 alone is never used.
func TestRunSkipsStaleLinks(t *testing.T) {
	var s synthSpace
	c, u := s.identity(nil, 0), s.identity(nil, 0) // u: a direction only faces 1 and 3 share
	faces := []Face{
		synthCore(1, "a1", synthF32(s.blend([]float64{math.Sqrt(0.8), math.Sqrt(0.19)}, c, u))),
		synthCore(2, "a2", s.face(c, 0.8)),
		synthCore(3, "x", synthF32(s.blend([]float64{0.25 / math.Sqrt(0.8), 0.37 / math.Sqrt(0.19)}, c, u))),
	}
	for _, p := range []struct {
		i, j int
		want float64
	}{{0, 1, 0.80}, {0, 2, 0.62}, {1, 2, 0.25}} {
		if d := Dot(faces[p.i].Vec, faces[p.j].Vec); math.Abs(float64(d)-p.want) > 1e-6 {
			t.Fatalf("fixture: cos(face %d, face %d) = %v, want %v", faces[p.i].ID, faces[p.j].ID, d, p.want)
		}
	}
	res := synthRun(t, faces, nil)
	if want := [][]int64{{1, 2}, {3}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("groups %v, want %v", synthGroups(res), want)
	}
}

// Item 4: faces pinned to different persons never merge, even at cosine 0.93.
func TestRunNeverMergesFacesPinnedToDifferentPersons(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := []Face{synthCore(1, "a", s.face(c, 0.93)), synthCore(2, "b", s.face(c, 0.93))}
	res := synthRun(t, faces, nil)
	if !synthTogether(res, 1, 2) {
		t.Fatalf("fixture: unpinned faces at 0.93 should merge: %v", synthGroups(res))
	}
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 2, PersonID: synthQ}}
	res = synthRun(t, faces, pins)
	if synthTogether(res, 1, 2) {
		t.Fatalf("faces pinned to P and Q share a cluster: %v", synthGroups(res))
	}
	if res.Stats.Blocked == 0 {
		t.Errorf("Stats.Blocked = 0, want the pinned merge counted")
	}
}

// Item 4: a face with is_not P stays out of the cluster pinned to P (pass 1
// and pass 2a).
func TestRunKeepsAnIsNotFaceOutOfThatPersonsCluster(t *testing.T) {
	var s synthSpace
	faces := s.faces(s.identity(nil, 0), 0.8, 1, 6, "a")
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 2, PersonID: synthP}, {FaceID: 3, IsNot: []string{synthP}}}
	res := synthRun(t, faces, pins)
	if synthTogether(res, 1, 3) {
		t.Fatalf("the is_not P face is in P's cluster: %v", synthGroups(res))
	}
	if want := [][]int64{{1, 2, 4, 5, 6}, {3}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("groups %v, want %v", synthGroups(res), want)
	}
}

// Item 4 through a merge: a cluster takes the pins and is_not of the faces it
// absorbs. Faces 1–3 are pairwise 0.90 (an exact tie), so face 1 (no
// verdict) merges with face 2 first, and face 3 meets face 2's verdict only
// through cluster {1, 2}.
func TestRunCarriesPinsThroughAMerge(t *testing.T) {
	var s synthSpace
	faces := s.faces(s.identity(nil, 0), 0.9, 1, 3, "a")
	if res := synthRun(t, faces, nil); !reflect.DeepEqual(synthGroups(res), [][]int64{{1, 2, 3}}) {
		t.Fatalf("fixture: without pins, groups %v, want one cluster", synthGroups(res))
	}
	for name, pins := range map[string][]Pin{
		"2 is P, 3 is Q":     {{FaceID: 2, PersonID: synthP}, {FaceID: 3, PersonID: synthQ}},
		"2 is_not P, 3 is P": {{FaceID: 2, IsNot: []string{synthP}}, {FaceID: 3, PersonID: synthP}},
	} {
		res := synthRun(t, faces, pins)
		if want := [][]int64{{1, 2}, {3}}; !reflect.DeepEqual(synthGroups(res), want) {
			t.Errorf("%s: groups %v, want %v", name, synthGroups(res), want)
		}
	}
}

// Item 4: two faces pinned to P at cosine 0.05 (a child and an adult) give
// two clusters; pins never pre-merge them (MapIdentities maps both to P,
// TestMapIdentitiesNamesEveryClusterOfAPinnedPerson).
func TestRunLetsOnePersonHaveTwoClusters(t *testing.T) {
	var s synthSpace
	fam := s.family()
	child, adult := s.identity(fam, 0.05/0.7), s.identity(fam, 0.05/0.7)
	faces := append(s.faces(child, 0.7, 1, 5, "c"), s.faces(adult, 0.7, 11, 5, "a")...)
	if d := Dot(faces[0].Vec, faces[5].Vec); math.Abs(float64(d)-0.05) > 1e-6 {
		t.Fatalf("fixture: child–adult cosine %v, want 0.05", d)
	}
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 11, PersonID: synthP}}
	res := synthRun(t, faces, pins)
	if want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Fatalf("groups %v, want %v", synthGroups(res), want)
	}
	if res.Stats.Blocked != 0 || res.Stats.Pass2Merges != 0 {
		t.Errorf("stats %+v: the two clusters of P were never candidates to merge", res.Stats)
	}
}

// pass2Fixture is big identities A and B (5 faces each at ρ 0.7, orthogonal)
// and a small group S of 2 faces (ρ 0.8) whose mean link is linkA to A and
// linkB to B.
func pass2Fixture(t *testing.T, linkA, linkB float64) []Face {
	t.Helper()
	var s synthSpace
	ca, cb := s.identity(nil, 0), s.identity(nil, 0)
	k := math.Sqrt(0.8 * 0.7)
	cs := s.blend([]float64{linkA / k, linkB / k}, ca, cb)
	faces := append(s.faces(ca, 0.7, 1, 5, "a"), s.faces(cb, 0.7, 11, 5, "b")...)
	faces = append(faces, s.faces(cs, 0.8, 21, 2, "s")...)
	if d := Dot(faces[10].Vec, faces[0].Vec); math.Abs(float64(d)-linkA) > 1e-6 {
		t.Fatalf("fixture: S–A cosine %v, want %v", d, linkA)
	}
	return faces
}

// Item 5: a small group with link 0.46 to big A and 0.30 to big B joins A;
// with 0.46 and 0.43 (margin 0.03 < LooseMargin 0.05) it stays apart, and so
// it does with 0.35 and 0 (below LooseLink 0.40).
func TestRunSmallGroupJoinsTheClearlyBestBigGroup(t *testing.T) {
	res := synthRun(t, pass2Fixture(t, 0.46, 0.30), nil)
	if want := [][]int64{{1, 2, 3, 4, 5, 21, 22}, {11, 12, 13, 14, 15}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Fatalf("groups %v, want %v", synthGroups(res), want)
	}
	if res.Stats.Pass2Merges != 1 {
		t.Errorf("Pass2Merges = %d, want 1", res.Stats.Pass2Merges)
	}
	res = synthRun(t, pass2Fixture(t, 0.46, 0.43), nil)
	if want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}, {21, 22}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Fatalf("with no clear margin: groups %v, want %v", synthGroups(res), want)
	}
	if res.Stats.Pass2Merges != 0 {
		t.Errorf("with no clear margin: Pass2Merges = %d, want 0", res.Stats.Pass2Merges)
	}
	res = synthRun(t, pass2Fixture(t, 0.35, 0), nil)
	if want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}, {21, 22}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("below LooseLink: groups %v, want %v", synthGroups(res), want)
	}
}

// Pass 2a keeps "one face per identity per photo" across a person's
// clusters: P has two big clusters (two modes, both pinned); small S (link
// 0.46 to the second) has a face in a photo of the first, so it stays apart.
func TestRunSmallGroupNeverGivesAPersonTwoFacesOfOnePhoto(t *testing.T) {
	var s synthSpace
	c1, c2 := s.identity(nil, 0), s.identity(nil, 0)
	cs := s.blend([]float64{0.46 / math.Sqrt(0.8*0.7)}, c2)
	faces := append(s.faces(c1, 0.7, 1, 5, "m1"), s.faces(c2, 0.7, 11, 5, "m2")...)
	small := s.faces(cs, 0.8, 21, 2, "s")
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 11, PersonID: synthP}}
	res := synthRun(t, append(slices.Clone(faces), small...), pins)
	if !synthTogether(res, 11, 21) {
		t.Fatalf("fixture: S should join P's second cluster when no photo is shared: %v", synthGroups(res))
	}
	small[0].PhotoID = faces[2].PhotoID // S's first face now shares a photo with P's first cluster
	small[0].Moment = faces[2].Moment
	res = synthRun(t, append(slices.Clone(faces), small...), pins)
	if synthTogether(res, 11, 21) || res.Stats.Pass2Merges != 0 {
		t.Errorf("S joined P although P already has a face in its photo: %v", synthGroups(res))
	}
}

// Pass 2a never puts two faces of one photo in one cluster: S stays out of A
// when it shares a photo with A itself. Of two small groups that share a
// photo, both clearly closest to A, only the one with the higher link (0.47
// over 0.43) joins: the conflict is checked again when proposals are applied.
// On an exact tie (both 0.46) the lower small-group id joins.
func TestRunSmallGroupNeverJoinsABigGroupOfItsPhoto(t *testing.T) {
	faces := pass2Fixture(t, 0.46, 0.30)
	faces[10].PhotoID, faces[10].Moment = faces[2].PhotoID, faces[2].Moment // S's first face in a photo of A
	if res := synthRun(t, faces, nil); synthTogether(res, 1, 21) || res.Stats.Pass2Merges != 0 {
		t.Errorf("S joined A although they share a photo: %v", synthGroups(res))
	}
	var s synthSpace
	ca := s.identity(nil, 0)
	k := math.Sqrt(0.8 * 0.7)
	s1 := s.faces(s.blend([]float64{0.47 / k}, ca), 0.8, 21, 2, "s1")
	s2 := s.faces(s.blend([]float64{0.43 / k}, ca), 0.8, 31, 2, "s2")
	s2[0].PhotoID, s2[0].Moment = s1[0].PhotoID, s1[0].Moment
	res := synthRun(t, append(append(s.faces(ca, 0.7, 1, 5, "a"), s1...), s2...), nil)
	if want := [][]int64{{1, 2, 3, 4, 5, 21, 22}, {31, 32}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("groups %v, want %v", synthGroups(res), want)
	}
	t1 := s.faces(s.blend([]float64{0.46 / k}, ca), 0.8, 21, 2, "t1")
	t2 := s.faces(s.blend([]float64{0.46 / k}, ca), 0.8, 31, 2, "t2")
	t2[0].PhotoID, t2[0].Moment = t1[0].PhotoID, t1[0].Moment
	res = synthRun(t, append(append(s.faces(ca, 0.7, 1, 5, "a"), t2...), t1...), nil)
	if want := [][]int64{{1, 2, 3, 4, 5, 21, 22}, {31, 32}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("an exact tie: groups %v, want %v (the lower id joins)", synthGroups(res), want)
	}
}

// A big group that takes in a small group pinned to P is P's from then on: a
// second small group, pinned to Q and also clearly closest to it, is refused
// when the proposals are applied (P and Q never share a cluster).
func TestRunBigGroupTakesThePinOfTheSmallGroupItJoins(t *testing.T) {
	var s synthSpace
	ca := s.identity(nil, 0)
	k := math.Sqrt(0.8 * 0.7)
	faces := append(s.faces(ca, 0.7, 1, 5, "a"), s.faces(s.blend([]float64{0.47 / k}, ca), 0.8, 21, 2, "s1")...)
	faces = append(faces, s.faces(s.blend([]float64{0.43 / k}, ca), 0.8, 31, 2, "s2")...)
	if res := synthRun(t, faces, nil); !reflect.DeepEqual(synthGroups(res), [][]int64{{1, 2, 3, 4, 5, 21, 22, 31, 32}}) {
		t.Fatalf("fixture: without pins both small groups join A: %v", synthGroups(res))
	}
	res := synthRun(t, faces, []Pin{{FaceID: 21, PersonID: synthP}, {FaceID: 31, PersonID: synthQ}})
	if want := [][]int64{{1, 2, 3, 4, 5, 21, 22}, {31, 32}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Errorf("groups %v, want %v (P and Q never share a cluster)", synthGroups(res), want)
	}
}

// Item 5: two big groups with mean link 0.46 are never merged (big groups
// never join each other; no suggestion exists, D37).
func TestRunNeverMergesTwoBigGroups(t *testing.T) {
	var s synthSpace
	fam := s.family()
	a, b := s.identity(fam, 0.46/0.7), s.identity(fam, 0.46/0.7)
	faces := append(s.faces(a, 0.7, 1, 5, "a"), s.faces(b, 0.7, 11, 5, "b")...)
	res := synthRun(t, faces, nil)
	if want := [][]int64{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Fatalf("groups %v, want %v", synthGroups(res), want)
	}
	if res.Stats.Pass2Merges != 0 {
		t.Errorf("Pass2Merges = %d, want 0", res.Stats.Pass2Merges)
	}
}

// Item 5 at the SmallMax edge: next to a big group A of 6 moments, a group of
// 4 moments (SmallMax) is small and joins A at link 0.46; a group of 5 is big
// and stays apart.
func TestRunTreatsUpToSmallMaxMomentsAsSmall(t *testing.T) {
	for _, c := range []struct {
		n     int
		joins bool
	}{{4, true}, {5, false}} {
		var s synthSpace
		ca := s.identity(nil, 0)
		cs := s.blend([]float64{0.46 / math.Sqrt(0.8*0.7)}, ca)
		faces := append(s.faces(ca, 0.7, 1, 6, "a"), s.faces(cs, 0.8, 21, c.n, "s")...)
		if res := synthRun(t, faces, nil); synthTogether(res, 1, 21) != c.joins {
			t.Errorf("a group of %d moments: joined A = %v, want %v: %v", c.n, !c.joins, c.joins, synthGroups(res))
		}
	}
}

// Item 5: an attach-tier face joins as Attached and leaves Sum bit-identical.
func TestRunAttachFaceNeverChangesTheSum(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	core := s.faces(c, 0.7, 1, 5, "a")
	att := synthAttach(9, "x", s.face(c, 0.8))
	without := synthRun(t, core, nil)
	with := synthRun(t, append(slices.Clone(core), att), nil)
	if with.Tiers[9] != TierAttach {
		t.Fatalf("fixture: face 9 tier %d, want attach", with.Tiers[9])
	}
	cw, co := synthClusterOf(with, 1), synthClusterOf(without, 1)
	if cw == nil || !reflect.DeepEqual(cw.Attached, []int64{9}) || !reflect.DeepEqual(cw.Faces, []int64{1, 2, 3, 4, 5}) {
		t.Fatalf("with the attach face: cluster %+v, want faces 1–5 and Attached [9]", cw)
	}
	for i := range co.Sum {
		if math.Float64bits(co.Sum[i]) != math.Float64bits(cw.Sum[i]) {
			t.Fatalf("Sum[%d] changed from %v to %v", i, co.Sum[i], cw.Sum[i])
		}
	}
	if with.Stats.Attached != 1 || with.Stats.Attach != 1 || without.Stats.Attached != 0 {
		t.Errorf("Stats.Attached = %d (Attach %d) and %d, want 1 (1) and 0", with.Stats.Attached, with.Stats.Attach, without.Stats.Attached)
	}
}

// Pass 2b keeps one face per identity per photo: two attach faces of one
// photo, both closest to A, attach only the higher-scoring one, and the
// lower id on an exact tie.
func TestRunAttachesOneFacePerIdentityPerPhoto(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := s.faces(c, 0.7, 1, 5, "a")
	faces = append(faces, synthAttach(8, "x", s.face(c, 0.6)), synthAttach(9, "x", s.face(c, 0.8)))
	res := synthRun(t, faces, nil)
	cl := synthClusterOf(res, 1)
	if !reflect.DeepEqual(cl.Attached, []int64{9}) {
		t.Fatalf("Attached = %v, want [9] (the higher score; 8 shares its photo)", cl.Attached)
	}
	if synthClusterOf(res, 8) != nil || res.Tiers[8] != TierAttach {
		t.Errorf("face 8: cluster %v, tier %d; want none and attach", synthClusterOf(res, 8), res.Tiers[8])
	}
	faces = append(s.faces(c, 0.7, 1, 5, "a"), synthAttach(9, "x", s.face(c, 0.7)), synthAttach(8, "x", s.face(c, 0.7)))
	if cl := synthClusterOf(synthRun(t, faces, nil), 1); !reflect.DeepEqual(cl.Attached, []int64{8}) {
		t.Errorf("an exact tie: Attached = %v, want [8] (the lower id)", cl.Attached)
	}
}

// Pass 2b checks every cluster of the identity: an attach face closest to
// P's second cluster stays out when P's first cluster has a face in its photo.
func TestRunAttachChecksEveryClusterOfThePerson(t *testing.T) {
	var s synthSpace
	c1, c2 := s.identity(nil, 0), s.identity(nil, 0)
	faces := append(s.faces(c1, 0.7, 1, 5, "m1"), s.faces(c2, 0.7, 11, 5, "m2")...)
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 11, PersonID: synthP}}
	att := synthAttach(31, "x", s.face(c2, 0.8))
	res := synthRun(t, append(slices.Clone(faces), att), pins)
	if cl := synthClusterOf(res, 31); cl == nil || cl.ID != 11 {
		t.Fatalf("fixture: in its own photo the face joins P's second cluster: %v", synthGroups(res))
	}
	att.PhotoID, att.Moment = faces[2].PhotoID, faces[2].Moment
	res = synthRun(t, append(slices.Clone(faces), att), pins)
	if cl := synthClusterOf(res, 31); cl != nil {
		t.Errorf("attached to %d although P already has face 3 in its photo", cl.ID)
	}
}

// Pass 2b follows the pins and both thresholds: an attach face that is_not P
// stays out of P's cluster, one pinned to Q never joins an unpinned cluster,
// and a face below AttachLink (0.40) or within AttachMargin of the runner-up
// (0.60 against 0.55) stays unattached; at 0.60 against 0.45 it attaches.
func TestRunAttachFollowsPinsAndThresholds(t *testing.T) {
	var s synthSpace
	c, d := s.identity(nil, 0), s.identity(nil, 0)
	core := s.faces(c, 0.7, 1, 5, "a")
	att := synthAttach(9, "x", s.face(c, 0.8))
	pinnedP := []Pin{{FaceID: 1, PersonID: synthP}}
	if cl := synthClusterOf(synthRun(t, append(slices.Clone(core), att), pinnedP), 9); cl == nil {
		t.Fatalf("fixture: without a verdict face 9 joins P's cluster")
	}
	for name, pins := range map[string][]Pin{
		"is_not P": append(slices.Clone(pinnedP), Pin{FaceID: 9, IsNot: []string{synthP}}),
		"is Q":     {{FaceID: 9, PersonID: synthQ}},
	} {
		if cl := synthClusterOf(synthRun(t, append(slices.Clone(core), att), pins), 9); cl != nil {
			t.Errorf("%s: attached to cluster %d", name, cl.ID)
		}
	}
	two := append(slices.Clone(core), s.faces(d, 0.7, 11, 5, "b")...)
	k := math.Sqrt(0.7)
	for _, tc := range []struct {
		name string
		w    []float64
		want int64 // the cluster face 9 joins, 0 for none
	}{
		{"0.40 < AttachLink", []float64{0.40 / k, 0}, 0},
		{"margin 0.05 < AttachMargin", []float64{0.60 / k, 0.55 / k}, 0},
		{"margin 0.15", []float64{0.60 / k, 0.45 / k}, 1},
	} {
		f := synthAttach(9, "x", synthF32(s.blend(tc.w, c, d)))
		var got int64
		if cl := synthClusterOf(synthRun(t, append(slices.Clone(two), f), nil), 9); cl != nil {
			got = cl.ID
		}
		if got != tc.want {
			t.Errorf("%s: face 9 is in cluster %d, want %d", tc.name, got, tc.want)
		}
	}
}

// A refused 2b candidate stays unattached: no retry with the runner-up
// identity. Faces 8 and 9 share photo x and are both clearly closest to A;
// 9 (0.70) takes A's place in x first. Face 8 scores 0.62 for A and 0.50 for
// B, which clears AttachLink on its own, yet 8 joins neither.
func TestRunAttachNeverRetriesARefusedFaceWithTheRunnerUp(t *testing.T) {
	var s synthSpace
	a, b := s.identity(nil, 0), s.identity(nil, 0)
	faces := append(s.faces(a, 0.7, 1, 5, "a"), s.faces(b, 0.7, 11, 5, "b")...)
	k := math.Sqrt(0.7)
	f8 := synthAttach(8, "x", synthF32(s.blend([]float64{0.62 / k, 0.50 / k}, a, b)))
	f9 := synthAttach(9, "x", synthF32(s.blend([]float64{0.70 / k, 0}, a, b)))
	if cl := synthClusterOf(synthRun(t, append(slices.Clone(faces), f8), nil), 8); cl == nil || cl.ID != 1 {
		t.Fatalf("fixture: alone in photo x, face 8 joins A (cluster 1): %+v", cl)
	}
	notA := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 8, IsNot: []string{synthP}}}
	if cl := synthClusterOf(synthRun(t, append(slices.Clone(faces), f8), notA), 8); cl == nil || cl.ID != 11 {
		t.Fatalf("fixture: barred from A, face 8 joins B (cluster 11): %+v", cl)
	}
	res := synthRun(t, append(slices.Clone(faces), f8, f9), nil)
	if cl := synthClusterOf(res, 9); cl == nil || cl.ID != 1 {
		t.Fatalf("face 9 is in %+v, want A (cluster 1)", cl)
	}
	if cl := synthClusterOf(res, 8); cl != nil {
		t.Errorf("face 8 attached to cluster %d after A refused it, want unattached: %v", cl.ID, synthGroups(res))
	}
}

// Item 6: support counts moments. A person seen only in one 6-frame burst
// has support 1 (其他人); three photos, one of them a 4-frame burst, give 3.
func TestRunCountsSupportInMoments(t *testing.T) {
	var s synthSpace
	burst := s.faces(s.identity(nil, 0), 0.9, 1, 6, "b")
	for i := range burst {
		burst[i].Moment = synthPhotoID("b-0")
	}
	three := s.faces(s.identity(nil, 0), 0.9, 11, 6, "c")
	for i := 2; i < 6; i++ {
		three[i].Moment = synthPhotoID("c-2")
	}
	res := synthRun(t, append(burst, three...), nil)
	b, c := synthClusterOf(res, 1), synthClusterOf(res, 11)
	if b == nil || len(b.Faces) != 6 || b.Support != 1 {
		t.Fatalf("burst person: %+v, want 6 faces with support 1", b)
	}
	if c == nil || len(c.Faces) != 6 || c.Support != 3 {
		t.Fatalf("three-photo person: %+v, want 6 faces with support 3", c)
	}
	if res.Stats.Visible != 1 {
		t.Errorf("Visible = %d, want 1", res.Stats.Visible)
	}
}

// Item 6 with an attached face: support counts the moments of core and
// attached faces. Three core faces of one burst and an attach face of another
// photo give support 2.
func TestRunCountsAttachedFacesInSupport(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := s.faces(c, 0.7, 1, 3, "b")
	for i := range faces {
		faces[i].Moment = synthPhotoID("b-0")
	}
	res := synthRun(t, append(faces, synthAttach(9, "x", s.face(c, 0.8))), nil)
	cl := synthClusterOf(res, 1)
	if cl == nil || !reflect.DeepEqual(cl.Faces, []int64{1, 2, 3}) || !reflect.DeepEqual(cl.Attached, []int64{9}) {
		t.Fatalf("groups %v, want faces 1–3 with face 9 attached", synthGroups(res))
	}
	if cl.Support != 2 {
		t.Errorf("Support = %d, want 2 (the burst and face 9's photo)", cl.Support)
	}
}

// Item 7: the same face in 3 photos at cosine 0.97 (>= DupCos) is one moment;
// at 0.93 it is three.
func TestRunCollapsesNearDuplicatesIntoOneMoment(t *testing.T) {
	var s synthSpace
	dup := s.faces(s.identity(nil, 0), 0.97, 1, 3, "d")
	distinct := s.faces(s.identity(nil, 0), 0.93, 11, 3, "e")
	res := synthRun(t, append(dup, distinct...), nil)
	if c := synthClusterOf(res, 1); c == nil || len(c.Faces) != 3 || c.Support != 1 {
		t.Fatalf("near-duplicates: %+v, want 3 faces with support 1", c)
	}
	if c := synthClusterOf(res, 11); c == nil || len(c.Faces) != 3 || c.Support != 3 {
		t.Fatalf("distinct shots: %+v, want 3 faces with support 3", c)
	}
}

// Item 9: the same Result for any input order, any worker count and a rerun
// (timings aside), with pins in play: at the shipped Params, and at the p2
// candidate, whose pass 2b scores faces in parallel by top-k with the
// split-aware runner-up.
func TestRunIsDeterministic(t *testing.T) {
	w := synthLibrary(5, 600, 30)
	var pins []Pin
	for _, f := range w.Faces {
		switch {
		case w.Identity[f.ID] == 0 && f.ID%4 == 0:
			pins = append(pins, Pin{FaceID: f.ID, PersonID: synthP})
		case w.Identity[f.ID] == 0 && f.ID%7 == 0:
			pins = append(pins, Pin{FaceID: f.ID, IsNot: []string{synthP}})
		}
	}
	canon := func(r Result) Result {
		r.Stats.KNNMillis, r.Stats.Pass1Millis, r.Stats.Pass2Millis = 0, 0, 0
		return r
	}
	shuffled := slices.Clone(w.Faces)
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	revPins := slices.Clone(pins)
	slices.Reverse(revPins)
	for _, p := range []Params{ParamsAuraFaceV1, ParamsAuraFaceV1P2} {
		first, err := Run(w.Faces, pins, p, 1)
		if err != nil {
			t.Fatal(err)
		}
		for name, run := range map[string]func() (Result, error){
			"shuffled, 8 workers": func() (Result, error) { return Run(shuffled, revPins, p, 8) },
			"again, 1 worker":     func() (Result, error) { return Run(w.Faces, pins, p, 1) },
			"again, 3 workers":    func() (Result, error) { return Run(w.Faces, pins, p, 3) },
		} {
			got, err := run()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(canon(got), canon(first)) {
				t.Errorf("%s, %s: the result differs from the first run", p.Version, name)
			}
		}
		if first.Stats.Clusters < 10 || first.Stats.Blocked == 0 {
			t.Errorf("%s: fixture: %d clusters, %d blocked; want a non-trivial run that hits the pins", p.Version, first.Stats.Clusters, first.Stats.Blocked)
		}
	}
}

// Item 16: grouping never mixes spaces. The caller passes one space only
// (faces.ClusterInput(space)); an embedding of another length is an error.
// A face id twice is an error too.
func TestRunRejectsForeignEmbeddingsAndRepeatedIDs(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	other := synthCore(2, "b", make([]float32, 128))
	other.Vec[0] = 1
	_, err := Run([]Face{synthCore(1, "a", s.face(c, 0.8)), other}, nil, ParamsAuraFaceV1, 1)
	if err == nil || !strings.Contains(err.Error(), "128") {
		t.Fatalf("a 128-value embedding: err %v, want one naming 128", err)
	}
	_, err = Run([]Face{synthCore(1, "a", s.face(c, 0.8)), synthCore(1, "b", s.face(c, 0.8))}, nil, ParamsAuraFaceV1, 1)
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("a repeated id: err %v, want one saying twice", err)
	}
}

// NotFace pins, ignored faces and faces without an embedding are in no
// cluster and count as ignored.
func TestRunLeavesNotFaceAndIgnoredFacesOut(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	faces := s.faces(c, 0.8, 1, 5, "a")
	notFace := synthCore(6, "n", s.face(c, 0.8))
	tiny := synthCore(7, "t", s.face(c, 0.8))
	tiny.WidthPx = 30
	blank := synthCore(8, "v", nil)
	faces = append(faces, notFace, tiny, blank)
	res := synthRun(t, faces, []Pin{{FaceID: 6, NotFace: true}})
	if want := [][]int64{{1, 2, 3, 4, 5}}; !reflect.DeepEqual(synthGroups(res), want) {
		t.Fatalf("groups %v, want %v", synthGroups(res), want)
	}
	for _, id := range []int64{6, 7, 8} {
		if res.Tiers[id] != TierIgnored {
			t.Errorf("face %d: tier %d, want ignored", id, res.Tiers[id])
		}
	}
	if res.Stats.Faces != 8 || res.Stats.Core != 5 || res.Stats.Ignored != 3 || res.Stats.Attach != 0 {
		t.Errorf("stats %+v, want 8 faces: 5 core, 3 ignored", res.Stats)
	}
}

// Pass 2b scores only clusters with >= MinCoreForAccept core faces: an
// attach face close to a 2-face cluster stays out; with 3 core faces it joins.
func TestRunAttachesOnlyToClustersWithEnoughCoreFaces(t *testing.T) {
	var s synthSpace
	c := s.identity(nil, 0)
	core := s.faces(c, 0.7, 1, 3, "a")
	att := synthAttach(9, "x", s.face(c, 0.8))
	res := synthRun(t, []Face{core[0], core[1], att}, nil)
	if cl := synthClusterOf(res, 9); cl != nil {
		t.Errorf("attached to a 2-core cluster: %+v", cl)
	}
	res = synthRun(t, append(core, att), nil)
	if cl := synthClusterOf(res, 9); cl == nil || !reflect.DeepEqual(cl.Attached, []int64{9}) {
		t.Errorf("with 3 core faces: cluster %+v, want face 9 attached", cl)
	}
}
