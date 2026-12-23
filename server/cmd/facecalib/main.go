// Command facecalib prints a calibration report of the node's face grouping
// (contract §6.13 and §13.2): stage a before any labels (Gate A), stage c
// later, with the faces the user confirmed. Stage a measures the library
// under the shipped grouping Params, or under the auraface-v1/p2 candidate
// with -params p2, and ends with Gate A's rule lines (rules.go), its verdict
// (GO, NO-GO or ASK) and the recommended tier gates and StrictLink.
//
// It is read-only: it opens <state>/rwc.db with database.OpenReadOnly
// and <state>/faces_index.db with faces.OpenIndexReadOnly, reads everything
// it needs into memory, closes both, and only then computes. It never
// creates, changes, migrates or moves a database, so it is safe beside the
// running node. With the node stopped, SQLite may add a database's -shm and
// -wal side files, as any reader of a WAL database does.
//
// It prints aggregates only: counts, quantiles and recommended values, never
// a photo id, face id, person, name, key or path. It exits 0 whenever it
// prints a report, whatever the verdict says; a non-zero exit is a tooling
// failure (a database it cannot read, an unknown flag value), never a verdict.
//
//	go run ./cmd/facecalib -stage a
//	go run ./cmd/facecalib -stage a -params p2
//	go run ./cmd/facecalib -stage c
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// Stage C floors (contract §13.2). Stage A's rule constants are in rules.go.
const (
	minPinnedCore = 200 // stage c: user-pinned core faces needed
	minPersons    = 5   // stage c: across this many persons
)

// labelTime is how the main database stores times.
const labelTime = "2006-01-02T15:04:05Z"

type options struct {
	StateDir string
	Stage    string // "a" | "c"
	Params   string // "shipped" (or "") | "p2": the grouping Params evaluated
	Workers  int
	Owner    string // stage c: whose labels
	Out      io.Writer
}

func main() {
	defaults, err := config.Peek()
	if err != nil {
		log.Fatalf("facecalib: read the node config: %v", err)
	}
	state := flag.String("state", defaults.StateDir(), "the node's state dir, holding rwc.db and faces_index.db")
	stage := flag.String("stage", "a", "a: before any labels (Gate A); c: with the user's confirmed faces")
	params := flag.String("params", "shipped", "shipped: the grouping parameters the node ships; p2 evaluates the auraface-v1/p2 candidate (grouping.ParamsAuraFaceV1P2) instead of the shipped set; Gate A Round 5 uses it")
	workers := flag.Int("workers", max(1, runtime.NumCPU()/2), "goroutines for the kNN steps")
	flag.Parse()
	if err := run(options{StateDir: *state, Stage: *stage, Params: *params, Workers: *workers, Owner: defaults.UserID, Out: os.Stdout}); err != nil {
		log.Fatalf("facecalib: %v", err)
	}
}

// userLabels is the owner's own face marks (source 'user'), as grouping reads them.
type userLabels struct {
	labels  []grouping.Label
	canon   map[string]string
	missing bool // the people tables do not exist yet
}

// input is everything the report needs, read before any computing.
type input struct {
	faces    []grouping.Face
	burstRep map[string]string
	users    userLabels
	dets     []grouping.Det
	shapes   []faces.FaceShape // stage a: faces[i]'s stored points and preview size
	lens     map[string]bool   // stage a: photo → front camera, for photos with lens data
	state    indexState        // stage a: how final the index is
}

// indexState is how far the node has come with the reads Stage A measures:
// library items by their face analysis against the current pipeline, the
// faces of items not read by it, and the preview orientation repair, which
// sends the photos it remade back to the face worker when it ends.
type indexState struct {
	Pipeline   string
	Items      int    // library items
	Current    int    // read by Pipeline
	ToRead     int    // the worker reads them (again), NeverRead of them for the first time
	NeverRead  int    // no face analysis yet
	GivenUp    int    // failed too often; read again only after a node start
	Faces      int    // the faces the report calibrates on
	StaleFaces int    // of them, faces of items not read by Pipeline
	Repair     string // "done", "not finished", "not recorded" or "unreadable"
}

func run(o options) error {
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Stage != "a" && o.Stage != "c" {
		return fmt.Errorf("-stage %q: want a or c", o.Stage)
	}
	if o.Workers < 1 {
		o.Workers = 1
	}
	base, err := paramsOf(o.Params)
	if err != nil {
		return err
	}
	in, err := load(o)
	if err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "faces in the library: %d (space %s, params %s)\n", len(in.faces), faces.ModelAuraFaceV1, base.Version)
	if o.Stage == "a" {
		stageA(o.Out, in, base, o.Workers)
	} else {
		stageC(o.Out, in, base, o.Workers)
	}
	return nil
}

// paramsOf is the grouping Params a report evaluates: the shipped set
// (grouping.ParamsFor) for "shipped" or "", the auraface-v1/p2 candidate
// (grouping.ParamsAuraFaceV1P2) for "p2". Both stages use them.
func paramsOf(name string) (grouping.Params, error) {
	switch name {
	case "", "shipped":
		p, ok := grouping.ParamsFor(faces.ModelAuraFaceV1)
		if !ok {
			return grouping.Params{}, errors.New("no grouping parameters for " + faces.ModelAuraFaceV1)
		}
		return p, nil
	case "p2":
		return grouping.ParamsAuraFaceV1P2, nil
	}
	return grouping.Params{}, fmt.Errorf("-params %q: want shipped or p2", name)
}

// load reads the main database, then the face index, each read-only, and
// closes both before returning.
func load(o options) (input, error) {
	var in input
	db, err := database.OpenReadOnly(filepath.Join(o.StateDir, "rwc.db"))
	if err != nil {
		return in, err
	}
	photos, err := db.LibraryPhotos()
	if err == nil {
		in.burstRep, err = db.BurstReps()
	}
	if err == nil && o.Stage == "a" {
		in.state.Repair, err = repairOf(db)
	}
	if err == nil && o.Stage == "c" {
		in.users, err = readUserLabels(db.SQL(), o.Owner)
	}
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return in, err
	}
	lib := make(map[string]*model.Photo, len(photos))
	for _, p := range photos {
		lib[p.ID] = p
	}

	idx, err := faces.OpenIndexReadOnly(filepath.Join(o.StateDir, faces.IndexFile))
	if err != nil {
		return in, err
	}
	stored, err := idx.ClusterInput(faces.ModelAuraFaceV1)
	var shapes map[int64]faces.FaceShape
	var states map[string]faces.AnalysisState
	if err == nil && o.Stage == "a" {
		var list []faces.FaceShape
		if list, err = idx.FaceShapes(); err == nil {
			shapes = make(map[int64]faces.FaceShape, len(list))
			for _, sh := range list {
				shapes[sh.FaceID] = sh
			}
			in.lens, err = idx.FrontCamera()
		}
		if err == nil {
			in.state.Pipeline = faces.DefaultInfo.Pipeline()
			states, err = idx.AnalysisStates(in.state.Pipeline)
		}
	}
	if err == nil && len(in.users.labels) > 0 {
		var ids []string
		seen := map[string]bool{}
		for _, l := range in.users.labels {
			if lib[l.PhotoID] != nil && !seen[l.PhotoID] {
				seen[l.PhotoID] = true
				ids = append(ids, l.PhotoID)
			}
		}
		sort.Strings(ids)
		in.dets, err = idx.Boxes(ids)
	}
	if cerr := idx.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return in, err
	}

	for _, f := range stored {
		p := lib[f.PhotoID]
		if p == nil {
			continue // the photo is gone (Live Photo motion clips never come)
		}
		moment := f.PhotoID
		if rep := in.burstRep[f.PhotoID]; rep != "" {
			moment = rep
		}
		taken := p.CreatedAt
		if p.TakenAt != nil {
			taken = *p.TakenAt
		}
		sh := shapes[f.FaceID]
		in.faces = append(in.faces, grouping.Face{ID: f.FaceID, PhotoID: f.PhotoID, Moment: moment, DeviceID: p.DeviceID,
			TakenAt: taken.Unix(), Box: f.Box, WidthPx: f.WidthPx, Quality: f.Quality, YawDeg: f.Yaw, PitchDeg: f.Pitch, Vec: f.Vec,
			Norm: sh.Norm})
		if o.Stage == "a" {
			in.shapes = append(in.shapes, sh)
			if states[f.PhotoID] != faces.AnalysisCurrent {
				in.state.StaleFaces++
			}
		}
	}
	if o.Stage == "a" {
		in.state.Items, in.state.Faces = len(photos), len(in.faces)
		for _, p := range photos {
			switch states[p.ID] {
			case faces.AnalysisCurrent:
				in.state.Current++
			case faces.AnalysisGivenUp:
				in.state.GivenUp++
			case 0:
				in.state.NeverRead++
				in.state.ToRead++
			default:
				in.state.ToRead++
			}
		}
	}
	return in, nil
}

// repairOf reads whether the node's preview orientation repair is done. Its
// progress lists photo ids: only the done flag is kept. A main DB from before
// node_meta, or without the key, reads as not recorded.
func repairOf(db *database.DB) (string, error) {
	v, err := db.Meta(thumbnail.OrientationRepairKey)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return "not recorded", nil
		}
		return "", err
	}
	if v == "" {
		return "not recorded", nil
	}
	var st struct {
		Done bool `json:"done"`
	}
	if json.Unmarshal([]byte(v), &st) != nil {
		return "unreadable", nil
	}
	if st.Done {
		return "done", nil
	}
	return "not finished", nil
}

// readUserLabels reads the owner's people (for the merge canon) and their
// 'user' labels; anchors are never ground truth. No people tables yet is not
// an error: missing is set.
func readUserLabels(db *sql.DB, owner string) (userLabels, error) {
	u := userLabels{canon: map[string]string{}}
	rows, err := db.Query(`SELECT id, merged_into FROM people WHERE owner_user_id = ?`, owner)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			u.missing = true
			return u, nil
		}
		return u, err
	}
	merged := map[string]string{}
	for rows.Next() {
		var id, into string
		if err := rows.Scan(&id, &into); err != nil {
			rows.Close()
			return u, err
		}
		merged[id] = into
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return u, err
	}
	u.canon = canonOf(merged)

	rows, err = db.Query(`SELECT id, photo_id, x, y, w, h, verdict, person_id, source, created_at FROM people_labels WHERE owner_user_id = ? AND source = 'user' ORDER BY created_at, id`, owner)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			u.missing = true
			return u, nil
		}
		return u, err
	}
	defer rows.Close()
	for rows.Next() {
		var l grouping.Label
		var at string
		if err := rows.Scan(&l.ID, &l.PhotoID, &l.Box.X, &l.Box.Y, &l.Box.W, &l.Box.H, &l.Verdict, &l.PersonID, &l.Source, &at); err != nil {
			return u, err
		}
		if t, err := time.Parse(labelTime, at); err == nil {
			l.CreatedAt = t.Unix()
		}
		u.labels = append(u.labels, l)
	}
	return u, rows.Err()
}

// canonOf maps every person to its canonical person, following merged_into
// (cycle-safe; a merge into a missing person stops before it).
func canonOf(merged map[string]string) map[string]string {
	canon := make(map[string]string, len(merged))
	for id := range merged {
		cur := id
		seen := map[string]bool{id: true}
		for {
			next := merged[cur]
			if _, ok := merged[next]; next == "" || !ok || seen[next] {
				break
			}
			seen[next] = true
			cur = next
		}
		canon[id] = cur
	}
	return canon
}

// floor2 rounds down to 0.01, ceil2 up; the 1e-9 absorbs binary noise.
func floor2(x float64) float64 { return math.Floor(x*100+1e-9) / 100 }
func ceil2(x float64) float64  { return math.Ceil(x*100-1e-9) / 100 }

func clamp(x, lo, hi float64) float64 { return math.Min(hi, math.Max(lo, x)) }

func quantLine(q grouping.Quantiles) string {
	return fmt.Sprintf("n=%d p10=%.3f p30=%.3f p50=%.3f p90=%.3f p99=%.3f p99.5=%.3f p99.9=%.3f max=%.3f",
		q.N, q.P10, q.P30, q.P50, q.P90, q.P99, q.P995, q.P999, q.Max)
}

func tierLines(w io.Writer, tc grouping.TierCounts, p grouping.Params) {
	fmt.Fprintf(w, "gates: QIgnore=%.2f QCore=%.2f MinWidthPx=%.0f CoreWidthPx=%.0f\n", p.QIgnore, p.QCore, p.MinWidthPx, p.CoreWidthPx)
	fmt.Fprintf(w, "core=%d attach=%d ignored=%d core share=%.3f\n", tc.Core, tc.Attach, tc.Ignored, tc.CoreShare)
}

// stageA prints the Stage A report (contract §6.13, rules §13.2 after the
// repeat) under base, the shipped Params or the p2 candidate: the sections
// in order, each measured once, then the 25 rule lines, the verdict and the
// recommended line. Rule 2 recommends QIgnore and QCore from the current
// quality quantiles (CoreWidthPx never moves) and rule 3 StrictLink
// (decideStrictLink, before the full run); every other field stays base's.
// The full run, the coverage, the attach check and the outsiders use the
// recommended Params. Sections no rule reads (burst pairs by quality and norm,
// same-photo pairs with lens data, both impurity curves, the histogram) only
// print, and SUSPECT markers stand next to the rule 1 and rule 2 tier
// failures for people; the rule lines are authoritative.
func stageA(w io.Writer, in input, base grouping.Params, workers int) {
	n := stageANumbers{Current: base.StrictLink}
	lens := func(photo string) bool { _, ok := in.lens[photo]; return ok }

	// 0. How final the index is.
	fmt.Fprintln(w, "== index state ==")
	indexStateLines(w, in.state)

	// 1. Tiers under the current Params.
	cur := grouping.TierReport(in.faces, base)
	fmt.Fprintln(w, "== tiers (current) ==")
	tierLines(w, cur, base)
	fmt.Fprintf(w, "quality %s\n", quantLine(cur.Quality))
	fmt.Fprintf(w, "width px %s\n", quantLine(cur.Width))

	// 2. Rule 2's gates: QIgnore from the quality P10, QCore from the P30.
	rec := base
	rec.QIgnore = clamp(floor2(cur.Quality.P10), minQIgnore, maxQIgnore)
	rec.QCore = clamp(floor2(cur.Quality.P30), minQCore, maxQCore)
	tiers := grouping.TierReport(in.faces, rec)
	n.Embedded, n.Core, n.Ignored = tiers.Embedded, tiers.Core, tiers.Embedded-tiers.Core-tiers.Attach
	fmt.Fprintln(w, "== tiers (recommended) ==")
	tierLines(w, tiers, rec)
	fmt.Fprintf(w, "with an embedding=%d: ignored=%d (%s) core=%d (%s)\n", n.Embedded, n.Ignored, pct(n.Ignored, n.Embedded), n.Core, pct(n.Core, n.Embedded))
	if !ignoredOK(n.Ignored, n.Embedded) {
		fmt.Fprintf(w, "TIERS SUSPECT: ignored %d of %d (%s) > %d%%\n", n.Ignored, n.Embedded, pct(n.Ignored, n.Embedded), maxIgnoredPct)
	}
	if !coreOK(n.Core, n.Embedded) {
		fmt.Fprintf(w, "TIERS SUSPECT: core %d of %d (%s) < %d%%\n", n.Core, n.Embedded, pct(n.Core, n.Embedded), minCorePct)
	}

	// 3. Rule 1 (a) and (b): the stored five-point sets.
	fmt.Fprintln(w, "== five-point sets ==")
	n.Five, n.Mirrored, n.FarFit, n.Residuals = fivePointLines(w, in, rec)
	if lim := mirroredLimit(n.Five); n.Mirrored > lim {
		fmt.Fprintf(w, "ALIGNMENT SUSPECT: mirrored five-point sets %d > %d\n", n.Mirrored, lim)
	}
	if !residualOK(n.FarFit, n.Residuals) {
		fmt.Fprintf(w, "ALIGNMENT SUSPECT: fit residual > %d px on %d of %d (more than %d%%)\n", maxFitResidual, n.FarFit, n.Residuals, maxResidualPct)
	}

	// 4. Burst siblings under the recommended gates (information only).
	recPairs := grouping.BurstPairList(in.faces, in.burstRep, rec)
	burst := grouping.QuantilesOf(burstCos(recPairs))
	fmt.Fprintln(w, "== burst pairs ==")
	fmt.Fprintln(w, quantLine(burst))
	if burst.N == 0 {
		fmt.Fprintln(w, "no burst pairs")
	}
	fmt.Fprintln(w, "== burst pairs by quality and norm ==")
	burstDetail(w, recPairs)

	// 5. Rule 1 (c): burst siblings at p1's fixed core gates.
	fixed := base
	fixed.QIgnore, fixed.QCore, fixed.MinWidthPx, fixed.CoreWidthPx = alignQIgnore, alignQCore, alignMinWidthPx, alignCoreWidthPx
	fixed.MaxYawCore, fixed.MaxPitchCore = alignMaxYaw, alignMaxPitch
	fx := fixedGateLines(w, grouping.BurstPairList(in.faces, in.burstRep, fixed))
	n.FixedPairs, n.FixedBursts, n.FixedLowCos, n.FixedP10 = fx.pairs, fx.bursts, fx.low, fx.p10

	// 6. Two faces of one photo: certain negatives (information only).
	same := grouping.SamePhotoPairs(in.faces, rec)
	fmt.Fprintln(w, "== same-photo pairs ==")
	fmt.Fprintln(w, quantLine(same))
	fmt.Fprintf(w, "old rule, P99.9 + 0.02 rounded up (information only): %.2f\n", ceil2(math.Max(0.50, same.P999+0.02)))
	fmt.Fprintln(w, "== same-photo pairs, photos with lens data ==")
	lensLines(w, in, rec)

	// 7. Rule 3's impostor level I: photos with lens data, one per moment.
	fmt.Fprintln(w, "== impostor level, photos with lens data ==")
	n.LensPairs = impostorLines(w, grouping.SamePhotoMoments(in.faces, rec, lens), fx, &n.I)

	// 8. Impurity of an unconstrained pass 1, by clusters and by faces
	// (information only).
	fmt.Fprintln(w, "== impurity curve (no same-photo constraint) ==")
	lowest := -1.0
	curve := grouping.ImpurityCurve(in.faces, rec, []float64{0.40, 0.45, 0.50, 0.55, 0.60, 0.65}, workers)
	for _, r := range curve {
		fmt.Fprintf(w, "T=%.2f visible=%d impure=%d (%.1f%%) blocked=%d singletons=%.1f%% top=%v\n",
			r.Threshold, r.Visible, r.Impure, 100*r.ImpureShare, r.Blocked, 100*r.SingletonShare, r.Top)
		if lowest < 0 && r.ImpureShare <= 0.01 { // the rule before the repeat: impure clusters <= 1%
			lowest = r.Threshold
		}
	}
	if lowest < 0 {
		fmt.Fprintln(w, "old rule, lowest T with impure clusters <= 1% (information only): none up to 0.65")
	} else {
		fmt.Fprintf(w, "old rule, lowest T with impure clusters <= 1%% (information only): %.2f\n", lowest)
	}
	fmt.Fprintln(w, "== impurity curve by faces ==")
	for _, r := range curve {
		fmt.Fprintf(w, "T=%.2f faces in visible clusters=%d in impure ones=%d (%s)\n", r.Threshold, r.VisibleFaces, r.ImpureFaces,
			pct(r.ImpureFaces, r.VisibleFaces))
	}

	// 9. Rule 3's T_v: violating faces of an unconstrained pass 1.
	fmt.Fprintln(w, "== violating faces (no same-photo constraint) ==")
	n.TV, n.TVKind = violatingLines(w, grouping.ViolatingCurve(in.faces, rec, violatingThresholds(), workers))

	// 10. Rule 3's StrictLink, decided once.
	n.Strict = decideStrictLink(strictLinkInputs{I: n.I, TV: n.TV, FixedLo: fx.lo, HaveInterval: fx.pairs > 0,
		BurstEnough: burstEnough(fx.pairs, fx.bursts), Current: base.StrictLink})
	rec.StrictLink = n.Strict.Recommended
	fmt.Fprintln(w, "== StrictLink ==")
	fmt.Fprintf(w, "L=%.2f U=%.2f current=%.2f recommended=%.2f\n", n.Strict.L, n.Strict.U, base.StrictLink, n.Strict.Recommended)

	// 11. Nearest neighbours (information only).
	fmt.Fprintln(w, "== nearest-neighbour histogram ==")
	for i, k := range grouping.NNHistogram(in.faces, rec, workers) {
		if k > 0 {
			lo := -1 + 0.05*float64(i)
			fmt.Fprintf(w, "[%.2f,%.2f) %d\n", lo, lo+0.05, k)
		}
	}

	// 12. A full run with everything recommended.
	fmt.Fprintln(w, "== full run (recommended) ==")
	res, runErr := grouping.Run(in.faces, nil, rec, workers)
	if runErr != nil {
		fmt.Fprintf(w, "run failed: %v\n", runErr)
	} else {
		st := res.Stats
		fmt.Fprintf(w, "faces=%d core=%d attach=%d ignored=%d clusters=%d visible=%d others=%d blocked=%d pass2 merges=%d attached=%d\n",
			st.Faces, st.Core, st.Attach, st.Ignored, st.Clusters, st.Visible, st.Clusters-st.Visible, st.Blocked, st.Pass2Merges, st.Attached)
		fmt.Fprintf(w, "knn=%dms pass1=%dms pass2=%dms\n", st.KNNMillis, st.Pass1Millis, st.Pass2Millis)
		sizes := make([]int, 0, len(res.Clusters))
		for _, c := range res.Clusters {
			sizes = append(sizes, len(c.Faces)+len(c.Attached))
		}
		sort.Sort(sort.Reverse(sort.IntSlice(sizes)))
		if len(sizes) > 30 {
			sizes = sizes[:30]
		}
		fmt.Fprintf(w, "top sizes: %v\n", sizes)
		fmt.Fprintf(w, "pass 2b candidates=%d refused because the identity is in the photo=%d (%s)\n",
			st.AttachCandidates, st.AttachRefused, pct(st.AttachRefused, st.AttachCandidates))
	}
	n.Candidates, n.Refused = res.Stats.AttachCandidates, res.Stats.AttachRefused

	// 13. Rule 2's coverage: the same run, one with the current Params, the
	// recurring faces, and burst siblings missed (information only).
	fmt.Fprintln(w, "== coverage (non-ignored faces) ==")
	curRes, curErr := grouping.Run(in.faces, nil, base, workers)
	coverageLine(w, "current", base, curRes, curErr)
	coverageLine(w, "recommended", rec, res, runErr)
	member := members(res)
	for _, f := range in.faces {
		if grouping.ClassifyTier(f, rec) != grouping.TierIgnored {
			n.NonIgnored++
			if !member[f.ID] {
				n.NoIdentity++
			}
		}
	}
	recurring := grouping.Recurring(in.faces, rec, workers)
	n.Recurring = len(recurring)
	for id := range recurring {
		if !member[id] {
			n.RecurringNoIdentity++
		}
	}
	fmt.Fprintf(w, "recurring faces under recommended params: %d of %d non-ignored, with no identity=%d (%s)\n",
		n.Recurring, n.NonIgnored, n.RecurringNoIdentity, pct(n.RecurringNoIdentity, n.Recurring))
	sib, sibNone := grouping.BurstSiblingsMissed(in.faces, in.burstRep, res, rec)
	fmt.Fprintf(w, "burst siblings of faces in shown groups: %d, with no identity=%d (%s)\n", sib, sibNone, pct(sibNone, sib))

	// 14. Rule 2's attach check.
	ac := grouping.AttachCheck(in.faces, in.burstRep, res, rec, workers)
	n.Attach, n.CoreNew = ac.Attach2b, ac.CoreNew
	fmt.Fprintln(w, "== attach check (certain positives, leave-moment-out) ==")
	a, c, an := ac.Attach2b, ac.CoreNew, ac.AttachNew
	fmt.Fprintf(w, "attach-tier positives (pass 2b rule): n=%d right=%d split sibling=%d wrong=%d none=%d\n", a.N, a.Right, a.Sibling, a.Wrong, a.None)
	fmt.Fprintf(w, "core positives (new-photo rule): n=%d right=%d split sibling=%d wrong=%d pending=%d\n", c.N, c.Right, c.Sibling, c.Wrong, c.None)
	fmt.Fprintf(w, "attach-tier positives (new-photo rule, information only): n=%d right=%d split sibling=%d wrong=%d pending=%d\n",
		an.N, an.Right, an.Sibling, an.Wrong, an.None)

	// 15. Rule 3's mixing checks.
	fmt.Fprintln(w, "== outsiders ==")
	n.CollisionAttached, n.Collisions = grouping.Collisions(in.faces, rec, workers)
	fmt.Fprintf(w, "free run (no same-photo checks): attached faces in visible clusters=%d collisions=%d (%s)\n",
		n.CollisionAttached, n.Collisions, pct(n.Collisions, n.CollisionAttached))
	n.Out = grouping.Outsiders(in.faces, res, rec, lens, workers)
	o := n.Out
	fmt.Fprintf(w, "contaminated visible clusters=%d\n", o.Contaminated)
	fmt.Fprintf(w, "shown groups with >= 5 faces: faces=%d isolated core=%d isolated attached=%d\n", o.GroupFaces, o.IsolatedCore, o.IsolatedAttached)
	fmt.Fprintf(w, "known outsiders: pairs=%d pass 2a=%d pass 2b=%d new-photo core=%d new-photo attach=%d\n",
		o.KnownPairs, o.Known2a, o.Known2b, o.KnownNewCore, o.KnownNewAttach)

	// 16. The rules, the verdict and the one result line.
	fmt.Fprintln(w, "== Gate A rules ==")
	lines, verdict := gateARules(n)
	for _, l := range lines {
		fmt.Fprintf(w, "%s: %s\n", l.Text, l.Status)
	}
	fmt.Fprintf(w, "Gate A verdict: %s\n", verdict)
	fmt.Fprintf(w, "recommended: QIgnore=%.2f QCore=%.2f CoreWidthPx=%.0f StrictLink=%.2f\n", rec.QIgnore, rec.QCore, rec.CoreWidthPx, rec.StrictLink)
}

// stageC prints the Stage C report (contract §6.13, cluster facts §8.3) on
// the user's own labels only.
func stageC(w io.Writer, in input, base grouping.Params, workers int) {
	if in.users.missing {
		fmt.Fprintln(w, "stage c: no user labels yet")
		return
	}
	pins, _ := grouping.Reattach(in.users.labels, in.dets, in.users.canon)
	byID := make(map[int64]grouping.Face, len(in.faces))
	for _, f := range in.faces {
		byID[f.ID] = f
	}
	var pinned []grouping.Face
	personOf := map[int64]string{}
	persons := map[string]bool{}
	for _, p := range pins {
		f, ok := byID[p.FaceID]
		if !ok || p.PersonID == "" || grouping.ClassifyTier(f, base) != grouping.TierCore {
			continue
		}
		pinned = append(pinned, f)
		personOf[f.ID] = p.PersonID
		persons[p.PersonID] = true
	}
	fmt.Fprintf(w, "user-pinned core faces: %d across %d persons\n", len(pinned), len(persons))
	if len(pinned) < minPinnedCore || len(persons) < minPersons {
		fmt.Fprintln(w, "stage c: not enough user labels")
		return
	}

	res, err := grouping.Run(in.faces, pins, base, workers)
	if err != nil {
		fmt.Fprintf(w, "run failed: %v\n", err)
		return
	}
	// AcceptLink 0.40–0.70 by 0.01 × AcceptMargin around the p2 candidate's
	// 0.55/0.05, scored as the Model of base scores (D38).
	var links []float64
	for i := 0; i <= 30; i++ {
		links = append(links, math.Round((0.40+0.01*float64(i))*100)/100)
	}
	margins := []float64{0.03, 0.05, 0.08, 0.10, 0.12}
	fmt.Fprintln(w, "== incremental leave-one-out ==")
	var best grouping.LOOResult
	bestCover := -1.0
	for _, r := range grouping.LeaveOneOut(in.faces, pins, res, base, links, margins) {
		decided := r.Right + r.Wrong
		total := decided + r.Pending
		precision, cover := 1.0, 0.0
		if decided > 0 {
			precision = float64(r.Right) / float64(decided)
		}
		if total > 0 {
			cover = float64(decided) / float64(total)
		}
		fmt.Fprintf(w, "AcceptLink=%.2f AcceptMargin=%.2f right=%d wrong=%d pending=%d precision=%.4f coverage=%.3f\n",
			r.Link, r.Margin, r.Right, r.Wrong, r.Pending, precision, cover)
		if precision >= 0.995 && cover > bestCover {
			best, bestCover = r, cover
		}
	}

	fmt.Fprintln(w, "== pairwise ROC on pinned pairs ==")
	var genuine, impostor []float64
	for i := range pinned {
		for j := i + 1; j < len(pinned); j++ {
			a, b := pinned[i], pinned[j]
			sim := float64(grouping.Dot(a.Vec, b.Vec))
			switch {
			case personOf[a.ID] != personOf[b.ID]:
				impostor = append(impostor, sim)
			case a.Moment != b.Moment:
				genuine = append(genuine, sim)
			}
		}
	}
	fmt.Fprintf(w, "genuine pairs=%d impostor pairs=%d\n", len(genuine), len(impostor))
	strict := -1.0
	for i := 0; i <= 8; i++ {
		th := math.Round((0.30+0.05*float64(i))*100) / 100
		tar, far := share(genuine, th), share(impostor, th)
		fmt.Fprintf(w, "T=%.2f TAR=%.4f FAR=%.5f\n", th, tar, far)
		if strict < 0 && far <= 0.001 {
			strict = th
		}
	}
	if bestCover < 0 {
		fmt.Fprintln(w, "no AcceptLink/AcceptMargin reaches precision 0.995")
	} else {
		fmt.Fprintf(w, "recommended: AcceptLink=%.2f AcceptMargin=%.2f (coverage %.3f)\n", best.Link, best.Margin, bestCover)
	}
	if strict < 0 {
		fmt.Fprintln(w, "no StrictLink from 0.30 to 0.70 keeps FAR <= 0.1%")
	} else {
		fmt.Fprintf(w, "recommended: StrictLink=%.2f (FAR <= 0.1%%)\n", strict)
	}
}

// share is the fraction of xs at or above th.
func share(xs []float64, th float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	n := 0
	for _, x := range xs {
		if x >= th {
			n++
		}
	}
	return float64(n) / float64(len(xs))
}
