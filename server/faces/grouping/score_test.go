package grouping

import (
	"math"
	"slices"
	"testing"
)

// topKMean over hand cosines: v = e_0 and each vector is x·e_0 in float32, so
// every cosine is exactly float64(float32(x)). One buf of capacity 5 serves
// every case in turn, so stale contents would show.
func TestTopKMean(t *testing.T) {
	v := make([]float32, Dim)
	v[0] = 1
	vecsOf := func(xs []float64) [][]float32 {
		var out [][]float32
		for _, x := range xs {
			w := make([]float32, Dim)
			w[0] = float32(x)
			out = append(out, w)
		}
		return out
	}
	// want sums the k highest cosines from the highest down and divides by
	// the number taken; 0 without values or for k <= 0.
	want := func(xs []float64, k int) float64 {
		cos := make([]float64, len(xs))
		for i, x := range xs {
			cos[i] = float64(float32(x))
		}
		slices.Sort(cos)
		slices.Reverse(cos)
		n := min(k, len(cos))
		if n <= 0 {
			return 0
		}
		var s float64
		for _, c := range cos[:n] {
			s += c
		}
		return s / float64(n)
	}
	tiny := math.Ldexp(1, -54)
	buf := make([]float64, 0, 5)
	for _, c := range []struct {
		name string
		xs   []float64
		k    int
	}{
		{"more than k", []float64{0.95, 0.2, 0.9, 0.85, 0.1, 0.8, 0.75}, 5},
		{"fewer than k", []float64{0.9, 0.5, 0.4}, 5},
		{"exactly k", []float64{0.7, 0.3, 0.6, 0.4, 0.5}, 5},
		{"k zero", []float64{0.9, 0.5}, 0},
		{"k negative", []float64{0.9, 0.5}, -1},
		{"no vectors", nil, 5},
		{"highest first", []float64{tiny, 1, tiny, tiny, tiny}, 5},
	} {
		w := want(c.xs, c.k)
		if got := topKMean(v, vecsOf(c.xs), c.k, buf); got != w {
			t.Errorf("%s: topKMean = %v, want %v", c.name, got, w)
		}
	}
	// 1 + 2^-54 rounds to 1, so the descending sum is exactly 1 and the mean
	// exactly 0.2; an ascending sum reaches 2^-52 first and gives
	// 0.20000000000000004.
	if got := topKMean(v, vecsOf([]float64{tiny, 1, tiny, tiny, tiny}), 5, buf); got != 0.2 {
		t.Errorf("highest first: topKMean = %v, want exactly 0.2", got)
	}
	if asc := (tiny + tiny + tiny + tiny + 1) / 5; asc == 0.2 {
		t.Fatalf("guard: the ascending mean %v equals 0.2, so the case cannot tell the orders apart", asc)
	}
	for _, c := range []struct {
		xs   []float64
		k    int
		near float64
	}{
		{[]float64{0.95, 0.2, 0.9, 0.85, 0.1, 0.8, 0.75}, 5, 0.85},
		{[]float64{0.9, 0.5, 0.4}, 5, 0.6},
		{[]float64{0.7, 0.3, 0.6, 0.4, 0.5}, 5, 0.5},
	} {
		if got := topKMean(v, vecsOf(c.xs), c.k, buf); math.Abs(got-c.near) > 1e-6 {
			t.Errorf("topKMean(%v, k %d) = %v, want about %v", c.xs, c.k, got, c.near)
		}
	}
}

// The split-sibling rule (p2 brief §2) at the candidate's SplitLink S: a link
// >= S (exact equality included), no shared core photo, and not two different
// persons; never with SplitLink 0.
func TestSplitSiblingRule(t *testing.T) {
	p := ParamsAuraFaceV1P2
	s := p.SplitLink
	for _, c := range []struct {
		name       string
		link       float64
		disjoint   bool
		keyA, keyB string
		want       bool
	}{
		{"link exactly SplitLink", s, true, "#1", "#2", true},
		{"link SplitLink + 0.01", s + 0.01, true, "#1", "#2", true},
		{"link SplitLink - 0.01", s - 0.01, true, "#1", "#2", false},
		{"a shared core photo", s + 0.01, false, "#1", "#2", false},
		{"two different persons", s + 0.01, true, "p-a", "p-b", false},
		{"one person", s + 0.01, true, "p-a", "p-a", true},
		{"a person and a group", s + 0.01, true, "p-a", "g-x", true},
		{"two groups", s + 0.01, true, "g-x", "g-y", true},
	} {
		if got := splitSibling(c.link, c.disjoint, c.keyA, c.keyB, p); got != c.want {
			t.Errorf("%s: splitSibling(%v, %v, %q, %q) = %v, want %v", c.name, c.link, c.disjoint, c.keyA, c.keyB, got, c.want)
		}
	}
	off := p
	off.SplitLink = 0
	if splitSibling(0.99, true, "#1", "#2", off) {
		t.Errorf("SplitLink 0: link 0.99 makes siblings, want none")
	}
	if got := sumLink([]float64{3, 0}, 3, []float64{1.5, 1.5}, 3); math.Abs(got-0.5) > 1e-12 {
		t.Errorf("sumLink((3,0)/3, (1.5,1.5)/3) = %v, want 0.5", got)
	}
	for _, c := range []struct {
		a, b []string
		want bool
	}{
		{nil, []string{"a"}, true},
		{[]string{"a", "c"}, []string{"b", "d"}, true},
		{[]string{"a", "c"}, []string{"c"}, false},
	} {
		if got := sortedDisjoint(c.a, c.b); got != c.want {
			t.Errorf("sortedDisjoint(%v, %v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// bestCluster is §2's ranking (p2 brief) for the Model and calibration: the
// highest score, a tie going to the smaller key and then to the earlier
// cluster, and the runner-up over the other identities' candidates that are
// no split sibling of the best, floored at 0.
func TestBestClusterRanksByScoreKeyAndSiblings(t *testing.T) {
	all := func(n int) []bool {
		ok := make([]bool, n)
		for i := range ok {
			ok[i] = true
		}
		return ok
	}
	for _, c := range []struct {
		name  string
		ok    []bool
		score []float64
		key   []string
		sibs  [][]int32
		best  int
		s2    float64
	}{
		{"no clusters", nil, nil, nil, nil, -1, 0},
		{"no candidate", []bool{false, false}, []float64{0.9, 0.8}, []string{"g-1", "g-2"}, nil, -1, 0},
		{"the highest score", all(3), []float64{0.6, 0.9, 0.7}, []string{"g-1", "g-2", "g-3"}, nil, 1, 0.7},
		{"a tie: the smaller key", all(2), []float64{0.8, 0.8}, []string{"p-b", "g-9"}, nil, 1, 0.8},
		{"a tie within a key: the earlier cluster", all(3), []float64{0.8, 0.5, 0.8}, []string{"g-1", "g-2", "g-1"}, nil, 0, 0.5},
		{"the best identity's other cluster is no runner-up", all(3), []float64{0.6, 0.9, 0.7}, []string{"g-1", "g-2", "g-2"}, nil, 1, 0.6},
		{"a non-candidate is no runner-up", []bool{true, true, false}, []float64{0.6, 0.9, 0.7}, []string{"g-1", "g-2", "g-3"}, nil, 1, 0.6},
		{"floored at 0", all(2), []float64{0.4, -0.1}, []string{"g-1", "g-2"}, nil, 0, 0},
		{"siblings before and after the best are skipped", all(4), []float64{0.68, 0.70, 0.66, 0.30},
			[]string{"g-1", "g-2", "g-3", "g-4"}, [][]int32{{1}, {0, 2}, {1}, nil}, 1, 0.30},
		{"only the best's siblings are skipped", all(3), []float64{0.68, 0.70, 0.66},
			[]string{"g-1", "g-2", "g-3"}, [][]int32{{2}, nil, {0}}, 1, 0.68},
		{"a sibling of the best that is the best identity's", all(2), []float64{0.70, 0.68}, []string{"g-1", "g-1"}, [][]int32{{1}, {0}}, 0, 0},
	} {
		best, s2 := bestCluster(c.ok, c.score, c.key, c.sibs)
		if best != c.best || s2 != c.s2 {
			t.Errorf("%s: bestCluster = %d, %v; want %d, %v", c.name, best, s2, c.best, c.s2)
		}
	}
}
