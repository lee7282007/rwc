package main

import (
	"fmt"
	"io"
	"maps"
	"math"
	"slices"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
)

// Stage A's sections beside the main flow: the diagnostics added after Gate A
// (its root-cause notes, F4), which only print, and the sections that measure
// what Gate A's rules after the repeat read (rules.go). All print aggregates
// only.

// pct is k of n as a percentage with one decimal, "-" when n is 0.
func pct(k, n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(k)/float64(n))
}

// shortQuant is "n=… p10=… p50=…" of xs, or "n=0".
func shortQuant(xs []float64) string {
	q := grouping.QuantilesOf(xs)
	if q.N == 0 {
		return "n=0"
	}
	return fmt.Sprintf("n=%d p10=%.3f p50=%.3f", q.N, q.P10, q.P50)
}

// below is how many of xs are under th: "k of n (x%)".
func below(xs []float64, th float64) string {
	k := 0
	for _, x := range xs {
		if x < th {
			k++
		}
	}
	return fmt.Sprintf("%d of %d (%s)", k, len(xs), pct(k, len(xs)))
}

// indexStateLines prints how final the index is: Stage A measures the final
// reads only when no library item is left to read and the preview
// orientation repair is done (contract §15.2 step 2).
func indexStateLines(w io.Writer, st indexState) {
	fmt.Fprintf(w, "pipeline: %s\n", st.Pipeline)
	fmt.Fprintf(w, "library items read by it: %d of %d; still to read: %d (never read: %d); given up: %d\n",
		st.Current, st.Items, st.ToRead, st.NeverRead, st.GivenUp)
	fmt.Fprintf(w, "faces from an older or unfinished read: %d of %d\n", st.StaleFaces, st.Faces)
	fmt.Fprintf(w, "preview orientation repair: %s\n", st.Repair)
}

// fivePointLines counts the library faces with five stored points, the
// mirrored sets among them and the sets that fit the template worse than
// maxFitResidual (each also among the recommended core faces), and prints
// the fit residual quantiles. It returns rule 1 (a) and (b)'s numbers: the
// faces with five points, the mirrored sets, the far fits and the faces with
// a residual.
func fivePointLines(w io.Writer, in input, rec grouping.Params) (five, mirrored, far, residuals int) {
	var mirroredCore, farCore int
	var res []float64
	for i, f := range in.faces {
		var sh faces.FaceShape
		if i < len(in.shapes) {
			sh = in.shapes[i]
		}
		m, ok := mirroredFive(sh.Landmarks)
		if !ok {
			continue
		}
		five++
		core := grouping.ClassifyTier(f, rec) == grouping.TierCore
		if m {
			mirrored++
			if core {
				mirroredCore++
			}
		}
		if r, ok := fiveResidual(sh.Landmarks, sh.Width, sh.Height); ok {
			res = append(res, r)
			if r > maxFitResidual {
				far++
				if core {
					farCore++
				}
			}
		}
	}
	fmt.Fprintf(w, "faces with five points: %d of %d\n", five, len(in.faces))
	fmt.Fprintf(w, "mirrored (only a reflection fits the template): %d (%s), core %d\n", mirrored, pct(mirrored, five), mirroredCore)
	fmt.Fprintf(w, "fit residual > %d px: %d (%s), core %d\n", maxFitResidual, far, pct(far, len(res)), farCore)
	fmt.Fprintf(w, "fit residual px %s\n", quantLine(grouping.QuantilesOf(res)))
	return five, mirrored, far, len(res)
}

// normBands are the bands of a burst pair's lower raw norm (the Gate A tier
// investigation's), then the norm >= 16 core gate it proposed: lo <= norm <
// hi, for known norms (> 0).
var normBands = []struct {
	name   string
	lo, hi float64
}{
	{"< 12", 0, 12}, {"12-15", 12, 15}, {"15-18", 15, 18}, {"18-22", 18, 22}, {">= 22", 22, math.Inf(1)}, {">= 16", 16, math.Inf(1)},
}

// burstDetail breaks the burst pairs down: cosine quantiles where both faces
// have at least a quality, the share of all pairs under 0.30 and 0.50, and
// P10 and the share under 0.50 by the pair's lower raw norm.
func burstDetail(w io.Writer, pairs []grouping.BurstPair) {
	if len(pairs) == 0 {
		fmt.Fprintln(w, "no burst pairs")
		return
	}
	cosWhere := func(keep func(grouping.BurstPair) bool) []float64 {
		var xs []float64
		for _, p := range pairs {
			if keep(p) {
				xs = append(xs, p.Cos)
			}
		}
		return xs
	}
	for _, q := range []float64{0.35, 0.40, 0.45} {
		fmt.Fprintf(w, "both quality >= %.2f: %s\n", q, shortQuant(cosWhere(func(p grouping.BurstPair) bool { return p.MinQuality >= q })))
	}
	all := cosWhere(func(grouping.BurstPair) bool { return true })
	fmt.Fprintf(w, "cos < 0.30: %s; cos < 0.50: %s\n", below(all, 0.30), below(all, 0.50))
	unknown := cosWhere(func(p grouping.BurstPair) bool { return !(p.MinNorm > 0) })
	if len(unknown) == len(pairs) {
		fmt.Fprintln(w, "lower norm: raw norms not stored")
		return
	}
	band := func(name string, xs []float64) {
		if len(xs) == 0 {
			fmt.Fprintf(w, "lower norm %s: n=0\n", name)
			return
		}
		fmt.Fprintf(w, "lower norm %s: %s, cos < 0.50: %s\n", name, shortQuant(xs), below(xs, 0.50))
	}
	for _, b := range normBands {
		band(b.name, cosWhere(func(p grouping.BurstPair) bool { return p.MinNorm > 0 && p.MinNorm >= b.lo && p.MinNorm < b.hi }))
	}
	if len(unknown) > 0 {
		band("unknown", unknown)
	}
}

// lensLines prints the same-photo pairs of the photos with lens data
// (front_camera known: camera photos, not screenshots or saved images), all
// of them and one value per burst moment both ways (see
// grouping.SamePhotoByMoment).
func lensLines(w io.Writer, in input, rec grouping.Params) {
	photos, withLens := map[string]bool{}, 0
	for _, f := range in.faces {
		if !photos[f.PhotoID] {
			photos[f.PhotoID] = true
			if _, ok := in.lens[f.PhotoID]; ok {
				withLens++
			}
		}
	}
	fmt.Fprintf(w, "photos with lens data: %d of %d\n", withLens, len(photos))
	sub := grouping.SamePhotoByMoment(in.faces, rec, func(photo string) bool { _, ok := in.lens[photo]; return ok })
	fmt.Fprintf(w, "all pairs: %s\n", quantLine(sub.All))
	fmt.Fprintf(w, "one photo per moment: %s\n", quantLine(sub.OnePhoto))
	fmt.Fprintf(w, "max per moment: %s\n", quantLine(sub.MaxPerMoment))
}

// coverageLine prints where a run under p leaves the non-ignored faces: in
// a shown group (support >= MinSupport), in a hidden cluster, or with no
// identity (in no cluster and not attached).
func coverageLine(w io.Writer, name string, p grouping.Params, res grouping.Result, err error) {
	fmt.Fprintf(w, "under %s params QIgnore=%.2f QCore=%.2f CoreWidthPx=%.0f StrictLink=%.2f: ", name, p.QIgnore, p.QCore, p.CoreWidthPx, p.StrictLink)
	if err != nil {
		fmt.Fprintln(w, "run failed")
		return
	}
	member := map[int64]bool{}
	shown, hidden := 0, 0
	for _, c := range res.Clusters {
		n := len(c.Faces) + len(c.Attached)
		if c.Support >= p.MinSupport {
			shown += n
		} else {
			hidden += n
		}
		for _, list := range [][]int64{c.Faces, c.Attached} {
			for _, id := range list {
				member[id] = true
			}
		}
	}
	eligible, loose := 0, 0
	for id, t := range res.Tiers {
		if t == grouping.TierIgnored {
			continue
		}
		eligible++
		if !member[id] {
			loose++
		}
	}
	fmt.Fprintf(w, "non-ignored=%d in shown groups=%d (%s) in hidden clusters=%d (%s) no identity=%d (%s)\n",
		eligible, shown, pct(shown, eligible), hidden, pct(hidden, eligible), loose, pct(loose, eligible))
}

// burstCos is the cosines of burst pairs.
func burstCos(pairs []grouping.BurstPair) []float64 {
	xs := make([]float64, len(pairs))
	for i, p := range pairs {
		xs[i] = p.Cos
	}
	return xs
}

// fixedGate is rule 1 (c)'s evidence: the burst pairs at the fixed core
// gates, their bursts, those below cos 0.30, their nearest-rank P10 and its
// interval over burst resamples (lo, hi; 0 without pairs), and the cosines
// by burst, for resampling.
type fixedGate struct {
	pairs, bursts, low int
	p10, lo, hi        float64
	cos                []float64
	blocks             [][]float64
}

// p10 is the nearest-rank P10 of xs, the statistic rule 1 (c) resamples.
func p10(xs []float64) float64 { return grouping.QuantilesOf(xs).P10 }

// fixedGateLines prints rule 1 (c)'s section on the fixed-gate burst pairs:
// the gates, the counts, the cosine quantiles, the low tail, the P10's 95%
// interval over 2000 burst resamples, and, with enough evidence, a marker for
// each failure.
func fixedGateLines(w io.Writer, pairs []grouping.BurstPair) fixedGate {
	fx := fixedGate{pairs: len(pairs), cos: burstCos(pairs)}
	byBurst := map[int][]float64{}
	for _, p := range pairs {
		byBurst[p.Burst] = append(byBurst[p.Burst], p.Cos)
		if p.Cos < lowCos {
			fx.low++
		}
	}
	fx.bursts = len(byBurst)
	for _, b := range slices.Sorted(maps.Keys(byBurst)) { // one block per burst, in burst order
		fx.blocks = append(fx.blocks, byBurst[b])
	}
	q := grouping.QuantilesOf(fx.cos)
	fx.p10 = q.P10
	fmt.Fprintln(w, "== burst pairs at the fixed core gates ==")
	fmt.Fprintf(w, "gates: QCore=%.2f CoreWidthPx=%d MaxYawCore=%d MaxPitchCore=%d\n", alignQCore, alignCoreWidthPx, alignMaxYaw, alignMaxPitch)
	fmt.Fprintf(w, "pairs=%d bursts=%d\n", fx.pairs, fx.bursts)
	fmt.Fprintln(w, quantLine(q))
	fmt.Fprintf(w, "cos < %.2f: %d of %d (%s)\n", lowCos, fx.low, fx.pairs, pct(fx.low, fx.pairs))
	if fx.pairs > 0 {
		fx.lo, fx.hi = grouping.BlockBootstrap(fx.blocks, p10, bootstrapResamples, bootstrapSeed)
		fmt.Fprintf(w, "p10 95%% interval, %d burst resamples, seed %d: [%.3f, %.3f]\n", bootstrapResamples, bootstrapSeed, fx.lo, fx.hi)
	}
	if burstEnough(fx.pairs, fx.bursts) {
		if !lowCosOK(fx.low, fx.pairs) {
			fmt.Fprintf(w, "ALIGNMENT SUSPECT: cos < %.2f on %d of %d (more than %d%%)\n", lowCos, fx.low, fx.pairs, maxLowCosPct)
		}
		if fx.p10 < minFixedP10 {
			fmt.Fprintf(w, "ALIGNMENT SUSPECT: p10 %.3f < %.2f\n", fx.p10, minFixedP10)
		}
	}
	return fx
}

// impostorLines prints rule 3's impostor level of the lens photos' pairs,
// one photo per moment (blocks: one slice per moment): the level and its 95%
// interval over 2000 moment resamples with at least 200 pairs, thin evidence
// below; I (stored in *i); and the share of the fixed-gate burst pairs below
// the level, with its interval over burst resamples (information only). It
// returns the number of pairs.
func impostorLines(w io.Writer, blocks [][]float64, fx fixedGate, i *float64) int {
	var all []float64
	for _, b := range blocks {
		all = append(all, b...)
	}
	fmt.Fprintf(w, "one photo per moment: pairs=%d moments=%d\n", len(all), len(blocks))
	level, how, ok := grouping.ImpostorLevel(all)
	var hi float64
	if ok {
		fmt.Fprintf(w, "level: %s=%.3f\n", how, level)
		var lo float64
		lo, hi = grouping.BlockBootstrap(blocks, func(xs []float64) float64 { return grouping.LevelOf(xs, how) }, bootstrapResamples, bootstrapSeed)
		fmt.Fprintf(w, "95%% interval, %d moment resamples, seed %d: [%.3f, %.3f]\n", bootstrapResamples, bootstrapSeed, lo, hi)
	} else {
		fmt.Fprintln(w, "level: thin evidence")
	}
	*i = impostorI(len(all), hi)
	fmt.Fprintf(w, "I=%.3f\n", *i)
	if !ok || fx.pairs == 0 {
		fmt.Fprintln(w, "fixed-gate burst pairs below the level: thin evidence")
		return len(all)
	}
	below := func(xs []float64) int {
		k := 0
		for _, x := range xs {
			if x < level {
				k++
			}
		}
		return k
	}
	share := func(xs []float64) float64 {
		if len(xs) == 0 {
			return 0
		}
		return float64(below(xs)) / float64(len(xs))
	}
	k := below(fx.cos)
	lo, up := grouping.BlockBootstrap(fx.blocks, share, bootstrapResamples, bootstrapSeed)
	fmt.Fprintf(w, "fixed-gate burst pairs below the level: %d of %d (%s), 95%% interval [%.1f%%, %.1f%%]\n", k, fx.pairs, pct(k, fx.pairs), 100*lo, 100*up)
	return len(all)
}

// violatingThresholds is rule 3's T grid: 0.50 to 0.65 by 0.01.
func violatingThresholds() []float64 {
	var ts []float64
	for k := 0; k <= 15; k++ {
		ts = append(ts, math.Round((0.50+0.01*float64(k))*100)/100)
	}
	return ts
}

// violatingLines prints the violating faces at each T with their Wilson 95%
// upper bound, and T_v (decideTV).
func violatingLines(w io.Writer, rows []grouping.ImpurityRow) (float64, tvKind) {
	for _, r := range rows {
		fmt.Fprintf(w, "T=%.2f faces in visible clusters=%d violating=%d wilson upper=%.2f%%\n",
			r.Threshold, r.VisibleFaces, r.Violating, 100*grouping.WilsonUpper(r.Violating, r.VisibleFaces))
	}
	tv, kind := decideTV(rows)
	switch kind {
	case tvPass:
		fmt.Fprintf(w, "T_v=%.2f\n", tv)
	case tvNone:
		fmt.Fprintf(w, "T_v: none up to %.2f\n", strictCeil)
	default:
		fmt.Fprintln(w, "T_v: thin evidence (no T has enough faces)")
	}
	return tv, kind
}

// members is the faces in res's clusters, core or attached: the faces with
// an identity.
func members(res grouping.Result) map[int64]bool {
	out := map[int64]bool{}
	for _, c := range res.Clusters {
		for _, list := range [][]int64{c.Faces, c.Attached} {
			for _, id := range list {
				out[id] = true
			}
		}
	}
	return out
}
