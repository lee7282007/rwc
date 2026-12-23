package grouping

import "strings"

// Shared scoring of a face against clusters (contract D38): pass 2b, the
// Model and calibration use these helpers, never their own copies.

// topKMean is the mean of the k highest cosines of v to vecs (all of them when
// fewer), summed from the highest down; 0 without vecs or k <= 0. buf is
// scratch space of capacity >= k, reused across calls.
func topKMean(v []float32, vecs [][]float32, k int, buf []float64) float64 {
	if k <= 0 || len(vecs) == 0 {
		return 0
	}
	top := buf[:0]
	for _, w := range vecs {
		c := float64(Dot(v, w))
		if len(top) == k {
			if c <= top[k-1] {
				continue
			}
			top = top[:k-1]
		}
		i := len(top)
		top = append(top, c)
		for ; i > 0 && top[i-1] < c; i-- {
			top[i] = top[i-1]
		}
		top[i] = c
	}
	var s float64
	for _, c := range top {
		s += c
	}
	return s / float64(len(top))
}

// faceScore is a face's score against one cluster under p: topKMean over the
// cluster's core vectors when p.AttachTopK > 0, else dot(v, sum)/n.
func faceScore(v []float32, sum []float64, n int, core [][]float32, p Params, buf []float64) float64 {
	if p.AttachTopK > 0 {
		return topKMean(v, core, p.AttachTopK, buf)
	}
	return DotF64(v, sum) / float64(n)
}

// sumLink is the link of two clusters, dot(sumA, sumB)/(nA·nB): the mean
// pairwise cosine of their core faces (hac.link's formula).
func sumLink(sumA []float64, nA float64, sumB []float64, nB float64) float64 {
	return dotSums(sumA, sumB) / (nA * nB)
}

// splitSibling reports whether two eligible clusters are split siblings under p
// (§2 of the p2 brief): p.SplitLink > 0, link >= p.SplitLink, disjoint (no
// shared core photo), and not two different persons (keyA, keyB both "p-…"
// and different). link is the clusters' mean pairwise core cosine (sumLink, or
// hac.link in pass 2b).
func splitSibling(link float64, disjoint bool, keyA, keyB string, p Params) bool {
	if p.SplitLink <= 0 || link < p.SplitLink || !disjoint {
		return false
	}
	return !(strings.HasPrefix(keyA, "p-") && strings.HasPrefix(keyB, "p-") && keyA != keyB)
}

// sortedDisjoint reports whether two sorted string slices share no value.
func sortedDisjoint(a, b []string) bool {
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			return false
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return true
}

// bestCluster is the ranking of §2 of the p2 brief over clusters in
// cluster-ID order, for the Model and calibration: ok[j] marks the
// candidates, score[j] their scores and key[j] their identity keys, and
// sibs[j] lists j's split siblings as ascending positions (nil: none). best is
// the candidate with the highest score, a tie going to the smaller key and
// then to the earlier cluster; -1 when there is none. s2 is the highest score
// of a candidate whose key is not best's and that is no split sibling of
// best, floored at 0.
func bestCluster(ok []bool, score []float64, key []string, sibs [][]int32) (best int, s2 float64) {
	best = -1
	for j := range ok {
		if ok[j] && (best < 0 || score[j] > score[best] || (score[j] == score[best] && key[j] < key[best])) {
			best = j
		}
	}
	if best < 0 {
		return -1, 0
	}
	var sib []int32
	if best < len(sibs) {
		sib = sibs[best]
	}
	for j := range ok {
		for len(sib) > 0 && int(sib[0]) < j {
			sib = sib[1:]
		}
		if !ok[j] || key[j] == key[best] || (len(sib) > 0 && int(sib[0]) == j) {
			continue
		}
		s2 = max(s2, score[j])
	}
	return best, s2
}
