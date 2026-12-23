package grouping

import (
	"testing"
	"time"
)

// synthPairScores is the pairwise precision (pairs in one cluster that are
// one identity) and recall (pairs of one identity and one age mode, among
// the core and attach faces, that share a cluster). Age modes are split on
// purpose (spec 已知局限), so recall is counted per mode, and the 0.80 bar
// applies to it. idRecall counts every pair of one identity, across its
// modes, as the cluster facts' §3.5 measurement did; it is lower, logged for
// Gate A and Stage B, and not asserted.
func synthPairScores(w synthWorld, res Result) (precision, recall, idRecall float64) {
	pairs := func(n int) float64 { return float64(n) * float64(n-1) / 2 }
	var inCluster, sameID, together, all, idAll float64
	type im struct{ id, mode int }
	modeTotal, idTotal := map[im]int{}, map[int]int{}
	for _, f := range w.Faces {
		if res.Tiers[f.ID] != TierIgnored {
			modeTotal[im{w.Identity[f.ID], w.Mode[f.ID]}]++
			idTotal[w.Identity[f.ID]]++
		}
	}
	for _, n := range modeTotal {
		all += pairs(n)
	}
	for _, n := range idTotal {
		idAll += pairs(n)
	}
	for _, members := range synthGroups(res) {
		inCluster += pairs(len(members))
		ids, modes := map[int]int{}, map[im]int{}
		for _, f := range members {
			ids[w.Identity[f]]++
			modes[im{w.Identity[f], w.Mode[f]}]++
		}
		for _, n := range ids {
			sameID += pairs(n)
		}
		for _, n := range modes {
			together += pairs(n)
		}
	}
	return sameID / inCluster, together / all, sameID / idAll
}

func TestRunMeetsPrecisionAndRecallOnASeededLibrary(t *testing.T) {
	for _, seed := range []uint64{20261004, 7, 99} {
		w := synthLibrary(seed, 3000, 60)
		res, err := Run(w.Faces, nil, calibratedP1Params(), 4)
		if err != nil {
			t.Fatal(err)
		}
		precision, recall, idRecall := synthPairScores(w, res)
		t.Logf("seed %d: %d faces, %d clusters (%d shown), pass-2 merges %d, attached %d, blocked %d: precision %.4f recall %.4f (identity %.4f)",
			seed, len(w.Faces), res.Stats.Clusters, res.Stats.Visible, res.Stats.Pass2Merges, res.Stats.Attached, res.Stats.Blocked, precision, recall, idRecall)
		if precision < 0.995 || recall < 0.80 {
			t.Errorf("seed %d: precision %.4f (want >= 0.995), recall %.4f (want >= 0.80)", seed, precision, recall)
		}
	}
}

func TestRunAtFifteenThousandFaces(t *testing.T) {
	if testing.Short() {
		t.Skip("15k-face scale run; skipped under -short")
	}
	w := synthLibrary(20261004, 15000, 300)
	start := time.Now()
	res, err := Run(w.Faces, nil, calibratedP1Params(), 8)
	if err != nil {
		t.Fatal(err)
	}
	precision, recall, idRecall := synthPairScores(w, res)
	t.Logf("%d faces in %s (kNN %d ms, pass 1 %d ms, pass 2 %d ms): %d clusters, %d shown; precision %.4f recall %.4f (identity %.4f)",
		len(w.Faces), time.Since(start).Round(time.Millisecond), res.Stats.KNNMillis, res.Stats.Pass1Millis, res.Stats.Pass2Millis,
		res.Stats.Clusters, res.Stats.Visible, precision, recall, idRecall)
	if precision < 0.995 || recall < 0.80 {
		t.Errorf("precision %.4f (want >= 0.995), recall %.4f (want >= 0.80)", precision, recall)
	}

	// The p2 candidate: top-k pass 2b in parallel, at LooseLink 0.50 (recall
	// floor 0.50, p2 brief §0.2 deviation 3).
	start = time.Now()
	res, err = Run(w.Faces, nil, ParamsAuraFaceV1P2, 8)
	if err != nil {
		t.Fatal(err)
	}
	precision, recall, idRecall = synthPairScores(w, res)
	t.Logf("%s: %d faces in %s (pass 2 %d ms): %d clusters, %d shown; precision %.4f recall %.4f (identity %.4f)",
		ParamsAuraFaceV1P2.Version, len(w.Faces), time.Since(start).Round(time.Millisecond), res.Stats.Pass2Millis,
		res.Stats.Clusters, res.Stats.Visible, precision, recall, idRecall)
	if precision < 0.995 || recall < 0.50 {
		t.Errorf("%s: precision %.4f (want >= 0.995), recall %.4f (want >= 0.50)", ParamsAuraFaceV1P2.Version, precision, recall)
	}
}
