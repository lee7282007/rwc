package grouping

import (
	"cmp"
	"math"
	"slices"
)

const (
	exemplarNearCos = 0.90 // a pick this similar to an earlier pick is a near-duplicate
	exemplarPerYear = 3    // picks per home-zone year
)

// Exemplars picks up to k representative faces of one cluster (contract
// §12.6), best first; the first is the cover. members are the cluster's core
// faces and sum is Σ of their vectors. Only members whose leave-one-out
// similarity loo(f) = (dot(f,sum) − 1)/(n − 1) is at least the median (the
// lower middle value for an even count) are eligible; a single member has
// loo 1. They are taken by q(f)·loo(f) desc, then id asc, skipping a face
// with cosine >= 0.90 to an earlier pick or whose year(TakenAt) already has 3
// picks. year is the home-zone year of a unix time; nil drops the year rule.
func Exemplars(members []Face, sum []float64, k int, year func(int64) int) []int64 {
	n := len(members)
	if n == 0 || k <= 0 {
		return nil
	}
	type cand struct {
		f      *Face
		loo, w float64
	}
	cands := make([]cand, n)
	loos := make([]float64, n)
	for i := range members {
		f := &members[i]
		loo := 1.0
		if n >= 2 {
			loo = (DotF64(f.Vec, sum) - 1) / float64(n-1)
		}
		cands[i] = cand{f: f, loo: loo, w: exemplarQuality(f) * loo}
		loos[i] = loo
	}
	slices.Sort(loos)
	median := loos[(n-1)/2]
	cands = slices.DeleteFunc(cands, func(c cand) bool { return c.loo < median })
	slices.SortFunc(cands, func(a, b cand) int {
		if a.w != b.w {
			return cmp.Compare(b.w, a.w)
		}
		return cmp.Compare(a.f.ID, b.f.ID)
	})
	var picks []int64
	var picked []*Face
	perYear := map[int]int{}
	for _, c := range cands {
		if len(picks) == k {
			break
		}
		y := 0
		if year != nil {
			y = year(c.f.TakenAt)
			if perYear[y] >= exemplarPerYear {
				continue
			}
		}
		near := false
		for _, p := range picked {
			if Dot(c.f.Vec, p.Vec) >= exemplarNearCos {
				near = true
				break
			}
		}
		if near {
			continue
		}
		picks = append(picks, c.f.ID)
		picked = append(picked, c.f)
		perYear[y]++
	}
	return picks
}

// exemplarQuality is q(f) = 0.4·max(Quality,0) + 0.3·min(1, WidthPx/112) + 0.3·cos(Yaw)·cos(Pitch).
func exemplarQuality(f *Face) float64 {
	const rad = math.Pi / 180
	return 0.4*math.Max(f.Quality, 0) + 0.3*math.Min(1, f.WidthPx/112) + 0.3*math.Cos(f.YawDeg*rad)*math.Cos(f.PitchDeg*rad)
}
