package grouping

import "testing"

// calibratedP1Params is still contract §12.2's p1 set, field by field (Gate A
// shipped auraface-v1/p2; TestParamsAuraFaceV1Calibrated pins it). ParamsFor
// gives the shipped set for auraface-v1 and nothing for any other space.
func TestP1ParamsHelperIsTheP1Set(t *testing.T) {
	want := Params{Version: "auraface-v1/p1", K: 20, EdgeMin: 0.45, StrictLink: 0.50, SmallMax: 4, LooseLink: 0.40, LooseMargin: 0.05,
		AttachLink: 0.45, AttachMargin: 0.08, AcceptLink: 0.42, AcceptLinkAt: 0.47, AcceptMargin: 0.08,
		DupCos: 0.95, MinSupport: 3, FrequentSupport: 10, MinCoreForAccept: 3, Exemplars: 12,
		MinWidthPx: 40, CoreWidthPx: 64, QIgnore: 0.15, QCore: 0.30, MaxYawIgnore: 60, MaxPitchIgnore: 45, MaxYawCore: 35, MaxPitchCore: 30,
		AvatarLink: 0.45, AvatarMargin: 0.08}
	if got := calibratedP1Params(); got != want {
		t.Fatalf("calibratedP1Params() = %+v\nwant %+v", got, want)
	}
	if got, ok := ParamsFor("auraface-v1"); !ok || got != ParamsAuraFaceV1 {
		t.Fatalf("ParamsFor(auraface-v1) = %+v, %v; want ParamsAuraFaceV1, true", got, ok)
	}
	for _, space := range []string{"", "auraface-v1/p1", "sface-2021", "AuraFace-v1"} {
		if got, ok := ParamsFor(space); ok || got != (Params{}) {
			t.Errorf("ParamsFor(%q) = %+v, %v; want zero, false", space, got, ok)
		}
	}
}

// ClassifyTier on both sides of every p1 gate (contract §12.1).
func TestClassifyTierEdges(t *testing.T) {
	p := calibratedP1Params()
	vec := make([]float32, Dim)
	vec[0] = 1
	face := func(width, quality, yaw, pitch float64) Face {
		return Face{ID: 1, PhotoID: "a", WidthPx: width, Quality: quality, YawDeg: yaw, PitchDeg: pitch, Vec: vec}
	}
	cases := []struct {
		name string
		f    Face
		want Tier
	}{
		{"core exactly at every core gate", face(64, 0.30, 35, 30), TierCore},
		{"core with negative angles at the gates", face(64, 0.30, -35, -30), TierCore},
		{"width 63.9 is attach", face(63.9, 0.30, 0, 0), TierAttach},
		{"quality 0.29 is attach", face(120, 0.29, 0, 0), TierAttach},
		{"yaw 36 is attach", face(120, 0.8, 36, 0), TierAttach},
		{"yaw -36 is attach", face(120, 0.8, -36, 0), TierAttach},
		{"pitch 31 is attach", face(120, 0.8, 0, 31), TierAttach},
		{"unknown quality is at most attach", face(200, -1, 0, 0), TierAttach},
		{"width 40 and quality 0.15 is attach", face(40, 0.15, 0, 0), TierAttach},
		{"yaw 60 and pitch 45 is attach", face(120, 0.8, 60, 45), TierAttach},
		{"width 39.9 is ignored", face(39.9, 0.8, 0, 0), TierIgnored},
		{"quality 0.14 is ignored", face(120, 0.14, 0, 0), TierIgnored},
		{"yaw 61 is ignored", face(120, 0.8, 61, 0), TierIgnored},
		{"pitch -46 is ignored", face(120, 0.8, 0, -46), TierIgnored},
	}
	for _, c := range cases {
		if got := ClassifyTier(c.f, p); got != c.want {
			t.Errorf("%s: tier %d, want %d", c.name, got, c.want)
		}
	}
	noVec := face(120, 0.8, 0, 0)
	noVec.Vec = nil
	if got := ClassifyTier(noVec, p); got != TierIgnored {
		t.Errorf("no embedding: tier %d, want ignored", got)
	}
	short := face(120, 0.8, 0, 0)
	short.Vec = make([]float32, 128)
	if got := ClassifyTier(short, p); got != TierIgnored {
		t.Errorf("a 128-value embedding: tier %d, want ignored", got)
	}
}
