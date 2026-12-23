package grouping

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
)

// Calibration statistics (contract §13.2; cluster facts §8). Every result is
// an aggregate: no face id, photo id or key leaves these functions.

// The cut-offs of Gate A's checks after the repeat (contract §13.2 rules 2
// and 3; the p2 brief §6.2). They are rule constants, not Params: no node
// decision reads them.
const (
	recurringLo  = 0.55 // a face recurs with faces of 2 other moments at cos in [recurringLo, recurringHi)
	recurringHi  = 0.95
	isolationCos = 0.55 // a member whose best cosine to any other member is below this is isolated
	twoPeopleCos = 0.50 // two faces of one photo below this are two people
	closeMember  = 0.70 // a member at least this close to a face looks like the face's person
	groupSize    = 5    // isolation is counted in shown groups of at least this many faces
)

// Quantiles are nearest-rank quantiles of N values (all zero when N is 0).
type Quantiles struct {
	N                                        int
	P10, P30, P50, P90, P99, P995, P999, Max float64
}

// QuantilesOf is the nearest-rank quantiles of xs: P_q is the value of rank
// ceil(q·N) in ascending order, computed in integers so float rounding never
// moves a rank.
func QuantilesOf(xs []float64) Quantiles {
	if len(xs) == 0 {
		return Quantiles{}
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	n := len(s)
	at := func(perMille int) float64 { return s[max(1, (perMille*n+999)/1000)-1] }
	return Quantiles{N: n, P10: at(100), P30: at(300), P50: at(500), P90: at(900), P99: at(990), P995: at(995), P999: at(999), Max: s[n-1]}
}

// corePhotos groups the core faces of faces by photo.
func corePhotos(faces []Face, p Params) map[string][]Face {
	out := map[string][]Face{}
	for _, f := range split(faces, nil, p).core {
		out[f.PhotoID] = append(out[f.PhotoID], f)
	}
	return out
}

// SamePhotoPairs is the cosine of every pair of core faces in one photo: the
// impostor proxy (two faces of one photo are two people).
func SamePhotoPairs(faces []Face, p Params) Quantiles {
	var xs []float64
	for _, fs := range corePhotos(faces, p) {
		for i := range fs {
			for j := i + 1; j < len(fs); j++ {
				xs = append(xs, float64(Dot(fs[i].Vec, fs[j].Vec)))
			}
		}
	}
	return QuantilesOf(xs)
}

// SamePhotoSubsets are the same-photo pairs of some photos, three ways: All
// their pairs; OnePhoto, every pair of one photo per moment, so a burst
// counts once; MaxPerMoment, the highest pair of each moment.
type SamePhotoSubsets struct{ All, OnePhoto, MaxPerMoment Quantiles }

// SamePhotoByMoment is the same-photo pairs (see SamePhotoPairs) of the
// photos keep admits (facecalib: the photos with lens data), by moment
// (f.Moment, else the photo). OnePhoto's photo is the moment's own photo (its
// representative) when it holds a pair, else the smallest photo id that does.
func SamePhotoByMoment(faces []Face, p Params, keep func(photo string) bool) SamePhotoSubsets {
	var all, one, top []float64
	for moment, list := range samePhotoByMoment(faces, p, keep) {
		best := math.Inf(-1)
		for _, pp := range list {
			all = append(all, pp.cos...)
			best = math.Max(best, slices.Max(pp.cos))
		}
		one = append(one, onePhoto(moment, list).cos...)
		top = append(top, best)
	}
	return SamePhotoSubsets{All: QuantilesOf(all), OnePhoto: QuantilesOf(one), MaxPerMoment: QuantilesOf(top)}
}

// SamePhotoMoments is SamePhotoByMoment's OnePhoto set kept by moment: one
// slice of pair cosines per moment, moments in id order. (SamePhotoByMoment's
// OnePhoto equals the concatenation.) Rule 3's impostor level resamples these
// moments.
func SamePhotoMoments(faces []Face, p Params, keep func(photo string) bool) [][]float64 {
	byMoment := samePhotoByMoment(faces, p, keep)
	var out [][]float64
	for _, moment := range slices.Sorted(maps.Keys(byMoment)) {
		out = append(out, onePhoto(moment, byMoment[moment]).cos)
	}
	return out
}

// photoPairs is the pair cosines of one photo's core faces, pairs in face id order.
type photoPairs struct {
	photo string
	cos   []float64
}

// samePhotoByMoment is the photos keep admits that hold a pair of core
// faces, grouped by moment (f.Moment, else the photo).
func samePhotoByMoment(faces []Face, p Params, keep func(photo string) bool) map[string][]photoPairs {
	byMoment := map[string][]photoPairs{}
	for photo, fs := range corePhotos(faces, p) {
		if len(fs) < 2 || !keep(photo) {
			continue
		}
		pp := photoPairs{photo: photo}
		for i := range fs {
			for j := i + 1; j < len(fs); j++ {
				pp.cos = append(pp.cos, float64(Dot(fs[i].Vec, fs[j].Vec)))
			}
		}
		moment := fs[0].Moment
		if moment == "" {
			moment = photo
		}
		byMoment[moment] = append(byMoment[moment], pp)
	}
	return byMoment
}

// onePhoto is the photo that stands for a moment: the moment's own photo when
// it holds a pair, else the smallest photo id.
func onePhoto(moment string, list []photoPairs) photoPairs {
	pick := list[0]
	for _, pp := range list {
		if pick.photo != moment && (pp.photo == moment || pp.photo < pick.photo) {
			pick = pp
		}
	}
	return pick
}

// BurstPair is one pair of BurstPairs: its cosine, the lower Quality and the
// lower Norm of its two faces, and Burst, the index of its burst (the rank of
// the burst's representative id among the representatives that have a pair,
// in id order, from 0), for resampling. Burst is never printed.
type BurstPair struct {
	Cos, MinQuality, MinNorm float64
	Burst                    int
}

// BurstPairList is the pairs of core faces of a burst member and its
// representative (burstRep: photo → representative) whose boxes overlap with
// IoU >= 0.5: certain positives, by member photo id, then face ids.
func BurstPairList(faces []Face, burstRep map[string]string, p Params) []BurstPair {
	byPhoto := corePhotos(faces, p)
	var out []BurstPair
	var reps []string // out[i]'s representative
	for _, photo := range slices.Sorted(maps.Keys(byPhoto)) {
		rep := burstRep[photo]
		if rep == "" || rep == photo {
			continue
		}
		for _, a := range byPhoto[photo] {
			for _, b := range byPhoto[rep] {
				if IoU(a.Box, b.Box) >= matchIoU {
					out = append(out, BurstPair{Cos: float64(Dot(a.Vec, b.Vec)), MinQuality: math.Min(a.Quality, b.Quality),
						MinNorm: math.Min(a.Norm, b.Norm)})
					reps = append(reps, rep)
				}
			}
		}
	}
	ranked := slices.Compact(slices.Sorted(slices.Values(reps)))
	for i, rep := range reps {
		out[i].Burst, _ = slices.BinarySearch(ranked, rep)
	}
	return out
}

// BurstPairs is the cosine quantiles of BurstPairList: the alignment check.
func BurstPairs(faces []Face, burstRep map[string]string, p Params) Quantiles {
	var xs []float64
	for _, bp := range BurstPairList(faces, burstRep, p) {
		xs = append(xs, bp.Cos)
	}
	return QuantilesOf(xs)
}

// ImpurityRow is pass 1 at one StrictLink Threshold run without the
// same-photo cannot-link (and without pins): Visible clusters (support >=
// MinSupport), Impure ones holding two faces of one photo and their share,
// the merges the cannot-link Blocks at that threshold, the share of
// single-face clusters, and the 30 largest cluster sizes. VisibleFaces and
// ImpureFaces count the core faces in visible and in impure visible
// clusters, ImpureFaceShare is their ratio: the impurity by faces. Violating
// counts the core members of visible clusters that share their photo with
// another member of their cluster: all c of a photo with c >= 2 (rule 3's
// T_v).
type ImpurityRow struct {
	Threshold       float64
	Visible         int
	Impure          int
	ImpureShare     float64
	Blocked         int
	SingletonShare  float64
	Top             []int
	VisibleFaces    int
	ImpureFaces     int
	ImpureFaceShare float64
	Violating       int
}

// ImpurityCurve is the unsupervised impurity curve (cluster facts §8.1 step
// 3), one row per threshold in the given order. kNN and moments are computed
// once.
func ImpurityCurve(faces []Face, p Params, thresholds []float64, workers int) []ImpurityRow {
	return impurityCurve(faces, p, thresholds, workers, true)
}

// ViolatingCurve is ImpurityCurve without the cannot-link runs: the same
// rows, field for field, except Blocked, which stays 0. Stage A's violating
// faces use it (16 thresholds).
func ViolatingCurve(faces []Face, p Params, thresholds []float64, workers int) []ImpurityRow {
	return impurityCurve(faces, p, thresholds, workers, false)
}

// impurityCurve is ImpurityCurve; strict false skips the cannot-link run
// that only Blocked reads.
func impurityCurve(faces []Face, p Params, thresholds []float64, workers int, strict bool) []ImpurityRow {
	in := split(faces, nil, p)
	edges := unionEdges(KNN(in.core, p.K, workers), p.EdgeMin)
	mo := newMoments(in, edges, p.DupCos)
	var rows []ImpurityRow
	for _, t := range thresholds {
		free := newHAC(in, edges, t, false)
		free.run()
		row := ImpurityRow{Threshold: t}
		if strict {
			h := newHAC(in, edges, t, true)
			h.run()
			row.Blocked = h.blocked
		}
		var sizes []int
		singles := 0
		for i := range free.cl {
			c := &free.cl[i]
			if !c.alive {
				continue
			}
			sizes = append(sizes, len(c.members))
			if len(c.members) == 1 {
				singles++
			}
			ms, photos := map[int32]bool{}, map[string]int{}
			for _, m := range c.members {
				ms[mo.find(mo.core[m])] = true
				photos[in.core[m].PhotoID]++
			}
			if len(ms) >= p.MinSupport {
				row.Visible++
				row.VisibleFaces += len(c.members)
				violating := 0
				for _, n := range photos {
					if n >= 2 {
						violating += n
					}
				}
				if violating > 0 {
					row.Impure++
					row.ImpureFaces += len(c.members)
					row.Violating += violating
				}
			}
		}
		if row.Visible > 0 {
			row.ImpureShare = float64(row.Impure) / float64(row.Visible)
			row.ImpureFaceShare = float64(row.ImpureFaces) / float64(row.VisibleFaces)
		}
		if len(sizes) > 0 {
			row.SingletonShare = float64(singles) / float64(len(sizes))
		}
		slices.SortFunc(sizes, func(a, b int) int { return cmp.Compare(b, a) })
		row.Top = sizes[:min(30, len(sizes))]
		rows = append(rows, row)
	}
	return rows
}

// NNHistogram counts each core face's best cosine to a core face of another
// moment (f.Moment, else its photo) in 40 bins of 0.05 over [-1, 1): bin
// floor((cos+1)·20), clamped to [0, 39]. Faces with no such neighbour are not
// counted.
func NNHistogram(faces []Face, p Params, workers int) []int {
	core := split(faces, nil, p).core
	moment := make([]string, len(core))
	for i, f := range core {
		moment[i] = f.Moment
		if moment[i] == "" {
			moment[i] = f.PhotoID
		}
	}
	best := make([]float32, len(core))
	has := make([]bool, len(core))
	workers = max(1, min(workers, len(core)))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; i < len(core); i += workers {
				for j := range core {
					if moment[j] == moment[i] {
						continue
					}
					if s := Dot(core[i].Vec, core[j].Vec); !has[i] || s > best[i] {
						best[i], has[i] = s, true
					}
				}
			}
		}(w)
	}
	wg.Wait()
	bins := make([]int, 40)
	for i := range core {
		if has[i] {
			bins[min(39, max(0, int(math.Floor((float64(best[i])+1)*20))))]++
		}
	}
	return bins
}

// TierCounts is the tier split of a library. Quality quantiles are over faces
// with an embedding and Quality >= 0, Width over faces with an embedding.
// Embedded is the faces with a len-Dim vector; CoreShare = Core / Embedded, 0
// when none.
type TierCounts struct {
	Core, Attach, Ignored int
	Embedded              int
	CoreShare             float64
	Quality, Width        Quantiles
}

// TierReport is the tier split of faces under p (no pins).
func TierReport(faces []Face, p Params) TierCounts {
	var tc TierCounts
	var quality, width []float64
	embedded := 0
	for _, f := range faces {
		switch ClassifyTier(f, p) {
		case TierCore:
			tc.Core++
		case TierAttach:
			tc.Attach++
		default:
			tc.Ignored++
		}
		if len(f.Vec) == Dim {
			embedded++
			width = append(width, f.WidthPx)
			if f.Quality >= 0 {
				quality = append(quality, f.Quality)
			}
		}
	}
	tc.Embedded = embedded
	if embedded > 0 {
		tc.CoreShare = float64(tc.Core) / float64(embedded)
	}
	tc.Quality, tc.Width = QuantilesOf(quality), QuantilesOf(width)
	return tc
}

// LOOResult is the incremental scorer replayed on pinned faces at one
// (Link, Margin): Right, Wrong and Pending decisions.
type LOOResult struct {
	Link, Margin          float64
	Right, Wrong, Pending int
}

// LeaveOneOut replays the incremental scorer of p (the Model's, contract
// D38) on every pinned core face f of res (pin PersonID P, not NotFace) for
// each (link, margin), links outer (cluster facts §8.3). f is taken out of its
// own cluster: the top-k of its other core faces when p.AttachTopK > 0, else
// (S − f)·f/(n − 1); a cluster left empty is skipped. Every other cluster of
// res is scored by faceScore. A cluster's identity is the person most pinned
// on its faces (ties: id asc; f's own pin not counted for its own cluster),
// else the cluster itself. The best cluster and the runner-up follow
// Model.Score's ranking, the runner-up skipping split siblings of the best
// (p.SplitLink > 0), judged once on res's clusters as given: links from their
// sums, their core faces' photos, their identities, and >= MinCoreForAccept
// core faces each. Accepted (s1 >= link, s1 − s2 >= margin, s2 floored at 0)
// is Right when the best identity is P, else Wrong; the rest are Pending.
// Faces without a len-Dim vector are skipped.
func LeaveOneOut(faces []Face, pins []Pin, res Result, p Params, links, margins []float64) []LOOResult {
	vec := map[int64][]float32{}
	photo := map[int64]string{}
	for _, f := range faces {
		if len(f.Vec) == Dim {
			vec[f.ID] = f.Vec
		}
		photo[f.ID] = f.PhotoID
	}
	pinOf := mergePins(pins)
	type looCluster struct {
		id     int64
		sum    []float64
		n      float64
		key    string
		counts map[string]int
		faces  []int64
		core   [][]float32 // faces' vectors
		photos []string    // faces' distinct photos, sorted
	}
	clusters := slices.Clone(res.Clusters)
	slices.SortStableFunc(clusters, func(a, b Cluster) int { return cmp.Compare(a.ID, b.ID) })
	cls := make([]looCluster, 0, len(clusters))
	for _, c := range clusters {
		lc := looCluster{id: c.ID, counts: map[string]int{}}
		for _, f := range c.Faces {
			if v := vec[f]; v != nil {
				lc.faces = append(lc.faces, f)
				lc.core = append(lc.core, v)
				if ph := photo[f]; ph != "" {
					lc.photos = append(lc.photos, ph)
				}
			}
		}
		slices.Sort(lc.photos)
		lc.photos = slices.Compact(lc.photos)
		if len(c.Sum) == Dim && len(lc.faces) == len(c.Faces) {
			lc.sum = c.Sum
		} else {
			lc.sum = make([]float64, Dim)
			for _, f := range lc.faces {
				AddTo(lc.sum, vec[f])
			}
		}
		lc.n = float64(len(lc.faces))
		for _, list := range [][]int64{c.Faces, c.Attached} {
			for _, f := range list {
				if pid := pinOf[f].PersonID; pid != "" {
					lc.counts[pid]++
				}
			}
		}
		lc.key = looKey(lc.counts, c.ID)
		cls = append(cls, lc)
	}
	keys := make([]string, len(cls))
	for i := range cls {
		keys[i] = cls[i].key
	}
	var sibs [][]int32
	if p.SplitLink > 0 {
		sibs = make([][]int32, len(cls))
		for a := range cls {
			for b := a + 1; b < len(cls); b++ {
				ca, cb := &cls[a], &cls[b]
				if len(ca.faces) < p.MinCoreForAccept || len(cb.faces) < p.MinCoreForAccept {
					continue
				}
				if splitSibling(sumLink(ca.sum, ca.n, cb.sum, cb.n), sortedDisjoint(ca.photos, cb.photos), ca.key, cb.key, p) {
					sibs[a] = append(sibs[a], int32(b))
					sibs[b] = append(sibs[b], int32(a))
				}
			}
		}
	}
	type outcome struct {
		right, decided bool
		s1, s2         float64
	}
	var outs []outcome
	ok := make([]bool, len(cls))
	score := make([]float64, len(cls))
	buf := make([]float64, 0, max(p.AttachTopK, 0))
	var others [][]float32
	for ci, c := range cls {
		for fi, f := range c.faces {
			pin := pinOf[f]
			if pin.PersonID == "" || pin.NotFace {
				continue
			}
			v := vec[f]
			for cj, d := range cls {
				ok[cj], score[cj] = false, 0
				switch {
				case cj != ci:
					if d.n == 0 {
						continue
					}
					score[cj] = faceScore(v, d.sum, len(d.faces), d.core, p, buf)
				case d.n <= 1:
					continue
				case p.AttachTopK > 0:
					others = append(append(others[:0], d.core[:fi]...), d.core[fi+1:]...)
					score[cj] = topKMean(v, others, p.AttachTopK, buf)
				default:
					var self float64
					for _, x := range v {
						self += float64(x) * float64(x)
					}
					score[cj] = (DotF64(v, d.sum) - self) / (d.n - 1)
				}
				ok[cj] = true
			}
			own := maps.Clone(c.counts)
			own[pin.PersonID]--
			keys[ci] = looKey(own, c.id)
			best, s2 := bestCluster(ok, score, keys, sibs)
			o := outcome{decided: best >= 0, s2: s2}
			if best >= 0 {
				o.right, o.s1 = keys[best] == PersonKey(pin.PersonID), score[best]
			}
			keys[ci] = c.key
			outs = append(outs, o)
		}
	}
	var rows []LOOResult
	for _, link := range links {
		for _, margin := range margins {
			r := LOOResult{Link: link, Margin: margin}
			for _, o := range outs {
				switch {
				case !o.decided || o.s1 < link || o.s1-o.s2 < margin:
					r.Pending++
				case o.right:
					r.Right++
				default:
					r.Wrong++
				}
			}
			rows = append(rows, r)
		}
	}
	return rows
}

// looKey is a LOO cluster's identity: PersonKey of the person most pinned on
// it (count > 0; ties: id asc), else "#<cluster id>".
func looKey(counts map[string]int, id int64) string {
	pos := map[string]int{}
	for k, n := range counts {
		if n > 0 {
			pos[k] = n
		}
	}
	if p, _ := mostCommon(pos); p != "" {
		return PersonKey(p)
	}
	return "#" + strconv.FormatInt(id, 10)
}

// ---- Gate A after the repeat (contract §13.2 rules 1–3; the p2 brief §6.2–§6.3) ----

// BlockBootstrap resamples whole blocks with replacement: resamples times, it
// draws len(blocks) block indexes with rand.New(rand.NewPCG(seed,
// seed^0x9e3779b97f4a7c15)).IntN, concatenates those blocks and applies stat.
// lo and hi are the nearest-rank 2.5% and 97.5% of the resample values
// (ranks ceil(0.025·B) and ceil(0.975·B): the 50th and 1950th of 2000).
// Without blocks both are 0.
func BlockBootstrap(blocks [][]float64, stat func([]float64) float64, resamples int, seed uint64) (lo, hi float64) {
	if len(blocks) == 0 || resamples < 1 {
		return 0, 0
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	vals := make([]float64, resamples)
	var buf []float64
	for r := range vals {
		buf = buf[:0]
		for range blocks {
			buf = append(buf, blocks[rng.IntN(len(blocks))]...)
		}
		vals[r] = stat(buf)
	}
	slices.Sort(vals)
	at := func(perMille int) float64 { return vals[max(1, (perMille*resamples+999)/1000)-1] }
	return at(25), at(975)
}

// The impostor level's two rules (rule 3): the nearest-rank P99 from
// impostorP99Pairs values, else the 11th-highest value from impostorMinPairs.
const (
	levelP99         = "P99"
	level11th        = "11th highest"
	impostorP99Pairs = 1000
	impostorMinPairs = 200
)

// ImpostorLevel is the impostor level of same-photo pairs: nearest-rank P99
// with >= 1000 values ("P99"), the 11th-highest value with 200–999
// ("11th highest"); ok is false below 200. LevelOf applies the same rule
// chosen by how to a resample: "P99" its nearest-rank P99, "11th highest"
// its 11th-highest value (fewer than 11 values: its lowest); 0 without
// values.
func ImpostorLevel(xs []float64) (level float64, how string, ok bool) {
	switch {
	case len(xs) >= impostorP99Pairs:
		how = levelP99
	case len(xs) >= impostorMinPairs:
		how = level11th
	default:
		return 0, "", false
	}
	return LevelOf(xs, how), how, true
}

// LevelOf is the impostor level of xs by the rule how names (see
// ImpostorLevel), for a moment resample of any size.
func LevelOf(xs []float64, how string) float64 {
	if len(xs) == 0 {
		return 0
	}
	switch how {
	case levelP99:
		return QuantilesOf(xs).P99
	case level11th:
		s := slices.Clone(xs)
		slices.Sort(s)
		return s[max(0, len(s)-11)]
	}
	return 0
}

// WilsonUpper is the Wilson 95% upper bound (z = 1.96) of k of n; 1 when n is 0.
func WilsonUpper(k, n int) float64 {
	if n == 0 {
		return 1
	}
	const z = 1.96
	nf := float64(n)
	p := float64(k) / nf
	return (p + z*z/(2*nf) + z*math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf))) / (1 + z*z/nf)
}

// parallel runs fn(w, i) for every i in [0, n) on max(1, min(workers, n))
// goroutines; worker w takes i = w, w + workers, …, so per-worker scratch can
// be indexed by w. Callers store results by i, so the outcome does not depend
// on workers.
func parallel(n, workers int, fn func(w, i int)) {
	workers = max(1, min(workers, n))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; i < n; i += workers {
				fn(w, i)
			}
		}(w)
	}
	wg.Wait()
}

// momentOf is a face's moment: f.Moment, else its photo.
func momentOf(f Face) string {
	if f.Moment != "" {
		return f.Moment
	}
	return f.PhotoID
}

// Recurring is the set of faces non-ignored under p that have a non-ignored
// face of at least 2 other moments with cosine in [0.55, 0.95). Rows are
// computed in parallel; the result does not depend on workers.
func Recurring(faces []Face, p Params, workers int) map[int64]bool {
	in := split(faces, nil, p)
	fs := append(slices.Clone(in.core), in.attach...)
	ids := map[string]int32{}
	mom := make([]int32, len(fs))
	for i, f := range fs {
		key := momentOf(f)
		m, ok := ids[key]
		if !ok {
			m = int32(len(ids))
			ids[key] = m
		}
		mom[i] = m
	}
	recurs := make([]bool, len(fs))
	parallel(len(fs), workers, func(_, i int) {
		first := int32(-1)
		for j := range fs {
			if mom[j] == mom[i] || mom[j] == first {
				continue
			}
			if c := float64(Dot(fs[i].Vec, fs[j].Vec)); c >= recurringLo && c < recurringHi {
				if first >= 0 {
					recurs[i] = true
					return
				}
				first = mom[j]
			}
		}
	})
	out := map[int64]bool{}
	for i, f := range fs {
		if recurs[i] {
			out[f.ID] = true
		}
	}
	return out
}

// burstMatch is one ordered burst match: face f and the other face g.
type burstMatch struct{ f, g Face }

// burstMatches is the p2 brief's burst matches (§6.3 item 1): for every photo
// whose burstRep is another photo, each face a of it and each face b of the
// representative's photo, both non-ignored under tiers, with IoU(a.Box,
// b.Box) >= 0.5; both orders, (a, b) then (b, a), in photo id, then face id
// order.
func burstMatches(faces []Face, burstRep map[string]string, tiers map[int64]Tier) []burstMatch {
	byPhoto := map[string][]Face{}
	for _, f := range faces {
		if len(f.Vec) == Dim && tiers[f.ID] != TierIgnored {
			byPhoto[f.PhotoID] = append(byPhoto[f.PhotoID], f)
		}
	}
	for _, fs := range byPhoto {
		slices.SortFunc(fs, func(a, b Face) int { return cmp.Compare(a.ID, b.ID) })
	}
	var out []burstMatch
	for _, photo := range slices.Sorted(maps.Keys(byPhoto)) {
		rep := burstRep[photo]
		if rep == "" || rep == photo {
			continue
		}
		for _, a := range byPhoto[photo] {
			for _, b := range byPhoto[rep] {
				if IoU(a.Box, b.Box) >= matchIoU {
					out = append(out, burstMatch{a, b}, burstMatch{b, a})
				}
			}
		}
	}
	return out
}

// memberIndex maps every member of res's clusters (core or attached) to its
// cluster's index in res.Clusters.
func memberIndex(res Result) map[int64]int {
	out := map[int64]int{}
	for i, c := range res.Clusters {
		for _, list := range [][]int64{c.Faces, c.Attached} {
			for _, id := range list {
				out[id] = i
			}
		}
	}
	return out
}

// BurstSiblingsMissed: over burst matches (a face of a burst member photo
// and a face of its representative's photo with IoU >= 0.5, both
// non-ignored under res.Tiers, both orders), those whose other face is in a
// shown cluster (Support >= p.MinSupport) of res: n, and none of them that
// are in no cluster.
func BurstSiblingsMissed(faces []Face, burstRep map[string]string, res Result, p Params) (n, none int) {
	member := memberIndex(res)
	for _, m := range burstMatches(faces, burstRep, res.Tiers) {
		ci, ok := member[m.g.ID]
		if !ok || res.Clusters[ci].Support < p.MinSupport {
			continue
		}
		n++
		if _, ok := member[m.f.ID]; !ok {
			none++
		}
	}
	return n, none
}

// calibView is the eligible clusters of a pinless result (>= MinCoreForAccept
// core faces with a vector) as AttachCheck and Outsiders score a face against
// them, by the shared helpers and the ranking of §2 of the p2 brief: in
// cluster-ID order, each cluster its own identity, keyed by its zero-padded
// ID (so keys sort as IDs), with the split siblings judged once on res's
// clusters as given.
type calibView struct {
	p        Params
	cl       []viewCluster
	keys     []string
	sibs     [][]int32        // split siblings, ascending positions (nil at SplitLink 0)
	pos      map[int64]int    // cluster ID → position
	byMoment map[string][]int // moment → positions of the clusters holding a core face of it
}

// viewCluster is one eligible cluster: res index, sum, core vectors in Faces
// order with each one's moment and photo, and the distinct core photos.
type viewCluster struct {
	id     int64
	res    int
	sum    []float64
	core   [][]float32
	moment []string
	photo  []string
	photos []string
}

// viewReduced is a cluster with the core faces of one moment taken out: the
// sum adjusted, the core vectors and the distinct photos left.
type viewReduced struct {
	sum    []float64
	core   [][]float32
	photos []string
}

func newCalibView(faces []Face, res Result, p Params) *calibView {
	byID := map[int64]Face{}
	for _, f := range faces {
		if len(f.Vec) == Dim {
			byID[f.ID] = f
		}
	}
	v := &calibView{p: p, pos: map[int64]int{}, byMoment: map[string][]int{}}
	order := make([]int, len(res.Clusters))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(res.Clusters[a].ID, res.Clusters[b].ID) })
	for _, ri := range order {
		c := res.Clusters[ri]
		vc := viewCluster{id: c.ID, res: ri}
		for _, id := range c.Faces {
			if f, ok := byID[id]; ok {
				vc.core = append(vc.core, f.Vec)
				vc.moment = append(vc.moment, momentOf(f))
				vc.photo = append(vc.photo, f.PhotoID)
			}
		}
		if len(vc.core) < p.MinCoreForAccept {
			continue
		}
		if len(c.Sum) == Dim && len(vc.core) == len(c.Faces) {
			vc.sum = c.Sum
		} else {
			vc.sum = make([]float64, Dim)
			for _, x := range vc.core {
				AddTo(vc.sum, x)
			}
		}
		vc.photos = slices.Compact(slices.Sorted(slices.Values(vc.photo)))
		j := len(v.cl)
		v.pos[c.ID] = j
		for _, m := range slices.Compact(slices.Sorted(slices.Values(vc.moment))) {
			v.byMoment[m] = append(v.byMoment[m], j)
		}
		v.cl = append(v.cl, vc)
		v.keys = append(v.keys, fmt.Sprintf("%020d", c.ID))
	}
	if p.SplitLink > 0 {
		v.sibs = make([][]int32, len(v.cl))
		for a := range v.cl {
			for b := a + 1; b < len(v.cl); b++ {
				ca, cb := &v.cl[a], &v.cl[b]
				if splitSibling(sumLink(ca.sum, float64(len(ca.core)), cb.sum, float64(len(cb.core))), sortedDisjoint(ca.photos, cb.photos), v.keys[a], v.keys[b], p) {
					v.sibs[a] = append(v.sibs[a], int32(b))
					v.sibs[b] = append(v.sibs[b], int32(a))
				}
			}
		}
	}
	return v
}

// leaveOut takes every core face of moment out of every cluster (the p2
// brief's leave-moment-out, §2): its vector, its part of the sum and its
// photo. Only the clusters holding such a face are in the result.
func (v *calibView) leaveOut(moment string) map[int]viewReduced {
	var out map[int]viewReduced
	for _, j := range v.byMoment[moment] {
		c := &v.cl[j]
		r := viewReduced{sum: slices.Clone(c.sum)}
		var photos []string
		for k, x := range c.core {
			if c.moment[k] == moment {
				for d, y := range x {
					r.sum[d] -= float64(y)
				}
				continue
			}
			r.core = append(r.core, x)
			photos = append(photos, c.photo[k])
		}
		r.photos = slices.Compact(slices.Sorted(slices.Values(photos)))
		if out == nil {
			out = map[int]viewReduced{}
		}
		out[j] = r
	}
	return out
}

// at is cluster j's sum, core vectors and distinct core photos in the view.
func (v *calibView) at(j int, red map[int]viewReduced) ([]float64, [][]float32, []string) {
	if r, ok := red[j]; ok {
		return r.sum, r.core, r.photos
	}
	c := &v.cl[j]
	return c.sum, c.core, c.photos
}

// viewScratch is one goroutine's scratch for decide.
type viewScratch struct {
	ok    []bool
	score []float64
	sibs  [][]int32
	buf   []float64
}

func (v *calibView) scratch() *viewScratch {
	return &viewScratch{ok: make([]bool, len(v.cl)), score: make([]float64, len(v.cl)), sibs: make([][]int32, len(v.cl)),
		buf: make([]float64, 0, max(v.p.AttachTopK, 0))}
}

// decide scores vec against every cluster of the view with red taken out
// (those left with fewer than MinCoreForAccept core faces are no candidates)
// and the cluster at position exclude left out (-1: none), by faceScore, and
// ranks them by bestCluster: best (-1: none), its score s1, the runner-up s2
// skipping best's split siblings judged in this view, and those siblings.
func (v *calibView) decide(vec []float32, red map[int]viewReduced, exclude int, sc *viewScratch) (best int, s1, s2 float64, bsibs []int32) {
	for j := range v.cl {
		sc.ok[j], sc.score[j] = false, 0
		if j == exclude {
			continue
		}
		sum, core, _ := v.at(j, red)
		if len(core) < v.p.MinCoreForAccept {
			continue
		}
		sc.ok[j], sc.score[j] = true, faceScore(vec, sum, len(core), core, v.p, sc.buf)
	}
	if best, _ = bestCluster(sc.ok, sc.score, v.keys, nil); best < 0 {
		return -1, 0, 0, nil
	}
	bsibs = v.siblingsOf(best, red, sc.ok)
	sc.sibs[best] = bsibs
	_, s2 = bestCluster(sc.ok, sc.score, v.keys, sc.sibs)
	sc.sibs[best] = nil
	return best, sc.score[best], s2, bsibs
}

// siblingsOf is cluster b's split siblings among the candidates ok in the
// view (ascending): res's relation for two clusters red does not touch,
// judged again on the reduced sums and photos otherwise.
func (v *calibView) siblingsOf(b int, red map[int]viewReduced, ok []bool) []int32 {
	if v.p.SplitLink <= 0 {
		return nil
	}
	if len(red) == 0 {
		return v.sibs[b]
	}
	_, bRed := red[b]
	sumB, coreB, photosB := v.at(b, red)
	var out []int32
	for j := range v.cl {
		if j == b || !ok[j] {
			continue
		}
		if _, jRed := red[j]; !bRed && !jRed {
			if _, found := slices.BinarySearch(v.sibs[b], int32(j)); found {
				out = append(out, int32(j))
			}
			continue
		}
		sumJ, coreJ, photosJ := v.at(j, red)
		if splitSibling(sumLink(sumB, float64(len(coreB)), sumJ, float64(len(coreJ))), sortedDisjoint(photosB, photosJ), v.keys[b], v.keys[j], v.p) {
			out = append(out, int32(j))
		}
	}
	return out
}

// CheckCounts is one class of the attach check: N cases, and their outcomes.
// None holds the cases not accepted (the new-photo rule's pending ones).
type CheckCounts struct{ N, Right, Sibling, Wrong, None int }

// AttachCheckResult is the attach check's three classes: attach-tier
// positives under pass 2b's rule, core positives under the new-photo rule,
// and (information only) attach-tier positives under the new-photo rule.
type AttachCheckResult struct{ Attach2b, CoreNew, AttachNew CheckCounts }

// AttachCheck replays pass 2b and the new-photo rule on certain positives
// (see the p2 brief §6.3), leave-moment-out, against res (a pinless run under p).
//
// Burst matches (f, g) with g core in cluster T are the cases. An attach-tier
// f is a case of pass 2b's rule and of the new-photo rule's attach class when
// no other face of f's photo is in T; a core f is a case of the new-photo
// rule's core class. Every core face of f's moment is taken out of every
// cluster first; a case whose T is then no longer eligible is skipped. f
// scores every eligible cluster by faceScore; B is the best, s2 the runner-up
// skipping B's split siblings in that view. Accepted at the rule's link and
// margin (pass 2b also refuses B when another face of f's photo is in B in
// res): Right when B is T, Sibling when B is T's split sibling in the view,
// else Wrong; not accepted: None.
func AttachCheck(faces []Face, burstRep map[string]string, res Result, p Params, workers int) AttachCheckResult {
	v := newCalibView(faces, res, p)
	member := memberIndex(res)
	inPhoto := map[string][]int64{} // photo → the members of res's clusters in it
	for _, f := range faces {
		if _, ok := member[f.ID]; ok {
			inPhoto[f.PhotoID] = append(inPhoto[f.PhotoID], f.ID)
		}
	}
	// holds reports whether another face of f's photo than f is in res's cluster ci.
	holds := func(f Face, ci int) bool {
		for _, id := range inPhoto[f.PhotoID] {
			if id != f.ID && member[id] == ci {
				return true
			}
		}
		return false
	}
	type checkCase struct {
		f      Face
		t      int // T's position in the view
		attach bool
	}
	var cases []checkCase
	for _, m := range burstMatches(faces, burstRep, res.Tiers) {
		ti, ok := member[m.g.ID]
		if !ok || res.Tiers[m.g.ID] != TierCore {
			continue
		}
		t, ok := v.pos[res.Clusters[ti].ID]
		if !ok {
			continue // T is not eligible, with or without the moment
		}
		switch res.Tiers[m.f.ID] {
		case TierAttach:
			if !holds(m.f, ti) {
				cases = append(cases, checkCase{f: m.f, t: t, attach: true})
			}
		case TierCore:
			cases = append(cases, checkCase{f: m.f, t: t})
		}
	}
	type outcome struct {
		skip, sibling, refused bool
		best                   int
		s1, s2                 float64
	}
	outs := make([]outcome, len(cases))
	scratch := make([]*viewScratch, max(1, min(workers, len(cases))))
	for w := range scratch {
		scratch[w] = v.scratch()
	}
	parallel(len(cases), workers, func(w, i int) {
		c := cases[i]
		red := v.leaveOut(momentOf(c.f))
		if _, core, _ := v.at(c.t, red); len(core) < p.MinCoreForAccept {
			outs[i].skip = true
			return
		}
		best, s1, s2, bsibs := v.decide(c.f.Vec, red, -1, scratch[w])
		o := outcome{best: best, s1: s1, s2: s2}
		if best >= 0 {
			_, o.sibling = slices.BinarySearch(bsibs, int32(c.t))
			o.refused = holds(c.f, v.cl[best].res)
		}
		outs[i] = o
	})
	var r AttachCheckResult
	tally := func(cc *CheckCounts, o outcome, t int, link, margin float64, refusal bool) {
		cc.N++
		switch {
		case o.best < 0 || o.s1 < link || o.s1-o.s2 < margin || (refusal && o.refused):
			cc.None++
		case o.best == t:
			cc.Right++
		case o.sibling:
			cc.Sibling++
		default:
			cc.Wrong++
		}
	}
	for i, c := range cases {
		o := outs[i]
		switch {
		case o.skip:
		case c.attach:
			tally(&r.Attach2b, o, c.t, p.AttachLink, p.AttachMargin, true)
			tally(&r.AttachNew, o, c.t, p.AcceptLinkAt, p.AcceptMargin, false)
		default:
			tally(&r.CoreNew, o, c.t, p.AcceptLink, p.AcceptMargin, false)
		}
	}
	return r
}

// OutsiderCounts is rule 3's mixing checks on a run. Contaminated counts
// visible clusters; GroupFaces, IsolatedCore and IsolatedAttached are about
// the members of shown groups with >= 5 faces; KnownPairs are the known
// outsider pairs and Known2a … KnownNewAttach those each rule would place.
type OutsiderCounts struct {
	Contaminated                                               int // visible clusters
	GroupFaces, IsolatedCore, IsolatedAttached                 int // shown groups with >= 5 faces
	KnownPairs, Known2a, Known2b, KnownNewCore, KnownNewAttach int
}

// Outsiders is rule 3's mixing checks under res, a pinless run under p (the
// p2 brief §6.3 item 6). Every face named is non-ignored under res.Tiers and
// has a vector.
//   - Contamination: a visible cluster B holding a member g of a photo whose
//     other face f has cos(f, g) < 0.50, is not in B, and has cos >= 0.70 to
//     at least 2 members of B.
//   - Isolated: in visible clusters with >= 5 members (core + attached), a
//     member whose highest cosine to any other member is < 0.55; core and
//     attached counted apart, GroupFaces the members of those clusters.
//   - Known outsiders: every face f of a photo with lens data (lens) holding
//     >= 2 such faces. Its targets are the visible eligible clusters, other
//     than f's own, that hold another face g of the photo with cos(f, g) <
//     0.50, each one pair. f scores every eligible cluster but its own: by
//     the cluster mean with the plain runner-up for pass 2a (LooseLink,
//     LooseMargin), by faceScore with the split-aware runner-up for pass 2b
//     (AttachLink, AttachMargin) and new photos (AcceptLink or AcceptLinkAt,
//     AcceptMargin). A rule counts a pair when its best cluster is the target
//     and its link and margin pass.
func Outsiders(faces []Face, res Result, p Params, lens func(photo string) bool, workers int) OutsiderCounts {
	var oc OutsiderCounts
	vec := map[int64][]float32{}
	byPhoto := map[string][]Face{}
	for _, f := range faces {
		if len(f.Vec) == Dim && res.Tiers[f.ID] != TierIgnored {
			vec[f.ID] = f.Vec
			byPhoto[f.PhotoID] = append(byPhoto[f.PhotoID], f)
		}
	}
	photos := slices.Sorted(maps.Keys(byPhoto))
	for _, ph := range photos {
		slices.SortFunc(byPhoto[ph], func(a, b Face) int { return cmp.Compare(a.ID, b.ID) })
	}
	member := memberIndex(res)
	visible := func(ci int) bool { return res.Clusters[ci].Support >= p.MinSupport }
	// members is cluster ci's members' vectors, core first; core of them.
	members := func(ci int) (vs [][]float32, core int) {
		c := res.Clusters[ci]
		for k, list := range [][]int64{c.Faces, c.Attached} {
			for _, id := range list {
				if x, ok := vec[id]; ok {
					vs = append(vs, x)
					if k == 0 {
						core++
					}
				}
			}
		}
		return vs, core
	}

	contaminated := map[int]bool{}
	for _, ph := range photos {
		fs := byPhoto[ph]
		for _, g := range fs {
			ci, ok := member[g.ID]
			if !ok || !visible(ci) || contaminated[ci] {
				continue
			}
			ms, _ := members(ci)
			for _, f := range fs {
				if fi, in := member[f.ID]; f.ID == g.ID || (in && fi == ci) || float64(Dot(f.Vec, g.Vec)) >= twoPeopleCos {
					continue
				}
				close := 0
				for _, m := range ms {
					if float64(Dot(f.Vec, m)) >= closeMember {
						if close++; close >= 2 {
							break
						}
					}
				}
				if close >= 2 {
					contaminated[ci] = true
					break
				}
			}
		}
	}
	oc.Contaminated = len(contaminated)

	type groupMember struct {
		vs   [][]float32
		k    int
		core bool
	}
	var items []groupMember
	for ci := range res.Clusters {
		if !visible(ci) {
			continue
		}
		vs, core := members(ci)
		if len(vs) < groupSize {
			continue
		}
		oc.GroupFaces += len(vs)
		for k := range vs {
			items = append(items, groupMember{vs: vs, k: k, core: k < core})
		}
	}
	isolated := make([]bool, len(items))
	parallel(len(items), workers, func(_, i int) {
		it := items[i]
		best := math.Inf(-1)
		for k, x := range it.vs {
			if k != it.k {
				best = math.Max(best, float64(Dot(it.vs[it.k], x)))
			}
		}
		isolated[i] = best < isolationCos
	})
	for i, it := range items {
		switch {
		case !isolated[i]:
		case it.core:
			oc.IsolatedCore++
		default:
			oc.IsolatedAttached++
		}
	}

	v := newCalibView(faces, res, p)
	type probe struct {
		f       Face
		own     int // f's own cluster's position in the view, -1 for none
		targets []int
	}
	var probes []probe
	for _, ph := range photos {
		fs := byPhoto[ph]
		if len(fs) < 2 || !lens(ph) {
			continue
		}
		for _, f := range fs {
			pr := probe{f: f, own: -1}
			oi, inOwn := member[f.ID]
			if inOwn {
				if j, ok := v.pos[res.Clusters[oi].ID]; ok {
					pr.own = j
				}
			}
			for _, g := range fs {
				gi, ok := member[g.ID]
				if g.ID == f.ID || !ok || (inOwn && gi == oi) || !visible(gi) || float64(Dot(f.Vec, g.Vec)) >= twoPeopleCos {
					continue
				}
				if t, ok := v.pos[res.Clusters[gi].ID]; ok && !slices.Contains(pr.targets, t) {
					pr.targets = append(pr.targets, t)
				}
			}
			oc.KnownPairs += len(pr.targets)
			if len(pr.targets) > 0 {
				probes = append(probes, pr)
			}
		}
	}
	type placed struct{ by2a, by2b, byCore, byAttach int }
	outs := make([]placed, len(probes))
	scratch := make([]*viewScratch, max(1, min(workers, len(probes))))
	for w := range scratch {
		scratch[w] = v.scratch()
	}
	parallel(len(probes), workers, func(w, i int) {
		pr, sc := probes[i], scratch[w]
		o := placed{by2a: -1, by2b: -1, byCore: -1, byAttach: -1}
		for j := range v.cl {
			c := &v.cl[j]
			sc.ok[j], sc.score[j] = j != pr.own, DotF64(pr.f.Vec, c.sum)/float64(len(c.core))
		}
		if b, s2 := bestCluster(sc.ok, sc.score, v.keys, nil); b >= 0 && sc.score[b] >= p.LooseLink && sc.score[b]-s2 >= p.LooseMargin {
			o.by2a = b
		}
		if b, s1, s2, _ := v.decide(pr.f.Vec, nil, pr.own, sc); b >= 0 {
			if s1 >= p.AttachLink && s1-s2 >= p.AttachMargin {
				o.by2b = b
			}
			if s1-s2 >= p.AcceptMargin {
				if s1 >= p.AcceptLink {
					o.byCore = b
				}
				if s1 >= p.AcceptLinkAt {
					o.byAttach = b
				}
			}
		}
		outs[i] = o
	})
	for i, pr := range probes {
		o := outs[i]
		for _, t := range pr.targets {
			if o.by2a == t {
				oc.Known2a++
			}
			if o.by2b == t {
				oc.Known2b++
			}
			if o.byCore == t {
				oc.KnownNewCore++
			}
			if o.byAttach == t {
				oc.KnownNewAttach++
			}
		}
	}
	return oc
}

// Collisions runs Run's passes under p with every same-photo check off (pass
// 1's cannot-link, pass 2a's shared-photo blocks, pass 2b's refusal) and
// counts, over visible clusters, the excess faces the attached ones add:
// Σ over cluster and photo of max(0, members−1) − max(0, core members−1).
// attached is the attached faces in visible clusters.
func Collisions(faces []Face, p Params, workers int) (attached, collisions int) {
	res, err := run(faces, nil, p, workers, false)
	if err != nil {
		return 0, 0
	}
	photoOf := map[int64]string{}
	for _, f := range faces {
		photoOf[f.ID] = f.PhotoID
	}
	for _, c := range res.Clusters {
		if c.Support < p.MinSupport {
			continue
		}
		attached += len(c.Attached)
		all, core := map[string]int{}, map[string]int{}
		for _, id := range c.Faces {
			all[photoOf[id]]++
			core[photoOf[id]]++
		}
		for _, id := range c.Attached {
			all[photoOf[id]]++
		}
		for ph, n := range all {
			collisions += max(0, n-1) - max(0, core[ph]-1)
		}
	}
	return attached, collisions
}
