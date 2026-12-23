package main

import (
	"io"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/faces/grouping"
)

// passingNumbers is a Stage A that passes every rule with room to spare:
// run 2's library at the p2 candidate (the p2 brief §8), with no isolated
// core face.
func passingNumbers() stageANumbers {
	return stageANumbers{
		Five: 14106, Mirrored: 1, Residuals: 14106, FarFit: 113,
		FixedPairs: 610, FixedBursts: 359, FixedLowCos: 1, FixedP10: 0.782,
		Embedded: 14106, Ignored: 2217, Core: 5048,
		NonIgnored: 11889, NoIdentity: 3177, Recurring: 9520, RecurringNoIdentity: 1017,
		Attach:    grouping.CheckCounts{N: 150, Right: 120, Sibling: 15, None: 15},
		CoreNew:   grouping.CheckCounts{N: 1187, Right: 1168, Wrong: 3, None: 16},
		LensPairs: 793, I: 0.486, TV: 0.50, TVKind: tvPass, Current: 0.50,
		Strict:            strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"},
		CollisionAttached: 3703, Collisions: 41, Candidates: 3699, Refused: 35,
		Out: grouping.OutsiderCounts{GroupFaces: 8314, KnownPairs: 5338},
	}
}

// statusOf is the status of the one rule line whose text starts with prefix.
func statusOf(t *testing.T, lines []ruleLine, prefix string) (text, status string) {
	t.Helper()
	found := -1
	for i, l := range lines {
		if strings.HasPrefix(l.Text, prefix) {
			if found >= 0 {
				t.Fatalf("two rule lines start with %q", prefix)
			}
			found = i
		}
	}
	if found < 0 {
		t.Fatalf("no rule line starts with %q", prefix)
	}
	return lines[found].Text, lines[found].Status
}

// vrow is one row of rule 3's violating curve: at T, faces in visible
// clusters and, of them, violating ones.
func vrow(th float64, faces, violating int) grouping.ImpurityRow {
	return grouping.ImpurityRow{Threshold: th, VisibleFaces: faces, Violating: violating}
}

// violatingRows is a row at each T of rule 3's grid (0.50 … 0.65), all with
// the same faces and violating faces.
func violatingRows(faces, violating int) []grouping.ImpurityRow {
	var rows []grouping.ImpurityRow
	for _, th := range violatingThresholds() {
		rows = append(rows, vrow(th, faces, violating))
	}
	return rows
}

// Every rule line on both sides of its limit (the p2 brief §6.6), with
// the integer forms of the limits; the thin cases of rule 1 (c), the attach
// check and the impostor level; and the isolated core under the user's
// answer A (0.1% of the shown groups' faces, as the isolated attached).
func TestGateARulesEveryEdge(t *testing.T) {
	for _, c := range []struct {
		name   string
		edit   func(*stageANumbers)
		prefix string
		text   string // the whole line text, or "" not to check it
		status string
	}{
		{"mirrored at the limit", func(n *stageANumbers) { n.Mirrored = 14 }, "rule 1 (a)", "rule 1 (a) mirrored five-point sets: 14, limit 14", "PASS"},
		{"mirrored over", func(n *stageANumbers) { n.Mirrored = 15 }, "rule 1 (a)", "", "FAIL"},
		{"mirrored, small library: limit 5", func(n *stageANumbers) { n.Five, n.Mirrored = 5999, 5 }, "rule 1 (a)", "rule 1 (a) mirrored five-point sets: 5, limit 5", "PASS"},
		{"mirrored, small library over", func(n *stageANumbers) { n.Five, n.Mirrored = 5999, 6 }, "rule 1 (a)", "", "FAIL"},
		{"fit residual at 2%", func(n *stageANumbers) { n.FarFit = 282 }, "rule 1 (b)", "rule 1 (b) fit residual > 10 px: 282 of 14106, limit 2%", "PASS"},
		{"fit residual over", func(n *stageANumbers) { n.FarFit = 283 }, "rule 1 (b)", "", "FAIL"},
		{"burst evidence enough", func(n *stageANumbers) { n.FixedPairs, n.FixedBursts = 200, 100 }, "rule 1 (c) evidence", "rule 1 (c) evidence: 200 burst pairs from 100 bursts, need 200 from 100", "ENOUGH"},
		{"199 burst pairs", func(n *stageANumbers) { n.FixedPairs = 199 }, "rule 1 (c) evidence", "", "THIN EVIDENCE"},
		{"99 bursts", func(n *stageANumbers) { n.FixedBursts = 99 }, "rule 1 (c) evidence", "", "THIN EVIDENCE"},
		{"low cos at 1%", func(n *stageANumbers) { n.FixedLowCos = 6 }, "rule 1 (c) cos", "rule 1 (c) cos < 0.30: 6 of 610, limit 1%", "PASS"},
		{"low cos over", func(n *stageANumbers) { n.FixedLowCos = 7 }, "rule 1 (c) cos", "", "FAIL"},
		{"low cos, 199 pairs", func(n *stageANumbers) { n.FixedPairs, n.FixedLowCos = 199, 7 }, "rule 1 (c) cos", "", "THIN EVIDENCE"},
		{"low cos, 99 bursts", func(n *stageANumbers) { n.FixedBursts = 99 }, "rule 1 (c) cos", "", "THIN EVIDENCE"},
		{"low cos, 200 from 100", func(n *stageANumbers) { n.FixedPairs, n.FixedBursts, n.FixedLowCos = 200, 100, 3 }, "rule 1 (c) cos", "", "FAIL"},
		{"p10 at the floor", func(n *stageANumbers) { n.FixedP10 = 0.75 }, "rule 1 (c) p10", "rule 1 (c) p10 0.750, floor 0.75", "PASS"},
		{"p10 below", func(n *stageANumbers) { n.FixedP10 = 0.7499 }, "rule 1 (c) p10", "", "FAIL"},
		{"p10, 199 pairs", func(n *stageANumbers) { n.FixedPairs, n.FixedP10 = 199, 0.5 }, "rule 1 (c) p10", "", "THIN EVIDENCE"},
		{"ignored at 20%", func(n *stageANumbers) { n.Ignored = 2821 }, "rule 2 tiers: ignored", "rule 2 tiers: ignored 2821 of 14106, limit 20%", "PASS"},
		{"ignored over", func(n *stageANumbers) { n.Ignored = 2822 }, "rule 2 tiers: ignored", "", "FAIL"},
		{"core at 25%", func(n *stageANumbers) { n.Core = 3527 }, "rule 2 tiers: core", "rule 2 tiers: core 3527 of 14106, floor 25%", "PASS"},
		{"core under", func(n *stageANumbers) { n.Core = 3526 }, "rule 2 tiers: core", "", "FAIL"},
		{"no identity at 35%", func(n *stageANumbers) { n.NoIdentity = 4161 }, "rule 2 coverage: no identity", "rule 2 coverage: no identity 4161 of 11889, limit 35%", "PASS"},
		{"no identity over", func(n *stageANumbers) { n.NoIdentity = 4162 }, "rule 2 coverage: no identity", "", "FAIL"},
		{"recurring at 20%", func(n *stageANumbers) { n.RecurringNoIdentity = 1904 }, "rule 2 coverage: recurring", "rule 2 coverage: recurring with no identity 1904 of 9520, limit 20%", "PASS"},
		{"recurring over", func(n *stageANumbers) { n.RecurringNoIdentity = 1905 }, "rule 2 coverage: recurring", "", "FAIL"},
		{"attach right or sibling at 75%", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 150, Right: 100, Sibling: 13, None: 37} }, "rule 2 attach check: attach-tier right", "rule 2 attach check: attach-tier right or split sibling 113 of 150, floor 75%", "PASS"},
		{"attach right or sibling under", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 150, Right: 100, Sibling: 12, None: 38} }, "rule 2 attach check: attach-tier right", "", "FAIL"},
		{"attach right, 49 cases", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 49, None: 49} }, "rule 2 attach check: attach-tier right", "", "NOTED (thin evidence)"},
		{"attach right, 50 cases", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 50, None: 50} }, "rule 2 attach check: attach-tier right", "", "FAIL"},
		{"attach wrong at 2%", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 150, Right: 140, Wrong: 3, None: 7} }, "rule 2 attach check: attach-tier wrong", "rule 2 attach check: attach-tier wrong 3 of 150, limit 2%", "PASS"},
		{"attach wrong over", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 150, Right: 140, Wrong: 4, None: 6} }, "rule 2 attach check: attach-tier wrong", "", "FAIL"},
		{"attach wrong, 49 cases", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 49, Wrong: 49} }, "rule 2 attach check: attach-tier wrong", "", "NOTED (thin evidence)"},
		{"attach wrong, 50 cases", func(n *stageANumbers) { n.Attach = grouping.CheckCounts{N: 50, Wrong: 2, Right: 48} }, "rule 2 attach check: attach-tier wrong", "", "FAIL"},
		{"core pending at 10%", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 1187, Right: 1069, None: 118} }, "rule 2 attach check: core pending", "rule 2 attach check: core pending 118 of 1187, limit 10%", "PASS"},
		{"core pending over", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 1187, Right: 1068, None: 119} }, "rule 2 attach check: core pending", "", "FAIL"},
		{"core pending, 49 cases", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 49, None: 49} }, "rule 2 attach check: core pending", "", "NOTED (thin evidence)"},
		{"core pending, 50 cases", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 50, None: 6, Right: 44} }, "rule 2 attach check: core pending", "", "FAIL"},
		{"core wrong at 2%", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 1187, Right: 1164, Wrong: 23} }, "rule 2 attach check: core wrong", "rule 2 attach check: core wrong 23 of 1187, limit 2%", "PASS"},
		{"core wrong over", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 1187, Right: 1163, Wrong: 24} }, "rule 2 attach check: core wrong", "", "FAIL"},
		{"core wrong, 49 cases", func(n *stageANumbers) { n.CoreNew = grouping.CheckCounts{N: 49, Wrong: 49} }, "rule 2 attach check: core wrong", "", "NOTED (thin evidence)"},
		{"impostor level measured at 200 pairs", func(n *stageANumbers) { n.LensPairs = 200 }, "rule 3 impostor", "rule 3 impostor level: I=0.486", "MEASURED"},
		{"impostor level, 199 pairs", func(n *stageANumbers) { n.LensPairs, n.I = 199, impostorI(199, 0.9) }, "rule 3 impostor", "rule 3 impostor level: I=0.500", "NOTED (thin evidence)"},
		{"impurity T_v", func(n *stageANumbers) { n.TV, n.TVKind = 0.53, tvPass }, "rule 3 impurity", "rule 3 impurity: T_v=0.53", "PASS"},
		{"impurity none", func(n *stageANumbers) { n.TV, n.TVKind = 0.50, tvNone }, "rule 3 impurity", "rule 3 impurity: none up to 0.65", "FAIL"},
		{"impurity thin", func(n *stageANumbers) { n.TV, n.TVKind = 0.50, tvThin }, "rule 3 impurity", "rule 3 impurity: thin evidence (no T has enough faces)", "THIN EVIDENCE"},
		{"impurity from the rows: 0 of 381", func(n *stageANumbers) {
			n.TV, n.TVKind = decideTV([]grouping.ImpurityRow{vrow(0.50, 380, 0), vrow(0.51, 381, 0)})
		},
			"rule 3 impurity", "rule 3 impurity: T_v=0.51", "PASS"},
		{"impurity from the rows: 1 of 381", func(n *stageANumbers) {
			n.TV, n.TVKind = decideTV([]grouping.ImpurityRow{vrow(0.50, 380, 0), vrow(0.51, 381, 1)})
		},
			"rule 3 impurity", "rule 3 impurity: none up to 0.65", "FAIL"},
		{"impurity from the rows: 0 of 380 at every T", func(n *stageANumbers) { n.TV, n.TVKind = decideTV(violatingRows(380, 0)) },
			"rule 3 impurity", "rule 3 impurity: thin evidence (no T has enough faces)", "THIN EVIDENCE"},
		{"StrictLink keep", func(n *stageANumbers) {}, "rule 3 StrictLink", "rule 3 StrictLink: L=0.50 U=0.65 current 0.50", "KEEP 0.50"},
		{"StrictLink set", func(n *stageANumbers) {
			n.Strict = strictLinkResult{L: 0.53, U: 0.65, Recommended: 0.53, Status: "SET 0.53"}
		}, "rule 3 StrictLink", "rule 3 StrictLink: L=0.53 U=0.65 current 0.50", "SET 0.53"},
		{"StrictLink L > U", func(n *stageANumbers) {
			n.Strict = strictLinkResult{L: 0.60, U: 0.57, Recommended: 0.60, Status: "FAIL (L > U)"}
		}, "rule 3 StrictLink", "rule 3 StrictLink: L=0.60 U=0.57 current 0.50", "FAIL (L > U)"},
		{"collisions at 2%", func(n *stageANumbers) { n.Collisions = 74 }, "rule 3 collisions", "rule 3 collisions: 74 of 3703, limit 2%", "PASS"},
		{"collisions over", func(n *stageANumbers) { n.Collisions = 75 }, "rule 3 collisions", "", "FAIL"},
		{"refused at 2%", func(n *stageANumbers) { n.Refused = 73 }, "rule 3 refused", "rule 3 refused: 73 of 3699, limit 2%", "PASS"},
		{"refused over", func(n *stageANumbers) { n.Refused = 74 }, "rule 3 refused", "", "FAIL"},
		{"contamination 0", func(n *stageANumbers) {}, "rule 3 contamination", "rule 3 contamination: 0 clusters, limit 0", "PASS"},
		{"contamination 1", func(n *stageANumbers) { n.Out.Contaminated = 1 }, "rule 3 contamination", "", "FAIL"},
		{"isolated core at 0.1%", func(n *stageANumbers) { n.Out.IsolatedCore = 8 }, "rule 3 isolated core", "rule 3 isolated core: 8 of 8314, limit 0.1%", "PASS"},
		{"isolated core over", func(n *stageANumbers) { n.Out.IsolatedCore = 9 }, "rule 3 isolated core", "", "FAIL"},
		{"isolated attached at 0.1%", func(n *stageANumbers) { n.Out.IsolatedAttached = 8 }, "rule 3 isolated attached", "rule 3 isolated attached: 8 of 8314, limit 0.1%", "PASS"},
		{"isolated attached over", func(n *stageANumbers) { n.Out.IsolatedAttached = 9 }, "rule 3 isolated attached", "", "FAIL"},
		{"known 2a at 0.05%", func(n *stageANumbers) { n.Out.Known2a = 2 }, "rule 3 known outsiders, pass 2a", "rule 3 known outsiders, pass 2a: 2 of 5338, limit 0.05%", "PASS"},
		{"known 2a over", func(n *stageANumbers) { n.Out.Known2a = 3 }, "rule 3 known outsiders, pass 2a", "", "FAIL"},
		{"known 2b at 0.05%", func(n *stageANumbers) { n.Out.Known2b = 2 }, "rule 3 known outsiders, pass 2b", "rule 3 known outsiders, pass 2b: 2 of 5338, limit 0.05%", "PASS"},
		{"known 2b over", func(n *stageANumbers) { n.Out.Known2b = 3 }, "rule 3 known outsiders, pass 2b", "", "FAIL"},
		{"known new core at 0.05%", func(n *stageANumbers) { n.Out.KnownNewCore = 2 }, "rule 3 known outsiders, new-photo core", "rule 3 known outsiders, new-photo core: 2 of 5338, limit 0.05%", "PASS"},
		{"known new core over", func(n *stageANumbers) { n.Out.KnownNewCore = 3 }, "rule 3 known outsiders, new-photo core", "", "FAIL"},
		{"known new attach at 0.05%", func(n *stageANumbers) { n.Out.KnownNewAttach = 2 }, "rule 3 known outsiders, new-photo attach", "rule 3 known outsiders, new-photo attach: 2 of 5338, limit 0.05%", "PASS"},
		{"known new attach over", func(n *stageANumbers) { n.Out.KnownNewAttach = 3 }, "rule 3 known outsiders, new-photo attach", "", "FAIL"},
		{"denominator 0: vacuous", func(n *stageANumbers) { n.Out = grouping.OutsiderCounts{} }, "rule 3 isolated core", "rule 3 isolated core: 0 of 0, limit 0.1%", "PASS"},
		{"no recurring faces: vacuous", func(n *stageANumbers) { n.Recurring, n.RecurringNoIdentity = 0, 0 }, "rule 2 coverage: recurring", "", "PASS"},
	} {
		n := passingNumbers()
		c.edit(&n)
		lines, _ := gateARules(n)
		if len(lines) != 25 {
			t.Fatalf("%s: %d rule lines, want 25", c.name, len(lines))
		}
		text, status := statusOf(t, lines, c.prefix)
		if status != c.status || (c.text != "" && text != c.text) {
			t.Errorf("%s: %q: %s, want %q: %s", c.name, text, status, c.text, c.status)
		}
	}
	if got := impostorI(200, 0.466); math.Abs(got-0.486) > 1e-12 {
		t.Errorf("impostorI(200, 0.466) = %v, want hi + 0.02 = 0.486", got)
	}
}

// decideTV is rule 3's T_v (the p2 brief §6.4): the lowest T whose violating
// faces' Wilson upper bound is <= 1%. With no such T it is 0.50 for L, and
// the impurity rule fails (none) when some row has the 381 faces that
// 0 violating needs, else the evidence is thin. Each limit on both sides:
// 0 of 381 qualifies and 0 of 380 cannot; 33 of 4711 qualifies and 34 does
// not.
func TestDecideTV(t *testing.T) {
	// The fixture's premises, against the literal 1%.
	for _, c := range []struct {
		k, n int
		ok   bool
	}{{0, 381, true}, {0, 380, false}, {6, 4711, true}, {33, 4711, true}, {34, 4711, false}, {1, 381, false}} {
		if got := grouping.WilsonUpper(c.k, c.n); (got <= 0.01) != c.ok {
			t.Fatalf("fixture: WilsonUpper(%d, %d) = %.6f, want <= 1%% %v", c.k, c.n, got, c.ok)
		}
	}
	// Rows 0.50 … 0.55 at 34 of 4711, 0.56 … 0.65 at 6 of 4711.
	from056 := append(violatingRows(4711, 34)[:6], violatingRows(4711, 6)[6:]...)
	for _, c := range []struct {
		name string
		rows []grouping.ImpurityRow
		tv   float64
		kind tvKind
	}{
		{"0 of 381 qualifies", []grouping.ImpurityRow{vrow(0.53, 381, 0)}, 0.53, tvPass},
		{"0 of 380 is thin, T_v 0.50", []grouping.ImpurityRow{vrow(0.53, 380, 0)}, 0.50, tvThin},
		{"0 of 380, then 0 of 381", []grouping.ImpurityRow{vrow(0.52, 380, 0), vrow(0.53, 381, 0)}, 0.53, tvPass},
		{"run 2: 6 of 4711", []grouping.ImpurityRow{vrow(0.50, 4711, 6)}, 0.50, tvPass},
		{"33 of 4711 at the limit", []grouping.ImpurityRow{vrow(0.54, 4711, 33)}, 0.54, tvPass},
		{"34 of 4711 over: none", []grouping.ImpurityRow{vrow(0.54, 4711, 34)}, 0.50, tvNone},
		{"a qualifying row after ones that do not", []grouping.ImpurityRow{vrow(0.50, 4711, 120), vrow(0.51, 4711, 34), vrow(0.52, 4711, 6), vrow(0.53, 4711, 0)}, 0.52, tvPass},
		{"the lowest of two qualifying rows", []grouping.ImpurityRow{vrow(0.57, 4711, 6), vrow(0.58, 4711, 0)}, 0.57, tvPass},
		{"the grid, qualifying from 0.56", from056, 0.56, tvPass},
		{"many violating at every T: none", violatingRows(500, 50), 0.50, tvNone},
		{"34 of 4711 at every T: none", violatingRows(4711, 34), 0.50, tvNone},
		{"one row of 381 with 1 violating, the rest thin: none", []grouping.ImpurityRow{vrow(0.50, 380, 0), vrow(0.51, 381, 1), vrow(0.52, 200, 0)}, 0.50, tvNone},
		{"0 of 380 at every T: thin", violatingRows(380, 0), 0.50, tvThin},
		{"under 381 faces at every T, with violating faces: thin", violatingRows(380, 20), 0.50, tvThin},
		{"no rows: thin", nil, 0.50, tvThin},
	} {
		tv, kind := decideTV(c.rows)
		if tv != c.tv || kind != c.kind {
			t.Errorf("%s: decideTV = %.2f, %d; want %.2f, %d (pass %d, none %d, thin %d)", c.name, tv, kind, c.tv, c.kind, tvPass, tvNone, tvThin)
		}
	}
}

// violatingLines prints each row with its Wilson upper bound, then T_v in
// the form the Step 11 script's tv_line reads: T_v=…, none, or thin.
func TestViolatingLinesPrintsEachRowAndTV(t *testing.T) {
	for _, c := range []struct {
		name string
		rows []grouping.ImpurityRow
		want string
		tv   float64
		kind tvKind
	}{
		{"T_v", []grouping.ImpurityRow{vrow(0.50, 4711, 34), vrow(0.51, 4711, 6)},
			"T=0.50 faces in visible clusters=4711 violating=34 wilson upper=1.01%\n" +
				"T=0.51 faces in visible clusters=4711 violating=6 wilson upper=0.28%\nT_v=0.51\n", 0.51, tvPass},
		{"none", []grouping.ImpurityRow{vrow(0.50, 381, 1)},
			"T=0.50 faces in visible clusters=381 violating=1 wilson upper=1.47%\nT_v: none up to 0.65\n", 0.50, tvNone},
		{"thin", []grouping.ImpurityRow{vrow(0.50, 380, 0)},
			"T=0.50 faces in visible clusters=380 violating=0 wilson upper=1.00%\nT_v: thin evidence (no T has enough faces)\n", 0.50, tvThin},
	} {
		var b strings.Builder
		tv, kind := violatingLines(&b, c.rows)
		if b.String() != c.want || tv != c.tv || kind != c.kind {
			t.Errorf("%s: violatingLines = %.2f, %d:\n%s\nwant %.2f, %d:\n%s", c.name, tv, kind, b.String(), c.tv, c.kind, c.want)
		}
	}
}

// fixedGateLines makes one bootstrap block per burst, in burst order, from
// whatever numbers the bursts carry: a gap in the numbering drops no burst
// from rule 1 (c)'s interval or from U.
func TestFixedGateLinesBlocksEveryBurst(t *testing.T) {
	for _, c := range []struct {
		name   string
		pairs  []grouping.BurstPair
		bursts int
		blocks [][]float64
	}{
		{"bursts 0, 1, 2", []grouping.BurstPair{{Cos: 0.9, Burst: 0}, {Cos: 0.8, Burst: 1}, {Cos: 0.85, Burst: 0}, {Cos: 0.2, Burst: 2}},
			3, [][]float64{{0.9, 0.85}, {0.8}, {0.2}}},
		{"bursts 0, 3, 7", []grouping.BurstPair{{Cos: 0.9, Burst: 0}, {Cos: 0.8, Burst: 3}, {Cos: 0.85, Burst: 0}, {Cos: 0.2, Burst: 7}},
			3, [][]float64{{0.9, 0.85}, {0.8}, {0.2}}},
		{"bursts 5 and 2, from 2", []grouping.BurstPair{{Cos: 0.7, Burst: 5}, {Cos: 0.6, Burst: 2}, {Cos: 0.65, Burst: 5}},
			2, [][]float64{{0.6}, {0.7, 0.65}}},
		{"no pairs", nil, 0, nil},
	} {
		fx := fixedGateLines(io.Discard, c.pairs)
		if fx.pairs != len(c.pairs) || fx.bursts != c.bursts || !reflect.DeepEqual(fx.blocks, c.blocks) {
			t.Errorf("%s: pairs %d bursts %d blocks %v, want %d, %d, %v", c.name, fx.pairs, fx.bursts, fx.blocks, len(c.pairs), c.bursts, c.blocks)
		}
	}
}

// decideStrictLink is the one place L, U and the recommended StrictLink are
// computed (rule 3): L = ceil2(max(0.50, I, T_v)); U = min(0.65,
// floor2(lo) − 0.05) from the fixed-gate interval, 0.65 without pairs or on
// thin burst evidence; the current value stays inside [L, U], else L.
func TestDecideStrictLink(t *testing.T) {
	enough := strictLinkInputs{I: 0.486, TV: 0.50, FixedLo: 0.753, HaveInterval: true, BurstEnough: true, Current: 0.50}
	for _, c := range []struct {
		name string
		edit func(*strictLinkInputs)
		want strictLinkResult
	}{
		{"keep: run 2", func(in *strictLinkInputs) {}, strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"}},
		{"keep at L", func(in *strictLinkInputs) { in.I, in.Current = 0.523, 0.53 }, strictLinkResult{L: 0.53, U: 0.65, Recommended: 0.53, Status: "KEEP 0.53"}},
		{"keep at U", func(in *strictLinkInputs) { in.FixedLo, in.Current = 0.689, 0.63 }, strictLinkResult{L: 0.50, U: 0.63, Recommended: 0.63, Status: "KEEP 0.63"}},
		{"set: I above current", func(in *strictLinkInputs) { in.I = 0.583 }, strictLinkResult{L: 0.59, U: 0.65, Recommended: 0.59, Status: "SET 0.59"}},
		{"set: T_v above current", func(in *strictLinkInputs) { in.TV = 0.56 }, strictLinkResult{L: 0.56, U: 0.65, Recommended: 0.56, Status: "SET 0.56"}},
		{"set: current above U", func(in *strictLinkInputs) { in.FixedLo, in.Current = 0.65, 0.62 }, strictLinkResult{L: 0.50, U: 0.60, Recommended: 0.50, Status: "SET 0.50"}},
		{"L > U", func(in *strictLinkInputs) { in.I, in.FixedLo = 0.60, 0.62 }, strictLinkResult{L: 0.60, U: 0.57, Recommended: 0.60, Status: "FAIL (L > U)"}},
		{"I thin", func(in *strictLinkInputs) { in.I = impostorI(150, 0.9) }, strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"}},
		{"T_v thin, from the rows", func(in *strictLinkInputs) { in.TV, _ = decideTV(violatingRows(380, 0)) }, strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"}},
		{"T_v none, from the rows", func(in *strictLinkInputs) { in.TV, _ = decideTV(violatingRows(500, 50)) }, strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"}},
		{"T_v from the rows", func(in *strictLinkInputs) {
			in.TV, _ = decideTV(append(violatingRows(4711, 34)[:6], violatingRows(4711, 6)[6:]...))
		}, strictLinkResult{L: 0.56, U: 0.65, Recommended: 0.56, Status: "SET 0.56"}},
		{"U with no pairs", func(in *strictLinkInputs) { in.HaveInterval, in.BurstEnough, in.FixedLo = false, false, 0 }, strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"}},
		{"U on thin burst evidence, though the interval exists", func(in *strictLinkInputs) { in.BurstEnough, in.FixedLo = false, 0.55 }, strictLinkResult{L: 0.50, U: 0.65, Recommended: 0.50, Status: "KEEP 0.50"}},
		{"U an exact hundredth", func(in *strictLinkInputs) { in.FixedLo = 0.689 }, strictLinkResult{L: 0.50, U: 0.63, Recommended: 0.50, Status: "KEEP 0.50"}},
	} {
		in := enough
		c.edit(&in)
		if got := decideStrictLink(in); got != c.want {
			t.Errorf("%s: decideStrictLink(%+v) = %+v, want %+v", c.name, in, got, c.want)
		}
	}
}

// The verdict (the p2 brief §6.6): NO-GO when any status begins with FAIL,
// else ASK when any is THIN EVIDENCE, else GO. NOTED lines never move it, a
// SET StrictLink is no failure, and the StrictLink line carries
// decideStrictLink's status as it is.
func TestGateARulesVerdict(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*stageANumbers)
		want string
	}{
		{"every rule passes", func(n *stageANumbers) {}, "GO"},
		{"thin burst evidence", func(n *stageANumbers) { n.FixedBursts = 99 }, "ASK"},
		{"thin T_v", func(n *stageANumbers) { n.TVKind = tvThin }, "ASK"},
		{"a failure over thin evidence", func(n *stageANumbers) { n.FixedBursts, n.Out.Contaminated = 99, 1 }, "NO-GO"},
		{"T_v none", func(n *stageANumbers) { n.TVKind = tvNone }, "NO-GO"},
		{"T_v from the rows: 6 of 4711", func(n *stageANumbers) { n.TV, n.TVKind = decideTV(violatingRows(4711, 6)) }, "GO"},
		{"T_v from the rows: none", func(n *stageANumbers) { n.TV, n.TVKind = decideTV(violatingRows(500, 50)) }, "NO-GO"},
		{"T_v from the rows: thin", func(n *stageANumbers) { n.TV, n.TVKind = decideTV(violatingRows(380, 0)) }, "ASK"},
		{"NOTED lines only", func(n *stageANumbers) {
			n.Attach, n.CoreNew, n.LensPairs = grouping.CheckCounts{N: 3, Wrong: 3}, grouping.CheckCounts{N: 4, None: 4}, 12
		}, "GO"},
		{"StrictLink set", func(n *stageANumbers) {
			n.Strict = decideStrictLink(strictLinkInputs{I: 0.583, TV: 0.50, Current: 0.50})
		}, "GO"},
		{"StrictLink L > U", func(n *stageANumbers) {
			n.Strict = decideStrictLink(strictLinkInputs{I: 0.60, TV: 0.50, FixedLo: 0.62, HaveInterval: true, BurstEnough: true, Current: 0.50})
		}, "NO-GO"},
	} {
		n := passingNumbers()
		c.edit(&n)
		lines, verdict := gateARules(n)
		if verdict != c.want {
			var b strings.Builder
			for _, l := range lines {
				b.WriteString(l.Text + ": " + l.Status + "\n")
			}
			t.Errorf("%s: verdict %s, want %s:\n%s", c.name, verdict, c.want, b.String())
		}
		if _, status := statusOf(t, lines, "rule 3 StrictLink"); status != n.Strict.Status {
			t.Errorf("%s: the StrictLink line says %q, decideStrictLink %q", c.name, status, n.Strict.Status)
		}
	}
}
