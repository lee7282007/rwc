package main

import (
	"bytes"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/thumbnail"
)

// peopleDDL is the part of contract §5.2 that stage c reads, byte for byte.
// personal creates it from Task 6 on; IF NOT EXISTS keeps this fixture valid then.
const peopleDDL = `
CREATE TABLE IF NOT EXISTS people (
	id            TEXT PRIMARY KEY,           -- uuid v4, lowercase with dashes (github.com/google/uuid, vendored)
	owner_user_id TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL DEFAULT '',
	aliases       TEXT NOT NULL DEFAULT '[]', -- JSON []string, 称呼
	is_me         INTEGER NOT NULL DEFAULT 0,
	hidden        INTEGER NOT NULL DEFAULT 0,
	merged_into   TEXT NOT NULL DEFAULT '',   -- '' = not merged; else a people.id of the same owner
	created_at    TEXT NOT NULL,              -- UTC 2006-01-02T15:04:05Z
	updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_people_owner ON people(owner_user_id);
CREATE TABLE IF NOT EXISTS people_labels (
	id            INTEGER PRIMARY KEY,
	owner_user_id TEXT NOT NULL DEFAULT '',
	photo_id      TEXT NOT NULL,
	x             REAL NOT NULL,              -- normalized [0,1], top-left origin, oriented preview frame
	y             REAL NOT NULL,
	w             REAL NOT NULL,
	h             REAL NOT NULL,
	verdict       TEXT NOT NULL,              -- 'is' | 'is_not' | 'not_face'
	person_id     TEXT NOT NULL DEFAULT '',   -- '' only for 'not_face'
	source        TEXT NOT NULL,              -- 'user' | 'anchor'
	op_id         INTEGER NOT NULL,           -- people_ops.id that wrote it
	created_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_people_labels_owner_photo ON people_labels(owner_user_id, photo_id);`

// calibPersons are person ids in the node's format; calibNames their names.
var (
	calibPersons = []string{"3f6a1d2e-8b4c-4e7a-9c1d-6e5f4a3b2c1d", "a0c4e7f2-1b3d-4c5e-8f9a-0b1c2d3e4f5a",
		"6b2e9d41-7c0a-4f3e-b5d8-1a2b3c4d5e6f", "d7f3a1c9-2e4b-4d6f-a8c0-9e1f2a3b4c5d", "4e8b2c6a-9d1f-4a3c-8e5b-7f0a1b2c3d4e"}
	calibNames = []string{"妈妈", "爸爸", "外婆", "小明", "王阿姨"}
)

// calibState is a node state dir under construction: rwc.db made by
// database.Open (and personal.Open), faces_index.db by faces.OpenIndex and
// SaveFaces, as the node makes them. close shuts both before a report runs.
type calibState struct {
	t        *testing.T
	dir      string
	db       *database.DB
	idx      *faces.Index
	photoIDs []string
	boxOf    map[int64]grouping.Box // face → stored box
}

func calibPhotoID(n int) string {
	return fmt.Sprintf("%08x-2e7d-4c1a-8b3f-%012x", 0x7a110000+n, 0xc0de0000+n)
}

// calibVec is √rho·e_ident + √(1−rho)·e_private.
func calibVec(ident, private int, rho float64) []float32 {
	v := make([]float32, faces.EmbeddingDim)
	v[ident], v[private] = float32(math.Sqrt(rho)), float32(math.Sqrt(1-rho))
	return v
}

// calibFace is a face as the helper reports it: box w of a 1080-px preview
// (0.12 → 130 px), the given quality and yaw, five landmarks in the box.
func calibFace(x, w, quality, yaw float64, vec []float32) faces.Detected {
	return faces.Detected{Box: grouping.Box{X: x, Y: 0.25, W: w, H: 0.16}, Confidence: 0.97, Quality: quality, Yaw: yaw, Pitch: -2,
		Landmarks: [][2]float64{{x + w*0.3, 0.31}, {x + w*0.7, 0.31}, {x + w*0.5, 0.34}, {x + w*0.35, 0.37}, {x + w*0.65, 0.37}},
		Norm:      22.4, Embedding: vec}
}

// goodFace is a clear frontal face, 130 px wide.
func goodFace(x float64, vec []float32) faces.Detected { return calibFace(x, 0.12, 0.62, 5, vec) }

// newCalibState starts a state dir. withPeople also runs personal.Open and
// creates the people tables (no rows).
func newCalibState(t *testing.T, withPeople bool) *calibState {
	t.Helper()
	s := &calibState{t: t, dir: t.TempDir(), boxOf: map[int64]grouping.Box{}}
	db, err := database.Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	s.db = db
	if withPeople {
		if _, err := personal.Open(db.SQL()); err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL().Exec(peopleDDL); err != nil {
			t.Fatal(err)
		}
	}
	idx, err := faces.OpenIndex(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	s.idx = idx
	return s
}

// newPhoto adds a photo id, and the photo to the library unless gone; the
// face worker has not read it yet.
func (s *calibState) newPhoto(gone bool) string {
	s.t.Helper()
	n := len(s.photoIDs) + 1
	id := calibPhotoID(n)
	s.photoIDs = append(s.photoIDs, id)
	if !gone {
		taken := time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC).AddDate(0, 0, n)
		if err := s.db.CreatePhoto(&model.Photo{ID: id, Filename: fmt.Sprintf("IMG_%04d.HEIC", 5100+n), MimeType: "image/heic",
			Size: 2_100_000 + int64(n), Checksum: fmt.Sprintf("%016x", 0x5f3a9c0e1b200000+n), DeviceID: "d1", TakenAt: &taken}); err != nil {
			s.t.Fatal(err)
		}
	}
	return id
}

// photo adds a photo (to the library unless gone) holding dets, and saves its faces.
func (s *calibState) photo(gone bool, dets ...faces.Detected) []int64 {
	s.t.Helper()
	return s.photoReadBy(faces.DefaultInfo.Pipeline(), gone, dets...)
}

// photoReadBy is photo, with the faces saved as read by pipeline.
func (s *calibState) photoReadBy(pipeline string, gone bool, dets ...faces.Detected) []int64 {
	s.t.Helper()
	id := s.newPhoto(gone)
	ids, err := s.idx.SaveFaces(id, pipeline, faces.ModelAuraFaceV1,
		faces.ImageFaces{OK: true, Width: 1080, Height: 810, Faces: dets}, time.Now())
	if err != nil {
		s.t.Fatal(err)
	}
	for i, fid := range ids {
		if b, ok := dets[i].Box.Clamp(); ok {
			s.boxOf[fid] = b
		}
	}
	return ids
}

// lens records the lens of the photo at position n (0-based), as the face
// worker does once it read the original.
func (s *calibState) lens(n int, front bool) {
	s.t.Helper()
	if err := s.idx.SetFrontCamera(s.photoIDs[n], front); err != nil {
		s.t.Fatal(err)
	}
}

// flipped is d with its eyes and its mouth corners swapped: the mirror image
// the first helper stored for faces turned past about 90°.
func flipped(d faces.Detected) faces.Detected {
	l := d.Landmarks
	d.Landmarks = [][2]float64{l[1], l[0], l[2], l[4], l[3]}
	return d
}

// burst makes the photos at positions rep and member (0-based) one burst.
func (s *calibState) burst(rep, member int) {
	s.t.Helper()
	if err := s.db.ReplaceBurstMembers(map[string]string{s.photoIDs[rep]: s.photoIDs[rep], s.photoIDs[member]: s.photoIDs[rep]}); err != nil {
		s.t.Fatal(err)
	}
}

// bursts makes each member position's photo (0-based) one burst with its
// representative's: the main database's burst table holds them all at once.
func (s *calibState) bursts(members map[int]int) {
	s.t.Helper()
	m := map[string]string{}
	for member, rep := range members {
		m[s.photoIDs[member]], m[s.photoIDs[rep]] = s.photoIDs[rep], s.photoIDs[rep]
	}
	if err := s.db.ReplaceBurstMembers(m); err != nil {
		s.t.Fatal(err)
	}
}

func (s *calibState) close() {
	s.t.Helper()
	if err := s.idx.Close(); err != nil {
		s.t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		s.t.Fatal(err)
	}
}

// standardCalib: A ×6, B ×6, C ×4 one-face photos; A and B together in two
// photos (the same-photo pairs); a two-frame burst of D; and a face of a
// deleted photo. 23 faces, 22 of them in library photos. It returns A's
// faces in photo order.
func standardCalib(t *testing.T, withPeople bool) (*calibState, []int64) {
	t.Helper()
	s := newCalibState(t, withPeople)
	private := 100
	next := func() int { private++; return private }
	var a []int64
	for i := 0; i < 6; i++ {
		a = append(a, s.photo(false, goodFace(0.3, calibVec(0, next(), 0.7)))[0])
	}
	for i := 0; i < 6; i++ {
		s.photo(false, goodFace(0.3, calibVec(1, next(), 0.7)))
	}
	for i := 0; i < 4; i++ {
		s.photo(false, goodFace(0.3, calibVec(2, next(), 0.7)))
	}
	for i := 0; i < 2; i++ {
		s.photo(false, goodFace(0.1, calibVec(0, next(), 0.7)), goodFace(0.6, calibVec(1, next(), 0.7)))
	}
	s.photo(false, goodFace(0.4, calibVec(3, next(), 0.98)))
	s.photo(false, goodFace(0.4, calibVec(3, next(), 0.98)))
	s.burst(18, 19)
	s.photo(true, goodFace(0.3, calibVec(0, next(), 0.7)))
	s.close()
	return s, a
}

type fileStamp struct {
	size  int64
	mtime time.Time
}

func stamps(t *testing.T, dir string) map[string]fileStamp {
	t.Helper()
	out := map[string]fileStamp{}
	for _, name := range []string{"rwc.db", faces.IndexFile} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = fileStamp{fi.Size(), fi.ModTime()}
	}
	return out
}

// report runs facecalib on s at the shipped Params (see reportWith).
func report(t *testing.T, s *calibState, stage string) string {
	t.Helper()
	return reportWith(t, s, stage, "")
}

// reportWith runs facecalib on s with -params params and checks that it
// changed neither database and printed no photo id, person id or name. A
// stage a report must read as the Round 5 Step 11 script reads it
// (gateARulesInputs). With P2_DUMP_DIR set, a stage a report is also written
// to $P2_DUMP_DIR/<test name>.txt, for the p2 brief's area 4 to run Step 11
// on.
func reportWith(t *testing.T, s *calibState, stage, params string) string {
	t.Helper()
	before := stamps(t, s.dir)
	var out bytes.Buffer
	if err := run(options{StateDir: s.dir, Stage: stage, Params: params, Workers: 2, Owner: "u1", Out: &out}); err != nil {
		t.Fatalf("run -stage %s -params %q: %v", stage, params, err)
	}
	after := stamps(t, s.dir)
	for name, b := range before {
		if a := after[name]; a.size != b.size || !a.mtime.Equal(b.mtime) {
			t.Fatalf("%s changed during a read-only report: %+v → %+v", name, b, a)
		}
	}
	text := out.String()
	for _, id := range append(append([]string{}, s.photoIDs...), calibPersons...) {
		if strings.Contains(text, id) {
			t.Fatalf("the report prints an id:\n%s", text)
		}
	}
	for _, name := range calibNames {
		if strings.Contains(text, name) {
			t.Fatalf("the report prints a name:\n%s", text)
		}
	}
	// Nothing that looks like an id, a key, a path or a file name, in any
	// section: Gate A's own privacy grep (pp-task-12-brief.md Step 10), then
	// this fixture's names.
	if l := gateAPrivacy.FindString(text); l != "" {
		t.Fatalf("the report prints %q, which Gate A counts as a privacy hit:\n%s", l, text)
	}
	for _, leak := range []string{s.dir, "IMG_", ".HEIC", "rwc.db", faces.IndexFile} {
		if strings.Contains(text, leak) {
			t.Fatalf("the report prints %q:\n%s", leak, text)
		}
	}
	if stage == "a" {
		if dir := os.Getenv("P2_DUMP_DIR"); dir != "" {
			name := strings.ReplaceAll(t.Name(), "/", "_") + ".txt"
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatalf("dump the report: %v", err)
			}
		}
		gateARulesInputs(t, text)
	}
	return text
}

// gateAPrivacy is the Gate A privacy grep: a photo id (uuid), a path, or a
// key (p-…, g-…).
var gateAPrivacy = regexp.MustCompile(`(?m)[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|/Volumes/|/Users/|(^|[^A-Za-z0-9])[pg]-[0-9a-f]`)

// gateAQuant is the quantile line the Gate A rules script parses.
const gateAQuant = `n=(\d+) p10=([-\d.]+) p30=([-\d.]+) p50=([-\d.]+) p90=([-\d.]+) p99=([-\d.]+) p99\.5=([-\d.]+) p99\.9=([-\d.]+) max=([-\d.]+)`

// gateARulesHeaders are the 15 sections the Round 5 Step 11 script reads, in
// order (the p2 brief §6.8).
var gateARulesHeaders = []string{"== index state ==", "== tiers (current) ==", "== tiers (recommended) ==", "== five-point sets ==",
	"== burst pairs ==", "== burst pairs at the fixed core gates ==", "== same-photo pairs ==",
	"== impostor level, photos with lens data ==", "== violating faces (no same-photo constraint) ==",
	"== StrictLink ==", "== full run (recommended) ==", "== coverage (non-ignored faces) ==",
	"== attach check (certain positives, leave-moment-out) ==", "== outsiders ==", "== Gate A rules =="}

// gateARulesLines are the lines the Step 11 script needs, by section, as its
// regular expressions (each matches a whole line).
var gateARulesLines = []struct{ name, header, rx string }{
	{"qq", "== tiers (current) ==", `quality ` + gateAQuant},
	{"gates_cur", "== tiers (current) ==", `gates: QIgnore=(\d\.\d\d) QCore=(\d\.\d\d) MinWidthPx=(\d+) CoreWidthPx=(\d+)`},
	{"gates", "== tiers (recommended) ==", `gates: QIgnore=(\d\.\d\d) QCore=(\d\.\d\d) MinWidthPx=(\d+) CoreWidthPx=(\d+)`},
	{"emb", "== tiers (recommended) ==", `with an embedding=(\d+): ignored=(\d+) \([^)]*\) core=(\d+) \([^)]*\)`},
	{"five", "== five-point sets ==", `faces with five points: (\d+) of (\d+)`},
	{"mir", "== five-point sets ==", `mirrored \(only a reflection fits the template\): (\d+) \([^)]*\), core (\d+)`},
	{"far", "== five-point sets ==", `fit residual > 10 px: (\d+) \([^)]*\), core (\d+)`},
	{"resq", "== five-point sets ==", `fit residual px ` + gateAQuant},
	{"fxg", "== burst pairs at the fixed core gates ==", `gates: QCore=0\.30 CoreWidthPx=64 MaxYawCore=35 MaxPitchCore=30`},
	{"fxn", "== burst pairs at the fixed core gates ==", `pairs=(\d+) bursts=(\d+)`},
	{"fxq", "== burst pairs at the fixed core gates ==", gateAQuant},
	{"fx30", "== burst pairs at the fixed core gates ==", `cos < 0\.30: (\d+) of (\d+) \([^)]*\)`},
	{"impn", "== impostor level, photos with lens data ==", `one photo per moment: pairs=(\d+) moments=(\d+)`},
	{"impl", "== impostor level, photos with lens data ==", `level: (P99|11th highest)=([-\d.]+)|level: thin evidence`},
	{"impI", "== impostor level, photos with lens data ==", `I=([-\d.]+)`},
	{"tv_line", "== violating faces (no same-photo constraint) ==", `T_v=(\d\.\d\d)|T_v: none up to 0\.65|T_v: thin evidence \(no T has enough faces\)`},
	{"st", "== StrictLink ==", `L=(\d\.\d\d) U=(\d\.\d\d) current=(\d\.\d\d) recommended=(\d\.\d\d)`},
	{"run_m", "== full run (recommended) ==", `faces=(\d+) core=(\d+) attach=(\d+) ignored=(\d+) clusters=(\d+) visible=(\d+) others=(\d+) .*`},
	{"ref", "== full run (recommended) ==", `pass 2b candidates=(\d+) refused because the identity is in the photo=(\d+) \([^)]*\)`},
	{"covr", "== coverage (non-ignored faces) ==", `under recommended params .*: non-ignored=(\d+) in shown groups=(\d+) \([^)]*\) in hidden clusters=(\d+) \([^)]*\) no identity=(\d+) \([^)]*\)`},
	{"rec_", "== coverage (non-ignored faces) ==", `recurring faces under recommended params: (\d+) of (\d+) non-ignored, with no identity=(\d+) \([^)]*\)`},
	{"ap", "== attach check (certain positives, leave-moment-out) ==", `attach-tier positives \(pass 2b rule\): n=(\d+) right=(\d+) split sibling=(\d+) wrong=(\d+) none=(\d+)`},
	{"cp", "== attach check (certain positives, leave-moment-out) ==", `core positives \(new-photo rule\): n=(\d+) right=(\d+) split sibling=(\d+) wrong=(\d+) pending=(\d+)`},
	{"col", "== outsiders ==", `free run \(no same-photo checks\): attached faces in visible clusters=(\d+) collisions=(\d+) \([^)]*\)`},
	{"con", "== outsiders ==", `contaminated visible clusters=(\d+)`},
	{"iso", "== outsiders ==", `shown groups with >= 5 faces: faces=(\d+) isolated core=(\d+) isolated attached=(\d+)`},
	{"kno", "== outsiders ==", `known outsiders: pairs=(\d+) pass 2a=(\d+) pass 2b=(\d+) new-photo core=(\d+) new-photo attach=(\d+)`},
}

// gateARulesStatus is a rule line's status as the script splits it (after
// the last ": "): the statuses §6.6 allows.
var gateARulesStatus = regexp.MustCompile(`^(PASS|FAIL|ENOUGH|MEASURED|THIN EVIDENCE|NOTED \(thin evidence\)|KEEP \d\.\d\d|SET \d\.\d\d|FAIL \(L > U\))$`)

// gateARulesInputs checks a stage a report the way the Round 5 Step 11
// script (the p2 brief §7.4) reads it, so the report always parses: its 15
// sections in order, a section running to the next "== " header, the
// recommended: line or the verdict line; every line it parses, by its
// expressions, in its section; 16 violating rows, T = 0.50 … 0.65; 25 rule
// lines with a known status; "Gate A verdict:" second to last and agreeing
// with the statuses; one recommended: line, last; SUSPECT only as the two
// markers.
func gateARulesInputs(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	last := -1
	for _, h := range gateARulesHeaders {
		i := slices.Index(lines, h)
		if i <= last {
			t.Fatalf("Step 11: section %q missing or out of order:\n%s", h, out)
		}
		last = i
	}
	section := func(h string) []string {
		var sec []string
		for _, l := range lines[slices.Index(lines, h)+1:] {
			if strings.HasPrefix(l, "== ") || strings.HasPrefix(l, "recommended: ") || strings.HasPrefix(l, "Gate A verdict: ") {
				break
			}
			sec = append(sec, l)
		}
		return sec
	}
	for _, need := range gateARulesLines {
		rx := regexp.MustCompile(`^(?:` + need.rx + `)$`)
		if !slices.ContainsFunc(section(need.header), rx.MatchString) {
			t.Fatalf("Step 11: %s (%s) missing in %q:\n%s", need.name, need.rx, need.header, out)
		}
	}
	row := regexp.MustCompile(`^T=(\d\.\d\d) faces in visible clusters=(\d+) violating=(\d+) wilson upper=[-\d.]+%$`)
	var ts []string
	for _, l := range section("== violating faces (no same-photo constraint) ==") {
		if m := row.FindStringSubmatch(l); m != nil {
			ts = append(ts, m[1])
		}
	}
	var want []string
	for k := 0; k <= 15; k++ {
		want = append(want, fmt.Sprintf("%.2f", 0.50+0.01*float64(k)))
	}
	if !slices.Equal(ts, want) {
		t.Fatalf("Step 11: violating rows at T %v, want 0.50 … 0.65:\n%s", ts, out)
	}
	rules := section("== Gate A rules ==")
	verdict := "GO"
	for _, l := range rules {
		i := strings.LastIndex(l, ": ")
		if i < 0 || !strings.HasPrefix(l, "rule ") || !gateARulesStatus.MatchString(l[i+2:]) {
			t.Fatalf("Step 11: %q is no rule line with a known status:\n%s", l, out)
		}
		switch st := l[i+2:]; {
		case strings.HasPrefix(st, "FAIL"):
			verdict = "NO-GO"
		case st == "THIN EVIDENCE" && verdict == "GO":
			verdict = "ASK"
		}
	}
	if len(rules) != 25 {
		t.Fatalf("Step 11: %d rule lines, want 25:\n%s", len(rules), out)
	}
	if n := len(lines); n < 2 || lines[n-2] != "Gate A verdict: "+verdict {
		t.Fatalf("Step 11: want %q second to last:\n%s", "Gate A verdict: "+verdict, out)
	}
	for _, l := range lines {
		if strings.Contains(l, "SUSPECT") && !strings.HasPrefix(l, "TIERS SUSPECT: ") && !strings.HasPrefix(l, "ALIGNMENT SUSPECT: ") {
			t.Fatalf("Step 11: %q would read as a flag:\n%s", l, out)
		}
	}
	recs := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "recommended: ") {
			recs++
		}
	}
	if recs != 1 || !regexp.MustCompile(`^recommended: QIgnore=(\d\.\d\d) QCore=(\d\.\d\d) CoreWidthPx=(\d+) StrictLink=(\d\.\d\d)$`).MatchString(lines[len(lines)-1]) {
		t.Fatalf("Step 11: want one recommended: line, last:\n%s", out)
	}
}

// ruleStatus is the status of the rule line of out that starts with prefix.
func ruleStatus(t *testing.T, out, prefix string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l[strings.LastIndex(l, ": ")+2:]
		}
	}
	t.Fatalf("no rule line starts with %q:\n%s", prefix, out)
	return ""
}

// recommendedLine is the last line Stage A prints for the given values.
func recommendedLine(qIgnore, qCore, coreWidth, strict float64) string {
	return fmt.Sprintf("\nrecommended: QIgnore=%.2f QCore=%.2f CoreWidthPx=%.0f StrictLink=%.2f\n", qIgnore, qCore, coreWidth, strict)
}

// Stage A on the standard library, at the shipped Params: every section in
// order, the old rules' numbers as information, and the recommendation. Its
// one burst pair is thin evidence for rule 1 (c), and its 20 faces in
// visible clusters are too few for T_v (381 at least), so the verdict asks;
// without lens data and with few positives the impostor level and the attach
// check are noted, not judged. Every quality is 0.62: both quality gates hit
// their clamps, and CoreWidthPx and StrictLink stay as shipped (thin burst
// evidence leaves U at 0.65).
func TestStageAReportsEverySectionAndTheRecommendation(t *testing.T) {
	s, _ := standardCalib(t, false)
	out := report(t, s, "a")
	base := grouping.ParamsAuraFaceV1
	if !strings.HasPrefix(out, "faces in the library: 22 (space auraface-v1, params "+base.Version+")\n") {
		t.Fatalf("first line; want 22 library faces (the deleted photo's face dropped):\n%s", out)
	}
	at := 0
	for _, h := range []string{"== index state ==", "== tiers (current) ==", "== tiers (recommended) ==", "== five-point sets ==", "== burst pairs ==",
		"== burst pairs by quality and norm ==", "== burst pairs at the fixed core gates ==", "== same-photo pairs ==",
		"== same-photo pairs, photos with lens data ==", "== impostor level, photos with lens data ==",
		"== impurity curve (no same-photo constraint) ==", "== impurity curve by faces ==", "== violating faces (no same-photo constraint) ==",
		"== StrictLink ==", "== nearest-neighbour histogram ==", "== full run (recommended) ==", "== coverage (non-ignored faces) ==",
		"== attach check (certain positives, leave-moment-out) ==", "== outsiders ==", "== Gate A rules =="} {
		i := strings.Index(out[at:], "\n"+h+"\n")
		if i < 0 {
			t.Fatalf("section %q missing or out of order:\n%s", h, out)
		}
		at += i + 1
	}
	for _, want := range []string{
		"\n== burst pairs ==\nn=1 p10=0.980 ", // one burst pair, cos 0.98
		"\n== same-photo pairs ==\nn=2 p10=0.000 ",
		"\nold rule, P99.9 + 0.02 rounded up (information only): 0.50\n",
		"\nold rule, lowest T with impure clusters <= 1% (information only): 0.40\n", // A and B never mix
		"\nwith an embedding=22: ignored=0 (0.0%) core=22 (100.0%)\n",
		"\n== burst pairs at the fixed core gates ==\ngates: QCore=0.30 CoreWidthPx=64 MaxYawCore=35 MaxPitchCore=30\npairs=1 bursts=1\nn=1 p10=0.980 ",
		"\none photo per moment: pairs=0 moments=0\nlevel: thin evidence\nI=0.500\nfixed-gate burst pairs below the level: thin evidence\n",
		"\nT_v: thin evidence (no T has enough faces)\n== StrictLink ==\n" + fmt.Sprintf("L=0.50 U=0.65 current=%.2f recommended=%.2f\n", base.StrictLink, base.StrictLink),
		"clusters=4 visible=3 others=1 ", // A, B, C shown; D is one burst
		"\nGate A verdict: ASK\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	for prefix, want := range map[string]string{
		"rule 1 (c) evidence":                    "THIN EVIDENCE",
		"rule 1 (c) cos":                         "THIN EVIDENCE",
		"rule 1 (c) p10":                         "THIN EVIDENCE",
		"rule 3 impurity":                        "THIN EVIDENCE",
		"rule 3 impostor level":                  "NOTED (thin evidence)",
		"rule 2 attach check: attach-tier right": "NOTED (thin evidence)",
		"rule 2 attach check: attach-tier wrong": "NOTED (thin evidence)",
		"rule 2 attach check: core pending":      "NOTED (thin evidence)",
		"rule 2 attach check: core wrong":        "NOTED (thin evidence)",
		"rule 3 StrictLink":                      fmt.Sprintf("KEEP %.2f", base.StrictLink),
		"rule 2 coverage: no identity":           "PASS",
	} {
		if got := ruleStatus(t, out, prefix); got != want {
			t.Errorf("%q: %s, want %s:\n%s", prefix, got, want, out)
		}
	}
	if !strings.HasSuffix(out, recommendedLine(0.15, 0.40, base.CoreWidthPx, base.StrictLink)) {
		t.Fatalf("last line is not the recommendation:\n%s", out)
	}
	if strings.Contains(out, "SUSPECT") {
		t.Fatalf("clean synthetic data flagged:\n%s", out)
	}
}

// The tier rule of contract §13.2 rule 2: QIgnore from the quality P10
// clamped to [0.05, 0.15], QCore from the P30 clamped to [0.30, 0.40], both
// rounded down to 0.01, and CoreWidthPx never lowered: here P10 0.083 gives
// 0.08, P30 0.254 is clamped up to 0.30, and the seven 48-px faces stay
// attach. Six of the 20 faces with an embedding are core (30%) and none is
// ignored, so the tiers are no suspects; a 21st face without an embedding
// is ignored, but rule 2 counts only the faces with one.
func TestStageANeverLowersCoreWidth(t *testing.T) {
	s := newCalibState(t, false)
	quality := []float64{0.081, 0.083, 0.086, 0.24, 0.251, 0.254, 0.257}
	for len(quality) < 20 {
		quality = append(quality, 0.60)
	}
	for i, q := range quality {
		w := 0.12 // 130 px
		if i >= 7 && i < 14 {
			w = (48.1 + 0.1*float64(i-7)) / 1080 // 48.1–48.7 px
		}
		s.photo(false, calibFace(0.3, w, q, 5, calibVec(i, 100+i, 0.7)))
	}
	s.photo(false, calibFace(0.3, 0.12, 0.6, 5, nil))
	s.close()
	out := report(t, s, "a")
	base := grouping.ParamsAuraFaceV1
	want := fmt.Sprintf("== tiers (recommended) ==\ngates: QIgnore=0.08 QCore=0.30 MinWidthPx=40 CoreWidthPx=%.0f\ncore=6 attach=14 ignored=1 core share=0.300\n"+
		"with an embedding=20: ignored=0 (0.0%%) core=6 (30.0%%)\n== five-point sets ==\n", base.CoreWidthPx)
	if !strings.Contains(out, want) {
		t.Fatalf("report lacks %q:\n%s", want, out)
	}
	if !strings.HasSuffix(out, recommendedLine(0.08, 0.30, base.CoreWidthPx, base.StrictLink)) || strings.Contains(out, "SUSPECT") {
		t.Fatalf("recommendation:\n%s", out)
	}
	for _, prefix := range []string{"rule 2 tiers: ignored", "rule 2 tiers: core"} {
		if got := ruleStatus(t, out, prefix); got != "PASS" {
			t.Errorf("%q: %s, want PASS", prefix, got)
		}
	}
}

// What the rules flag and cannot fix: six mirrored five-point sets among 20
// (the limit is max(5, 0.1%) = 5; their fit residual is 20.6 px, so rule 1
// (b) fails too), and 16 faces turned 40° away, which leaves 4 of 20 core
// (under 25%). Both markers print beside the failing rules, and the verdict
// is NO-GO.
func TestStageAFlagsTiersAndAlignmentItCannotFix(t *testing.T) {
	s := newCalibState(t, false)
	for i := 0; i < 20; i++ {
		yaw := 5.0
		if i < 16 {
			yaw = 40
		}
		d := calibFace(0.3, 0.12, 0.6, yaw, calibVec(i, 100+i, 0.7))
		if i < 6 {
			d = flipped(d)
		}
		s.photo(false, d)
	}
	s.close()
	out := report(t, s, "a")
	for _, want := range []string{
		"\nALIGNMENT SUSPECT: mirrored five-point sets 6 > 5\n",
		"\nALIGNMENT SUSPECT: fit residual > 10 px on 6 of 20 (more than 2%)\n",
		"\nTIERS SUSPECT: core 4 of 20 (20.0%) < 25%\n",
		"\nrule 1 (a) mirrored five-point sets: 6, limit 5: FAIL\n",
		"\nrule 2 tiers: core 4 of 20, floor 25%: FAIL\n",
		"\nGate A verdict: NO-GO\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "TIERS SUSPECT: ignored") {
		t.Fatalf("no face is ignored, yet the ignored share is flagged:\n%s", out)
	}
	if !strings.HasSuffix(out, recommendedLine(0.15, 0.40, grouping.ParamsAuraFaceV1.CoreWidthPx, grouping.ParamsAuraFaceV1.StrictLink)) {
		t.Fatalf("recommendation:\n%s", out)
	}
}

// Rule 1 (c) reads burst pairs at p1's fixed core gates (QCore 0.30, 64 px,
// 35°/30°), whatever rule 2 recommends: three two-frame bursts at quality
// 0.35 are attach under the recommended QCore 0.40 (20 faces at 0.62 put the
// P30 there), so the recommended gates see no burst pair, while the fixed
// gates see all three.
func TestStageAChecksAlignmentAtTheFixedCoreGates(t *testing.T) {
	s := newCalibState(t, false)
	for i := 0; i < 20; i++ {
		s.photo(false, goodFace(0.3, calibVec(0, 100+i, 0.7)))
	}
	members := map[int]int{}
	for b := 0; b < 3; b++ {
		s.photo(false, calibFace(0.4, 0.12, 0.35, 5, calibVec(1+b, 200+b, 0.98)))
		s.photo(false, calibFace(0.4, 0.12, 0.35, 5, calibVec(1+b, 210+b, 0.98)))
		members[len(s.photoIDs)-1] = len(s.photoIDs) - 2
	}
	s.bursts(members)
	s.close()
	out := report(t, s, "a")
	for _, want := range []string{
		"\ngates: QIgnore=0.15 QCore=0.40 MinWidthPx=40 CoreWidthPx=",
		"\n== burst pairs ==\nn=0 p10=0.000 p30=0.000 p50=0.000 p90=0.000 p99=0.000 p99.5=0.000 p99.9=0.000 max=0.000\nno burst pairs\n",
		"\n== burst pairs at the fixed core gates ==\ngates: QCore=0.30 CoreWidthPx=64 MaxYawCore=35 MaxPitchCore=30\npairs=3 bursts=3\nn=3 p10=0.980 ",
		"\nrule 1 (c) evidence: 3 burst pairs from 3 bursts, need 200 from 100: THIN EVIDENCE\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
}

// Rule 3 sets StrictLink from the impostor level of the lens photos, one
// photo per moment: 200 photos of two faces each (400 faces), 30 pairs at cos
// 0.575 and 170 at 0.10. With 200 pairs the level is the 11th highest, 0.575,
// and every moment resample keeps it, so I = 0.575 + 0.02 = 0.595 and L =
// 0.60: above 0.56, the highest StrictLink Stage B can ship, and below U =
// 0.65 (no burst pairs). So L is recommended and the rule line says SET,
// whatever ships.
func TestStageARaisesStrictLinkAboveTheImpostorLevel(t *testing.T) {
	s := newCalibState(t, false)
	for k := 0; k < 200; k++ {
		x := 0.10
		if k < 30 {
			x = 0.575
		}
		s.photo(false, goodFace(0.1, calibVec(2*k, 2*k+1, 1)), goodFace(0.6, calibVec(2*k, 2*k+1, x*x)))
		s.lens(k, k%2 == 0)
	}
	s.close()
	out := report(t, s, "a")
	cur := grouping.ParamsAuraFaceV1.StrictLink
	for _, want := range []string{
		"\n== impostor level, photos with lens data ==\none photo per moment: pairs=200 moments=200\nlevel: 11th highest=0.575\n" +
			"95% interval, 2000 moment resamples, seed 20261007: [0.575, 0.575]\nI=0.595\n",
		fmt.Sprintf("\n== StrictLink ==\nL=0.60 U=0.65 current=%.2f recommended=0.60\n", cur),
		fmt.Sprintf("\nrule 3 StrictLink: L=0.60 U=0.65 current %.2f: SET 0.60\n", cur),
		"\nrule 3 impostor level: I=0.595: MEASURED\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, recommendedLine(0.15, 0.40, grouping.ParamsAuraFaceV1.CoreWidthPx, 0.60)) {
		t.Fatalf("recommendation:\n%s", out)
	}
}

// The Gate A follow-up diagnostics, on a library built for them (photo
// positions in brackets): A ×6 [0–5], B ×6 [6–11], A and B together [12, 13];
// a two-frame burst of D [14, 15]; C, core, stored mirrored [16]; a stranger
// turned 40° (attach), stored mirrored [17]; X at quality 0.35 [18], core
// under p1's QCore 0.30 but attach under the recommended 0.40; A turned 40°
// [19], attach, which joins A; and a 30-px face without points [20], ignored.
// Photos 0, 12 and 13 have lens data. 23 faces, 22 with five points and 22
// not ignored. Every quality but X's is 0.62, so the recommendation is
// QIgnore 0.15 and QCore 0.40, with the shipped CoreWidthPx and StrictLink.
// Two mirrored sets of 22 fit the template worse than 10 px: rule 1 (b)
// fails (9.1% > 2%), so the verdict is NO-GO.
func TestStageAPrintsTheDiagnostics(t *testing.T) {
	s := newCalibState(t, false)
	private := 100
	next := func() int { private++; return private }
	for i := 0; i < 6; i++ {
		s.photo(false, goodFace(0.3, calibVec(0, next(), 0.7)))
	}
	for i := 0; i < 6; i++ {
		s.photo(false, goodFace(0.3, calibVec(1, next(), 0.7)))
	}
	for i := 0; i < 2; i++ {
		s.photo(false, goodFace(0.1, calibVec(0, next(), 0.7)), goodFace(0.6, calibVec(1, next(), 0.7)))
	}
	s.photo(false, goodFace(0.4, calibVec(3, next(), 0.98)))
	s.photo(false, goodFace(0.4, calibVec(3, next(), 0.98)))
	s.photo(false, flipped(goodFace(0.4, calibVec(2, next(), 0.7))))
	s.photo(false, flipped(calibFace(0.4, 0.12, 0.62, 40, calibVec(42, next(), 0.7))))
	s.photo(false, calibFace(0.4, 0.12, 0.35, 5, calibVec(40, next(), 0.7)))
	s.photo(false, calibFace(0.4, 0.12, 0.62, 40, calibVec(0, next(), 0.7)))
	bare := calibFace(0.4, 30.0/1080, 0.62, 5, calibVec(41, next(), 0.7))
	bare.Landmarks = nil
	s.photo(false, bare)
	s.burst(14, 15)
	s.lens(0, false)
	s.lens(12, true)
	s.lens(13, false)
	s.close()
	out := report(t, s, "a")
	base := grouping.ParamsAuraFaceV1

	at := 0
	for _, h := range []string{"== tiers (recommended) ==", "== five-point sets ==", "== burst pairs ==", "== burst pairs by quality and norm ==",
		"== burst pairs at the fixed core gates ==", "== same-photo pairs ==", "== same-photo pairs, photos with lens data ==",
		"== impostor level, photos with lens data ==", "== impurity curve (no same-photo constraint) ==", "== impurity curve by faces ==",
		"== violating faces (no same-photo constraint) ==", "== StrictLink ==", "== nearest-neighbour histogram ==", "== full run (recommended) ==",
		"== coverage (non-ignored faces) ==", "== attach check (certain positives, leave-moment-out) ==", "== outsiders ==", "== Gate A rules =="} {
		i := strings.Index(out[at:], "\n"+h+"\n")
		if i < 0 {
			t.Fatalf("section %q missing or out of order:\n%s", h, out)
		}
		at += i + 1
	}
	for _, want := range []string{
		// Under the recommended gates X is attach and the 30-px face ignored.
		"\ncore=19 attach=3 ignored=1 core share=0.826\nwith an embedding=23: ignored=1 (4.3%) core=19 (82.6%)\n== five-point sets ==\n",
		// Calibration faces fit the template to 1.831 px; their mirror
		// images to 20.584 px (both computed independently).
		"\n== five-point sets ==\nfaces with five points: 22 of 23\n" +
			"mirrored (only a reflection fits the template): 2 (9.1%), core 1\n" +
			"fit residual > 10 px: 2 (9.1%), core 1\n" +
			"fit residual px n=22 p10=1.831 p30=1.831 p50=1.831 p90=1.831 p99=20.584 p99.5=20.584 p99.9=20.584 max=20.584\n" +
			"ALIGNMENT SUSPECT: fit residual > 10 px on 2 of 22 (more than 2%)\n== burst pairs ==\n",
		"\n== burst pairs by quality and norm ==\nboth quality >= 0.35: n=1 p10=0.980 p50=0.980\n" +
			"both quality >= 0.40: n=1 p10=0.980 p50=0.980\nboth quality >= 0.45: n=1 p10=0.980 p50=0.980\n" +
			"cos < 0.30: 0 of 1 (0.0%); cos < 0.50: 0 of 1 (0.0%)\n",
		"\nlower norm >= 22: n=1 p10=0.980 p50=0.980, cos < 0.50: 0 of 1 (0.0%)\n",
		// D's burst pair is core at the fixed gates too: one pair, thin evidence.
		"\n== burst pairs at the fixed core gates ==\ngates: QCore=0.30 CoreWidthPx=64 MaxYawCore=35 MaxPitchCore=30\npairs=1 bursts=1\n" +
			"n=1 p10=0.980 p30=0.980 p50=0.980 p90=0.980 p99=0.980 p99.5=0.980 p99.9=0.980 max=0.980\ncos < 0.30: 0 of 1 (0.0%)\n" +
			"p10 95% interval, 2000 burst resamples, seed 20261007: [0.980, 0.980]\n== same-photo pairs ==\n",
		"\nold rule, P99.9 + 0.02 rounded up (information only): 0.50\n",
		"\n== same-photo pairs, photos with lens data ==\nphotos with lens data: 3 of 21\n" +
			"all pairs: n=2 p10=0.000 ",
		"\none photo per moment: n=2 p10=0.000 ",
		"\nmax per moment: n=2 p10=0.000 ",
		"\n== impostor level, photos with lens data ==\none photo per moment: pairs=2 moments=2\nlevel: thin evidence\nI=0.500\n" +
			"fixed-gate burst pairs below the level: thin evidence\n",
		"\n== impurity curve by faces ==\nT=0.40 faces in visible clusters=16 in impure ones=0 (0.0%)\n",
		"\nT=0.65 faces in visible clusters=16 in impure ones=0 (0.0%)\n",
		// A's 8 core faces and B's 8 at every T; WilsonUpper(0, 16) = 19.36%.
		"\n== violating faces (no same-photo constraint) ==\nT=0.50 faces in visible clusters=16 violating=0 wilson upper=19.36%\n",
		"\nT=0.65 faces in visible clusters=16 violating=0 wilson upper=19.36%\nT_v: thin evidence (no T has enough faces)\n",
		fmt.Sprintf("\n== StrictLink ==\nL=0.50 U=0.65 current=%.2f recommended=%.2f\n", base.StrictLink, base.StrictLink),
		// The turned A is pass 2b's one candidate.
		"\npass 2b candidates=1 refused because the identity is in the photo=0 (0.0%)\n== coverage (non-ignored faces) ==\n",
		// Shown: A's 8 core faces and the turned A, B's 8. Hidden: D's two
		// frames, C, and under p1 X. No identity: the stranger, and under the
		// recommendation X. A's 9 and B's 8 recur. D's burst is no shown group.
		"\n== coverage (non-ignored faces) ==\n" +
			fmt.Sprintf("under current params QIgnore=%.2f QCore=%.2f CoreWidthPx=%.0f StrictLink=%.2f: ", base.QIgnore, base.QCore, base.CoreWidthPx, base.StrictLink) +
			"non-ignored=22 in shown groups=17 (77.3%) in hidden clusters=4 (18.2%) no identity=1 (4.5%)\n" +
			fmt.Sprintf("under recommended params QIgnore=0.15 QCore=0.40 CoreWidthPx=%.0f StrictLink=%.2f: ", base.CoreWidthPx, base.StrictLink) +
			"non-ignored=22 in shown groups=17 (77.3%) in hidden clusters=3 (13.6%) no identity=2 (9.1%)\n" +
			"recurring faces under recommended params: 17 of 22 non-ignored, with no identity=0 (0.0%)\n" +
			"burst siblings of faces in shown groups: 0, with no identity=0 (-)\n",
		// D's cluster has 2 core faces: no eligible T, so no case.
		"\n== attach check (certain positives, leave-moment-out) ==\n" +
			"attach-tier positives (pass 2b rule): n=0 right=0 split sibling=0 wrong=0 none=0\n" +
			"core positives (new-photo rule): n=0 right=0 split sibling=0 wrong=0 pending=0\n" +
			"attach-tier positives (new-photo rule, information only): n=0 right=0 split sibling=0 wrong=0 pending=0\n",
		// The turned A is the free run's one attached face; A (9) and B (8)
		// are the groups of >= 5; photos 12 and 13 give 4 known pairs.
		"\n== outsiders ==\nfree run (no same-photo checks): attached faces in visible clusters=1 collisions=0 (0.0%)\n" +
			"contaminated visible clusters=0\nshown groups with >= 5 faces: faces=17 isolated core=0 isolated attached=0\n" +
			"known outsiders: pairs=4 pass 2a=0 pass 2b=0 new-photo core=0 new-photo attach=0\n== Gate A rules ==\n",
		"\nrule 1 (b) fit residual > 10 px: 2 of 22, limit 2%: FAIL\n",
		"\nGate A verdict: NO-GO\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, recommendedLine(0.15, 0.40, base.CoreWidthPx, base.StrictLink)) {
		t.Fatalf("recommendation:\n%s", out)
	}
	if strings.Contains(out, "TIERS SUSPECT") || strings.Contains(out, "ALIGNMENT SUSPECT: mirrored") {
		t.Fatalf("only the fit residual is a suspect here:\n%s", out)
	}
}

// -params p2 evaluates the auraface-v1/p2 candidate (Gate A Round 5); the
// default, and "shipped", evaluate the shipped set; anything else is an
// error.
func TestRunEvaluatesTheP2CandidateOnRequest(t *testing.T) {
	s, _ := standardCalib(t, false)
	for params, version := range map[string]string{"p2": grouping.ParamsAuraFaceV1P2.Version, "": grouping.ParamsAuraFaceV1.Version, "shipped": grouping.ParamsAuraFaceV1.Version} {
		if out := reportWith(t, s, "a", params); !strings.HasPrefix(out, "faces in the library: 22 (space auraface-v1, params "+version+")\n") {
			t.Errorf("-params %q: first line names another set (want %s):\n%s", params, version, out)
		}
	}
	if out := reportWith(t, s, "a", "p2"); !strings.HasSuffix(out, recommendedLine(0.15, 0.40, grouping.ParamsAuraFaceV1P2.CoreWidthPx, grouping.ParamsAuraFaceV1P2.StrictLink)) {
		t.Errorf("-params p2: recommendation not from the candidate:\n%s", out)
	}
	if err := run(options{StateDir: s.dir, Stage: "a", Params: "p3"}); err == nil || err.Error() != `-params "p3": want shipped or p2` {
		t.Errorf("-params p3: %v", err)
	}
}

// goLibrary is a library on which every Gate A rule has its evidence and
// passes at the candidate (the p2 brief §6.7): 20 persons with orthogonal
// centres, each face √0.7·centre + √0.3·private (private parts random, off the
// centres' axes: cos about 0.70 within a person, about 0 across). Per person:
// 30 frontal one-face photos at quality 0.305 (core; they put the quality P30
// at 0.305, so QCore is 0.30) and 15 at 0.25 (attach; the P10 is 0.25, so
// QIgnore clamps to 0.15); 5 three-photo bursts (rep and 2 members on one
// box, quality 0.8, members √0.85·rep + √0.15·new: cos 0.92 to the rep) —
// 200 fixed-gate pairs from 100 bursts; 3 two-photo bursts whose member is
// turned 40° (attach by yaw alone, never a fixed-gate pair) — 60 attach-tier
// positives. And 200 lens photos holding faces of two persons: 200
// one-per-moment pairs at cos about 0. 1,720 faces: 1,360 core, 360 attach.
func goLibrary(t *testing.T) *calibState {
	t.Helper()
	s := newCalibState(t, false)
	const persons = 20
	rng := rand.New(rand.NewPCG(20261007, 7))
	unit := func() []float64 { // random, off the persons' axes
		v := make([]float64, faces.EmbeddingDim)
		var ss float64
		for i := persons; i < len(v); i++ {
			v[i] = rng.NormFloat64()
			ss += v[i] * v[i]
		}
		for i := range v {
			v[i] /= math.Sqrt(ss)
		}
		return v
	}
	mix := func(a float64, x []float64, b float64, y []float64) []float64 {
		v := make([]float64, len(x))
		var ss float64
		for i := range v {
			v[i] = a*x[i] + b*y[i]
			ss += v[i] * v[i]
		}
		for i := range v {
			v[i] /= math.Sqrt(ss)
		}
		return v
	}
	person := func(p int) []float64 {
		c := make([]float64, faces.EmbeddingDim)
		c[p] = 1
		return mix(math.Sqrt(0.7), c, math.Sqrt(0.3), unit())
	}
	f32 := func(v []float64) []float32 {
		out := make([]float32, len(v))
		for i, x := range v {
			out[i] = float32(x)
		}
		return out
	}
	const w = 120.0 / 1080 // 120 px
	members := map[int]int{}
	for p := 0; p < persons; p++ {
		for i := 0; i < 30; i++ {
			s.photo(false, calibFace(0.3, w, 0.305, 5, f32(person(p))))
		}
		for i := 0; i < 15; i++ {
			s.photo(false, calibFace(0.3, w, 0.25, 5, f32(person(p))))
		}
		for b := 0; b < 5; b++ {
			rep := person(p)
			s.photo(false, calibFace(0.3, w, 0.8, 5, f32(rep)))
			r := len(s.photoIDs) - 1
			for m := 0; m < 2; m++ {
				s.photo(false, calibFace(0.3, w, 0.8, 5, f32(mix(math.Sqrt(0.85), rep, math.Sqrt(0.15), unit()))))
				members[len(s.photoIDs)-1] = r
			}
		}
		for b := 0; b < 3; b++ {
			rep := person(p)
			s.photo(false, calibFace(0.3, w, 0.8, 5, f32(rep)))
			s.photo(false, calibFace(0.3, w, 0.8, 40, f32(mix(math.Sqrt(0.85), rep, math.Sqrt(0.15), unit()))))
			members[len(s.photoIDs)-1] = len(s.photoIDs) - 2
		}
	}
	for k := 0; k < 200; k++ {
		s.photo(false, calibFace(0.1, w, 0.8, 5, f32(person(k%persons))), calibFace(0.6, w, 0.8, 5, f32(person((k+7)%persons))))
		s.lens(len(s.photoIDs)-1, k%2 == 0)
	}
	s.bursts(members)
	s.close()
	return s
}

// On a library with enough evidence for every rule, Stage A at -params p2
// says GO and recommends the candidate's own gates and StrictLink.
func TestStageAGoesOnALibraryWithEnoughEvidence(t *testing.T) {
	s := goLibrary(t)
	out := reportWith(t, s, "a", "p2")
	p2 := grouping.ParamsAuraFaceV1P2
	if !strings.HasPrefix(out, "faces in the library: 1720 (space auraface-v1, params "+p2.Version+")\n") {
		t.Fatalf("first line:\n%s", out[:min(len(out), 200)])
	}
	for _, want := range []string{
		"\nwith an embedding=1720: ignored=0 (0.0%) core=1360 (79.1%)\n",
		"\n== burst pairs at the fixed core gates ==\ngates: QCore=0.30 CoreWidthPx=64 MaxYawCore=35 MaxPitchCore=30\npairs=200 bursts=100\n",
		"\none photo per moment: pairs=200 moments=200\nlevel: 11th highest=",
		"\nT_v=0.50\n",
		"\nattach-tier positives (pass 2b rule): n=60 right=60 split sibling=0 wrong=0 none=0\n",
		"\ncore positives (new-photo rule): n=400 right=400 split sibling=0 wrong=0 pending=0\n",
		"\nfree run (no same-photo checks): attached faces in visible clusters=360 collisions=0 (0.0%)\n" +
			"contaminated visible clusters=0\n",
		"\nknown outsiders: pairs=400 pass 2a=0 pass 2b=0 new-photo core=0 new-photo attach=0\n",
		"\nrecurring faces under recommended params: 1720 of 1720 non-ignored, with no identity=0 (0.0%)\n",
		"\nGate A verdict: GO\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	rules := out[strings.Index(out, "\n== Gate A rules ==\n"):]
	for _, l := range strings.Split(strings.TrimSpace(rules), "\n")[1:26] {
		switch st := l[strings.LastIndex(l, ": ")+2:]; st {
		case "PASS", "ENOUGH", "MEASURED", fmt.Sprintf("KEEP %.2f", p2.StrictLink):
		default:
			t.Errorf("%q: want PASS, ENOUGH, MEASURED or KEEP", l)
		}
	}
	for _, prefix := range []string{"rule 2 coverage: no identity 0 of", "rule 3 refused: 0 of", "rule 3 collisions: 0 of", "rule 3 contamination: 0 clusters",
		"rule 3 isolated core: 0 of", "rule 3 isolated attached: 0 of", "rule 3 known outsiders, pass 2b: 0 of 400"} {
		ruleStatus(t, out, prefix)
	}
	if !strings.HasSuffix(out, recommendedLine(0.15, 0.30, p2.CoreWidthPx, p2.StrictLink)) {
		t.Fatalf("recommendation:\n%s", out)
	}
}

// The burst breakdown: quality floors on both faces, the low tail, and the
// lower raw norm in bands (H6's bands, and the norm >= 16 gate it proposed).
func TestBurstDetailLines(t *testing.T) {
	var b strings.Builder
	burstDetail(&b, []grouping.BurstPair{
		{Cos: 0.20, MinQuality: 0.30, MinNorm: 10},
		{Cos: 0.45, MinQuality: 0.36, MinNorm: 13},
		{Cos: 0.70, MinQuality: 0.41, MinNorm: 16.5},
		{Cos: 0.85, MinQuality: 0.46, MinNorm: 19},
		{Cos: 0.90, MinQuality: 0.50, MinNorm: 25},
		{Cos: 0.95, MinQuality: 0.40, MinNorm: 0},
	})
	want := `both quality >= 0.35: n=5 p10=0.450 p50=0.850
both quality >= 0.40: n=4 p10=0.700 p50=0.850
both quality >= 0.45: n=2 p10=0.850 p50=0.850
cos < 0.30: 1 of 6 (16.7%); cos < 0.50: 2 of 6 (33.3%)
lower norm < 12: n=1 p10=0.200 p50=0.200, cos < 0.50: 1 of 1 (100.0%)
lower norm 12-15: n=1 p10=0.450 p50=0.450, cos < 0.50: 1 of 1 (100.0%)
lower norm 15-18: n=1 p10=0.700 p50=0.700, cos < 0.50: 0 of 1 (0.0%)
lower norm 18-22: n=1 p10=0.850 p50=0.850, cos < 0.50: 0 of 1 (0.0%)
lower norm >= 22: n=1 p10=0.900 p50=0.900, cos < 0.50: 0 of 1 (0.0%)
lower norm >= 16: n=3 p10=0.700 p50=0.850, cos < 0.50: 0 of 3 (0.0%)
lower norm unknown: n=1 p10=0.950 p50=0.950, cos < 0.50: 0 of 1 (0.0%)
`
	if b.String() != want {
		t.Fatalf("burst detail:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()
	burstDetail(&b, []grouping.BurstPair{{Cos: 0.6, MinQuality: 0.3}, {Cos: 0.9, MinQuality: 0.5}})
	if want := `both quality >= 0.35: n=1 p10=0.900 p50=0.900
both quality >= 0.40: n=1 p10=0.900 p50=0.900
both quality >= 0.45: n=1 p10=0.900 p50=0.900
cos < 0.30: 0 of 2 (0.0%); cos < 0.50: 0 of 2 (0.0%)
lower norm: raw norms not stored
`; b.String() != want {
		t.Fatalf("burst detail without norms:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()
	burstDetail(&b, nil)
	if b.String() != "no burst pairs\n" {
		t.Fatalf("burst detail without pairs: %q", b.String())
	}
}

// setRepair sets (or, for drop, removes the table of) the preview orientation
// repair's progress in the closed state dir's rwc.db, as the node keeps it.
func setRepair(t *testing.T, s *calibState, value string, drop bool) {
	t.Helper()
	db, err := database.Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	if drop {
		_, err = db.SQL().Exec(`DROP TABLE node_meta`)
	} else if value != "" {
		err = db.SetMeta(thumbnail.OrientationRepairKey, value)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// Stage A is only meaningful once every face comes from a finished read by
// the current pipeline: after the preview orientation repair has sent the
// photos it remade back to the face worker, and after the worker has read
// them. The report says how far the index is: library items read by the
// pipeline, still to read (by another pipeline or none, never, or failed with
// tries left) and given up; faces from anything else; and the repair. It
// only prints, before the sections the Gate A rules read.
func TestStageAPrintsTheIndexState(t *testing.T) {
	s := newCalibState(t, false)
	private := 100
	next := func() int { private++; return private }
	for i := 0; i < 5; i++ {
		s.photo(false, goodFace(0.3, calibVec(0, next(), 0.7))) // 0–4: read by the pipeline
	}
	s.photo(false, goodFace(0.1, calibVec(1, next(), 0.7)), goodFace(0.6, calibVec(2, next(), 0.7)))          // 5: remade, sent back
	s.photo(false, goodFace(0.3, calibVec(1, next(), 0.7)))                                                   // 6: given up since
	s.photo(true, goodFace(0.3, calibVec(1, next(), 0.7)))                                                    // 7: deleted
	s.newPhoto(false)                                                                                         // 8: never read
	s.photoReadBy("apple-vision-r3|auraface-v1|arcface5-112", false, goodFace(0.3, calibVec(2, next(), 0.7))) // 9: the first pipeline
	if n, err := s.idx.Redetect([]string{s.photoIDs[5]}); err != nil || n != 1 {
		t.Fatalf("Redetect = %d, %v", n, err)
	}
	for range 3 {
		if err := s.idx.FailFaces(s.photoIDs[6], "人物识别工具没有返回结果", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	s.close()
	setRepair(t, s, fmt.Sprintf(`{"scan_done":true,"after":%q,"redo":[%q],"checked":7,"remade":1,"failed":0,"unreadable":0,"redetected":0}`,
		s.photoIDs[4], s.photoIDs[5]), false)
	out := report(t, s, "a")

	want := "faces in the library: 9 (space auraface-v1, params " + grouping.ParamsAuraFaceV1.Version + ")\n" +
		"== index state ==\n" +
		"pipeline: " + faces.DefaultInfo.Pipeline() + "\n" +
		"library items read by it: 5 of 9; still to read: 3 (never read: 1); given up: 1\n" +
		"faces from an older or unfinished read: 4 of 9\n" +
		"preview orientation repair: not finished\n" +
		"== tiers (current) ==\n"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("report does not start with %q:\n%s", want, out)
	}
}

// The repair's progress is JSON holding photo ids; the report keeps only
// whether it is done. A main DB from before node_meta reads as not recorded.
func TestStageAReportsTheOrientationRepair(t *testing.T) {
	for _, c := range []struct {
		name, value string
		drop        bool
		want        string
	}{
		{"absent", "", false, "not recorded"},
		{"done", `{"done":true,"scan_done":true,"checked":20,"remade":2,"failed":0,"unreadable":0,"redetected":2}`, false, "done"},
		{"unreadable", `{"done":tru`, false, "unreadable"},
		{"no node_meta", "", true, "not recorded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := standardCalib(t, false)
			setRepair(t, s, c.value, c.drop)
			out := report(t, s, "a")
			want := "\n== index state ==\n" +
				"pipeline: " + faces.DefaultInfo.Pipeline() + "\n" +
				"library items read by it: 20 of 20; still to read: 0 (never read: 0); given up: 0\n" +
				"faces from an older or unfinished read: 0 of 22\n" +
				"preview orientation repair: " + c.want + "\n== tiers (current) ==\n"
			if !strings.Contains(out, want) {
				t.Fatalf("report lacks %q:\n%s", want, out)
			}
		})
	}
}

func TestStageCWithoutPeopleTables(t *testing.T) {
	s, _ := standardCalib(t, false)
	out := report(t, s, "c")
	if !strings.HasSuffix(out, "\nstage c: no user labels yet\n") {
		t.Fatalf("stage c on a node without people tables:\n%s", out)
	}
}

// insertPeople writes people rows and 'is' labels on the given faces' stored
// boxes, as the people store would (contract §5.2), straight into rwc.db.
func insertPeople(t *testing.T, s *calibState, labels map[int64]string, anchors map[int64]bool) {
	t.Helper()
	db, err := database.Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const at = "2026-10-04T08:00:00Z"
	for i, id := range calibPersons {
		if _, err := db.SQL().Exec(`INSERT OR IGNORE INTO people (id, owner_user_id, name, created_at, updated_at) VALUES (?, 'u1', ?, ?, ?)`,
			id, calibNames[i], at, at); err != nil {
			t.Fatal(err)
		}
	}
	photoOf := map[int64]string{}
	idx, err := faces.OpenIndexReadOnly(filepath.Join(s.dir, faces.IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	all, err := idx.IdentFaces()
	idx.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		photoOf[f.FaceID] = f.PhotoID
	}
	for face, person := range labels {
		source := "user"
		if anchors[face] {
			source = "anchor"
		}
		b := s.boxOf[face]
		if _, err := db.SQL().Exec(`INSERT INTO people_labels (owner_user_id, photo_id, x, y, w, h, verdict, person_id, source, op_id, created_at)
			VALUES ('u1', ?, ?, ?, ?, ?, 'is', ?, ?, 1, ?)`, photoOf[face], b.X, b.Y, b.W, b.H, person, source, at); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStageCNeedsEnoughUserLabels(t *testing.T) {
	s, a := standardCalib(t, true)
	out := report(t, s, "c")
	if !strings.Contains(out, "\nuser-pinned core faces: 0 across 0 persons\nstage c: not enough user labels\n") {
		t.Fatalf("stage c with no people rows:\n%s", out)
	}

	// Three user marks and one anchor on A: only the user marks count.
	insertPeople(t, s, map[int64]string{a[0]: calibPersons[0], a[1]: calibPersons[0], a[2]: calibPersons[0], a[3]: calibPersons[0]},
		map[int64]bool{a[3]: true})
	out = report(t, s, "c")
	if !strings.Contains(out, "\nuser-pinned core faces: 3 across 1 persons\nstage c: not enough user labels\n") {
		t.Fatalf("stage c with three user marks:\n%s", out)
	}
}

// setMergedInto sets people.merged_into straight in rwc.db (person →
// the person it was merged into), as a merge in the people store would.
func setMergedInto(t *testing.T, s *calibState, into map[string]string) {
	t.Helper()
	db, err := database.Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for id, target := range into {
		if _, err := db.SQL().Exec(`UPDATE people SET merged_into = ? WHERE id = ?`, target, id); err != nil {
			t.Fatal(err)
		}
	}
}

// Stage c counts canonical persons: merged_into is followed, a cycle ends,
// and a merge into a person that does not exist is ignored.
func TestStageCCountsCanonicalPersons(t *testing.T) {
	s, a := standardCalib(t, true)
	insertPeople(t, s, map[int64]string{a[0]: calibPersons[0], a[1]: calibPersons[1], a[2]: calibPersons[2], a[3]: calibPersons[4]}, nil)
	setMergedInto(t, s, map[string]string{
		calibPersons[1]: calibPersons[0], // 爸爸 was merged into 妈妈
		calibPersons[2]: calibPersons[3], // 外婆 and 小明 point at each other
		calibPersons[3]: calibPersons[2],
		calibPersons[4]: "1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4bed", // no such person
	})
	out := report(t, s, "c")
	if !strings.Contains(out, "\nuser-pinned core faces: 4 across 3 persons\nstage c: not enough user labels\n") {
		t.Fatalf("stage c with merged persons; want 4 faces across 3 canonical persons:\n%s", out)
	}
}

// With 205 confirmed faces of 5 people the report runs leave-one-out over the
// whole grid and the ROC, and recommends values. 妈妈 and 爸爸 look alike: a
// shared family axis gives their faces cos 0.42 (0.7 within each), so their
// 41×41 impostor pairs, 10% of all, clear T=0.30 to 0.40 but not 0.45.
func TestStageCReportsLeaveOneOutAndROC(t *testing.T) {
	s := newCalibState(t, true)
	labels := map[int64]string{}
	for i := 0; i < 205; i++ {
		person := i % 5
		vec := calibVec(person, 100+i, 0.7)
		if person < 2 {
			vec[50], vec[person] = float32(math.Sqrt(0.42)), float32(math.Sqrt(0.28))
		}
		ids := s.photo(false, goodFace(0.3, vec))
		labels[ids[0]] = calibPersons[person]
	}
	s.close()
	insertPeople(t, s, labels, nil)
	out := report(t, s, "c")
	for _, want := range []string{
		"\nuser-pinned core faces: 205 across 5 persons\n== incremental leave-one-out ==\n",
		// The grid is AcceptLink 0.40–0.70 × AcceptMargin {0.03, 0.05, 0.08,
		// 0.10, 0.12}, around the p2 candidate's 0.55/0.05. These rows hold
		// under both scorers; 0.70 is knife-edge at ρ 0.7 and not asserted.
		"\nAcceptLink=0.40 AcceptMargin=0.03 right=205 wrong=0 pending=0 precision=1.0000 coverage=1.000\n",
		"\nAcceptLink=0.55 AcceptMargin=0.05 right=205 wrong=0 pending=0 precision=1.0000 coverage=1.000\n", // the candidate's own row
		"\nAcceptLink=0.65 AcceptMargin=0.12 right=205 wrong=0 pending=0 precision=1.0000 coverage=1.000\n",
		"\n== pairwise ROC on pinned pairs ==\ngenuine pairs=4100 impostor pairs=16810\n",
		"\nrecommended: AcceptLink=0.40 AcceptMargin=0.03 (coverage 1.000)\n",
		// The lowest T with FAR <= 0.1% (cluster facts §8.3).
		"\nT=0.30 TAR=1.0000 FAR=0.10000\n",
		"\nT=0.40 TAR=1.0000 FAR=0.10000\nT=0.45 TAR=1.0000 FAR=0.00000\n",
		"\nrecommended: StrictLink=0.45 (FAR <= 0.1%)\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("report lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "\nAcceptLink="); n != 31*5 {
		t.Fatalf("leave-one-out has %d rows, want 155 (31 links × 5 margins)", n)
	}
}

func TestRunRefusesAnUnknownStage(t *testing.T) {
	if err := run(options{StateDir: t.TempDir(), Stage: "b"}); err == nil || !strings.Contains(err.Error(), `-stage "b"`) {
		t.Fatalf("run -stage b = %v", err)
	}
}

// facecalib never creates, migrates or moves a database: a missing file is
// an error and stays missing, and an unreadable face index keeps its bytes
// and its place (faces.OpenIndex would move it aside and start an empty one).
func TestRunNeverCreatesOrMovesADatabase(t *testing.T) {
	s, _ := standardCalib(t, false)
	index := filepath.Join(s.dir, faces.IndexFile)
	mainDB := filepath.Join(s.dir, "rwc.db")
	held := t.TempDir()
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	missing := func(path string) {
		t.Helper()
		if err := run(options{StateDir: s.dir, Stage: "a"}); err == nil {
			t.Fatalf("run without %s succeeded", filepath.Base(path))
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("run created %s (stat err %v)", filepath.Base(path), err)
		}
	}

	move(index, filepath.Join(held, faces.IndexFile))
	missing(index)
	move(filepath.Join(held, faces.IndexFile), index)

	move(mainDB, filepath.Join(held, "rwc.db"))
	missing(mainDB)
	move(filepath.Join(held, "rwc.db"), mainDB)

	junk := bytes.Repeat([]byte("\xff\xd8\xff\xe0 a preview, not a face index "), 64)
	if err := os.WriteFile(index, junk, 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(options{StateDir: s.dir, Stage: "a"}); err == nil {
		t.Fatal("run on an unreadable faces_index.db succeeded")
	}
	if got, err := os.ReadFile(index); err != nil || !bytes.Equal(got, junk) {
		t.Fatalf("the unreadable faces_index.db was changed or moved (read err %v)", err)
	}
	if aside, _ := filepath.Glob(index + ".corrupt-*"); len(aside) != 0 {
		t.Fatalf("run moved the face index aside: %d files", len(aside))
	}
}
