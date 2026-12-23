package grouping

import "testing"

// calibratedP1Params is ParamsAuraFaceV1 as it shipped before Gate A
// (auraface-v1/p1, contract §12.2). Tests whose synthetic faces sit at p1's
// thresholds use it, so they keep testing those edges after p2 ships.
func calibratedP1Params() Params {
	return Params{Version: "auraface-v1/p1", K: 20, EdgeMin: 0.45, StrictLink: 0.50, SmallMax: 4, LooseLink: 0.40, LooseMargin: 0.05,
		AttachLink: 0.45, AttachMargin: 0.08, AcceptLink: 0.42, AcceptLinkAt: 0.47, AcceptMargin: 0.08,
		DupCos: 0.95, MinSupport: 3, FrequentSupport: 10, MinCoreForAccept: 3, Exemplars: 12,
		MinWidthPx: 40, CoreWidthPx: 64, QIgnore: 0.15, QCore: 0.30, MaxYawIgnore: 60, MaxPitchIgnore: 45, MaxYawCore: 35, MaxPitchCore: 30,
		AvatarLink: 0.45, AvatarMargin: 0.08}
}

// calibratedP1Params is the p1 set: equal to ParamsAuraFaceV1 while that is
// still auraface-v1/p1. Once Gate A ships p2, TestP1ParamsHelperIsTheP1Set
// also pins it against Task 4's own p1 literal.
func TestCalibratedP1ParamsIsP1(t *testing.T) {
	p := calibratedP1Params()
	if p.Version != "auraface-v1/p1" || p.AttachTopK != 0 || p.SplitLink != 0 {
		t.Fatalf("calibratedP1Params() = %+v: want auraface-v1/p1 with AttachTopK 0 and SplitLink 0", p)
	}
	if ParamsAuraFaceV1.Version == "auraface-v1/p1" && ParamsAuraFaceV1 != p {
		t.Fatalf("calibratedP1Params() = %+v\nParamsAuraFaceV1 (p1) = %+v", p, ParamsAuraFaceV1)
	}
}
