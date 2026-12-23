package grouping

import (
	"math"
	"testing"
)

// calibratedFace is a frontal face, alone in its own photo and moment. photo
// is a readable tag; Task 4's synthPhotoID turns it into the node's photo id
// format (a lowercase uuid).
func calibratedFace(id int64, photo string, widthPx, quality float64, vec []float32) Face {
	pid := synthPhotoID(photo)
	return Face{ID: id, PhotoID: pid, Moment: pid, WidthPx: widthPx, Quality: quality, Vec: vec}
}

// calibratedPair returns two unit vectors whose cosine is c, built in float64.
func calibratedPair(c float64) (a, b []float32) {
	a = make([]float32, Dim)
	b = make([]float32, Dim)
	a[0] = 1
	b[0] = float32(c)
	b[1] = float32(math.Sqrt(1 - c*c))
	return a, b
}

// calibratedSameCluster reports whether faces a and b ended in one cluster.
func calibratedSameCluster(res Result, a, b int64) bool {
	for _, c := range res.Clusters {
		in := map[int64]bool{}
		for _, id := range c.Faces {
			in[id] = true
		}
		for _, id := range c.Attached {
			in[id] = true
		}
		if in[a] && in[b] {
			return true
		}
	}
	return false
}

// Gate A (Round 5, contract §13.2) said GO on the auraface-v1/p2 candidate
// and the user agreed, so ParamsAuraFaceV1 ships it: D-cov attach and
// new-photo scoring, the split-aware runner-up and LooseLink 0.50 (contract
// D38, §12.2).
func TestParamsAuraFaceV1Calibrated(t *testing.T) {
	want := ParamsAuraFaceV1P2
	if ParamsAuraFaceV1 != want {
		t.Fatalf("ParamsAuraFaceV1 = %+v\nwant %+v", ParamsAuraFaceV1, want)
	}
	got, ok := ParamsFor("auraface-v1")
	if !ok || got != want {
		t.Fatalf("ParamsFor(auraface-v1) = %+v, %v; want %+v", got, ok, want)
	}
}

// Both sides of every calibrated tier gate (contract §12.1).
func TestClassifyTierCalibratedEdges(t *testing.T) {
	p := ParamsAuraFaceV1
	vec, _ := calibratedPair(0)
	underQCore := TierAttach
	if p.QCore-0.005 < p.QIgnore { // only when QCore == QIgnore (both whole hundredths)
		underQCore = TierIgnored
	}
	cases := []struct {
		name    string
		widthPx float64
		quality float64
		vec     []float32
		want    Tier
	}{
		{"core at both core gates", p.CoreWidthPx, p.QCore, vec, TierCore},
		{"quality just under QCore", p.CoreWidthPx, p.QCore - 0.005, vec, underQCore},
		{"width just under CoreWidthPx", p.CoreWidthPx - 1, p.QCore, vec, TierAttach},
		{"quality at QIgnore, width at MinWidthPx", p.MinWidthPx, p.QIgnore, vec, TierAttach},
		{"quality just under QIgnore", p.CoreWidthPx, p.QIgnore - 0.01, vec, TierIgnored},
		{"width just under MinWidthPx", p.MinWidthPx - 1, p.QCore, vec, TierIgnored},
		{"unknown quality", p.CoreWidthPx, -1, vec, TierAttach},
		{"no embedding", p.CoreWidthPx, p.QCore, nil, TierIgnored},
	}
	for _, c := range cases {
		if got := ClassifyTier(calibratedFace(1, "a", c.widthPx, c.quality, c.vec), p); got != c.want {
			t.Errorf("%s (width %.0f, quality %.3f): tier %d, want %d", c.name, c.widthPx, c.quality, got, c.want)
		}
	}
}

// Two core faces of different photos merge in pass 1 at StrictLink+0.01 and
// stay apart at StrictLink-0.01 (contract §12.3).
func TestStrictLinkCalibratedEdge(t *testing.T) {
	p := ParamsAuraFaceV1
	for _, c := range []struct {
		cos  float64
		same bool
	}{
		{p.StrictLink + 0.01, true},
		{p.StrictLink - 0.01, false},
	} {
		a, b := calibratedPair(c.cos)
		faces := []Face{
			calibratedFace(1, "a", p.CoreWidthPx+20, p.QCore+0.2, a),
			calibratedFace(2, "b", p.CoreWidthPx+20, p.QCore+0.2, b),
		}
		res, err := Run(faces, nil, p, 1)
		if err != nil {
			t.Fatal(err)
		}
		if res.Tiers[1] != TierCore || res.Tiers[2] != TierCore {
			t.Fatalf("cos %.2f: tiers %v, want both core", c.cos, res.Tiers)
		}
		if got := calibratedSameCluster(res, 1, 2); got != c.same {
			t.Errorf("cos %.2f (StrictLink %.2f): same cluster %v, want %v", c.cos, p.StrictLink, got, c.same)
		}
	}
}

// A small group (two faces) joins a big one at LooseLink+0.01 and stays
// apart at LooseLink-0.01 (contract §12.4, §13.1). At p2 LooseLink equals
// StrictLink, so pass 1 already joins the +0.01 pair (Pass2Merges 0): this
// checks the shipped boundary, and pass 2a's own logic is covered at p1 by
// cluster_test.go's small-group tests (synthRun runs at calibratedP1Params).
func TestLooseLinkCalibratedEdge(t *testing.T) {
	p := ParamsAuraFaceV1
	for _, c := range []struct {
		link float64
		same bool
	}{
		{p.LooseLink + 0.01, true},
		{p.LooseLink - 0.01, false},
	} {
		faces := pass2Fixture(t, c.link, 0)
		res, err := Run(faces, nil, p, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := calibratedSameCluster(res, faces[0].ID, faces[10].ID); got != c.same {
			t.Errorf("S-A cosine %.2f (LooseLink %.2f, StrictLink %.2f): S in A's cluster %v, want %v", c.link, p.LooseLink, p.StrictLink, got, c.same)
		}
		t.Logf("S-A cosine %.2f: pass-2a merges %d", c.link, res.Stats.Pass2Merges)
	}
}
