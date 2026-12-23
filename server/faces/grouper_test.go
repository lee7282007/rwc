package faces

import (
	"bytes"
	"context"
	"log"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
)

// Person ids in the node's format (uuid v4, lowercase).
const (
	gpPersonX = "5d8e2f4a-1c3b-4e6f-9a7b-0c1d2e3f4a5b"
	gpPersonY = "9a41c7e0-6b2d-4f85-a3c9-7e1f0d2b6c48"
)

// gpLibrary is the main database as grouping reads it.
type gpLibrary struct {
	mu     sync.Mutex
	photos []*model.Photo
	reps   map[string]string
}

func (l *gpLibrary) LibraryPhotos() ([]*model.Photo, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*model.Photo(nil), l.photos...), nil
}

func (l *gpLibrary) BurstReps() (map[string]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]string, len(l.reps))
	for k, v := range l.reps {
		out[k] = v
	}
	return out, nil
}

func (l *gpLibrary) SmartAlbumPhotoIDs(names []string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (l *gpLibrary) add(id string, taken time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.photos = append(l.photos, &model.Photo{ID: id, Filename: "IMG_" + strconv.Itoa(4800+len(l.photos)) + ".HEIC", MimeType: "image/heic",
		Size: 2_481_152, DeviceID: "d1", TakenAt: &taken, CreatedAt: taken.Add(time.Hour)})
}

// remove deletes photos from the library; their faces stay in the index.
func (l *gpLibrary) remove(ids ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	gone := make(map[string]bool, len(ids))
	for _, id := range ids {
		gone[id] = true
	}
	var kept []*model.Photo
	for _, p := range l.photos {
		if !gone[p.ID] {
			kept = append(kept, p)
		}
	}
	l.photos = kept
}

// burst makes rep and members one burst, as BurstReps reports it.
func (l *gpLibrary) burst(rep string, members ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reps[rep] = rep
	for _, id := range members {
		l.reps[id] = rep
	}
}

// gpPins is a PinSource whose labels the test sets; every set moves Gen.
type gpPins struct {
	mu     sync.Mutex
	labels []grouping.Label
	canon  map[string]string
	gen    int64
}

func (p *gpPins) Pins(owner string) ([]grouping.Label, map[string]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	canon := make(map[string]string, len(p.canon))
	for k, v := range p.canon {
		canon[k] = v
	}
	return append([]grouping.Label(nil), p.labels...), canon, nil
}

func (p *gpPins) Gen() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen
}

func (p *gpPins) set(labels []grouping.Label, canon map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.labels, p.canon = labels, canon
	p.gen++
}

// gpClock is a settable clock.
type gpClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *gpClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *gpClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// gpFixture is a face index and a library with a Grouper over them.
type gpFixture struct {
	idx    *Index
	lib    *gpLibrary
	pins   *gpPins
	clock  *gpClock
	g      *Grouper
	n      int             // photos and faces made so far; also picks private basis axes
	params grouping.Params // the grouper's Params
}

func gpShanghai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func gpConfig(t *testing.T, f *gpFixture) GrouperConfig {
	home := gpShanghai(t)
	return GrouperConfig{Index: f.idx, Library: f.lib, Pins: f.pins, Owner: "u1", Params: f.params,
		Space: ModelAuraFaceV1, Home: func() *time.Location { return home }, Workers: 2, Now: f.clock.Now}
}

// newGPFixture is a fixture whose grouper runs the shipped Params.
func newGPFixture(t *testing.T) *gpFixture {
	t.Helper()
	return newGPFixtureAt(t, grouping.ParamsAuraFaceV1)
}

// newGPFixtureAt is a fixture whose grouper runs p.
func newGPFixtureAt(t *testing.T, p grouping.Params) *gpFixture {
	t.Helper()
	f := &gpFixture{idx: gpIndex(t), lib: &gpLibrary{reps: map[string]string{}}, pins: &gpPins{canon: map[string]string{}},
		clock: &gpClock{t: time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)}, params: p}
	f.g = NewGrouper(gpConfig(t, f))
	return f
}

// face is a face of identity axis ident (cos rho with the identity's other
// faces of the same rho) at x, on a private axis of its own.
func (f *gpFixture) face(ident int, rho, x float64) Detected {
	f.n++
	return gpDetected(x, 0.2, gpVec(ident, 100+f.n, rho))
}

// photoAt adds a library photo taken at taken holding dets, and saves its faces.
func (f *gpFixture) photoAt(t *testing.T, taken time.Time, dets ...Detected) (string, []int64) {
	t.Helper()
	f.n++
	id := gpPhotoID(f.n)
	f.lib.add(id, taken)
	return id, gpSave(t, f.idx, id, dets...)
}

// photo adds a library photo of early 2025 holding dets, and saves its faces.
func (f *gpFixture) photo(t *testing.T, dets ...Detected) (string, []int64) {
	t.Helper()
	return f.photoAt(t, time.Date(2025, 1, 1, 9, 0, 0, 0, time.UTC).AddDate(0, 0, f.n), dets...)
}

// person adds n one-face photos of identity ident (pairwise cos 0.7).
func (f *gpFixture) person(t *testing.T, ident, n int) (photos []string, faces []int64) {
	t.Helper()
	for i := 0; i < n; i++ {
		p, ids := f.photo(t, f.face(ident, 0.7, 0.3))
		photos, faces = append(photos, p), append(faces, ids[0])
	}
	return photos, faces
}

// gpLabel is a user label on the stored box of face id.
func gpLabel(t *testing.T, idx *Index, id int64, verdict, person string, n int64) grouping.Label {
	t.Helper()
	faces, err := idx.IdentFaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range faces {
		if f.FaceID == id {
			return grouping.Label{ID: n, PhotoID: f.PhotoID, Box: f.Box, Verdict: verdict, PersonID: person, Source: "user", CreatedAt: 1790000000 + n}
		}
	}
	t.Fatalf("no face %d", id)
	return grouping.Label{}
}

// gpGroupOf is the face_groups row of the cluster holding face id.
func gpGroupOf(t *testing.T, idx *Index, id int64) GroupRow {
	t.Helper()
	row := gpAssign(t, idx)[id]
	groups, err := idx.Groups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.ClusterID == row.ClusterID && row.ClusterID != 0 {
			return g
		}
	}
	t.Fatalf("face %d is in no stored group (row %+v)", id, row)
	return GroupRow{}
}

func gpRecluster(t *testing.T, g *Grouper) grouping.Stats {
	t.Helper()
	st, err := g.Recluster(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestReclusterWritesGroupsAssignmentsAndMeta(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	bPhotos, b := f.person(t, 1, 5)
	f.lib.burst(bPhotos[0], bPhotos[1]) // two frames of one burst: one moment

	st := gpRecluster(t, f.g)
	if st.Faces != 11 || st.Clusters != 2 || st.Visible != 2 {
		t.Fatalf("stats = %+v; want 11 faces in 2 shown groups", st)
	}
	ga, gb := gpGroupOf(t, f.idx, a[0]), gpGroupOf(t, f.idx, b[0])
	if ga.GroupID == gb.GroupID || ga.GroupID < 1 || ga.GroupID > 2 || gb.GroupID < 1 || gb.GroupID > 2 {
		t.Fatalf("group numbers %d and %d; want 1 and 2", ga.GroupID, gb.GroupID)
	}
	// Every A photo was taken in 2025 (home zone): at most 3 exemplars a year.
	if ga.Core != 6 || ga.Support != 6 || ga.PersonID != "" || len(ga.Exemplars) != 3 || ga.Cover != ga.Exemplars[0] {
		t.Fatalf("group of A = %+v; want 6 core faces, support 6, unnamed, 3 exemplars led by the cover", ga)
	}
	for _, id := range ga.Exemplars {
		if r := gpAssign(t, f.idx)[id]; r.ClusterID != ga.ClusterID {
			t.Fatalf("exemplar %d is not a member of A (%+v)", id, r)
		}
	}
	// Support counts moments: B's burst pair is one.
	if gb.Core != 5 || gb.Support != 4 {
		t.Fatalf("group of B = %+v; want 5 core faces, support 4 (the burst counts once)", gb)
	}
	rows := gpAssign(t, f.idx)
	for _, id := range a {
		r := rows[id]
		// Mean similarity to the cluster: (1 + 5·0.7) / 6 = 0.75.
		if r.ClusterID != ga.ClusterID || r.Ident != grouping.GroupKey(ga.GroupID) || r.How != howCore || math.Abs(r.Score-0.75) > 0.005 {
			t.Fatalf("row of an A face = %+v", r)
		}
	}
	if r := rows[b[2]]; r.Ident != grouping.GroupKey(gb.GroupID) || r.How != howCore {
		t.Fatalf("row of a B face = %+v", r)
	}
	now := strconv.FormatInt(f.clock.Now().Unix(), 10)
	for k, want := range map[string]string{"params_version": grouping.ParamsAuraFaceV1.Version, "clustered_at": now, "group_seq": "3",
		"eligible_at_cluster": "11", "new_since_cluster": "0", "removed_since_cluster": "0"} {
		if v := gpMeta(t, f.idx, k); v != want {
			t.Fatalf("meta %s = %q, want %q", k, v, want)
		}
	}
	if !f.g.Clustered() {
		t.Fatal("Clustered() = false after a run")
	}
	if due, err := f.g.Due(f.clock.Now(), 0); err != nil || due != "" {
		t.Fatalf("Due right after a run = %q, %v", due, err)
	}
}

// Exemplars count years in the home zone: two photos taken on 31 December
// 2025 in UTC were taken on 1 January 2026 in Shanghai, so they do not use
// up 2025's three picks.
func TestReclusterPicksExemplarsByHomeZoneYear(t *testing.T) {
	f := newGPFixture(t)
	home := gpShanghai(t)
	newYear := map[string]bool{}
	var ids []int64
	for i, rho := range []float64{0.90, 0.87, 0.84, 0.81, 0.78, 0.76, 0.74, 0.72} {
		taken := time.Date(2025, 6, 1+i, 9, 0, 0, 0, time.UTC)
		if i < 2 {
			taken = time.Date(2025, 12, 31, 18, 30*i, 0, 0, time.UTC) // 2026-01-01 02:00 / 02:30 in Shanghai
		}
		p, got := f.photoAt(t, taken, f.face(0, rho, 0.3))
		newYear[p] = taken.In(home).Year() == 2026
		ids = append(ids, got[0])
	}
	gpRecluster(t, f.g)

	g := gpGroupOf(t, f.idx, ids[0])
	if g.Core != 8 {
		t.Fatalf("group = %+v; want all 8 faces", g)
	}
	photoOf := map[int64]string{}
	faces, err := f.idx.IdentFaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, fc := range faces {
		photoOf[fc.FaceID] = fc.PhotoID
	}
	in2026, in2025 := 0, 0
	for _, id := range g.Exemplars {
		if newYear[photoOf[id]] {
			in2026++
		} else {
			in2025++
		}
	}
	if in2026 != 2 || in2025 < 2 || in2025 > 3 {
		t.Fatalf("exemplars by home-zone year: 2026 %d, 2025 %d (%v); want both 2026 faces and 2–3 of 2025", in2026, in2025, g.Exemplars)
	}
}

// A second run keeps each surviving group's number, and a new group never
// takes a retired one: with A (g-1) and D (g-3) deleted, B keeps g-2 and the
// new C gets g-4 from group_seq. Numbering afresh would give B g-1, and
// numbering past the surviving groups alone would give C g-3.
func TestReclusterKeepsGroupNumbersAcrossRuns(t *testing.T) {
	f := newGPFixture(t)
	aPhotos, a := f.person(t, 0, 6)
	_, b := f.person(t, 1, 5)
	dPhotos, d := f.person(t, 3, 4)
	gpRecluster(t, f.g)
	rows := gpAssign(t, f.idx)
	if rows[a[0]].Ident != "g-1" || rows[b[0]].Ident != "g-2" || rows[d[0]].Ident != "g-3" {
		t.Fatalf("first run numbered A %q, B %q, D %q; want g-1, g-2, g-3", rows[a[0]].Ident, rows[b[0]].Ident, rows[d[0]].Ident)
	}

	// A's and D's photos are deleted, B gains two photos, and C is new.
	f.lib.remove(aPhotos...)
	f.lib.remove(dPhotos...)
	_, b2 := f.person(t, 1, 2)
	_, c := f.person(t, 2, 3)
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g)

	rows = gpAssign(t, f.idx)
	for _, id := range append(b, b2...) {
		if rows[id].Ident != "g-2" {
			t.Fatalf("B face %d is %q after the second run, want g-2 (its number kept)", id, rows[id].Ident)
		}
	}
	if rows[c[0]].Ident != "g-4" {
		t.Fatalf("new identity C = %q, want g-4 (numbers 1 and 3 are retired, never reused)", rows[c[0]].Ident)
	}
	if v := gpMeta(t, f.idx, "group_seq"); v != "5" {
		t.Fatalf("group_seq = %q, want 5", v)
	}
	// The deleted groups have no faces left in the run, so nothing redirects.
	if red, err := f.idx.Redirects(); err != nil || len(red) != 0 {
		t.Fatalf("Redirects = %v, %v; want none", red, err)
	}
}

func TestDueAsksForAParamsReclusterAfterAVersionChange(t *testing.T) {
	f := newGPFixture(t)
	f.person(t, 0, 6)
	gpRecluster(t, f.g)
	c := gpConfig(t, f)
	c.Params.Version = grouping.ParamsAuraFaceV1.Version + "+next"
	g2 := NewGrouper(c)
	if due, err := g2.Due(f.clock.Now(), 40); err != nil || due != "params" {
		t.Fatalf("Due with new Params during backfill = %q, %v; want params", due, err)
	}
}

func TestAssignNewAcceptsIntoAnIdentityAndParksALookAlike(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	f.person(t, 1, 5)
	gpRecluster(t, f.g)
	ga := gpGroupOf(t, f.idx, a[0])

	same, sameIDs := f.photo(t, f.face(0, 0.7, 0.3))
	// cos 0.50 with every A face and 0.47 with every B face: a margin of
	// 0.03 < AcceptMargin 0.08, so it must wait.
	look, lookIDs := f.photo(t, gpDetected(0.3, 0.2, gpMix(map[int]float64{0: 0.5 / math.Sqrt(0.7), 1: 0.47 / math.Sqrt(0.7), 400: 0.572})))
	tiny := gpDetected(0.3, 0.2, gpVec(0, 401, 0.7))
	tiny.Box.W = 0.03 // 32 px of 1080: recorded, never grouped
	small, smallIDs := f.photo(t, tiny)
	// An A-like face embedded by another model: faces of two spaces are
	// never grouped together (contract D3).
	f.n++
	other := gpPhotoID(f.n)
	f.lib.add(other, time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC))
	otherIDs := gpSaveSpace(t, f.idx, other, "other-v2", f.face(0, 0.7, 0.3))
	f.clock.Add(time.Minute)

	if err := f.g.AssignNew([]string{same, look, small, other}); err != nil {
		t.Fatal(err)
	}
	rows := gpAssign(t, f.idx)
	if r := rows[sameIDs[0]]; r.How != howInc || r.Ident != grouping.GroupKey(ga.GroupID) || r.ClusterID != ga.ClusterID || math.Abs(r.Score-0.70) > 0.005 {
		t.Fatalf("new A face = %+v; want inc into A with score 0.70", r)
	}
	if r := rows[lookIDs[0]]; r.How != howPending || r.Ident != "" || r.ClusterID != 0 || r.PendingSince != f.clock.Now().Unix() {
		t.Fatalf("look-alike = %+v; want pending since now", r)
	}
	if r := rows[smallIDs[0]]; r.How != howNone || r.Ident != "" {
		t.Fatalf("tiny face = %+v; want none", r)
	}
	if r := rows[otherIDs[0]]; r.How != howNone || r.Ident != "" || r.ClusterID != 0 {
		t.Fatalf("face of another space = %+v; want none, never inc into A", r)
	}
	if gc, err := f.idx.GroupingCounts(ModelAuraFaceV1, 3); err != nil || gc.Pending != 1 {
		t.Fatalf("pending = %d, %v; want 1", gc.Pending, err)
	}
}

// A face the user marked takes its person at once, and no other face of that
// photo can join the same person.
func TestAssignNewKeepsOneFacePerPersonInAPhoto(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	gpRecluster(t, f.g)
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}

	// A new photo with two A-like faces; the user already marked the left one as X.
	p, ids := f.photo(t, f.face(0, 0.7, 0.1), f.face(0, 0.7, 0.6))
	f.pins.set(append(f.pins.labels, gpLabel(t, f.idx, ids[0], "is", gpPersonX, 2)), map[string]string{gpPersonX: gpPersonX})
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	rows := gpAssign(t, f.idx)
	if r := rows[ids[0]]; r.How != howPin || r.Ident != "p-"+gpPersonX || r.ClusterID != 0 {
		t.Fatalf("marked face = %+v; want pinned to X", r)
	}
	if r := rows[ids[1]]; r.How != howPending || r.Ident != "" {
		t.Fatalf("second A-like face = %+v; want pending (X is already in this photo)", r)
	}
}

// A new face the user marked 不是人脸 is placed nowhere, and one marked 不是 X
// never joins X, however sure the model is.
func TestAssignNewHonoursNotFaceAndIsNot(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	f.person(t, 1, 5)
	gpRecluster(t, f.g)
	named := gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)
	canon := map[string]string{gpPersonX: gpPersonX}
	f.pins.set([]grouping.Label{named}, canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}

	// A new photo with two A-like faces (cos 0.70 with X): the left one is
	// marked 不是人脸, the right one 不是 X.
	p, ids := f.photo(t, f.face(0, 0.7, 0.1), f.face(0, 0.7, 0.6))
	f.pins.set([]grouping.Label{named, gpLabel(t, f.idx, ids[0], "not_face", "", 2), gpLabel(t, f.idx, ids[1], "is_not", gpPersonX, 3)}, canon)
	f.clock.Add(time.Minute)
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	rows := gpAssign(t, f.idx)
	if r := rows[ids[0]]; r.How != howNone || r.Ident != "" || r.ClusterID != 0 {
		t.Fatalf("face marked 不是人脸 = %+v; want none", r)
	}
	if r := rows[ids[1]]; r.How != howPending || r.Ident != "" || r.ClusterID != 0 || r.PendingSince != f.clock.Now().Unix() {
		t.Fatalf("face marked 不是 X = %+v; want pending since now, never inc into X", r)
	}
}

// Remap names clusters from pins without a re-run. A cluster's members are its
// core, attach and inc faces (contract §12.13 step 2): the attached and the
// incrementally placed A faces follow A's new name. Pinned, they stay members,
// and once unpinned each is back in its role.
func TestRemapPinsOneFaceAndNamesAClusterWithoutARun(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	_, b := f.person(t, 1, 5)
	narrow := f.face(0, 0.7, 0.3)
	narrow.Box.W = 0.041 // 44 px of 1080: attach tier under every CoreWidthPx Gate A may ship (48–64)
	_, att := f.photo(t, narrow)
	gpRecluster(t, f.g)
	// The 1% removal trigger divides by the faces of tier attach or above: 11 core and 1 attach.
	if v := gpMeta(t, f.idx, "eligible_at_cluster"); v != "12" {
		t.Fatalf("eligible_at_cluster = %q, want 12 (the attach-tier face counts)", v)
	}
	ga, gb := gpGroupOf(t, f.idx, a[0]), gpGroupOf(t, f.idx, b[0])
	p, inc := f.photo(t, f.face(0, 0.7, 0.3))
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	if rows := gpAssign(t, f.idx); rows[att[0]].How != howAttach || rows[att[0]].ClusterID != ga.ClusterID ||
		rows[inc[0]].How != howInc || rows[inc[0]].ClusterID != ga.ClusterID {
		t.Fatalf("precondition: narrow face %+v attached to A, new face %+v inc into A", rows[att[0]], rows[inc[0]])
	}
	ranAt := gpMeta(t, f.idx, "clustered_at")
	f.clock.Add(time.Minute)

	// a[0] is named X: A becomes X. b[0] is moved to X, b[1] and b[2] are
	// named Y: B (two pins for Y, one for X) becomes Y, b[0] goes to X.
	canon := map[string]string{gpPersonX: gpPersonX, gpPersonY: gpPersonY}
	named := []grouping.Label{
		gpLabel(t, f.idx, a[0], "is", gpPersonX, 1),
		gpLabel(t, f.idx, b[0], "is", gpPersonX, 2),
		gpLabel(t, f.idx, b[1], "is", gpPersonY, 3),
		gpLabel(t, f.idx, b[2], "is", gpPersonY, 4),
	}
	f.pins.set(named, canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}

	rows := gpAssign(t, f.idx)
	for id, want := range map[int64]AssignRow{
		a[0]:   {Ident: "p-" + gpPersonX, How: howPin},
		a[3]:   {Ident: "p-" + gpPersonX, How: howCore},
		att[0]: {Ident: "p-" + gpPersonX, How: howAttach},
		inc[0]: {Ident: "p-" + gpPersonX, How: howInc},
		b[0]:   {Ident: "p-" + gpPersonX, How: howPin},
		b[1]:   {Ident: "p-" + gpPersonY, How: howPin},
		b[4]:   {Ident: "p-" + gpPersonY, How: howCore},
	} {
		if r := rows[id]; r.Ident != want.Ident || r.How != want.How {
			t.Fatalf("face %d = %q/%q, want %q/%q", id, r.Ident, r.How, want.Ident, want.How)
		}
	}
	if r := rows[b[0]]; r.ClusterID != gb.ClusterID {
		t.Fatalf("moved face left its cluster: %+v", r)
	}
	if g := gpGroupOf(t, f.idx, a[1]); g.PersonID != gpPersonX || g.GroupID != ga.GroupID {
		t.Fatalf("A's group = %+v; want named X, number kept", g)
	}
	if g := gpGroupOf(t, f.idx, b[4]); g.PersonID != gpPersonY || g.GroupID != gb.GroupID {
		t.Fatalf("B's group = %+v; want named Y, number kept", g)
	}
	if v := gpMeta(t, f.idx, "clustered_at"); v != ranAt {
		t.Fatalf("clustered_at %s → %s: Remap must not re-cluster", ranAt, v)
	}
	if key, s1, _ := f.g.ScoreVec(gpVec(0, 450, 0.7)); key != "p-"+gpPersonX || s1 < 0.69 {
		t.Fatalf("ScoreVec of an A face = %q %.3f; want p-X", key, s1)
	}

	// The narrow and the new face are pinned to X too, then the two pins are
	// taken back: each face is back in its role in A's cluster at once.
	f.pins.set(append(append([]grouping.Label(nil), named...),
		gpLabel(t, f.idx, att[0], "is", gpPersonX, 5), gpLabel(t, f.idx, inc[0], "is", gpPersonX, 6)), canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	if rows := gpAssign(t, f.idx); rows[att[0]].How != howPin || rows[inc[0]].How != howPin {
		t.Fatalf("pinned narrow face %+v, pinned new face %+v; want both pin", rows[att[0]], rows[inc[0]])
	}
	f.pins.set(named, canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	rows = gpAssign(t, f.idx)
	if r := rows[att[0]]; r.How != howAttach || r.Ident != "p-"+gpPersonX || r.ClusterID != ga.ClusterID {
		t.Fatalf("narrow face once unpinned = %+v; want attached to X again", r)
	}
	if r := rows[inc[0]]; r.How != howInc || r.Ident != "p-"+gpPersonX || r.ClusterID != ga.ClusterID {
		t.Fatalf("new face once unpinned = %+v; want inc in X again", r)
	}
}

// 不是人脸 and 不是 X take a face out of its identity at once (Remap). The face
// stays a member of its cluster ('none' with no key, its cluster id kept), so
// an undo gives it its role back at once; a face whose naming pin is gone
// stays a member too, and X carries over. A full run keeps both marks: the
// 不是人脸 face is grouped nowhere, and the 不是 X face stays in A's cluster
// without a key while A keeps X by carry-over.
func TestRemapAndAFullRunHonourNotFaceAndIsNot(t *testing.T) {
	f := newGPFixture(t)
	// Twelve faces: one 不是 X among the 12 (or among the 11 left once a full
	// run drops the 不是人脸 face) stays under the 10% that blocks a carry-over.
	_, a := f.person(t, 0, 12)
	f.person(t, 1, 5)
	gpRecluster(t, f.g)
	ga := gpGroupOf(t, f.idx, a[0])
	canon := map[string]string{gpPersonX: gpPersonX}
	named := gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)
	notFace := gpLabel(t, f.idx, a[1], "not_face", "", 2)
	notX := gpLabel(t, f.idx, a[2], "is_not", gpPersonX, 3)
	remap := func(labels ...grouping.Label) map[int64]AssignRow {
		t.Helper()
		f.pins.set(labels, canon)
		if err := f.g.Remap(); err != nil {
			t.Fatal(err)
		}
		return gpAssign(t, f.idx)
	}

	rows := remap(named, notFace, notX)
	for _, id := range []int64{a[1], a[2]} {
		if r := rows[id]; r.How != howNone || r.Ident != "" || r.ClusterID != ga.ClusterID {
			t.Fatalf("marked face %d after Remap = %+v; want none, no key, still in A's cluster", id, r)
		}
	}
	if r := rows[a[3]]; r.How != howCore || r.Ident != "p-"+gpPersonX {
		t.Fatalf("other A face after Remap = %+v; want core in X", r)
	}

	rows = remap(named) // both marks undone
	for _, id := range []int64{a[1], a[2]} {
		if r := rows[id]; r.How != howCore || r.Ident != "p-"+gpPersonX || r.ClusterID != ga.ClusterID {
			t.Fatalf("face %d after the undo = %+v; want core in X again at once", id, r)
		}
	}
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g) // a[0] is now stored as 'pin' in A's cluster
	rows = gpAssign(t, f.idx)
	for _, id := range []int64{a[1], a[2]} {
		if r := rows[id]; r.How != howCore || r.Ident != "p-"+gpPersonX || r.ClusterID != ga.ClusterID {
			t.Fatalf("face %d after the full run = %+v; want core in X", id, r)
		}
	}
	if r := rows[a[0]]; r.How != howPin || r.ClusterID != ga.ClusterID {
		t.Fatalf("a[0] after the full run = %+v; want pinned in A's cluster", r)
	}

	// The marks again, now without the pin that named A: a[0] stays in A's
	// cluster as a core face, and X carries over.
	f.clock.Add(time.Minute)
	rows = remap(notFace, notX)
	if r := rows[a[0]]; r.How != howCore || r.Ident != "p-"+gpPersonX || r.ClusterID != ga.ClusterID {
		t.Fatalf("a[0] once unpinned = %+v; want core in X, still in A's cluster", r)
	}
	if r := rows[a[3]]; r.How != howCore || r.Ident != "p-"+gpPersonX {
		t.Fatalf("other A face with the marks again = %+v; want core in X (carried over)", r)
	}
	for _, id := range []int64{a[1], a[2]} {
		if r := rows[id]; r.How != howNone || r.Ident != "" {
			t.Fatalf("face %d marked again = %+v; want none, no key", id, r)
		}
	}
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g)
	rows = gpAssign(t, f.idx)
	if r := rows[a[1]]; r.How != howNone || r.Ident != "" || r.ClusterID != 0 {
		t.Fatalf("不是人脸 face after a full run = %+v; want none, in no cluster", r)
	}
	if r := rows[a[2]]; r.How != howNone || r.Ident != "" || r.ClusterID != ga.ClusterID {
		t.Fatalf("不是 X face after a full run = %+v; want none, no key, in A's cluster", r)
	}
	if r := rows[a[0]]; r.How != howCore || r.Ident != "p-"+gpPersonX || r.ClusterID != ga.ClusterID {
		t.Fatalf("a[0] after a full run = %+v; want core in X again", r)
	}
	if g := gpGroupOf(t, f.idx, a[3]); g.PersonID != gpPersonX || g.GroupID != ga.GroupID {
		t.Fatalf("A's group after a full run = %+v; want X by carry-over, number %d kept", g, ga.GroupID)
	}
}

// Faces in no cluster: 不是人脸 on a pending face makes it none, and a face
// pinned on arrival goes back to pending once its mark is undone.
func TestRemapSettlesFacesInNoCluster(t *testing.T) {
	f := newGPFixture(t)
	f.person(t, 0, 6)
	f.person(t, 1, 5)
	gpRecluster(t, f.g)
	look, lookIDs := f.photo(t, gpDetected(0.3, 0.2, gpMix(map[int]float64{0: 0.5 / math.Sqrt(0.7), 1: 0.47 / math.Sqrt(0.7), 400: 0.572})))
	marked, markedIDs := f.photo(t, f.face(0, 0.7, 0.3))
	canon := map[string]string{gpPersonX: gpPersonX}
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, markedIDs[0], "is", gpPersonX, 1)}, canon)
	if err := f.g.AssignNew([]string{look, marked}); err != nil {
		t.Fatal(err)
	}
	rows := gpAssign(t, f.idx)
	if rows[lookIDs[0]].How != howPending || rows[markedIDs[0]].How != howPin || rows[markedIDs[0]].ClusterID != 0 {
		t.Fatalf("precondition: look-alike %+v pending, marked face %+v pinned in no cluster", rows[lookIDs[0]], rows[markedIDs[0]])
	}

	f.clock.Add(time.Minute)
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, lookIDs[0], "not_face", "", 2)}, canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	rows = gpAssign(t, f.idx)
	if r := rows[lookIDs[0]]; r.How != howNone || r.Ident != "" {
		t.Fatalf("pending face marked 不是人脸 = %+v; want none", r)
	}
	if r := rows[markedIDs[0]]; r.How != howPending || r.Ident != "" || r.PendingSince != f.clock.Now().Unix() {
		t.Fatalf("unmarked face in no cluster = %+v; want pending since now", r)
	}
}

// A full re-cluster keeps what the user did: a name given by a pin stays on
// its group, a face moved to a person stays with that person, a pinned face
// in no cluster keeps its person, and once the labels are gone (still in
// canon) the names carry over.
func TestAFullReclusterKeepsNamesAndMarks(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	// m looks like B, though less than B's faces look like each other (cos
	// 0.67 with them, above any StrictLink Gate A may ship; 0.30 with A's
	// faces): the first run puts it in B, and the user moves it to X.
	_, m := f.photo(t, gpDetected(0.3, 0.2, gpMix(map[int]float64{0: 0.30 / math.Sqrt(0.7), 1: 0.67 / math.Sqrt(0.7), 480: 0.4797})))
	_, b := f.person(t, 1, 4)
	tiny := gpDetected(0.3, 0.2, gpVec(0, 470, 0.7))
	tiny.Box.W = 0.03 // 32 px of 1080: never grouped, but it can still be named
	_, small := f.photo(t, tiny)
	gpRecluster(t, f.g)
	ga, gb := gpGroupOf(t, f.idx, a[0]), gpGroupOf(t, f.idx, b[0])
	if r := gpAssign(t, f.idx)[m[0]]; r.ClusterID != gb.ClusterID {
		t.Fatalf("precondition: m = %+v, want it in B's cluster %d", r, gb.ClusterID)
	}
	canon := map[string]string{gpPersonX: gpPersonX, gpPersonY: gpPersonY}
	// a[0] names A X, m is moved to X, b[0] and b[1] name B Y, and the tiny
	// face is named X.
	f.pins.set([]grouping.Label{
		gpLabel(t, f.idx, a[0], "is", gpPersonX, 1),
		gpLabel(t, f.idx, m[0], "is", gpPersonX, 2),
		gpLabel(t, f.idx, b[0], "is", gpPersonY, 3),
		gpLabel(t, f.idx, b[1], "is", gpPersonY, 4),
		gpLabel(t, f.idx, small[0], "is", gpPersonX, 5),
	}, canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}

	f.clock.Add(time.Hour)
	gpRecluster(t, f.g)
	if g := gpGroupOf(t, f.idx, a[3]); g.PersonID != gpPersonX || g.GroupID != ga.GroupID {
		t.Fatalf("A's group after a full run = %+v; want X, number %d kept", g, ga.GroupID)
	}
	gB := gpGroupOf(t, f.idx, b[3])
	if gB.PersonID != gpPersonY || gB.GroupID != gb.GroupID {
		t.Fatalf("B's group after a full run = %+v; want Y, number %d kept", gB, gb.GroupID)
	}
	rows := gpAssign(t, f.idx)
	for id, want := range map[int64]AssignRow{
		a[0]:     {Ident: "p-" + gpPersonX, How: howPin},
		a[3]:     {Ident: "p-" + gpPersonX, How: howCore},
		m[0]:     {Ident: "p-" + gpPersonX, How: howPin},
		b[0]:     {Ident: "p-" + gpPersonY, How: howPin},
		b[3]:     {Ident: "p-" + gpPersonY, How: howCore},
		small[0]: {Ident: "p-" + gpPersonX, How: howPin},
	} {
		if r := rows[id]; r.Ident != want.Ident || r.How != want.How {
			t.Fatalf("after a full run face %d = %q/%q, want %q/%q", id, r.Ident, r.How, want.Ident, want.How)
		}
	}
	if r := rows[m[0]]; r.ClusterID == gB.ClusterID {
		t.Fatalf("moved face = %+v; want it out of B's cluster", r)
	}
	if r := rows[small[0]]; r.ClusterID != 0 {
		t.Fatalf("tiny face = %+v; want it in no cluster", r)
	}

	// The labels are gone, but X and Y still exist: both names carry over.
	f.pins.set(nil, canon)
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g)
	if g := gpGroupOf(t, f.idx, a[3]); g.PersonID != gpPersonX || g.GroupID != ga.GroupID {
		t.Fatalf("A's group without labels = %+v; want X carried over", g)
	}
	if g := gpGroupOf(t, f.idx, b[3]); g.PersonID != gpPersonY {
		t.Fatalf("B's group without labels = %+v; want Y carried over", g)
	}
	if r := gpAssign(t, f.idx)[a[0]]; r.Ident != "p-"+gpPersonX || r.How != howCore {
		t.Fatalf("a[0] without its label = %+v; want core in X", r)
	}
}

func TestStopDuringAReclusterDiscardsItsWrite(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	f.g.beforeWrite = func() { f.g.Stop() }
	if _, err := f.g.Recluster(context.Background()); err != nil {
		t.Fatalf("Recluster stopped midway = %v; want nil", err)
	}
	if groups, _ := f.idx.Groups(); len(groups) != 0 {
		t.Fatalf("a stopped run wrote %d groups", len(groups))
	}
	if rows := gpAssign(t, f.idx); len(rows) != 0 {
		t.Fatalf("a stopped run wrote %d face_assign rows", len(rows))
	}
	if v := gpMeta(t, f.idx, "clustered_at"); v != "" || f.g.Clustered() {
		t.Fatalf("clustered_at = %q, Clustered %v after a stopped run", v, f.g.Clustered())
	}

	p, _ := f.photo(t, f.face(0, 0.7, 0.3))
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	if rows := gpAssign(t, f.idx); len(rows) != 0 {
		t.Fatalf("AssignNew/Remap after Stop wrote %d rows", len(rows))
	}
	if due, err := f.g.Due(f.clock.Now(), 0); err != nil || due != "" {
		t.Fatalf("Due after Stop = %q, %v", due, err)
	}
	done := make(chan struct{})
	go func() {
		f.g.Run(context.Background(), nil, time.Hour)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run after Stop did not return")
	}
}

// A name given while a re-cluster computes is applied to what it writes, and
// the edit's own "labels" re-cluster stays due.
func TestAnEditDuringAReclusterSurvives(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	f.person(t, 1, 5)
	f.g.beforeWrite = func() {
		f.clock.Add(time.Second)
		f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})
		f.g.Touch()
	}
	gpRecluster(t, f.g)

	if g := gpGroupOf(t, f.idx, a[2]); g.PersonID != gpPersonX {
		t.Fatalf("A's group = %+v; want named X by the edit made during the run", g)
	}
	rows := gpAssign(t, f.idx)
	if r := rows[a[0]]; r.Ident != "p-"+gpPersonX || r.How != howPin {
		t.Fatalf("labelled face = %+v", r)
	}
	if r := rows[a[5]]; r.Ident != "p-"+gpPersonX || r.How != howCore {
		t.Fatalf("other A face = %+v", r)
	}
	f.clock.Add(labelQuiet + time.Second)
	if due, err := f.g.Due(f.clock.Now(), 0); err != nil || due != "labels" {
		t.Fatalf("Due after the quiet minute = %q, %v; want labels", due, err)
	}
}

// A Touch before a re-cluster is settled by it.
func TestAReclusterSettlesAnEarlierTouch(t *testing.T) {
	f := newGPFixture(t)
	f.person(t, 0, 6)
	f.g.Touch()
	f.clock.Add(time.Second)
	gpRecluster(t, f.g)
	f.clock.Add(2 * labelQuiet)
	if due, err := f.g.Due(f.clock.Now(), 0); err != nil || due != "" {
		t.Fatalf("Due = %q, %v; want nothing, the run saw the edit", due, err)
	}
}

// Undoing a first 起名 deletes the person: its p- key must not survive by
// carry-over, the group is unnamed again, and the face that named it, still
// in the group's cluster, is a core face of the group again.
func TestRemapDropsAPersonMissingFromCanon(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	gpRecluster(t, f.g)
	ga := gpGroupOf(t, f.idx, a[0])
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	if r := gpAssign(t, f.idx)[a[4]]; r.Ident != "p-"+gpPersonX {
		t.Fatalf("precondition: A not named X (%+v)", r)
	}

	f.clock.Add(time.Minute)
	f.pins.set(nil, map[string]string{})
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	for id, r := range gpAssign(t, f.idx) {
		if strings.HasPrefix(r.Ident, "p-") {
			t.Fatalf("face %d still carries %q after the person was deleted", id, r.Ident)
		}
	}
	rows := gpAssign(t, f.idx)
	if r := rows[a[4]]; r.Ident != grouping.GroupKey(ga.GroupID) || r.How != howCore {
		t.Fatalf("A face = %+v; want core in g-%d again", r, ga.GroupID)
	}
	if r := rows[a[0]]; r.Ident != grouping.GroupKey(ga.GroupID) || r.How != howCore || r.ClusterID != ga.ClusterID {
		t.Fatalf("formerly labelled face = %+v; want core in g-%d again", r, ga.GroupID)
	}
	if g := gpGroupOf(t, f.idx, a[1]); g.PersonID != "" {
		t.Fatalf("A's group still names %q", g.PersonID)
	}
	if key, _, _ := f.g.ScoreVec(gpVec(0, 450, 0.7)); key != grouping.GroupKey(ga.GroupID) {
		t.Fatalf("ScoreVec = %q after the undo", key)
	}
}

// A small group named through anchors on most of its faces keeps its person
// at every later Remap: its pinned faces are still its members, so their pins
// name it again (contract D19, §12.12 step 3), and AssignNew files the
// person's new photos under the person, not under the unnamed group.
func TestRemapKeepsAGroupNamedByItsAnchors(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 3)
	_, b := f.person(t, 1, 5)
	gpRecluster(t, f.g)
	ga := gpGroupOf(t, f.idx, a[0])
	canon := map[string]string{gpPersonX: gpPersonX, gpPersonY: gpPersonY}
	// 起名 X on A writes anchors on two of its three faces.
	var named []grouping.Label
	for i, id := range a[:2] {
		l := gpLabel(t, f.idx, id, "is", gpPersonX, int64(1+i))
		l.Source = "anchor"
		named = append(named, l)
	}
	f.pins.set(named, canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g) // the "labels" re-cluster stores a[0] and a[1] as 'pin' in A's cluster

	// An unrelated edit: b[0] is named Y.
	f.pins.set(append(named, gpLabel(t, f.idx, b[0], "is", gpPersonY, 3)), canon)
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	if g := gpGroupOf(t, f.idx, a[2]); g.PersonID != gpPersonX || g.GroupID != ga.GroupID {
		t.Fatalf("A's group after an unrelated edit = %+v; want X, number %d kept", g, ga.GroupID)
	}
	rows := gpAssign(t, f.idx)
	for id, want := range map[int64]AssignRow{
		a[0]: {Ident: "p-" + gpPersonX, How: howPin},
		a[2]: {Ident: "p-" + gpPersonX, How: howCore},
		b[0]: {Ident: "p-" + gpPersonY, How: howPin},
		b[1]: {Ident: "p-" + gpPersonY, How: howCore},
	} {
		if r := rows[id]; r.Ident != want.Ident || r.How != want.How {
			t.Fatalf("face %d = %q/%q, want %q/%q", id, r.Ident, r.How, want.Ident, want.How)
		}
	}
	p, ids := f.photo(t, f.face(0, 0.7, 0.3))
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	if r := gpAssign(t, f.idx)[ids[0]]; r.Ident != "p-"+gpPersonX || r.How != howInc || r.ClusterID != ga.ClusterID {
		t.Fatalf("a new photo of X = %+v; want inc under X", r)
	}
}

// A full run maps the faces' previous persons through canon (contract
// §12.10, §12.12 step 1), so it repairs a re-map that never ran (Task 7 logs
// a failed Remap and relies on the re-cluster Touch schedules): a deleted
// person is never carried over, and a merged one carries over as the person
// it was merged into.
func TestAFullRunMapsPreviousPersonsThroughCanon(t *testing.T) {
	for _, tc := range []struct {
		name   string
		canon  map[string]string
		person string
	}{
		{"deleted", map[string]string{}, ""},
		{"merged", map[string]string{gpPersonX: gpPersonY, gpPersonY: gpPersonY}, gpPersonY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGPFixture(t)
			_, a := f.person(t, 0, 6)
			gpRecluster(t, f.g)
			ga := gpGroupOf(t, f.idx, a[0])
			f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})
			if err := f.g.Remap(); err != nil {
				t.Fatal(err)
			}
			// The label is gone and X deleted or merged, but no Remap follows.
			f.pins.set(nil, tc.canon)
			f.clock.Add(time.Hour)
			gpRecluster(t, f.g)

			want := grouping.GroupKey(ga.GroupID)
			if tc.person != "" {
				want = "p-" + tc.person
			}
			rows := gpAssign(t, f.idx)
			for _, id := range a {
				if r := rows[id]; r.Ident != want || r.How != howCore {
					t.Fatalf("A face %d after the run = %+v; want core in %s", id, r, want)
				}
			}
			if g := gpGroupOf(t, f.idx, a[1]); g.PersonID != tc.person || g.GroupID != ga.GroupID {
				t.Fatalf("A's group after the run = %+v; want person %q, number %d kept", g, tc.person, ga.GroupID)
			}
		})
	}
}

// A new Grouper rebuilds, from the index alone, the model the running grouper
// holds (contract §5.1, §12.12 step 3), so a restart places new faces as the
// running node did. This is p1's cluster-mean scorer (groupingP1Params;
// TestLoadRebuildsTheTopKModel is the top-5 one): a pinned member of the core
// tier is a core face of its cluster and adds to its sum (a probe equal to
// a[0] scores (1 + 5·0.7)/6 = 0.75), a pinned member of the attach tier and a
// face placed incrementally add nothing (§12.7: a probe equal to the new face
// scores 0.70; with the narrow face in the sum, a[0] would score
// (1 + 6·0.7)/7 ≈ 0.743), and a small group whose faces are all pinned stays
// in the model under its person.
func TestLoadRebuildsTheModelFromTheIndex(t *testing.T) {
	f := newGPFixtureAt(t, groupingP1Params())
	aPhotos, a := f.person(t, 0, 6)
	narrow := f.face(0, 0.7, 0.3)
	narrow.Box.W = 0.041 // 44 px of 1080: attach tier under every CoreWidthPx Gate A may ship (48–64)
	_, att := f.photo(t, narrow)
	_, b := f.person(t, 1, 5)
	_, c := f.person(t, 2, 3)
	gpRecluster(t, f.g)
	labels := []grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1), gpLabel(t, f.idx, att[0], "is", gpPersonX, 2)}
	for i, id := range c {
		labels = append(labels, gpLabel(t, f.idx, id, "is", gpPersonY, int64(3+i)))
	}
	f.pins.set(labels, map[string]string{gpPersonX: gpPersonX, gpPersonY: gpPersonY})
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g) // the "labels" re-cluster stores the pinned members as 'pin'
	p, inc := f.photo(t, f.face(0, 0.7, 0.3))
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	rows := gpAssign(t, f.idx)
	gc := gpGroupOf(t, f.idx, c[0])
	if rows[a[0]].How != howPin || rows[a[0]].ClusterID == 0 || rows[att[0]].How != howPin || rows[att[0]].ClusterID != rows[a[0]].ClusterID ||
		rows[inc[0]].How != howInc || gc.PersonID != gpPersonY {
		t.Fatalf("precondition: a[0] %+v and the narrow face %+v pinned in A's cluster, the new face %+v inc, C's group %+v named Y",
			rows[a[0]], rows[att[0]], rows[inc[0]], gc)
	}
	for _, id := range c {
		if rows[id].How != howPin || rows[id].ClusterID != gc.ClusterID {
			t.Fatalf("precondition: C face %+v pinned in C's cluster", rows[id])
		}
	}
	stored, err := f.idx.PhotoFaces([]string{aPhotos[0], p})
	if err != nil || len(stored) != 2 {
		t.Fatalf("PhotoFaces = %d faces, %v", len(stored), err)
	}

	g2 := NewGrouper(gpConfig(t, f))
	if key, _, _ := g2.ScoreVec(stored[0].Vec); key != "" {
		t.Fatalf("ScoreVec before Load = %q, want empty", key)
	}
	if err := g2.Load(); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name string
		vec  []float32
		key  string
		s1   float64
	}{
		{"pinned a[0]", stored[0].Vec, "p-" + gpPersonX, 0.75},
		{"the inc face", stored[1].Vec, "p-" + gpPersonX, 0.70},
		{"a new C face", gpVec(2, 452, 0.7), "p-" + gpPersonY, 0.70},
		{"a new B face", gpVec(1, 451, 0.7), grouping.GroupKey(gpGroupOf(t, f.idx, b[0]).GroupID), 0.70},
	} {
		k1, r1, q1 := f.g.ScoreVec(probe.vec)
		k2, r2, q2 := g2.ScoreVec(probe.vec)
		if k2 != probe.key || math.Abs(r2-probe.s1) > 0.005 || k1 != k2 || math.Abs(r1-r2) > 1e-9 || math.Abs(q1-q2) > 1e-9 {
			t.Fatalf("%s: after Load %q %.4f %.4f, running %q %.4f %.4f; want %q %.2f from both", probe.name, k2, r2, q2, k1, r1, q1, probe.key, probe.s1)
		}
	}
	if !g2.Clustered() {
		t.Fatal("Clustered() = false after Load of a clustered index")
	}
}

// splitPair adds two clusters of 5 one-face photos on the axes c, c+1 and c+2
// (the grouping package's sibling pair): X1's faces are √0.47·e_c +
// √0.40·e_{c+1} and X2's r·e_c + √0.40·e_{c+2} with r = (SplitLink +
// 0.01)/√0.47, each with a private axis, so every cross cosine is SplitLink +
// 0.01 (below StrictLink: two clusters). With share, X2's first face is in
// the photo of X1's first face. It returns X1's first face and a face at 0.70
// to X1 and 0.68 to X2.
func (f *gpFixture) splitPair(t *testing.T, c int, share bool) (x1 int64, probe []float32) {
	t.Helper()
	sl := grouping.ParamsAuraFaceV1P2.SplitLink
	r := (sl + 0.01) / math.Sqrt(0.47)
	var one, two []Detected
	for k := 0; k < 5; k++ {
		f.n++
		one = append(one, gpDetected(0.1, 0.2, gpMix(map[int]float64{c: math.Sqrt(0.47), c + 1: math.Sqrt(0.40), 100 + f.n: math.Sqrt(0.13)})))
		f.n++
		two = append(two, gpDetected(0.6, 0.2, gpMix(map[int]float64{c: r, c + 2: math.Sqrt(0.40), 100 + f.n: math.Sqrt(1 - r*r - 0.40)})))
	}
	for k := 0; k < 5; k++ {
		if share && k == 0 {
			_, ids := f.photo(t, one[k], two[k])
			x1 = ids[0]
			continue
		}
		_, ids := f.photo(t, one[k])
		if k == 0 {
			x1 = ids[0]
		}
		f.photo(t, two[k])
	}
	w0 := 0.6
	w1, w2 := (0.70-w0*math.Sqrt(0.47))/math.Sqrt(0.40), (0.68-w0*r)/math.Sqrt(0.40)
	return x1, gpMix(map[int]float64{c: w0, c + 1: w1, c + 2: w2, 460 + c: math.Sqrt(1 - w0*w0 - w1*w1 - w2*w2)})
}

// The top-5 Model of the p2 candidate survives a restart (contract §6.7,
// D38): a new Grouper rebuilds it from the index, core vectors and core
// photos included, on TestLoadRebuildsTheModelFromTheIndex's fixture. A probe
// equal to a[0] now scores (1 + 4·0.7)/5 = 0.76: its own vector is one of A's
// 6 core faces, so the top-5 holds it (the cluster mean gave 0.75). The other
// probes stay 0.70. Two split pairs cover the runner-up: D1 and D2 are split
// siblings, so a face at 0.70 to D1 and 0.68 to D2 has runner-up 0; E1 and
// E2 are linked alike but share a photo, so the same face of E keeps its
// runner-up 0.68, which needs the rebuilt core photos.
func TestLoadRebuildsTheTopKModel(t *testing.T) {
	f := newGPFixtureAt(t, grouping.ParamsAuraFaceV1P2)
	aPhotos, a := f.person(t, 0, 6)
	narrow := f.face(0, 0.7, 0.3)
	narrow.Box.W = 0.041 // 44 px of 1080: attach tier under every CoreWidthPx Gate A may ship (48–64)
	_, att := f.photo(t, narrow)
	_, b := f.person(t, 1, 5)
	_, c := f.person(t, 2, 3)
	d1, dProbe := f.splitPair(t, 10, false)
	e1, eProbe := f.splitPair(t, 20, true)
	gpRecluster(t, f.g)
	labels := []grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1), gpLabel(t, f.idx, att[0], "is", gpPersonX, 2)}
	for i, id := range c {
		labels = append(labels, gpLabel(t, f.idx, id, "is", gpPersonY, int64(3+i)))
	}
	f.pins.set(labels, map[string]string{gpPersonX: gpPersonX, gpPersonY: gpPersonY})
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(time.Hour)
	gpRecluster(t, f.g) // the "labels" re-cluster stores the pinned members as 'pin'
	p, inc := f.photo(t, f.face(0, 0.7, 0.3))
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	rows := gpAssign(t, f.idx)
	gc := gpGroupOf(t, f.idx, c[0])
	if rows[a[0]].How != howPin || rows[att[0]].How != howPin || rows[att[0]].ClusterID != rows[a[0]].ClusterID ||
		rows[inc[0]].How != howInc || gc.PersonID != gpPersonY {
		t.Fatalf("precondition: a[0] %+v and the narrow face %+v pinned in A's cluster, the new face %+v inc, C's group %+v named Y",
			rows[a[0]], rows[att[0]], rows[inc[0]], gc)
	}
	for _, x := range []int64{d1, e1} {
		if g := gpGroupOf(t, f.idx, x); g.Core != 5 {
			t.Fatalf("precondition: the split pair's first cluster has %d core faces, want 5", g.Core)
		}
	}
	stored, err := f.idx.PhotoFaces([]string{aPhotos[0], p})
	if err != nil || len(stored) != 2 {
		t.Fatalf("PhotoFaces = %d faces, %v", len(stored), err)
	}

	g2 := NewGrouper(gpConfig(t, f))
	if err := g2.Load(); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name   string
		vec    []float32
		key    string
		s1, s2 float64
	}{
		// a[0] is one of A's 6 core faces: its top-5 is (1 + 4·0.7)/5.
		{"pinned a[0]", stored[0].Vec, "p-" + gpPersonX, 0.76, 0},
		{"the inc face", stored[1].Vec, "p-" + gpPersonX, 0.70, 0},
		{"a new C face", gpVec(2, 452, 0.7), "p-" + gpPersonY, 0.70, 0},
		{"a new B face", gpVec(1, 451, 0.7), grouping.GroupKey(gpGroupOf(t, f.idx, b[0]).GroupID), 0.70, 0},
		{"between split siblings D1 and D2", dProbe, grouping.GroupKey(gpGroupOf(t, f.idx, d1).GroupID), 0.70, 0},
		{"between E1 and E2, which share a photo", eProbe, grouping.GroupKey(gpGroupOf(t, f.idx, e1).GroupID), 0.70, 0.68},
	} {
		k1, r1, q1 := f.g.ScoreVec(probe.vec)
		k2, r2, q2 := g2.ScoreVec(probe.vec)
		if k2 != probe.key || math.Abs(r2-probe.s1) > 0.005 || math.Abs(q2-probe.s2) > 0.005 ||
			k1 != k2 || math.Abs(r1-r2) > 1e-9 || math.Abs(q1-q2) > 1e-9 {
			t.Fatalf("%s: after Load %q %.4f %.4f, running %q %.4f %.4f; want %q %.2f %.2f from both",
				probe.name, k2, r2, q2, k1, r1, q1, probe.key, probe.s1, probe.s2)
		}
	}
}

// A node that ships new Params re-clusters once (contract §12.14, reason
// "params"), and only once: the run stores the new version, after which
// nothing is due. From then on new faces are scored by the new Params: at
// the p2 candidate a probe equal to one of A's 6 core faces scores
// (1 + 4·0.7)/5 = 0.76, where p1's cluster mean gave (1 + 5·0.7)/6 = 0.75.
func TestAParamsChangeReclustersOnceIntoTheNewModel(t *testing.T) {
	f := newGPFixtureAt(t, groupingP1Params())
	aPhotos, _ := f.person(t, 0, 6)
	f.person(t, 1, 5)
	gpRecluster(t, f.g)
	stored, err := f.idx.PhotoFaces(aPhotos[:1])
	if err != nil || len(stored) != 1 {
		t.Fatalf("PhotoFaces = %d faces, %v", len(stored), err)
	}
	if _, s1, _ := f.g.ScoreVec(stored[0].Vec); math.Abs(s1-0.75) > 0.005 {
		t.Fatalf("precondition: at p1 a[0] scores %.4f, want 0.75", s1)
	}
	c := gpConfig(t, f)
	c.Params = grouping.ParamsAuraFaceV1P2
	g2 := NewGrouper(c)
	if err := g2.Load(); err != nil {
		t.Fatal(err)
	}
	due, err := g2.Due(f.clock.Now(), 0)
	if err != nil || due != "params" {
		t.Fatalf("Due after the Params change = %q, %v; want params", due, err)
	}
	if _, err := g2.recluster(context.Background(), due); err != nil {
		t.Fatal(err)
	}
	if v := gpMeta(t, f.idx, "params_version"); v != grouping.ParamsAuraFaceV1P2.Version {
		t.Fatalf("params_version after the re-cluster = %q, want %q", v, grouping.ParamsAuraFaceV1P2.Version)
	}
	f.clock.Add(time.Hour)
	if due, err := g2.Due(f.clock.Now(), 0); err != nil || due != "" {
		t.Fatalf("Due after the params re-cluster = %q, %v; want nothing", due, err)
	}
	if key, s1, _ := g2.ScoreVec(stored[0].Vec); key == "" || math.Abs(s1-0.76) > 0.005 {
		t.Fatalf("after the re-cluster a[0] scores %q %.4f, want 0.76 (top-5)", key, s1)
	}
}

// With the switch off Run never starts: the first edit loads the grouper
// itself, so ScoreVec follows the edit at once.
func TestTheFirstRemapLoadsTheModel(t *testing.T) {
	f := newGPFixture(t)
	_, a := f.person(t, 0, 6)
	gpRecluster(t, f.g)

	g2 := NewGrouper(gpConfig(t, f)) // a fresh node: never loaded, never run
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[2], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})
	if err := g2.Remap(); err != nil {
		t.Fatal(err)
	}
	if r := gpAssign(t, f.idx)[a[2]]; r.How != howPin || r.Ident != "p-"+gpPersonX {
		t.Fatalf("named face = %+v; want pinned to X", r)
	}
	if key, s1, _ := g2.ScoreVec(gpVec(0, 450, 0.7)); key != "p-"+gpPersonX || math.Abs(s1-0.70) > 0.005 {
		t.Fatalf("ScoreVec after the first Remap = %q %.3f; want p-X 0.70", key, s1)
	}
}

func TestDueFollowsTheTriggerOrder(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	clustered := map[string]string{"clustered_at": strconv.FormatInt(now.Add(-time.Hour).Unix(), 10),
		"params_version": grouping.ParamsAuraFaceV1.Version, "new_since_cluster": "0", "eligible_at_cluster": "100"}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range clustered {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name       string
		faces      int
		meta       map[string]string
		pending    int
		pendingAge time.Duration
		backlog    int
		touchAgo   time.Duration // 0: no edit
		want       string
	}{
		{name: "no faces", faces: 0, want: ""},
		{name: "first waits for the backlog", faces: 100, backlog: 7, want: ""},
		{name: "first once the backlog drains", faces: 100, want: "first"},
		{name: "first during a long backfill", faces: 100, meta: map[string]string{"new_since_cluster": "2000"}, backlog: 7, want: "first"},
		{name: "params", faces: 100, meta: with(map[string]string{"params_version": "auraface-v1/p0"}), backlog: 7, want: "params"},
		{name: "backfill", faces: 100, meta: with(map[string]string{"new_since_cluster": "2000"}), backlog: 7, want: "backfill"},
		{name: "backfill not yet", faces: 100, meta: with(map[string]string{"new_since_cluster": "1999"}), backlog: 7, want: ""},
		{name: "pending", faces: 100, meta: clustered, pending: 50, pendingAge: time.Hour, want: "pending"},
		{name: "pending waits for the backlog", faces: 100, meta: clustered, pending: 50, pendingAge: 48 * time.Hour, backlog: 3, want: ""},
		{name: "pending below the floor", faces: 100, meta: clustered, pending: 49, pendingAge: time.Hour, want: ""},
		{name: "pending below 2% of the faces", faces: 2600, meta: clustered, pending: 51, pendingAge: time.Hour, want: ""},
		{name: "pending at 2% of the faces", faces: 2600, meta: clustered, pending: 52, pendingAge: time.Hour, want: "pending"},
		{name: "pending-age", faces: 100, meta: clustered, pending: 1, pendingAge: 25 * time.Hour, want: "pending-age"},
		{name: "pending-age not yet", faces: 100, meta: clustered, pending: 1, pendingAge: 23 * time.Hour, want: ""},
		{name: "removed", faces: 100, meta: with(map[string]string{"removed_since_cluster": "1"}), backlog: 7, want: "removed"},
		{name: "removed below 1%", faces: 100, meta: with(map[string]string{"removed_since_cluster": "1", "eligible_at_cluster": "101"}), want: ""},
		{name: "labels after the quiet minute", faces: 100, meta: clustered, backlog: 7, touchAgo: 61 * time.Second, want: "labels"},
		{name: "labels within the quiet minute", faces: 100, meta: clustered, touchAgo: 59 * time.Second, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := gpIndex(t)
			var dets []Detected
			for i := 0; i < tc.faces; i++ {
				dets = append(dets, gpDetected(float64(i%10)*0.088, float64(i/10%10)*0.08, gpVec(0, 100+i%400, 0.7)))
			}
			var ids []int64
			if len(dets) > 0 {
				ids = gpSave(t, idx, gpPhotoID(1), dets...)
			}
			for k, v := range tc.meta {
				if err := idx.SetMeta(k, v); err != nil {
					t.Fatal(err)
				}
			}
			var rows []AssignRow
			for i := 0; i < tc.pending; i++ {
				rows = append(rows, AssignRow{FaceID: ids[i], How: howPending, PendingSince: now.Add(-tc.pendingAge).Unix()})
			}
			if err := idx.WriteAssign(rows); err != nil {
				t.Fatal(err)
			}
			clock := &gpClock{t: now.Add(-tc.touchAgo)}
			g := NewGrouper(GrouperConfig{Index: idx, Library: &gpLibrary{}, Params: grouping.ParamsAuraFaceV1, Space: ModelAuraFaceV1, Now: clock.Now})
			if tc.touchAgo > 0 {
				g.Touch()
			}
			if got, err := g.Due(now, tc.backlog); err != nil || got != tc.want {
				t.Fatalf("Due = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// On a node where no worker runs, the grouper itself forgets the faces of
// deleted photos, so they never count as pending.
func TestRunForgetsFacesOfDeletedPhotos(t *testing.T) {
	f := newGPFixture(t)
	f.person(t, 0, 6)
	gpRecluster(t, f.g)
	gone := gpPhotoID(9000) // never in the library
	ids := gpSave(t, f.idx, gone, gpDetected(0.4, 0.3, gpVec(0, 460, 0.7)))
	if err := f.idx.WriteAssign([]AssignRow{{FaceID: ids[0], How: howPending, PendingSince: f.clock.Now().Add(-48 * time.Hour).Unix()}}); err != nil {
		t.Fatal(err)
	}
	// A library of 1000 faces where one goes: under the 1% removal trigger.
	if err := f.idx.SetMeta("eligible_at_cluster", "1000"); err != nil {
		t.Fatal(err)
	}
	if err := f.idx.SetMeta("new_since_cluster", "0"); err != nil {
		t.Fatal(err)
	}
	if due, err := f.g.Due(f.clock.Now(), 0); err != nil || due != "pending-age" {
		t.Fatalf("precondition: Due = %q, %v; want pending-age", due, err)
	}
	ranAt := gpMeta(t, f.idx, "clustered_at")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.g.Run(ctx, func() int { return 0 }, 10*time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		left, err := f.idx.PhotoFaces([]string{gone})
		if err != nil {
			t.Fatal(err)
		}
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not forget the deleted photo's face")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // a few more ticks
	cancel()
	<-done

	if due, err := f.g.Due(f.clock.Now(), 0); err != nil || due != "" {
		t.Fatalf("Due after forgetting = %q, %v; want nothing", due, err)
	}
	if v := gpMeta(t, f.idx, "clustered_at"); v != ranAt {
		t.Fatalf("clustered_at %s → %s: forgetting one face must not re-cluster", ranAt, v)
	}
	if gc, err := f.idx.GroupingCounts(ModelAuraFaceV1, 3); err != nil || gc.Pending != 0 || gc.RemovedSince != 1 {
		t.Fatalf("counts = %+v, %v; want 0 pending, 1 removed", gc, err)
	}
}

// The node log gets counts and timings only: never a person, group key or photo id.
func TestGrouperLogsCountsOnly(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)

	f := newGPFixture(t)
	photos, a := f.person(t, 0, 6)
	more, _ := f.person(t, 1, 5)
	photos = append(photos, more...)
	f.pins.set([]grouping.Label{gpLabel(t, f.idx, a[0], "is", gpPersonX, 1)}, map[string]string{gpPersonX: gpPersonX})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.g.Run(ctx, func() int { return 0 }, 10*time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !f.g.Clustered() {
		if time.Now().After(deadline) {
			t.Fatal("Run did not group within 3 s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p, _ := f.photo(t, f.face(0, 0.7, 0.3))
	photos = append(photos, p)
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	if err := f.g.Remap(); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done

	out := buf.String()
	if !strings.Contains(out, "faces: grouped 11 faces into 2 groups (2 shown) in ") || !strings.Contains(out, "(first)") {
		t.Fatalf("log has no count line for the first grouping:\n%s", out)
	}
	if regexp.MustCompile(`p-[0-9a-f]{8}|g-[0-9]`).MatchString(out) || strings.Contains(out, gpPersonX) {
		t.Fatalf("log names a person or group:\n%s", out)
	}
	for _, id := range photos {
		if strings.Contains(out, id) {
			t.Fatalf("log names a photo:\n%s", out)
		}
	}
}

func TestServiceReportsGroupingAndDeleteStopsTheGrouper(t *testing.T) {
	f := newGPFixture(t)
	f.person(t, 0, 6)
	f.person(t, 1, 1) // seen once: grouped, not shown
	svc := NewService(ServiceConfig{Index: f.idx, Library: f.lib, Files: newFakeFiles(t), Owner: "u1",
		Info: DefaultInfo, Enabled: true, Grouper: f.g, StateDir: t.TempDir()})
	gpRecluster(t, f.g)

	if st := svc.Status(); !st.Clustered || st.People != 1 || st.Faces != 7 {
		t.Fatalf("Status = %+v; want clustered, 1 person shown, 7 faces", st)
	}
	if _, err := svc.DeleteIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.g.Clustered() {
		t.Fatal("the grouper still reports a grouping after DeleteIndex")
	}
	p, _ := f.photo(t, f.face(0, 0.7, 0.3))
	if err := f.g.AssignNew([]string{p}); err != nil {
		t.Fatal(err)
	}
	if rows := gpAssign(t, f.idx); len(rows) != 0 {
		t.Fatalf("the grouper wrote %d rows after DeleteIndex", len(rows))
	}
}
