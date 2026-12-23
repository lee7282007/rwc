package grouping

import "testing"

// The auraface-v1/p2 candidate (decisions 1A and 2A, 2026-10-07; contract
// D38): p1 with D-cov attach and new-photo scoring, the split-aware runner-up
// and LooseLink 0.50. It ships as ParamsAuraFaceV1 only after Gate A's GO.
// It holds the conservative fallback (contract §12.2, §15.2 step 4): on
// 2026-10-08 the user's 1A/2A values (links 0.55, margins 0.05) failed Gate
// A's fallback-eligible lines only, the known-outsider checks for pass 2b,
// new-photo core and new-photo attach, so the links are 0.60 and the margins
// 0.08.
func TestParamsAuraFaceV1P2IsTheFallbackSet(t *testing.T) {
	want := calibratedP1Params()
	want.Version = "auraface-v1/p2"
	want.LooseLink = 0.50
	want.AttachLink, want.AttachMargin = 0.60, 0.08
	want.AcceptLink, want.AcceptLinkAt, want.AcceptMargin = 0.60, 0.60, 0.08
	want.AttachTopK, want.SplitLink = 5, 0.45
	if ParamsAuraFaceV1P2 != want {
		t.Fatalf("ParamsAuraFaceV1P2 = %+v\nwant %+v", ParamsAuraFaceV1P2, want)
	}
}
