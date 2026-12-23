package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/lee7282007/rwc/server/faces/grouping"
)

// Gate A's rules after the repeat (contract §13.2 rules 1–3; the memo of
// 2026-10-07, Appendix A, with the user's answers of that day: the isolated
// core faces of shown groups get the isolated attached ones' 0.1%, thin
// evidence for T_v asks, and thin burst evidence leaves U at its cap). Stage
// A measures; the constants and the pure functions below decide.
const (
	// Rule 1 (c): burst pairs at p1's fixed core gates, whatever rule 2
	// recommends.
	alignQIgnore     = 0.15
	alignMinWidthPx  = 40
	alignQCore       = 0.30
	alignCoreWidthPx = 64
	alignMaxYaw      = 35
	alignMaxPitch    = 30
	minBurstPairs    = 200 // evidence: at least this many pairs …
	minBursts        = 100 // … from at least this many bursts
	maxLowCosPct     = 1   // pairs below lowCos, at most
	lowCos           = 0.30
	minFixedP10      = 0.75
	// Rule 1 (a) and (b): the stored five-point sets.
	maxResidualPct   = 2 // fit residual > 10 px, at most
	minMirroredLimit = 5 // mirrored sets: at most max(5, 0.1% of the faces with five points)
	mirroredPerMille = 1
	// Rule 2: tiers, coverage and the attach check.
	maxIgnoredPct             = 20
	minCorePct                = 25
	maxNoIdentityPct          = 35
	maxRecurringNoIdentityPct = 20
	minPositives              = 50 // fewer cases in an attach-check class: printed, not judged
	minRightOrSiblingPct      = 75
	maxWrongPct               = 2
	maxPendingPct             = 10
	// Rule 3: the impostor level I, T_v, [L, U] and mixing.
	minImpostorPairs         = 200  // fewer lens pairs: printed, not judged; I = thinImpostorLevel
	impostorP99Pairs         = 1000 // from this many pairs the level is the P99 (grouping.ImpostorLevel)
	impostorMargin           = 0.02 // I = the level interval's upper end + this
	thinImpostorLevel        = 0.50
	strictFloor              = 0.50
	strictCeil               = 0.65
	burstMargin              = 0.05 // U = floor2(fixed-gate P10 interval's lower end) − this
	maxViolatingUpper        = 0.01 // T_v: violating faces' Wilson upper bound, at most
	maxCollisionPct          = 2
	maxRefusedPct            = 2
	isolatedCorePerMille     = 1 // the user's answer A of 2026-10-07 (was: none)
	isolatedAttachedPerMille = 1
	outsiderPer10000         = 5
	// The bootstrap of rules 1 (c) and 3.
	bootstrapResamples = 2000
	bootstrapSeed      = 20261007
)

// Rule line statuses. FAIL… makes the verdict NO-GO, THIN EVIDENCE makes it
// ASK; NOTED lines are printed and never judged.
const (
	statusPass     = "PASS"
	statusFail     = "FAIL"
	statusEnough   = "ENOUGH"
	statusMeasured = "MEASURED"
	statusThin     = "THIN EVIDENCE"
	statusNoted    = "NOTED (thin evidence)"
)

// Rule 2's gate clamps: QIgnore from the quality P10, QCore from the P30.
const (
	minQIgnore = 0.05
	maxQIgnore = 0.15
	minQCore   = 0.30
	maxQCore   = 0.40
)

// The limits stageA's SUSPECT markers and gateARules share.

// burstEnough is rule 1 (c)'s evidence: >= 200 fixed-gate pairs from >= 100 bursts.
func burstEnough(pairs, bursts int) bool { return pairs >= minBurstPairs && bursts >= minBursts }

// mirroredLimit is rule 1 (a)'s limit: max(5, 0.1% of the faces with five points).
func mirroredLimit(five int) int { return max(minMirroredLimit, five*mirroredPerMille/1000) }

// residualOK is rule 1 (b): at most 2% of the faces with a fit residual are over 10 px.
func residualOK(far, n int) bool { return far*100 <= maxResidualPct*n }

// lowCosOK is rule 1 (c): at most 1% of the fixed-gate pairs are below cos 0.30.
func lowCosOK(low, pairs int) bool { return low*100 <= maxLowCosPct*pairs }

// ignoredOK and coreOK are rule 2's tiers: at most 20% ignored and at least
// 25% core of the faces with an embedding.
func ignoredOK(ignored, embedded int) bool { return ignored*100 <= maxIgnoredPct*embedded }
func coreOK(core, embedded int) bool       { return core*100 >= minCorePct*embedded }

// impostorI is rule 3's impostor level I: the level interval's upper end plus
// 0.02, or 0.50 below 200 lens pairs (thin evidence).
func impostorI(lensPairs int, hi float64) float64 {
	if lensPairs < minImpostorPairs {
		return thinImpostorLevel
	}
	return hi + impostorMargin
}

// tvKind is how rule 3's T_v came out.
type tvKind int

const (
	tvPass tvKind = iota // the lowest T whose violating faces' Wilson upper bound is <= 1%
	tvNone               // no T qualifies, though some T has enough faces: the impurity rule fails
	tvThin               // no T has enough faces for any count to qualify (< 381 at every T)
)

// decideTV is T_v from the violating rows (T = 0.50 … 0.65): the lowest T
// with WilsonUpper(Violating, VisibleFaces) <= 1%. Without one T_v is 0.50
// for L, and the result is none when some row would qualify with no
// violating face, else thin evidence.
func decideTV(rows []grouping.ImpurityRow) (float64, tvKind) {
	for _, r := range rows {
		if grouping.WilsonUpper(r.Violating, r.VisibleFaces) <= maxViolatingUpper+1e-12 {
			return r.Threshold, tvPass
		}
	}
	for _, r := range rows {
		if grouping.WilsonUpper(0, r.VisibleFaces) <= maxViolatingUpper+1e-12 {
			return strictFloor, tvNone
		}
	}
	return strictFloor, tvThin
}

type strictLinkInputs struct {
	I, TV        float64 // rule 3's impostor level and T_v (0.50 when thin)
	FixedLo      float64 // lower end of the fixed-gate P10 interval
	HaveInterval bool    // the interval was computed (pairs > 0)
	BurstEnough  bool    // rule 1(c): >= 200 pairs from >= 100 bursts
	Current      float64 // base.StrictLink
}

type strictLinkResult struct {
	L, U, Recommended float64
	Status            string // "KEEP 0.50" | "SET 0.53" | "FAIL (L > U)"
}

// round2 is x to the nearest 0.01, so U is an exact hundredth.
func round2(x float64) float64 { return math.Round(x*100) / 100 }

// decideStrictLink is the one place L, U and the recommended StrictLink are
// computed (§6.4). stageA calls it once, before the full run; gateARules
// prints its result and never recomputes it. L = ceil2(max(0.50, I, T_v));
// U = round2(min(0.65, floor2(FixedLo) − 0.05)), or 0.65 without an interval
// or on thin burst evidence. The current value stays when L <= current <= U,
// else L is recommended; L > U fails.
func decideStrictLink(in strictLinkInputs) strictLinkResult {
	r := strictLinkResult{L: ceil2(math.Max(strictFloor, math.Max(in.I, in.TV))), U: strictCeil}
	if in.HaveInterval && in.BurstEnough {
		r.U = round2(math.Min(strictCeil, floor2(in.FixedLo)-burstMargin))
	}
	switch {
	case r.L > r.U+1e-9:
		r.Recommended, r.Status = r.L, "FAIL (L > U)"
	case r.L-1e-9 <= in.Current && in.Current <= r.U+1e-9:
		r.Recommended, r.Status = in.Current, fmt.Sprintf("KEEP %.2f", in.Current)
	default:
		r.Recommended, r.Status = r.L, fmt.Sprintf("SET %.2f", r.L)
	}
	return r
}

// stageANumbers is everything the rule lines read, as Stage A measured it.
type stageANumbers struct {
	Five, Mirrored                 int     // rule 1 (a): faces with five points, mirrored sets
	Residuals, FarFit              int     // rule 1 (b): faces with a fit residual, of them > 10 px
	FixedPairs, FixedBursts        int     // rule 1 (c): fixed-gate burst pairs and their bursts
	FixedLowCos                    int     //   pairs below cos 0.30
	FixedP10                       float64 //   their nearest-rank P10, exact
	Embedded, Ignored, Core        int     // rule 2 tiers under the recommended gates
	NonIgnored, NoIdentity         int     // rule 2 coverage of the recommended run
	Recurring, RecurringNoIdentity int
	Attach, CoreNew                grouping.CheckCounts // rule 2 attach check (pass 2b rule; new-photo rule, core)
	LensPairs                      int                  // rule 3: lens one-per-moment pairs
	I                              float64
	TV                             float64
	TVKind                         tvKind
	Current                        float64 // base.StrictLink
	Strict                         strictLinkResult
	CollisionAttached, Collisions  int // the free run
	Candidates, Refused            int // pass 2b of the recommended run
	Out                            grouping.OutsiderCounts
}

// ruleLine is one Gate A rule line, printed as Text + ": " + Status.
type ruleLine struct{ Text, Status string }

// gateARules is the 25 rule lines (the p2 brief §6.6) and the verdict:
// NO-GO when any status begins with FAIL, else ASK when any is THIN
// EVIDENCE, else GO. A limit's denominator of 0 passes, except where the line
// is thin evidence or noted.
func gateARules(n stageANumbers) (lines []ruleLine, verdict string) {
	add := func(status, format string, args ...any) {
		lines = append(lines, ruleLine{Text: fmt.Sprintf(format, args...), Status: status})
	}
	judge := func(ok bool) string {
		if ok {
			return statusPass
		}
		return statusFail
	}

	// Rule 1: alignment.
	lim := mirroredLimit(n.Five)
	add(judge(n.Mirrored <= lim), "rule 1 (a) mirrored five-point sets: %d, limit %d", n.Mirrored, lim)
	add(judge(residualOK(n.FarFit, n.Residuals)), "rule 1 (b) fit residual > %d px: %d of %d, limit %d%%", maxFitResidual, n.FarFit, n.Residuals, maxResidualPct)
	enough := burstEnough(n.FixedPairs, n.FixedBursts)
	evidence, ifEnough := statusThin, func(bool) string { return statusThin }
	if enough {
		evidence, ifEnough = statusEnough, judge
	}
	add(evidence, "rule 1 (c) evidence: %d burst pairs from %d bursts, need %d from %d", n.FixedPairs, n.FixedBursts, minBurstPairs, minBursts)
	add(ifEnough(lowCosOK(n.FixedLowCos, n.FixedPairs)), "rule 1 (c) cos < %.2f: %d of %d, limit %d%%", lowCos, n.FixedLowCos, n.FixedPairs, maxLowCosPct)
	add(ifEnough(n.FixedP10 >= minFixedP10), "rule 1 (c) p10 %.3f, floor %.2f", n.FixedP10, minFixedP10)

	// Rule 2: tiers, coverage, attach check.
	add(judge(ignoredOK(n.Ignored, n.Embedded)), "rule 2 tiers: ignored %d of %d, limit %d%%", n.Ignored, n.Embedded, maxIgnoredPct)
	add(judge(coreOK(n.Core, n.Embedded)), "rule 2 tiers: core %d of %d, floor %d%%", n.Core, n.Embedded, minCorePct)
	add(judge(n.NoIdentity*100 <= maxNoIdentityPct*n.NonIgnored), "rule 2 coverage: no identity %d of %d, limit %d%%", n.NoIdentity, n.NonIgnored, maxNoIdentityPct)
	add(judge(n.RecurringNoIdentity*100 <= maxRecurringNoIdentityPct*n.Recurring), "rule 2 coverage: recurring with no identity %d of %d, limit %d%%",
		n.RecurringNoIdentity, n.Recurring, maxRecurringNoIdentityPct)
	noted := func(cases int, ok bool) string {
		if cases < minPositives {
			return statusNoted
		}
		return judge(ok)
	}
	a, c := n.Attach, n.CoreNew
	add(noted(a.N, (a.Right+a.Sibling)*100 >= minRightOrSiblingPct*a.N), "rule 2 attach check: attach-tier right or split sibling %d of %d, floor %d%%",
		a.Right+a.Sibling, a.N, minRightOrSiblingPct)
	add(noted(a.N, a.Wrong*100 <= maxWrongPct*a.N), "rule 2 attach check: attach-tier wrong %d of %d, limit %d%%", a.Wrong, a.N, maxWrongPct)
	add(noted(c.N, c.None*100 <= maxPendingPct*c.N), "rule 2 attach check: core pending %d of %d, limit %d%%", c.None, c.N, maxPendingPct)
	add(noted(c.N, c.Wrong*100 <= maxWrongPct*c.N), "rule 2 attach check: core wrong %d of %d, limit %d%%", c.Wrong, c.N, maxWrongPct)

	// Rule 3: I, T_v, [L, U], StrictLink, mixing.
	impostor := statusMeasured
	if n.LensPairs < minImpostorPairs {
		impostor = statusNoted
	}
	add(impostor, "rule 3 impostor level: I=%.3f", n.I)
	switch n.TVKind {
	case tvPass:
		add(statusPass, "rule 3 impurity: T_v=%.2f", n.TV)
	case tvNone:
		add(statusFail, "rule 3 impurity: none up to %.2f", strictCeil)
	default:
		add(statusThin, "rule 3 impurity: thin evidence (no T has enough faces)")
	}
	add(n.Strict.Status, "rule 3 StrictLink: L=%.2f U=%.2f current %.2f", n.Strict.L, n.Strict.U, n.Current)
	add(judge(n.Collisions*100 <= maxCollisionPct*n.CollisionAttached), "rule 3 collisions: %d of %d, limit %d%%", n.Collisions, n.CollisionAttached, maxCollisionPct)
	add(judge(n.Refused*100 <= maxRefusedPct*n.Candidates), "rule 3 refused: %d of %d, limit %d%%", n.Refused, n.Candidates, maxRefusedPct)
	o := n.Out
	add(judge(o.Contaminated == 0), "rule 3 contamination: %d clusters, limit 0", o.Contaminated)
	add(judge(o.IsolatedCore*1000 <= isolatedCorePerMille*o.GroupFaces), "rule 3 isolated core: %d of %d, limit 0.1%%", o.IsolatedCore, o.GroupFaces)
	add(judge(o.IsolatedAttached*1000 <= isolatedAttachedPerMille*o.GroupFaces), "rule 3 isolated attached: %d of %d, limit 0.1%%", o.IsolatedAttached, o.GroupFaces)
	for _, k := range []struct {
		name string
		n    int
	}{{"pass 2a", o.Known2a}, {"pass 2b", o.Known2b}, {"new-photo core", o.KnownNewCore}, {"new-photo attach", o.KnownNewAttach}} {
		add(judge(k.n*10000 <= outsiderPer10000*o.KnownPairs), "rule 3 known outsiders, %s: %d of %d, limit 0.05%%", k.name, k.n, o.KnownPairs)
	}

	verdict = "GO"
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l.Status, statusFail):
			return lines, "NO-GO"
		case l.Status == statusThin:
			verdict = "ASK"
		}
	}
	return lines, verdict
}
