package grouping

// ParamsAuraFaceV1P2 is the auraface-v1/p2 candidate (the user's decisions 1A
// and 2A of 2026-10-07; contract D38, §12.2). Attach-tier and new faces score a
// cluster by the mean of their 5 best cosines to its core faces, the runner-up
// skips split siblings, and LooseLink is 0.50; the tier gates and StrictLink
// are p1's. Its attach and accept links (0.60) and margins (0.08) are the
// conservative fallback (contract §12.2, §15.2 step 4): on 2026-10-08 the
// user's 0.55 and 0.05 failed only Gate A's fallback-eligible known-outsider
// checks. It does not ship: ParamsAuraFaceV1 stays auraface-v1/p1 until Gate
// A's rules say GO on this set (facecalib -stage a -params p2) and the user
// agrees, and Gate A then copies these values into ParamsAuraFaceV1. Tests that
// check the p2 behaviour build their cases from this set.
var ParamsAuraFaceV1P2 = Params{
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
