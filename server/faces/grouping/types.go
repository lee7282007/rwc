// Package grouping turns face embeddings into people: pure functions, standard library only.
package grouping

import "math"

// Box is a face's box: normalized [0,1], top-left origin, in the oriented preview frame.
type Box struct{ X, Y, W, H float64 }

// Clamp cuts b to the unit square: Vision reports boxes that reach past the
// frame. ok is false when nothing of b lies inside it.
func (b Box) Clamp() (c Box, ok bool) {
	x0, y0 := math.Max(b.X, 0), math.Max(b.Y, 0)
	x1, y1 := math.Min(b.X+b.W, 1), math.Min(b.Y+b.H, 1)
	if !(x1 > x0 && y1 > y0) {
		return Box{}, false
	}
	return Box{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

// Dim is the length of every embedding grouping reads (AuraFace-v1: 512).
const Dim = 512

// Tier is how far a face takes part in grouping (contract §12.1).
type Tier uint8

const (
	TierIgnored Tier = 0 // recorded only: never clustered or scored
	TierAttach  Tier = 1 // joins clusters, never seeds or bridges them
	TierCore    Tier = 2 // clusters
)

// Face is one face as the algorithms see it.
type Face struct {
	ID               int64
	PhotoID          string
	Moment           string // burst representative id, else PhotoID (caller fills)
	DeviceID         string
	TakenAt          int64 // unix seconds UTC
	Box              Box
	WidthPx          float64   // Box.W * preview pixel width
	Quality          float64   // -1 unknown
	YawDeg, PitchDeg float64   // degrees
	Vec              []float32 // unit, len Dim; nil = no embedding (always Ignored)
	Norm             float64   // raw embedding norm before normalization, 0 unknown; only calibration reads it
}

// Params are one embedding space's grouping parameters. Every "Link" value is
// a mean pairwise cosine of unit vectors. Changing any value needs a new
// Version, which forces a full re-cluster.
type Params struct {
	Version          string
	K                int     // kNN per core face (union graph, not mutual)
	EdgeMin          float32 // pairwise cosine for a kNN edge
	StrictLink       float64 // pass 1 average-linkage merge threshold
	SmallMax         int     // pass 2: support <= SmallMax is "small"
	LooseLink        float64 // pass 2a: small group → big group
	LooseMargin      float64 // pass 2a: best − runner-up identity
	AttachLink       float64 // pass 2b: attach-tier face → cluster score (faceScore)
	AttachMargin     float64 // pass 2b: best − runner-up identity
	AcceptLink       float64 // incremental: core face → cluster score (faceScore)
	AcceptLinkAt     float64 // incremental: attach-tier face → cluster score (faceScore)
	AcceptMargin     float64 // incremental: best − runner-up identity
	AttachTopK       int     // pass 2b and new photos: a face scores a cluster by the mean of its AttachTopK best cosines to the cluster's core faces; 0 = the cosine to the cluster mean (p1)
	SplitLink        float64 // pass 2b and new photos: the runner-up skips the best cluster's split siblings, clusters linked >= SplitLink that never share a photo; 0 = the plain runner-up (p1)
	DupCos           float32 // faces this similar in different photos are one moment
	MinSupport       int     // shown: support (distinct moments) >= MinSupport
	FrequentSupport  int     // 常出现但没起名: support >= FrequentSupport
	MinCoreForAccept int     // a cluster needs this many core faces to take faces in pass 2b and incrementally
	Exemplars        int     // exemplars kept per cluster
	MinWidthPx       float64 // narrower faces are ignored
	CoreWidthPx      float64 // core faces are at least this wide
	QIgnore          float64 // known quality below this is ignored
	QCore            float64 // core faces have at least this quality
	MaxYawIgnore     float64 // |yaw| above this is ignored (degrees)
	MaxPitchIgnore   float64 // |pitch| above this is ignored (degrees)
	MaxYawCore       float64 // core faces have |yaw| <= this (degrees)
	MaxPitchCore     float64 // core faces have |pitch| <= this (degrees)
	AvatarLink       float64 // a contact avatar suggests its best identity at this score…
	AvatarMargin     float64 // …with this margin over the runner-up
}

// ParamsAuraFaceV1 are the AuraFace-v1 grouping parameters, auraface-v1/p2:
// the ParamsAuraFaceV1P2 candidate (contract D38, §12.2), shipped after Gate A
// said GO on it (facecalib -stage a -params p2, contract §13.2) and the user
// agreed. Changing any value needs a new Version, which forces a full
// re-cluster.
var ParamsAuraFaceV1 = Params{
	Version:          "auraface-v1/p2",
	K:                20,
	EdgeMin:          0.45,
	StrictLink:       0.50,
	SmallMax:         4,
	LooseLink:        0.50,
	LooseMargin:      0.05,
	AttachLink:       0.60,
	AttachMargin:     0.08,
	AcceptLink:       0.60,
	AcceptLinkAt:     0.60,
	AcceptMargin:     0.08,
	AttachTopK:       5,
	SplitLink:        0.45,
	DupCos:           0.95,
	MinSupport:       3,
	FrequentSupport:  10,
	MinCoreForAccept: 3,
	Exemplars:        12,
	MinWidthPx:       40,
	CoreWidthPx:      64,
	QIgnore:          0.15,
	QCore:            0.30,
	MaxYawIgnore:     60,
	MaxPitchIgnore:   45,
	MaxYawCore:       35,
	MaxPitchCore:     30,
	AvatarLink:       0.45,
	AvatarMargin:     0.08,
}

// ParamsFor is the parameters of an embedding space; ok is false for a space
// grouping has no parameters for.
func ParamsFor(space string) (Params, bool) {
	switch space {
	case "auraface-v1":
		return ParamsAuraFaceV1, true
	}
	return Params{}, false
}

// ClassifyTier sorts a face into a tier (contract §12.1). A face without a
// Dim-length embedding is ignored; an unknown quality (-1) is at most attach.
func ClassifyTier(f Face, p Params) Tier {
	yaw, pitch := absDeg(f.YawDeg), absDeg(f.PitchDeg)
	if len(f.Vec) != Dim || f.WidthPx < p.MinWidthPx || (f.Quality >= 0 && f.Quality < p.QIgnore) ||
		yaw > p.MaxYawIgnore || pitch > p.MaxPitchIgnore {
		return TierIgnored
	}
	if f.WidthPx >= p.CoreWidthPx && f.Quality >= p.QCore && yaw <= p.MaxYawCore && pitch <= p.MaxPitchCore {
		return TierCore
	}
	return TierAttach
}

// absDeg is |d| for an angle in degrees.
func absDeg(d float64) float64 {
	if d < 0 {
		return -d
	}
	return d
}
