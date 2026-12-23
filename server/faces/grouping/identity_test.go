package grouping

import (
	"reflect"
	"testing"
)

// identityCluster is a Cluster of the given core faces (no vectors needed).
func identityCluster(faces ...int64) Cluster { return Cluster{ID: faces[0], Faces: faces} }

// identityRange is the face ids from..to.
func identityRange(from, to int64) []int64 {
	var out []int64
	for f := from; f <= to; f++ {
		out = append(out, f)
	}
	return out
}

// identityPrev maps every face of ids to group g.
func identityPrev(m map[int64]int64, g int64, ids ...int64) map[int64]int64 {
	if m == nil {
		m = map[int64]int64{}
	}
	for _, f := range ids {
		m[f] = g
	}
	return m
}

// Item 10: a group number survives new faces joining.
func TestMatchGroupsKeepsNumbersWhenFacesJoin(t *testing.T) {
	prev := identityPrev(nil, 7, 1, 2, 3)
	identityPrev(prev, 9, 4, 5, 6)
	clusters := []Cluster{identityCluster(4, 5, 6, 11), identityCluster(1, 2, 3, 10)}
	groupOf, redirects, seq := MatchGroups(prev, clusters, 12)
	if want := map[int64]int64{1: 7, 4: 9}; !reflect.DeepEqual(groupOf, want) {
		t.Errorf("groupOf %v, want %v", groupOf, want)
	}
	if len(redirects) != 0 || seq != 12 {
		t.Errorf("redirects %v, seq %d; want none and 12", redirects, seq)
	}
}

// Item 10: a split keeps the number on the bigger half; the other half gets
// a new number from seq.
func TestMatchGroupsSplitKeepsTheNumberOnTheBiggerHalf(t *testing.T) {
	prev := identityPrev(nil, 5, identityRange(1, 10)...)
	clusters := []Cluster{identityCluster(identityRange(1, 4)...), identityCluster(identityRange(5, 10)...)}
	groupOf, redirects, seq := MatchGroups(prev, clusters, 6)
	if want := map[int64]int64{5: 5, 1: 6}; !reflect.DeepEqual(groupOf, want) {
		t.Errorf("groupOf %v, want %v (the 6-face half keeps 5)", groupOf, want)
	}
	if len(redirects) != 0 || seq != 7 {
		t.Errorf("redirects %v, seq %d; want none and 7", redirects, seq)
	}
}

// Item 10: a merge keeps the bigger contributor's number and redirects the
// other one to it.
func TestMatchGroupsMergeRedirectsTheSmallerGroup(t *testing.T) {
	prev := identityPrev(nil, 3, identityRange(1, 6)...)
	identityPrev(prev, 4, 7, 8, 9)
	groupOf, redirects, seq := MatchGroups(prev, []Cluster{identityCluster(identityRange(1, 9)...)}, 5)
	if groupOf[1] != 3 || !reflect.DeepEqual(redirects, map[int64]int64{4: 3}) || seq != 5 {
		t.Errorf("groupOf %v, redirects %v, seq %d; want 1→3, 4→3, 5", groupOf, redirects, seq)
	}
}

// Item 10: retired numbers are never reused; seq starts at nextSeq and also
// above every previous group; a group whose faces are all gone has no redirect.
func TestMatchGroupsNeverReusesANumber(t *testing.T) {
	prev := identityPrev(nil, 2, 1, 2)
	clusters := []Cluster{identityCluster(50), identityCluster(60, 61)}
	groupOf, redirects, seq := MatchGroups(prev, clusters, 10)
	if want := map[int64]int64{50: 10, 60: 11}; !reflect.DeepEqual(groupOf, want) || seq != 12 {
		t.Errorf("groupOf %v, seq %d; want %v and 12", groupOf, seq, want)
	}
	if len(redirects) != 0 {
		t.Errorf("redirects %v, want none (group 2's faces are in no cluster)", redirects)
	}
	stale := identityPrev(nil, 8, 70)
	groupOf, _, seq = MatchGroups(stale, []Cluster{identityCluster(80)}, 3)
	if groupOf[80] != 9 || seq != 10 {
		t.Errorf("a stale nextSeq 3 under group 8: groupOf %v, seq %d; want 80→9 and 10", groupOf, seq)
	}
	if groupOf, _, seq := MatchGroups(nil, []Cluster{identityCluster(5)}, 0); groupOf[5] != 1 || seq != 2 {
		t.Errorf("first run: groupOf %v, seq %d; want 5→1 and 2", groupOf, seq)
	}
}

// A cluster keeps a previous group only with half of itself or half of the
// group; a weaker overlap gets a new number and the old group redirects.
func TestMatchGroupsNeedsHalfAnOverlap(t *testing.T) {
	prev := identityPrev(nil, 4, 1, 30, 31)
	clusters := []Cluster{identityCluster(1, 20, 21, 22)}
	groupOf, redirects, seq := MatchGroups(prev, clusters, 5)
	if groupOf[1] != 5 || seq != 6 || !reflect.DeepEqual(redirects, map[int64]int64{4: 5}) {
		t.Errorf("groupOf %v, redirects %v, seq %d; want 1→5 (1 of 4 faces, 1 of 3 old), 4→5, 6", groupOf, redirects, seq)
	}
	// Attached faces count on both sides. Faces 30 and 31 are attached: the
	// cluster holds 3 of its 5 faces in group 4 and keeps it.
	withAttached := Cluster{ID: 1, Faces: []int64{1, 20, 21}, Attached: []int64{30, 31}}
	groupOf, redirects, _ = MatchGroups(prev, []Cluster{withAttached}, 5)
	if groupOf[1] != 4 || len(redirects) != 0 {
		t.Errorf("3 of 5 faces, 2 of them attached: groupOf %v, redirects %v; want 1→4 and none", groupOf, redirects)
	}
	// 2 of 5 faces (3 attached faces count in the 5) and 2 of group 4's 5 old
	// faces: a new number.
	prev = identityPrev(nil, 4, 1, 2, 50, 51, 52)
	withAttached = Cluster{ID: 1, Faces: []int64{1, 2}, Attached: []int64{20, 21, 22}}
	groupOf, redirects, seq = MatchGroups(prev, []Cluster{withAttached}, 5)
	if groupOf[1] != 5 || seq != 6 || !reflect.DeepEqual(redirects, map[int64]int64{4: 5}) {
		t.Errorf("2 of 5 faces, 3 of them attached: groupOf %v, redirects %v, seq %d; want 1→5, 4→5, 6", groupOf, redirects, seq)
	}
}

// Either half is enough. Group 7 (faces 1–3) inside a 10-face cluster keeps 7:
// all of the group, 3 of 10 of the cluster. Of group 5 (faces 1–10) split
// 4/3/3, the 4-face cluster keeps 5: all of the cluster, 4 of 10 of the group.
// Exactly half is enough on either side: 2 of a 4-face cluster with 2 of 5
// old faces, and 2 of 4 old faces in a 5-face cluster.
func TestMatchGroupsKeepsANumberWithHalfOfEitherSide(t *testing.T) {
	prev := identityPrev(nil, 7, 1, 2, 3)
	groupOf, redirects, seq := MatchGroups(prev, []Cluster{identityCluster(identityRange(1, 10)...)}, 8)
	if groupOf[1] != 7 || len(redirects) != 0 || seq != 8 {
		t.Errorf("a group grown to 10 faces: groupOf %v, redirects %v, seq %d; want 1→7, none, 8", groupOf, redirects, seq)
	}
	prev = identityPrev(nil, 5, identityRange(1, 10)...)
	clusters := []Cluster{identityCluster(1, 2, 3, 4), identityCluster(5, 6, 7), identityCluster(8, 9, 10)}
	groupOf, redirects, seq = MatchGroups(prev, clusters, 6)
	if want := map[int64]int64{1: 5, 5: 6, 8: 7}; !reflect.DeepEqual(groupOf, want) || len(redirects) != 0 || seq != 8 {
		t.Errorf("a 4/3/3 split: groupOf %v, redirects %v, seq %d; want %v, none, 8", groupOf, redirects, seq, want)
	}
	prev = identityPrev(nil, 4, 1, 2, 50, 51, 52)
	if groupOf, _, _ := MatchGroups(prev, []Cluster{identityCluster(1, 2, 3, 4)}, 5); groupOf[1] != 4 {
		t.Errorf("2 of 4 faces, 2 of 5 old: groupOf %v, want 1→4 (half the cluster)", groupOf)
	}
	prev = identityPrev(nil, 4, 1, 2, 50, 51)
	if groupOf, _, _ := MatchGroups(prev, []Cluster{identityCluster(1, 2, 3, 4, 5)}, 5); groupOf[1] != 4 {
		t.Errorf("2 of 5 faces, 2 of 4 old: groupOf %v, want 1→4 (half the group)", groupOf)
	}
}

// A retired group split evenly between two clusters redirects to the lower
// of their groups (ties: lower group), although the cluster holding the
// higher group comes first.
func TestMatchGroupsRedirectsATieToTheLowerGroup(t *testing.T) {
	prev := identityPrev(nil, 4, identityRange(1, 6)...)
	identityPrev(prev, 3, identityRange(7, 12)...)
	identityPrev(prev, 9, 20, 21)
	clusters := []Cluster{identityCluster(append(identityRange(1, 6), 20)...), identityCluster(append(identityRange(7, 12), 21)...)}
	groupOf, redirects, seq := MatchGroups(prev, clusters, 10)
	if want := map[int64]int64{1: 4, 7: 3}; !reflect.DeepEqual(groupOf, want) || seq != 10 {
		t.Fatalf("groupOf %v, seq %d; want %v and 10", groupOf, seq, want)
	}
	if want := map[int64]int64{9: 3}; !reflect.DeepEqual(redirects, want) {
		t.Errorf("redirects %v, want %v (one face of 9 in each cluster)", redirects, want)
	}
}

// Equal overlaps go by (group asc, cluster ID asc). A cluster holding two
// faces each of groups 6 and 4 keeps 4, and 6 redirects to it. Of group 5
// split 3/3, cluster 1 keeps 5 and cluster 4 gets a new number, although
// cluster 4 comes first.
func TestMatchGroupsBreaksOverlapTiesByGroupThenCluster(t *testing.T) {
	prev := identityPrev(nil, 6, 1, 2)
	identityPrev(prev, 4, 3, 4)
	groupOf, redirects, seq := MatchGroups(prev, []Cluster{identityCluster(1, 2, 3, 4)}, 7)
	if groupOf[1] != 4 || !reflect.DeepEqual(redirects, map[int64]int64{6: 4}) || seq != 7 {
		t.Errorf("2 faces each of groups 6 and 4: groupOf %v, redirects %v, seq %d; want 1→4, 6→4, 7", groupOf, redirects, seq)
	}
	prev = identityPrev(nil, 5, identityRange(1, 6)...)
	groupOf, redirects, seq = MatchGroups(prev, []Cluster{identityCluster(4, 5, 6), identityCluster(1, 2, 3)}, 6)
	if want := map[int64]int64{1: 5, 4: 6}; !reflect.DeepEqual(groupOf, want) || len(redirects) != 0 || seq != 7 {
		t.Errorf("group 5 split 3/3: groupOf %v, redirects %v, seq %d; want %v, none, 7", groupOf, redirects, seq, want)
	}
}

// Pins name a cluster: the most pinned person wins (ties: id asc); a face
// pinned to someone else keeps its own person; unpinned faces take the
// cluster's key.
func TestMapIdentitiesNamesClustersByTheirPins(t *testing.T) {
	c := identityCluster(identityRange(1, 6)...)
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 2, PersonID: synthP}, {FaceID: 3, PersonID: synthQ}}
	m := MapIdentities(MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 7}, Pins: pins})
	if m.ClusterPerson[1] != synthP {
		t.Fatalf("cluster person %q, want P", m.ClusterPerson[1])
	}
	want := map[int64]FaceIdent{
		1: {Key: PersonKey(synthP), Pinned: true}, 2: {Key: PersonKey(synthP), Pinned: true}, 3: {Key: PersonKey(synthQ), Pinned: true},
		4: {Key: PersonKey(synthP)}, 5: {Key: PersonKey(synthP)}, 6: {Key: PersonKey(synthP)},
	}
	if !reflect.DeepEqual(m.Face, want) {
		t.Errorf("faces %v, want %v", m.Face, want)
	}
	tie := []Pin{{FaceID: 1, PersonID: synthZ}, {FaceID: 2, PersonID: synthQ}}
	if m := MapIdentities(MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 7}, Pins: tie}); m.ClusterPerson[1] != synthQ {
		t.Errorf("a 1–1 tie names %q, want synthQ (id asc)", m.ClusterPerson[1])
	}
}

// Item 4 (face level): a face with is_not P drops out of P's cluster at
// once, before any re-cluster; not_face faces have no identity either.
func TestMapIdentitiesDropsIsNotAndNotFaceFaces(t *testing.T) {
	c := identityCluster(1, 2, 3, 4)
	pins := []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 3, IsNot: []string{synthP}}, {FaceID: 4, NotFace: true}}
	m := MapIdentities(MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 2}, Pins: pins})
	if m.Face[2].Key != PersonKey(synthP) || m.Face[3] != (FaceIdent{}) || m.Face[4] != (FaceIdent{}) {
		t.Errorf("faces %v, want 2 → p-P and 3, 4 without an identity", m.Face)
	}
	unnamed := []Pin{{FaceID: 3, IsNot: []string{synthP}}}
	if m := MapIdentities(MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 2}, Pins: unnamed}); m.Face[3].Key != "g-2" {
		t.Errorf("is_not P in an unnamed cluster: %q, want g-2", m.Face[3].Key)
	}
}

// Two clusters pinned to P (a child and an adult) both map to P.
func TestMapIdentitiesNamesEveryClusterOfAPinnedPerson(t *testing.T) {
	child, adult := identityCluster(1, 2, 3, 4, 5), identityCluster(11, 12, 13, 14, 15)
	m := MapIdentities(MapInput{
		Clusters: []Cluster{child, adult},
		GroupOf:  map[int64]int64{1: 1, 11: 2},
		Pins:     []Pin{{FaceID: 1, PersonID: synthP}, {FaceID: 11, PersonID: synthP}},
	})
	if m.ClusterPerson[1] != synthP || m.ClusterPerson[11] != synthP || m.Face[3].Key != PersonKey(synthP) || m.Face[13].Key != PersonKey(synthP) {
		t.Errorf("mapping %+v, want both clusters and their faces on P", m)
	}
}

// identityPrevPerson maps the given faces to person p.
func identityPrevPerson(m map[int64]string, p string, ids ...int64) map[int64]string {
	if m == nil {
		m = map[int64]string{}
	}
	for _, f := range ids {
		m[f] = p
	}
	return m
}

// Item 11: carry-over at 80% maps to P, and so does exactly half; at 40% the
// cluster is unnamed; with >= 10% of its faces is_not P there is no carry-over.
func TestMapIdentitiesCarriesOverAClearMajority(t *testing.T) {
	c := identityCluster(identityRange(1, 10)...)
	in := MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 3}}

	in.PrevPerson = identityPrevPerson(nil, synthP, identityRange(1, 8)...)
	m := MapIdentities(in)
	if m.ClusterPerson[1] != synthP || m.Face[10] != (FaceIdent{Key: PersonKey(synthP)}) {
		t.Errorf("80%% previously P: %q / %+v, want P and an unpinned p-P", m.ClusterPerson[1], m.Face[10])
	}

	in.PrevPerson = identityPrevPerson(nil, synthP, identityRange(1, 4)...)
	if m := MapIdentities(in); m.ClusterPerson[1] != "" || m.Face[1].Key != "g-3" {
		t.Errorf("40%% previously P: %q / %q, want unnamed g-3", m.ClusterPerson[1], m.Face[1].Key)
	}

	in.PrevPerson = identityPrevPerson(nil, synthP, identityRange(1, 8)...)
	in.Pins = []Pin{{FaceID: 9, IsNot: []string{synthP}}}
	if m := MapIdentities(in); m.ClusterPerson[1] != "" {
		t.Errorf("1 of 10 faces is_not P: %q, want no carry-over", m.ClusterPerson[1])
	}

	in.Clusters = []Cluster{identityCluster(identityRange(1, 11)...)}
	in.PrevPerson = identityPrevPerson(nil, synthP, identityRange(1, 9)...)
	if m := MapIdentities(in); m.ClusterPerson[1] != synthP {
		t.Errorf("1 of 11 faces is_not P (< 10%%): %q, want P", m.ClusterPerson[1])
	}

	in = MapInput{Clusters: []Cluster{identityCluster(1, 2)}, GroupOf: map[int64]int64{1: 3}, PrevPerson: identityPrevPerson(nil, synthP, 1)}
	if m := MapIdentities(in); m.ClusterPerson[1] != "" {
		t.Errorf("a single previous face: %q, want no carry-over (n_P >= 2)", m.ClusterPerson[1])
	}

	in = MapInput{Clusters: []Cluster{identityCluster(1, 2, 3, 4)}, GroupOf: map[int64]int64{1: 3}, PrevPerson: identityPrevPerson(nil, synthP, 1, 2)}
	if m := MapIdentities(in); m.ClusterPerson[1] != synthP {
		t.Errorf("2 of 4 faces previously P: %q, want P (2·n_P >= |C|)", m.ClusterPerson[1])
	}
}

// Carry-over to P is refused when a cluster already holding P (pinned, or
// carried over with more previous-P faces) shares a photo with the cluster.
func TestMapIdentitiesRefusesACarryOverIntoAPhotoOfP(t *testing.T) {
	pinned := identityCluster(1, 2, 3)
	carried := identityCluster(11, 12, 13)
	photoOf := map[int64]string{1: synthPhotoID("a"), 2: synthPhotoID("b"), 3: synthPhotoID("c"), 11: synthPhotoID("x"), 12: synthPhotoID("y"), 13: synthPhotoID("z")}
	in := MapInput{
		Clusters:   []Cluster{pinned, carried},
		GroupOf:    map[int64]int64{1: 1, 11: 2},
		Pins:       []Pin{{FaceID: 1, PersonID: synthP}},
		PrevPerson: identityPrevPerson(nil, synthP, 11, 12, 13),
		PhotoOf:    photoOf,
	}
	if m := MapIdentities(in); m.ClusterPerson[11] != synthP {
		t.Fatalf("no shared photo: %q, want the carry-over to P", m.ClusterPerson[11])
	}
	photoOf[12] = synthPhotoID("b")
	if m := MapIdentities(in); m.ClusterPerson[11] != "" || m.Face[12].Key != "g-2" {
		t.Errorf("sharing photo b with P's cluster: %q / %q, want unnamed g-2", m.ClusterPerson[11], m.Face[12].Key)
	}

	// Two unpinned clusters previously P that share a photo: only the one
	// with more previous-P faces carries P over.
	big, small := identityCluster(21, 22, 23, 24), identityCluster(31, 32, 33)
	in = MapInput{
		Clusters:   []Cluster{small, big},
		GroupOf:    map[int64]int64{21: 5, 31: 6},
		PrevPerson: identityPrevPerson(nil, synthP, 21, 22, 23, 24, 31, 32, 33),
		PhotoOf: map[int64]string{21: synthPhotoID("m"), 22: synthPhotoID("n"), 23: synthPhotoID("o"), 24: synthPhotoID("q"),
			31: synthPhotoID("m"), 32: synthPhotoID("r"), 33: synthPhotoID("s")},
	}
	if m := MapIdentities(in); m.ClusterPerson[21] != synthP || m.ClusterPerson[31] != "" || m.Face[31].Key != "g-6" {
		t.Errorf("two carry-overs sharing photo m: %v / %q, want only cluster 21 on P", m.ClusterPerson, m.Face[31].Key)
	}

	// With 3 previous-P faces each, the lower cluster id carries P over.
	in.PrevPerson = identityPrevPerson(nil, synthP, 21, 22, 23, 31, 32, 33)
	if m := MapIdentities(in); m.ClusterPerson[21] != synthP || m.ClusterPerson[31] != "" {
		t.Errorf("two carry-overs of 3 faces sharing photo m: %v, want only cluster 21 on P", m.ClusterPerson)
	}
}

// A person absent from PrevPerson (a deleted person the caller dropped
// through canon) is never carried over: no p- key of it appears.
func TestMapIdentitiesNeverCarriesOverAnAbsentPerson(t *testing.T) {
	c := identityCluster(1, 2, 3, 4)
	in := MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 7}, PrevPerson: identityPrevPerson(nil, synthZ, 1, 2, 3, 4)}
	if m := MapIdentities(in); m.ClusterPerson[1] != synthZ {
		t.Fatalf("fixture: with X in PrevPerson the cluster is %q, want X", m.ClusterPerson[1])
	}
	in.PrevPerson = map[int64]string{}
	m := MapIdentities(in)
	if m.ClusterPerson[1] != "" {
		t.Errorf("cluster person %q, want unnamed", m.ClusterPerson[1])
	}
	for f, id := range m.Face {
		if id.Key != "g-7" {
			t.Errorf("face %d → %+v, want g-7", f, id)
		}
	}
}

// Loose faces get their pin's person, else nothing; a cluster without a
// group number has no key.
func TestMapIdentitiesLooseFacesAndMissingGroups(t *testing.T) {
	in := MapInput{
		Clusters: []Cluster{identityCluster(1, 2)},
		Pins:     []Pin{{FaceID: 8, PersonID: synthP}, {FaceID: 9, IsNot: []string{synthP}}},
		Loose:    []int64{8, 9},
	}
	m := MapIdentities(in)
	want := map[int64]FaceIdent{1: {}, 2: {}, 8: {Key: PersonKey(synthP), Pinned: true}, 9: {}}
	if !reflect.DeepEqual(m.Face, want) {
		t.Errorf("faces %v, want %v", m.Face, want)
	}
}

// Attached faces are members like core ones (contract §6.6 Mapping.Face,
// §12.10): each gets the cluster key, and an is P pin on one names the
// cluster P.
func TestMapIdentitiesGivesAttachedFacesTheClusterKey(t *testing.T) {
	c := Cluster{ID: 1, Faces: identityRange(1, 4), Attached: identityRange(5, 10)}
	m := MapIdentities(MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 3}})
	if len(m.Face) != 10 || m.Face[7] != (FaceIdent{Key: "g-3"}) {
		t.Errorf("unnamed: %d faces, attached face 7 → %+v; want 10 faces and g-3", len(m.Face), m.Face[7])
	}
	m = MapIdentities(MapInput{Clusters: []Cluster{c}, GroupOf: map[int64]int64{1: 3}, Pins: []Pin{{FaceID: 6, PersonID: synthP}}})
	pinned, named := FaceIdent{Key: PersonKey(synthP), Pinned: true}, FaceIdent{Key: PersonKey(synthP)}
	if m.ClusterPerson[1] != synthP || m.Face[6] != pinned || m.Face[2] != named || m.Face[9] != named {
		t.Errorf("is P on attached face 6: cluster %q, faces 6, 2, 9 → %+v %+v %+v; want P, pinned p-P, then p-P twice",
			m.ClusterPerson[1], m.Face[6], m.Face[2], m.Face[9])
	}
}

// Carry-over counts attached faces in |C|, in the 10% is_not share and in
// the cluster's photos.
func TestMapIdentitiesCountsAttachedFacesInCarryOver(t *testing.T) {
	groups := map[int64]int64{1: 3}
	c := Cluster{ID: 1, Faces: identityRange(1, 4), Attached: identityRange(5, 10)}
	in := MapInput{Clusters: []Cluster{c}, GroupOf: groups, PrevPerson: identityPrevPerson(nil, synthP, 1, 2, 3, 4)}
	if m := MapIdentities(in); m.ClusterPerson[1] != "" || m.Face[2] != (FaceIdent{Key: "g-3"}) {
		t.Errorf("4 core faces previously P, 6 attached faces not: %q / %+v, want unnamed g-3 (2·4 < 10)", m.ClusterPerson[1], m.Face[2])
	}

	c = Cluster{ID: 1, Faces: identityRange(1, 9), Attached: []int64{10}}
	in = MapInput{Clusters: []Cluster{c}, GroupOf: groups, PrevPerson: identityPrevPerson(nil, synthP, identityRange(1, 9)...),
		Pins: []Pin{{FaceID: 10, IsNot: []string{synthP}}}}
	if m := MapIdentities(in); m.ClusterPerson[1] != "" {
		t.Errorf("attached face 10 is_not P, 1 of 10 faces: %q, want no carry-over", m.ClusterPerson[1])
	}

	c = Cluster{ID: 1, Faces: identityRange(1, 10), Attached: []int64{11}}
	in = MapInput{Clusters: []Cluster{c}, GroupOf: groups, PrevPerson: identityPrevPerson(nil, synthP, identityRange(1, 10)...),
		Pins: []Pin{{FaceID: 1, IsNot: []string{synthP}}}}
	if m := MapIdentities(in); m.ClusterPerson[1] != synthP || m.Face[11] != (FaceIdent{Key: PersonKey(synthP)}) || m.Face[1] != (FaceIdent{}) {
		t.Errorf("face 1 is_not P, 1 of 11 faces with the attached one: %q, faces 11 and 1 → %+v %+v; want P, p-P and none",
			m.ClusterPerson[1], m.Face[11], m.Face[1])
	}

	carried := Cluster{ID: 11, Faces: []int64{11, 12, 13}, Attached: []int64{14}}
	in = MapInput{
		Clusters:   []Cluster{identityCluster(1, 2, 3), carried},
		GroupOf:    map[int64]int64{1: 1, 11: 2},
		Pins:       []Pin{{FaceID: 1, PersonID: synthP}},
		PrevPerson: identityPrevPerson(nil, synthP, 11, 12, 13),
		PhotoOf: map[int64]string{1: synthPhotoID("a"), 2: synthPhotoID("b"), 3: synthPhotoID("c"),
			11: synthPhotoID("x"), 12: synthPhotoID("y"), 13: synthPhotoID("z"), 14: synthPhotoID("b")},
	}
	if m := MapIdentities(in); m.ClusterPerson[11] != "" || m.Face[14] != (FaceIdent{Key: "g-2"}) {
		t.Errorf("attached face 14 in photo b of P's cluster: %q / %+v, want unnamed g-2", m.ClusterPerson[11], m.Face[14])
	}
}
