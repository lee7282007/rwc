package grouping

import (
	"cmp"
	"container/heap"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Pin is the user's verdicts on one face, after Reattach, in canonical
// persons. A Pin never names its PersonID in IsNot.
type Pin struct {
	FaceID   int64
	PersonID string   // canonical; "" when the face only has is_not or not_face verdicts
	IsNot    []string // canonical persons this face must never join
	NotFace  bool
}

// Cluster is one group of faces.
type Cluster struct {
	ID         int64       // smallest core face id
	Faces      []int64     // core members, sorted
	Attached   []int64     // attach-tier (and, in the grouper, 'inc') members, sorted; never in Sum
	Sum        []float64   // Σ core member vectors (len Dim)
	CoreVecs   [][]float32 // the core members' vectors, in Faces order (shared, not copied): top-k scores
	CorePhotos []string    // the distinct photos of the core members, sorted: split siblings
	Support    int         // distinct moments after dup-collapse
	Exemplars  []int64     // ≤ Params.Exemplars, best first; Exemplars[0] is the cover
}

// Stats counts one Run, for status and calibration.
type Stats struct {
	Faces, Core, Attach, Ignored, Clusters, Visible, Blocked, Pass2Merges, Attached int
	AttachCandidates, AttachRefused                                                 int // pass 2b: candidates, and those refused because their identity already has a face in the photo
	KNNMillis, Pass1Millis, Pass2Millis                                             int64
}

// Result is a full clustering.
type Result struct {
	Clusters []Cluster // sorted by ID
	Tiers    map[int64]Tier
	Stats    Stats
}

// Run clusters faces (contract §12.3–§12.5): tiers, kNN over core faces,
// moments with near-duplicates joined, pass 1 (constrained average linkage),
// pass 2a (small groups into big ones) and pass 2b (attach-tier faces).
//
// It is an error when a Vec has len != Dim (an embedding of another space:
// the caller passes one space only) or when a face id appears twice.
// Tiers holds every face; a NotFace pin makes a face TierIgnored, and an
// ignored face is in no cluster. Run leaves Cluster.Exemplars nil: the caller
// fills them with Exemplars, which needs the home zone's year.
//
// The output is identical for any input order and any workers >= 1, timings
// (Stats.*Millis) aside.
func Run(faces []Face, pins []Pin, p Params, workers int) (Result, error) {
	return run(faces, pins, p, workers, true)
}

// run is Run. With samePhoto false it is calibration's free run (Collisions):
// pass 1 has no same-photo cannot-link, pass 2a no shared-photo blocks and
// pass 2b no refusal for a face of the identity in the photo; the pin rules
// stay.
func run(faces []Face, pins []Pin, p Params, workers int, samePhoto bool) (Result, error) {
	if err := checkFaces(faces); err != nil {
		return Result{}, err
	}
	in := split(faces, pins, p)
	res := Result{Tiers: in.tiers}
	st := &res.Stats
	st.Faces, st.Core, st.Attach, st.Ignored = len(faces), len(in.core), len(in.attach), in.ignored

	t := time.Now()
	nb := KNN(in.core, p.K, workers)
	st.KNNMillis = time.Since(t).Milliseconds()

	t = time.Now()
	edges := unionEdges(nb, p.EdgeMin)
	mo := newMoments(in, edges, p.DupCos)
	h := newHAC(in, edges, p.StrictLink, samePhoto)
	h.run()
	st.Blocked = h.blocked
	st.Pass1Millis = time.Since(t).Milliseconds()

	t = time.Now()
	s := newPass2(h, in, mo, p)
	s.workers, s.samePhoto = workers, samePhoto
	s.smallIntoBig()
	s.attachFaces()
	res.Clusters = s.result()
	st.Pass2Millis = time.Since(t).Milliseconds()
	st.Pass2Merges, st.Attached, st.Clusters = s.merges, s.attached, len(res.Clusters)
	st.AttachCandidates, st.AttachRefused = s.candidates, s.refused
	for _, c := range res.Clusters {
		if c.Support >= p.MinSupport {
			st.Visible++
		}
	}
	return res, nil
}

// checkFaces is Run's input check.
func checkFaces(faces []Face) error {
	seen := make(map[int64]bool, len(faces))
	for _, f := range faces {
		if f.Vec != nil && len(f.Vec) != Dim {
			return fmt.Errorf("grouping: face %d has %d embedding values, want %d", f.ID, len(f.Vec), Dim)
		}
		if seen[f.ID] {
			return fmt.Errorf("grouping: face %d appears twice", f.ID)
		}
		seen[f.ID] = true
	}
	return nil
}

// input is a set of faces in canonical order (by ID), split by tier.
type input struct {
	core, attach []Face
	pins         map[int64]Pin
	tiers        map[int64]Tier
	ignored      int
}

// split classifies faces. A repeated id keeps its first face.
func split(faces []Face, pins []Pin, p Params) *input {
	in := &input{pins: mergePins(pins), tiers: make(map[int64]Tier, len(faces))}
	sorted := slices.Clone(faces)
	slices.SortStableFunc(sorted, func(a, b Face) int { return cmp.Compare(a.ID, b.ID) })
	for i, f := range sorted {
		if i > 0 && sorted[i-1].ID == f.ID {
			continue
		}
		t := ClassifyTier(f, p)
		if in.pins[f.ID].NotFace {
			t = TierIgnored
		}
		in.tiers[f.ID] = t
		switch t {
		case TierCore:
			in.core = append(in.core, f)
		case TierAttach:
			in.attach = append(in.attach, f)
		default:
			in.ignored++
		}
	}
	return in
}

// mergePins indexes pins by face. Duplicates for one face are merged: IsNot
// and NotFace are unioned and the smallest non-empty PersonID is kept.
// IsNot comes out sorted, without duplicates and without PersonID.
func mergePins(pins []Pin) map[int64]Pin {
	out := make(map[int64]Pin, len(pins))
	for _, p := range pins {
		q, ok := out[p.FaceID]
		if !ok {
			q = Pin{FaceID: p.FaceID}
		}
		if p.PersonID != "" && (q.PersonID == "" || p.PersonID < q.PersonID) {
			q.PersonID = p.PersonID
		}
		q.IsNot = append(q.IsNot, p.IsNot...)
		q.NotFace = q.NotFace || p.NotFace
		out[p.FaceID] = q
	}
	for id, q := range out {
		nots := sortedUnique(q.IsNot)
		if q.PersonID != "" {
			nots = slices.DeleteFunc(nots, func(s string) bool { return s == q.PersonID })
		}
		if len(nots) == 0 {
			nots = nil
		}
		q.IsNot = nots
		out[id] = q
	}
	return out
}

// sortedUnique returns the distinct values of xs, sorted, in a new slice.
func sortedUnique(xs []string) []string {
	out := slices.Clone(xs)
	slices.Sort(out)
	return slices.Compact(out)
}

// unionSorted merges two sorted, duplicate-free slices into a new one.
func unionSorted(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]string, 0, len(a)+len(b))
	out = append(append(out, a...), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

// containsSorted reports whether the sorted xs holds x.
func containsSorted(xs []string, x string) bool {
	_, ok := slices.BinarySearch(xs, x)
	return ok
}

// pinConflict is the user-pin part of conflict(A,B): pinned to different
// persons, or one pinned to a person the other must never join.
func pinConflict(pinA string, notA []string, pinB string, notB []string) bool {
	if pinA != "" && pinB != "" && pinA != pinB {
		return true
	}
	return (pinA != "" && containsSorted(notB, pinA)) || (pinB != "" && containsSorted(notA, pinB))
}

// sharePhoto reports whether two photo sets meet.
func sharePhoto(a, b map[string]struct{}) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	for p := range a {
		if _, ok := b[p]; ok {
			return true
		}
	}
	return false
}

// edge is a kNN edge between core faces a < b.
type edge struct {
	a, b int32
	sim  float32
}

// unionEdges is {(i,j): j in top_K(i), sim >= min}, each pair once, sorted.
func unionEdges(nb [][]Neighbor, min float32) []edge {
	var es []edge
	for i, row := range nb {
		for _, n := range row {
			if n.Sim < min {
				break
			}
			a, b := int32(i), n.Index
			if a > b {
				a, b = b, a
			}
			es = append(es, edge{a: a, b: b, sim: n.Sim})
		}
	}
	slices.SortFunc(es, func(x, y edge) int {
		if c := cmp.Compare(x.a, y.a); c != 0 {
			return c
		}
		return cmp.Compare(x.b, y.b)
	})
	return slices.CompactFunc(es, func(x, y edge) bool { return x.a == y.a && x.b == y.b })
}

// moments maps faces to moments (f.Moment, else f.PhotoID); core faces of
// an edge with sim >= DupCos share one moment.
type moments struct {
	core, attach []int32 // moment of each core / attach face
	parent       []int32
}

func newMoments(in *input, edges []edge, dup float32) *moments {
	m := &moments{}
	ids := map[string]int32{}
	idOf := func(f Face) int32 {
		key := f.Moment
		if key == "" {
			key = f.PhotoID
		}
		if i, ok := ids[key]; ok {
			return i
		}
		i := int32(len(m.parent))
		ids[key] = i
		m.parent = append(m.parent, i)
		return i
	}
	for _, f := range in.core {
		m.core = append(m.core, idOf(f))
	}
	for _, f := range in.attach {
		m.attach = append(m.attach, idOf(f))
	}
	for _, e := range edges {
		if e.sim >= dup {
			m.union(m.core[e.a], m.core[e.b])
		}
	}
	return m
}

func (m *moments) find(x int32) int32 {
	for m.parent[x] != x {
		m.parent[x] = m.parent[m.parent[x]]
		x = m.parent[x]
	}
	return x
}

func (m *moments) union(a, b int32) {
	a, b = m.find(a), m.find(b)
	if a == b {
		return
	}
	if a > b {
		a, b = b, a
	}
	m.parent[b] = a
}

// hcl is one cluster while clustering; its index is its root core face.
type hcl struct {
	alive    bool
	ver      uint32
	members  []int32   // core faces
	attached []int32   // attach-tier faces (pass 2b)
	sum      []float64 // nil for a singleton in pass 1: its vector is the sum
	photos   map[string]struct{}
	pin      string
	isNot    []string // sorted
	adj      []int32  // neighbour clusters (may name merged ones; see find)
	key      string   // identity in pass 2
}

// hac is pass 1: average linkage on the kNN graph, exact through sums.
type hac struct {
	in        *input
	cl        []hcl
	parent    []int32
	heap      linkHeap
	threshold float64
	samePhoto bool // the same-photo cannot-link (off only for the impurity curve)
	blocked   int
}

func newHAC(in *input, edges []edge, threshold float64, samePhoto bool) *hac {
	n := len(in.core)
	h := &hac{in: in, cl: make([]hcl, n), parent: make([]int32, n), threshold: threshold, samePhoto: samePhoto}
	for i, f := range in.core {
		pin := in.pins[f.ID]
		h.cl[i] = hcl{
			alive:   true,
			members: []int32{int32(i)},
			photos:  map[string]struct{}{f.PhotoID: {}},
			pin:     pin.PersonID,
			isNot:   pin.IsNot,
		}
		h.parent[i] = int32(i)
	}
	for _, e := range edges {
		h.cl[e.a].adj = append(h.cl[e.a].adj, e.b)
		h.cl[e.b].adj = append(h.cl[e.b].adj, e.a)
		if float64(e.sim) >= threshold {
			h.heap = append(h.heap, linkEntry{sim: float64(e.sim), a: e.a, b: e.b})
		}
	}
	heap.Init(&h.heap)
	return h
}

// run pops links in (sim desc, a asc, b asc) order until one is below the
// threshold, merging every pair that does not conflict.
func (h *hac) run() {
	for h.heap.Len() > 0 {
		e := heap.Pop(&h.heap).(linkEntry)
		if e.sim < h.threshold {
			return
		}
		a, b := &h.cl[e.a], &h.cl[e.b]
		if !a.alive || !b.alive || a.ver != e.va || b.ver != e.vb {
			continue
		}
		if h.conflict(e.a, e.b) {
			h.blocked++
			continue
		}
		h.merge(e.a, e.b)
	}
}

// conflict(A,B): a shared photo, or the user's pins forbid it.
func (h *hac) conflict(ai, bi int32) bool {
	a, b := &h.cl[ai], &h.cl[bi]
	if h.samePhoto && sharePhoto(a.photos, b.photos) {
		return true
	}
	return pinConflict(a.pin, a.isNot, b.pin, b.isNot)
}

// merge folds cluster bi into ai (ai < bi survives) and re-scores ai's
// neighbours in id order.
func (h *hac) merge(ai, bi int32) {
	a, b := &h.cl[ai], &h.cl[bi]
	if a.sum == nil {
		a.sum = make([]float64, Dim)
		AddTo(a.sum, h.in.core[ai].Vec)
	}
	if b.sum == nil {
		AddTo(a.sum, h.in.core[bi].Vec)
	} else {
		for k, x := range b.sum {
			a.sum[k] += x
		}
	}
	a.members = append(a.members, b.members...)
	if len(a.photos) < len(b.photos) {
		a.photos, b.photos = b.photos, a.photos
	}
	for p := range b.photos {
		a.photos[p] = struct{}{}
	}
	if a.pin == "" {
		a.pin = b.pin
	}
	a.isNot = unionSorted(a.isNot, b.isNot)
	b.alive = false
	h.parent[bi] = ai
	adj := make([]int32, 0, len(a.adj)+len(b.adj))
	for _, list := range [][]int32{a.adj, b.adj} {
		for _, x := range list {
			if r := h.find(x); r != ai {
				adj = append(adj, r)
			}
		}
	}
	slices.Sort(adj)
	a.adj = slices.Compact(adj)
	b.adj, b.sum, b.photos, b.members, b.isNot = nil, nil, nil, nil, nil
	a.ver++
	for _, x := range a.adj {
		if s := h.link(ai, x); s >= h.threshold {
			lo, hi := min(ai, x), max(ai, x)
			heap.Push(&h.heap, linkEntry{sim: s, a: lo, b: hi, va: h.cl[lo].ver, vb: h.cl[hi].ver})
		}
	}
}

// find is the live cluster that absorbed cluster x.
func (h *hac) find(x int32) int32 {
	for h.parent[x] != x {
		h.parent[x] = h.parent[h.parent[x]]
		x = h.parent[x]
	}
	return x
}

// link(A,B) = dot(Sum_A, Sum_B)/(n_A·n_B): the mean pairwise cosine.
func (h *hac) link(ai, bi int32) float64 {
	a, b := &h.cl[ai], &h.cl[bi]
	na, nb := float64(len(a.members)), float64(len(b.members))
	switch {
	case a.sum == nil && b.sum == nil:
		return float64(Dot(h.in.core[ai].Vec, h.in.core[bi].Vec))
	case b.sum == nil:
		return DotF64(h.in.core[bi].Vec, a.sum) / na
	case a.sum == nil:
		return DotF64(h.in.core[ai].Vec, b.sum) / nb
	}
	return dotSums(a.sum, b.sum) / (na * nb)
}

// linkEntry is a candidate merge of clusters a < b at the versions it was
// scored for.
type linkEntry struct {
	sim    float64
	a, b   int32
	va, vb uint32
}

// linkHeap is a max-heap by (sim desc, a asc, b asc).
type linkHeap []linkEntry

func (q linkHeap) Len() int { return len(q) }
func (q linkHeap) Less(i, j int) bool {
	if q[i].sim != q[j].sim {
		return q[i].sim > q[j].sim
	}
	if q[i].a != q[j].a {
		return q[i].a < q[j].a
	}
	return q[i].b < q[j].b
}
func (q linkHeap) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *linkHeap) Push(x any)   { *q = append(*q, x.(linkEntry)) }
func (q *linkHeap) Pop() any {
	old := *q
	x := old[len(old)-1]
	*q = old[:len(old)-1]
	return x
}

// scored is a score and the cluster (index or id) it was found on.
type scored struct {
	s float64
	c int64
}

// rank picks the best identity by (score desc, key asc) and the runner-up
// identity's score, floored at 0 (0 when there is none).
func rank(per map[string]scored) (best string, top scored, runner float64) {
	found := false
	for k, v := range per {
		if !found || v.s > top.s || (v.s == top.s && k < best) {
			best, top, found = k, v, true
		}
	}
	for k, v := range per {
		if k != best && v.s > runner {
			runner = v.s
		}
	}
	return best, top, runner
}

// pass2 is the recall pass over pass 1's clusters, decided against a frozen
// snapshot and applied in score order. A cluster's identity (key) is
// PersonKey(pin) when pinned, else its own "#<index>".
type pass2 struct {
	h                   *hac
	in                  *input
	mo                  *moments
	p                   Params
	workers             int                // pass 2b scores attach-tier faces on this many goroutines (at least 1)
	samePhoto           bool               // the same-photo checks of pass 2a and 2b (off only in Collisions' free run)
	byKey               map[string][]int32 // identity → its live clusters
	merges, attached    int
	candidates, refused int // pass 2b: candidates, and those refused for a face of their identity in the photo
}

func newPass2(h *hac, in *input, mo *moments, p Params) *pass2 {
	s := &pass2{h: h, in: in, mo: mo, p: p, byKey: map[string][]int32{}}
	for i := range h.cl {
		c := &h.cl[i]
		if !c.alive {
			continue
		}
		if c.sum == nil {
			c.sum = make([]float64, Dim)
			AddTo(c.sum, in.core[i].Vec)
		}
		c.key = "#" + strconv.Itoa(i)
		if c.pin != "" {
			c.key = PersonKey(c.pin)
		}
		s.byKey[c.key] = append(s.byKey[c.key], int32(i))
	}
	return s
}

// support is the number of distinct moments of a cluster's faces.
func (s *pass2) support(i int32) int {
	c := &s.h.cl[i]
	seen := map[int32]bool{}
	for _, m := range c.members {
		seen[s.mo.find(s.mo.core[m])] = true
	}
	for _, a := range c.attached {
		seen[s.mo.find(s.mo.attach[a])] = true
	}
	return len(seen)
}

// smallIntoBig is pass 2a: each small cluster joins its best big identity's
// best cluster when that link reaches LooseLink with LooseMargin over the
// runner-up. Big clusters never merge with each other.
func (s *pass2) smallIntoBig() {
	var big, small []int32
	for i := range s.h.cl {
		if !s.h.cl[i].alive {
			continue
		}
		if s.support(int32(i)) > s.p.SmallMax {
			big = append(big, int32(i))
		} else {
			small = append(small, int32(i))
		}
	}
	type proposal struct {
		small, big int32
		s1         float64
	}
	var props []proposal
	for _, si := range small {
		best := map[string]scored{}
		for _, bi := range big {
			if s.blocked(si, bi) {
				continue
			}
			l := s.h.link(si, bi)
			k := s.h.cl[bi].key
			if c, ok := best[k]; !ok || l > c.s {
				best[k] = scored{s: l, c: int64(bi)}
			}
		}
		k1, c1, s2 := rank(best)
		if k1 != "" && c1.s >= s.p.LooseLink && c1.s-s2 >= s.p.LooseMargin {
			props = append(props, proposal{small: si, big: int32(c1.c), s1: c1.s})
		}
	}
	slices.SortFunc(props, func(x, y proposal) int {
		if x.s1 != y.s1 {
			return cmp.Compare(y.s1, x.s1)
		}
		return cmp.Compare(x.small, y.small)
	})
	for _, pr := range props {
		if s.blocked(pr.small, pr.big) {
			continue
		}
		s.mergeInto(pr.small, pr.big)
		s.merges++
	}
}

// blocked reports whether small cluster si may not join cluster bi: the
// pin rules, a shared photo, or a photo of a cluster that would newly join
// the resulting identity already held by another cluster of that identity.
// The free run (samePhoto false) keeps only the pin rules.
func (s *pass2) blocked(si, bi int32) bool {
	sc, bc := &s.h.cl[si], &s.h.cl[bi]
	if pinConflict(sc.pin, sc.isNot, bc.pin, bc.isNot) {
		return true
	}
	if !s.samePhoto {
		return false
	}
	if sharePhoto(sc.photos, bc.photos) {
		return true
	}
	key := bc.key
	if bc.pin == "" && sc.pin != "" {
		key = sc.key
	}
	for _, oi := range s.byKey[key] {
		if oi == si || oi == bi {
			continue
		}
		o := &s.h.cl[oi]
		if sc.key != key && sharePhoto(sc.photos, o.photos) {
			return true
		}
		if bc.key != key && sharePhoto(bc.photos, o.photos) {
			return true
		}
	}
	return false
}

// mergeInto folds small cluster si into bi; bi takes si's pin when it has none.
func (s *pass2) mergeInto(si, bi int32) {
	sc, bc := &s.h.cl[si], &s.h.cl[bi]
	for k, x := range sc.sum {
		bc.sum[k] += x
	}
	bc.members = append(bc.members, sc.members...)
	for p := range sc.photos {
		bc.photos[p] = struct{}{}
	}
	bc.isNot = unionSorted(bc.isNot, sc.isNot)
	s.byKey[sc.key] = slices.DeleteFunc(s.byKey[sc.key], func(x int32) bool { return x == si })
	if bc.pin == "" && sc.pin != "" {
		s.byKey[bc.key] = slices.DeleteFunc(s.byKey[bc.key], func(x int32) bool { return x == bi })
		bc.pin, bc.key = sc.pin, sc.key
		s.byKey[bc.key] = append(s.byKey[bc.key], bi)
	}
	sc.alive = false
	sc.sum, sc.photos, sc.members, sc.isNot, sc.adj = nil, nil, nil, nil, nil
}

// attachFaces is pass 2b: each attach-tier face scores the clusters with
// >= MinCoreForAccept core faces (a pinned face only its own person's; never a
// person in its IsNot) by faceScore, in cluster-ID order. The best identity's
// best cluster B wins; the runner-up is the best other cluster that is not a
// split sibling of B (SplitLink > 0). Candidates with AttachLink and
// AttachMargin are applied in (s1 desc, id asc) order, and only while no face
// of that identity is in the face's photo. Faces are scored in parallel; the
// result does not depend on workers. Sums never change. With AttachTopK 0 and
// SplitLink 0 this is p1's pass 2b.
func (s *pass2) attachFaces() {
	// The eligible clusters in cluster-ID order: s.in.core is in id order, so
	// a cluster's ID is its smallest member index. Each keeps its core
	// vectors in id order and its distinct core photos, sorted.
	type eligible struct {
		cl, first int32
		core      [][]float32
		photos    []string
	}
	var elig []eligible
	for i := range s.h.cl {
		c := &s.h.cl[i]
		if !c.alive || len(c.members) < s.p.MinCoreForAccept {
			continue
		}
		m := slices.Clone(c.members)
		slices.Sort(m)
		e := eligible{cl: int32(i), first: m[0], core: make([][]float32, len(m))}
		for k, x := range m {
			e.core[k] = s.in.core[x].Vec
			e.photos = append(e.photos, s.in.core[x].PhotoID)
		}
		slices.Sort(e.photos)
		e.photos = slices.Compact(e.photos)
		elig = append(elig, e)
	}
	slices.SortFunc(elig, func(a, b eligible) int { return cmp.Compare(a.first, b.first) })

	// Split siblings, judged once on the core photos before any attachment:
	// sibs[j] lists the positions in elig of j's siblings, ascending.
	sibs := make([][]int32, len(elig))
	if s.p.SplitLink > 0 {
		for a := range elig {
			for b := a + 1; b < len(elig); b++ {
				ka, kb := s.h.cl[elig[a].cl].key, s.h.cl[elig[b].cl].key
				link := s.h.link(elig[a].cl, elig[b].cl)
				if splitSibling(link, sortedDisjoint(elig[a].photos, elig[b].photos), ka, kb, s.p) {
					sibs[a] = append(sibs[a], int32(b))
					sibs[b] = append(sibs[b], int32(a))
				}
			}
		}
	}

	// Score every attach-tier face alone, in parallel, results by face index.
	type candidate struct {
		face, cl int32
		s1       float64
		ok       bool
	}
	found := make([]candidate, len(s.in.attach))
	n := max(1, min(s.workers, len(s.in.attach)))
	var wg sync.WaitGroup
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			buf := make([]float64, 0, max(s.p.AttachTopK, 0))
			score := make([]float64, len(elig))
			allowed := make([]bool, len(elig))
			for fi := w; fi < len(s.in.attach); fi += n {
				f := s.in.attach[fi]
				pin := s.in.pins[f.ID]
				best := -1
				for j, e := range elig {
					c := &s.h.cl[e.cl]
					allowed[j] = (pin.PersonID == "" || c.pin == pin.PersonID) && (c.pin == "" || !containsSorted(pin.IsNot, c.pin))
					if !allowed[j] {
						continue
					}
					score[j] = faceScore(f.Vec, c.sum, len(c.members), e.core, s.p, buf)
					if best < 0 || score[j] > score[best] || (score[j] == score[best] && c.key < s.h.cl[elig[best].cl].key) {
						best = j
					}
				}
				if best < 0 {
					continue
				}
				key, sib := s.h.cl[elig[best].cl].key, sibs[best]
				var s2 float64
				for j := range elig {
					for len(sib) > 0 && int(sib[0]) < j {
						sib = sib[1:]
					}
					if !allowed[j] || (len(sib) > 0 && int(sib[0]) == j) || s.h.cl[elig[j].cl].key == key {
						continue
					}
					s2 = max(s2, score[j])
				}
				if s1 := score[best]; s1 >= s.p.AttachLink && s1-s2 >= s.p.AttachMargin {
					found[fi] = candidate{face: int32(fi), cl: elig[best].cl, s1: s1, ok: true}
				}
			}
		}(w)
	}
	wg.Wait()

	var cands []candidate
	for _, cd := range found {
		if cd.ok {
			cands = append(cands, cd)
		}
	}
	slices.SortFunc(cands, func(x, y candidate) int {
		if x.s1 != y.s1 {
			return cmp.Compare(y.s1, x.s1)
		}
		return cmp.Compare(x.face, y.face)
	})
	s.candidates = len(cands)
	for _, cd := range cands {
		c := &s.h.cl[cd.cl]
		photo := s.in.attach[cd.face].PhotoID
		if s.samePhoto && s.identityHas(c.key, photo) {
			s.refused++
			continue
		}
		c.attached = append(c.attached, cd.face)
		c.photos[photo] = struct{}{}
		s.attached++
	}
}

// identityHas reports whether any face of identity key is in photo.
func (s *pass2) identityHas(key, photo string) bool {
	for _, i := range s.byKey[key] {
		if _, ok := s.h.cl[i].photos[photo]; ok {
			return true
		}
	}
	return false
}

// result is the live clusters as Clusters, sorted by ID.
func (s *pass2) result() []Cluster {
	var out []Cluster
	for i := range s.h.cl {
		c := &s.h.cl[i]
		if !c.alive {
			continue
		}
		m := slices.Clone(c.members)
		slices.Sort(m)
		faces := make([]int64, len(m))
		vecs := make([][]float32, len(m))
		photos := make([]string, len(m))
		for k, x := range m {
			faces[k], vecs[k], photos[k] = s.in.core[x].ID, s.in.core[x].Vec, s.in.core[x].PhotoID
		}
		slices.Sort(photos)
		photos = slices.Compact(photos)
		var att []int64
		if len(c.attached) > 0 {
			a := slices.Clone(c.attached)
			slices.Sort(a)
			att = make([]int64, len(a))
			for k, x := range a {
				att[k] = s.in.attach[x].ID
			}
		}
		out = append(out, Cluster{ID: faces[0], Faces: faces, Attached: att, Sum: c.sum, CoreVecs: vecs, CorePhotos: photos,
			Support: s.support(int32(i))})
	}
	slices.SortFunc(out, func(a, b Cluster) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
