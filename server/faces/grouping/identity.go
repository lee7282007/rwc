package grouping

import (
	"cmp"
	"maps"
	"slices"
)

// MatchGroups gives each cluster a stable group number (contract §12.9).
// prevGroup maps a face to its previous group (values < 1 are ignored).
// Candidate (cluster, group, overlap) triples are taken by (overlap desc,
// group asc, cluster ID asc); a cluster keeps a previous group when neither
// is taken yet and the overlap is at least half the cluster (core + attached)
// or half the group's previous faces. Every other cluster, in ID order, gets
// a new number from seq, which starts at max(nextSeq, 1, largest previous
// group + 1) and is returned one past the last number given. A previous group
// no cluster kept redirects to the group of the cluster holding most of its
// faces (ties: the lower group); with no such cluster it has no redirect.
// Both maps are non-nil.
func MatchGroups(prevGroup map[int64]int64, clusters []Cluster, nextSeq int64) (groupOf map[int64]int64, redirects map[int64]int64, seq int64) {
	cs := slices.Clone(clusters)
	slices.SortFunc(cs, func(a, b Cluster) int { return cmp.Compare(a.ID, b.ID) })
	prevSize := map[int64]int{}
	var maxPrev int64
	for _, g := range prevGroup {
		if g >= 1 {
			prevSize[g]++
			maxPrev = max(maxPrev, g)
		}
	}
	type cand struct {
		ci int
		g  int64
		n  int
	}
	overlap := make([]map[int64]int, len(cs))
	var cands []cand
	for ci, c := range cs {
		ov := map[int64]int{}
		for _, list := range [][]int64{c.Faces, c.Attached} {
			for _, f := range list {
				if g := prevGroup[f]; g >= 1 {
					ov[g]++
				}
			}
		}
		overlap[ci] = ov
		for g, n := range ov {
			cands = append(cands, cand{ci: ci, g: g, n: n})
		}
	}
	slices.SortFunc(cands, func(a, b cand) int {
		if a.n != b.n {
			return cmp.Compare(b.n, a.n)
		}
		if a.g != b.g {
			return cmp.Compare(a.g, b.g)
		}
		return cmp.Compare(cs[a.ci].ID, cs[b.ci].ID)
	})
	groupOf = map[int64]int64{}
	used := map[int64]bool{}
	for _, cd := range cands {
		c := cs[cd.ci]
		if _, done := groupOf[c.ID]; done || used[cd.g] {
			continue
		}
		if 2*cd.n >= len(c.Faces)+len(c.Attached) || 2*cd.n >= prevSize[cd.g] {
			groupOf[c.ID] = cd.g
			used[cd.g] = true
		}
	}
	seq = max(nextSeq, 1, maxPrev+1)
	for _, c := range cs {
		if _, done := groupOf[c.ID]; !done {
			groupOf[c.ID] = seq
			seq++
		}
	}
	redirects = map[int64]int64{}
	for _, g := range slices.Sorted(maps.Keys(prevSize)) {
		if used[g] {
			continue
		}
		bestN, bestG := 0, int64(0)
		for ci, c := range cs {
			n := overlap[ci][g]
			if n == 0 {
				continue
			}
			if cg := groupOf[c.ID]; n > bestN || (n == bestN && cg < bestG) {
				bestN, bestG = n, cg
			}
		}
		if bestN > 0 {
			redirects[g] = bestG
		}
	}
	return groupOf, redirects, seq
}

// MapInput is what MapIdentities reads.
type MapInput struct {
	Clusters   []Cluster
	GroupOf    map[int64]int64
	Pins       []Pin
	PrevPerson map[int64]string // face → canonical person before ("" none)
	PhotoOf    map[int64]string // face → photo
	Loose      []int64          // faces in no cluster that still need a key
}

// FaceIdent is one face's identity key ("" none) and whether a pin set it.
type FaceIdent struct {
	Key    string
	Pinned bool
}

// Mapping is MapIdentities' result.
type Mapping struct {
	ClusterPerson map[int64]string    // cluster → canonical person, "" unnamed
	Face          map[int64]FaceIdent // every face of Clusters (core + attached) and Loose
}

// MapIdentities names clusters and faces (contract §12.10).
//
// A cluster's person is the person most pinned (is) on its faces (ties: id
// asc). Otherwise it carries over P, the most common PrevPerson of its faces
// (ties: P asc), when P counts >= 2 and at least half the faces, fewer than
// 10% of the faces have is_not P, and no cluster already holding P shares a
// photo with it: pinned clusters first, then carry-overs taken by (count desc,
// cluster ID asc). Otherwise it is unnamed. PrevPerson must hold canonical,
// existing persons only: a person absent from it is never carried over.
//
// The cluster key is PersonKey(person), else GroupKey(GroupOf[ID]) ("" when
// GroupOf has no group for it). A face's key is, in order: its pin's person
// (Pinned); "" for NotFace; "" when it is_not the cluster person; else the
// cluster key. A Loose face gets its pin's person (Pinned), else "".
func MapIdentities(in MapInput) Mapping {
	pinOf := mergePins(in.Pins)
	cs := slices.Clone(in.Clusters)
	slices.SortFunc(cs, func(a, b Cluster) int { return cmp.Compare(a.ID, b.ID) })
	members := func(c Cluster) []int64 { return append(slices.Clone(c.Faces), c.Attached...) }
	photosOf := func(c Cluster) map[string]bool {
		out := map[string]bool{}
		for _, f := range members(c) {
			if p, ok := in.PhotoOf[f]; ok {
				out[p] = true
			}
		}
		return out
	}

	person := make([]string, len(cs))
	held := map[string]map[string]bool{} // person → photos of the clusters that hold it
	hold := func(p string, photos map[string]bool) {
		if held[p] == nil {
			held[p] = map[string]bool{}
		}
		for ph := range photos {
			held[p][ph] = true
		}
	}
	for ci, c := range cs {
		cnt := map[string]int{}
		for _, f := range members(c) {
			if pid := pinOf[f].PersonID; pid != "" {
				cnt[pid]++
			}
		}
		if p, _ := mostCommon(cnt); p != "" {
			person[ci] = p
			hold(p, photosOf(c))
		}
	}

	type carry struct {
		ci int
		p  string
		n  int
	}
	var carries []carry
	for ci, c := range cs {
		if person[ci] != "" {
			continue
		}
		ms := members(c)
		cnt := map[string]int{}
		for _, f := range ms {
			if p := in.PrevPerson[f]; p != "" {
				cnt[p]++
			}
		}
		p, n := mostCommon(cnt)
		if p == "" || n < 2 || 2*n < len(ms) {
			continue
		}
		not := 0
		for _, f := range ms {
			if containsSorted(pinOf[f].IsNot, p) {
				not++
			}
		}
		if 10*not >= len(ms) {
			continue
		}
		carries = append(carries, carry{ci: ci, p: p, n: n})
	}
	slices.SortFunc(carries, func(a, b carry) int {
		if a.n != b.n {
			return cmp.Compare(b.n, a.n)
		}
		return cmp.Compare(cs[a.ci].ID, cs[b.ci].ID)
	})
	for _, cr := range carries {
		photos := photosOf(cs[cr.ci])
		clash := false
		for ph := range photos {
			if held[cr.p][ph] {
				clash = true
				break
			}
		}
		if clash {
			continue
		}
		person[cr.ci] = cr.p
		hold(cr.p, photos)
	}

	out := Mapping{ClusterPerson: map[int64]string{}, Face: map[int64]FaceIdent{}}
	for _, f := range in.Loose {
		if pid := pinOf[f].PersonID; pid != "" {
			out.Face[f] = FaceIdent{Key: PersonKey(pid), Pinned: true}
		} else {
			out.Face[f] = FaceIdent{}
		}
	}
	for ci, c := range cs {
		p := person[ci]
		out.ClusterPerson[c.ID] = p
		key := ""
		if p != "" {
			key = PersonKey(p)
		} else if g := in.GroupOf[c.ID]; g >= 1 {
			key = GroupKey(g)
		}
		for _, f := range members(c) {
			pin := pinOf[f]
			switch {
			case pin.PersonID != "":
				out.Face[f] = FaceIdent{Key: PersonKey(pin.PersonID), Pinned: true}
			case pin.NotFace:
				out.Face[f] = FaceIdent{}
			case p != "" && containsSorted(pin.IsNot, p):
				out.Face[f] = FaceIdent{}
			default:
				out.Face[f] = FaceIdent{Key: key}
			}
		}
	}
	return out
}

// mostCommon is the key with the highest count (ties: key asc); "" for none.
func mostCommon(cnt map[string]int) (string, int) {
	best, n := "", 0
	for k, c := range cnt {
		if c > n || (c == n && k < best) {
			best, n = k, c
		}
	}
	return best, n
}
