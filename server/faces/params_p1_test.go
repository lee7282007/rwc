package faces

import "github.com/lee7282007/rwc/server/faces/grouping"

// groupingP1Params is grouping.ParamsAuraFaceV1 as it shipped before Gate A
// (auraface-v1/p1: cluster-mean scores, the plain runner-up). Tests whose
// synthetic faces sit at p1's thresholds use it.
func groupingP1Params() grouping.Params {
	return grouping.Params{Version: "auraface-v1/p1", K: 20, EdgeMin: 0.45, StrictLink: 0.50, SmallMax: 4, LooseLink: 0.40, LooseMargin: 0.05,
		AttachLink: 0.45, AttachMargin: 0.08, AcceptLink: 0.42, AcceptLinkAt: 0.47, AcceptMargin: 0.08,
		DupCos: 0.95, MinSupport: 3, FrequentSupport: 10, MinCoreForAccept: 3, Exemplars: 12,
		MinWidthPx: 40, CoreWidthPx: 64, QIgnore: 0.15, QCore: 0.30, MaxYawIgnore: 60, MaxPitchIgnore: 45, MaxYawCore: 35, MaxPitchCore: 30,
		AvatarLink: 0.45, AvatarMargin: 0.08}
}
