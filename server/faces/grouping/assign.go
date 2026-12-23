package grouping

import (
	"cmp"
	"maps"
	"slices"
)

// Decision is AssignPhoto's verdict on one face. Key and Cluster are set
// only when Accepted; Score and Runner are Model.Score's s1 and s2, the best
// cluster's score and the runner-up's (0 for an ignored face).
type Decision struct {
	FaceID, Cluster int64
	Key             string
	Score, Runner   float64
	Accepted        bool
}

// Model scores new faces against the identities of the last full run
// (contract §12.7, D38). Identities are frozen: accepting a face changes no
// Sum, no core vector and no split sibling.
type Model struct {
	p        Params
	clusters []modelCluster // eligible clusters, by ID
	keys     []string       // clusters[j].key, for bestCluster
	sibs     [][]int32      // clusters[j]'s split siblings, ascending positions (nil at SplitLink 0)
}

// modelCluster is one eligible cluster: a key and >= MinCoreForAccept core faces.
type modelCluster struct {
	id     int64
	key    string
	sum    []float64
	n      int
	core   [][]float32 // the core faces' vectors (faceScore's top-k)
	photos []string    // the core faces' distinct photos, sorted (split siblings)
}

// NewModel keeps the clusters that can take new faces: a key in keyOf
// (cluster ID → identity key), >= p.MinCoreForAccept core faces, a Sum of len
// Dim and, when p.AttachTopK > 0, one core vector per core face (CoreVecs).
// It keeps Sum, CoreVecs and CorePhotos: do not change them afterwards. With
// p.SplitLink > 0 it judges the split siblings of every pair once (D38): the
// link from the sums, no shared core photo (CorePhotos), never two persons.
func NewModel(clusters []Cluster, keyOf map[int64]string, p Params) *Model {
	m := &Model{p: p}
	for _, c := range clusters {
		key := keyOf[c.ID]
		if key == "" || len(c.Faces) < p.MinCoreForAccept || len(c.Sum) != Dim ||
			(p.AttachTopK > 0 && len(c.CoreVecs) != len(c.Faces)) {
			continue
		}
		m.clusters = append(m.clusters, modelCluster{id: c.ID, key: key, sum: c.Sum, n: len(c.Faces),
			core: c.CoreVecs, photos: c.CorePhotos})
	}
	slices.SortFunc(m.clusters, func(a, b modelCluster) int { return cmp.Compare(a.id, b.id) })
	m.keys = make([]string, len(m.clusters))
	for j, c := range m.clusters {
		m.keys[j] = c.key
	}
	if p.SplitLink > 0 {
		m.sibs = make([][]int32, len(m.clusters))
		for a := range m.clusters {
			for b := a + 1; b < len(m.clusters); b++ {
				ca, cb := &m.clusters[a], &m.clusters[b]
				link := sumLink(ca.sum, float64(ca.n), cb.sum, float64(cb.n))
				if splitSibling(link, sortedDisjoint(ca.photos, cb.photos), ca.key, cb.key, p) {
					m.sibs[a] = append(m.sibs[a], int32(b))
					m.sibs[b] = append(m.sibs[b], int32(a))
				}
			}
		}
	}
	return m
}

// Score is the best and runner-up identity for v by the Model's scorer
// (D38): each cluster's faceScore (the cluster mean at AttachTopK 0, else the
// mean of v's AttachTopK best cosines to its core faces), skipping exclude's
// keys. best is the best cluster's identity (the highest score, a tie going
// to the smaller key and then to the lower ID) and cluster its ID; s2 is the
// best score of another identity's cluster that is no split sibling of it,
// floored at 0 and 0 when there is none. best is "" when nothing is left (or
// v is not len Dim).
func (m *Model) Score(v []float32, exclude map[string]bool) (best string, cluster int64, s1, s2 float64) {
	if m == nil || len(v) != Dim {
		return "", 0, 0, 0
	}
	ok := make([]bool, len(m.clusters))
	score := make([]float64, len(m.clusters))
	buf := make([]float64, 0, max(m.p.AttachTopK, 0))
	for j, c := range m.clusters {
		if exclude[c.key] {
			continue
		}
		ok[j] = true
		score[j] = faceScore(v, c.sum, c.n, c.core, m.p, buf)
	}
	b, runner := bestCluster(ok, score, m.keys, m.sibs)
	if b < 0 {
		return "", 0, 0, 0
	}
	return m.clusters[b].key, m.clusters[b].id, score[b], runner
}

// AssignPhoto decides the new faces of one photo (contract §12.7) and returns
// one Decision per face, in faces order. present: keys already in the photo;
// isNot: face → canonical person ids it must never join. An ignored face
// (ClassifyTier) gets a zero Decision; the caller tells it from a pending one
// with ClassifyTier. A face is accepted when its best score (Score) reaches
// AcceptLink (core) or AcceptLinkAt (attach) with AcceptMargin over the
// runner-up; then, by score desc (id asc), an identity takes at most one face
// of the photo and a later face whose best identity is taken stays pending.
func (m *Model) AssignPhoto(faces []Face, present map[string]bool, isNot map[int64][]string) []Decision {
	out := make([]Decision, len(faces))
	type cand struct {
		i       int
		key     string
		cluster int64
		ok      bool
	}
	var cands []cand
	for i, f := range faces {
		out[i].FaceID = f.ID
		tier := ClassifyTier(f, m.p)
		if tier == TierIgnored {
			continue
		}
		exclude := maps.Clone(present)
		if exclude == nil {
			exclude = map[string]bool{}
		}
		for _, pid := range isNot[f.ID] {
			exclude[PersonKey(pid)] = true
		}
		key, cl, s1, s2 := m.Score(f.Vec, exclude)
		out[i].Score, out[i].Runner = s1, s2
		need := m.p.AcceptLink
		if tier == TierAttach {
			need = m.p.AcceptLinkAt
		}
		cands = append(cands, cand{i: i, key: key, cluster: cl, ok: key != "" && s1 >= need && s1-s2 >= m.p.AcceptMargin})
	}
	slices.SortFunc(cands, func(a, b cand) int {
		if sa, sb := out[a.i].Score, out[b.i].Score; sa != sb {
			return cmp.Compare(sb, sa)
		}
		return cmp.Compare(out[a.i].FaceID, out[b.i].FaceID)
	})
	taken := map[string]bool{}
	for _, c := range cands {
		if !c.ok || taken[c.key] {
			continue
		}
		taken[c.key] = true
		out[c.i].Key, out[c.i].Cluster, out[c.i].Accepted = c.key, c.cluster, true
	}
	return out
}

// RebuildClusters recomputes clusters from stored members (start-up, no
// run): core and attached map a cluster ID to its face ids, vecs a face to
// its vector and photoOf a face to its photo. Faces without a len-Dim vector
// are dropped, a cluster with no core face left is dropped, and Sum is summed
// in face-id order. CoreVecs are the kept core faces' vectors in Faces order
// (shared with vecs) and CorePhotos their distinct photos, sorted (an empty
// photo is skipped), as Run fills them. Support and Exemplars stay zero. The
// result is sorted by ID.
func RebuildClusters(core map[int64][]int64, attached map[int64][]int64, vecs map[int64][]float32, photoOf map[int64]string) []Cluster {
	ids := slices.Sorted(maps.Keys(core))
	var out []Cluster
	for _, id := range ids {
		var faces []int64
		for _, f := range core[id] {
			if len(vecs[f]) == Dim {
				faces = append(faces, f)
			}
		}
		if len(faces) == 0 {
			continue
		}
		slices.Sort(faces)
		faces = slices.Compact(faces)
		sum := make([]float64, Dim)
		coreVecs := make([][]float32, len(faces))
		var photos []string
		for k, f := range faces {
			AddTo(sum, vecs[f])
			coreVecs[k] = vecs[f]
			if ph := photoOf[f]; ph != "" {
				photos = append(photos, ph)
			}
		}
		slices.Sort(photos)
		photos = slices.Compact(photos)
		var att []int64
		for _, f := range attached[id] {
			if len(vecs[f]) == Dim {
				att = append(att, f)
			}
		}
		slices.Sort(att)
		att = slices.Compact(att)
		out = append(out, Cluster{ID: id, Faces: faces, Attached: att, Sum: sum, CoreVecs: coreVecs, CorePhotos: photos})
	}
	return out
}
