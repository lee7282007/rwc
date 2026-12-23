package faces

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// Real-shaped ids: account and person ids are lowercase UUIDs, device ids iPhone UUIDs.
const (
	pfOwner   = "3f2b8c1e-7a4d-4e21-9b6f-0c5d8e7a1b23"
	pfOther   = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	pfPhone   = "6F1C2A9E-3B4D-4E5F-8A7B-9C0D1E2F3A4B" // the owner's iPhone: front-camera shots and 自拍
	pfCamera  = "0B5E8D7C-1A2B-4C3D-8E9F-A0B1C2D3E4F5" // a second device
	pfPersonD = "4d7a2c9e-6b1f-4e8a-9c3d-2f5b8e1a7c60" // the hidden person the fixture makes of D
	pfPersonE = "b3e8f1a6-2d9c-4a7b-8e5f-1c4a7d2b9e03" // E, named 李雷 and merged into D
)

// pfStart is the fixture clock's first tick; every call moves it one second.
var pfStart = time.Date(2026, 10, 4, 8, 0, 0, 0, time.UTC)

// pfShanghai is the home zone; tests pin time.Local elsewhere (New York).
func pfShanghai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// pfNewYork pins time.Local to America/New_York for the test.
func pfNewYork(t *testing.T) {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = ny
	t.Cleanup(func() { time.Local = old })
}

// pfPhotoID is a photo id in the node's format (a lowercase UUID v4), coded
// by fixture letter and number so failures stay readable: the first two hex
// digits are the letter's ASCII code ('a' = 61, 's' = 73), then the number.
func pfPhotoID(letter byte, n int) string {
	return fmt.Sprintf("%02x%06d-4f2a-4c1e-9b3d-5e6f7a8b9c0d", letter, n)
}

// pfLetter is the fixture letter pfPhotoID coded into id.
func pfLetter(id string) byte {
	b, _ := strconv.ParseUint(id[:2], 16, 8)
	return byte(b)
}

// pfVec is a synthetic embedding from the exact basis builder (contract
// §13.1, cluster facts §10.1): √ρ on the identity's axis plus √(1−ρ) on the
// face's own axis, so two faces of one identity have cosine √(ρ₁ρ₂) and
// faces of different identities 0. ρ = 1 gives the identity axis itself.
func pfVec(identAxis, ownAxis int, rho float64) []float32 {
	v := make([]float32, EmbeddingDim)
	v[identAxis] = float32(math.Sqrt(rho))
	if rho < 1 {
		v[ownAxis] = float32(math.Sqrt(1 - rho))
	}
	return v
}

// pfFace is one face to store: who (fixture letter), where, and how good.
type pfFace struct {
	who     rune // 'A'…: the identity axis is who − 'A'
	x, w    float64
	rho     float64
	quality float64
}

// pfShot is one library photo of the fixture.
type pfShot struct {
	id     string
	at     time.Time
	device string
	faces  []pfFace
	front  bool // front camera (face_analysis.front_camera = 1)
	selfie bool // in the phone album 自拍
}

// pfFiles is the data drive as library.Files sees it.
type pfFiles struct{ root string }

func (f pfFiles) OriginalPath(id, ext string) (string, error) {
	return filepath.Join(f.root, "originals", id+ext), nil
}
func (f pfFiles) ThumbnailPath(id, size string) string {
	return filepath.Join(f.root, "thumbnails", size, id+".jpg")
}
func (f pfFiles) OriginalsDir() string { return filepath.Join(f.root, "originals") }
func (f pfFiles) Available() bool      { return true }

// pfPlaces names a few photos' places (library.Service.PlaceLabels' shape).
type pfPlaces map[string][2]string // photo id → {spot, city}

func (p pfPlaces) PlaceLabels(photos []*model.Photo) (spot, city map[string]string, err error) {
	spot, city = map[string]string{}, map[string]string{}
	for _, ph := range photos {
		if l, ok := p[ph.ID]; ok {
			spot[ph.ID], city[ph.ID] = l[0], l[1]
		}
	}
	return spot, city, nil
}

// peopleFixture is a node with a real face index, main database and people
// store, synthetic faces of six people, and one full clustering:
//   - A: 16 photos over 2022–2025 (4 a year in the home zone, one of them
//     2024-12-31 16:30 UTC, which is 2025 in Shanghai); 6 front-camera shots
//     and 2 in the 自拍 album on pfPhone, so A is the "me" candidate.
//   - B: 8 photos (3 with A; 3 in one burst, shot in the same second:
//     support 6), one face cut by the left edge of the frame (stored x = 0)
//     that is B's best face.
//   - C: 2 photos (support 2: under 其他人).
//   - D: 6 photos in 2020, hidden by the fixture (an unnamed hidden person, pfPersonD).
//   - E: 5 photos in 2019, named 李雷 (称呼 雷子) and merged into D by the fixture (pfPersonE).
//   - F: 8 photos in 2018, alone: shown, unnamed, never with A.
//
// D and E have enough faces that anchors (at most 3 exemplars a year) never
// pin all but one of them, so the faces left unpinned keep their person
// through carry-over when the grouper re-maps (contract §12.10, §12.13).
type peopleFixture struct {
	svc    *Service
	idx    *Index
	db     *database.DB
	users  *personal.Store
	g      *Grouper
	wc     *wechat.Store
	files  pfFiles
	home   *time.Location
	shots  []pfShot
	photos map[byte][]string // letter → photo ids, in fixture order
	faceOf map[string]map[rune]int64
	edge   string         // B's photo with the edge face
	axes   map[string]int // private axis of each stored face (photo + who)
	tick   atomic.Int64
}

func newPeopleFixture(t *testing.T) *peopleFixture {
	t.Helper()
	fx := &peopleFixture{home: pfShanghai(t), photos: map[byte][]string{}, faceOf: map[string]map[rune]int64{}, axes: map[string]int{}}
	var err error
	if fx.db, err = database.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fx.db.Close() })
	if fx.users, err = personal.Open(fx.db.SQL()); err != nil {
		t.Fatal(err)
	}
	if fx.idx, err = OpenIndex(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fx.idx.Close() })
	if fx.wc, err = wechat.OpenStore(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fx.wc.Close() })
	fx.files = pfFiles{root: t.TempDir()}
	if err := os.MkdirAll(fx.files.OriginalsDir(), 0o755); err != nil {
		t.Fatal(err)
	}

	shot := func(letter byte, n int, at time.Time, device string, faces ...pfFace) *pfShot {
		fx.shots = append(fx.shots, pfShot{id: pfPhotoID(letter, n), at: at, device: device, faces: faces})
		return &fx.shots[len(fx.shots)-1]
	}
	a := func(x float64) pfFace { return pfFace{who: 'A', x: x, w: 0.12, rho: 0.70, quality: 0.62} }
	other := func(who rune) pfFace { return pfFace{who: who, x: 0.60, w: 0.10, rho: 0.70, quality: 0.60} }
	n := 0
	for year := 2022; year <= 2025; year++ {
		for _, month := range []time.Month{2, 5, 8, 11} {
			at := time.Date(year, month, 10, 2, 0, 0, 0, time.UTC)
			if year == 2024 && month == 11 {
				at = time.Date(2024, 12, 31, 16, 30, 0, 0, time.UTC) // 2025-01-01 00:30 in Shanghai
			}
			faces := []pfFace{a(0.20)}
			if n < 3 {
				faces = append(faces, other('B')) // B with A in A's first three shots
			}
			s := shot('a', n, at, pfPhone, faces...)
			s.front = n < 6
			s.selfie = n == 6 || n == 7
			n++
		}
	}
	for i := 0; i < 5; i++ {
		f := other('B')
		if i == 0 {
			f = pfFace{who: 'B', x: -0.02, w: 0.10, rho: 0.80, quality: 0.90} // cut by the frame: stored x = 0, w = 0.08
		}
		at := time.Date(2023, 7, 1+i, 9, 0, 0, 0, time.UTC)
		if i >= 2 {
			at = time.Date(2023, 7, 3, 9, 0, 0, 0, time.UTC) // the burst: three shots in one second
		}
		shot('b', i, at, pfCamera, f)
	}
	fx.edge = pfPhotoID('b', 0)
	for i := 0; i < 2; i++ {
		shot('c', i, time.Date(2021, 3, 1+i, 9, 0, 0, 0, time.UTC), pfCamera, other('C'))
	}
	for i := 0; i < 6; i++ {
		shot('d', i, time.Date(2020, 4, 1+i, 9, 0, 0, 0, time.UTC), pfCamera, other('D'))
	}
	for i := 0; i < 5; i++ {
		shot('e', i, time.Date(2019, 5, 1+i, 9, 0, 0, 0, time.UTC), pfCamera, other('E'))
	}
	for i := 0; i < 8; i++ {
		shot('f', i, time.Date(2018, 6, 1+i, 9, 0, 0, 0, time.UTC), pfCamera, other('F'))
	}
	fx.store(t, fx.shots)
	if err := fx.db.ReplaceBurstMembers(map[string]string{pfPhotoID('b', 2): pfPhotoID('b', 2), pfPhotoID('b', 3): pfPhotoID('b', 2), pfPhotoID('b', 4): pfPhotoID('b', 2)}); err != nil {
		t.Fatal(err)
	}

	params, _ := grouping.ParamsFor(ModelAuraFaceV1)
	fx.g = NewGrouper(GrouperConfig{Index: fx.idx, Library: fx.db, Pins: UsersPins{Users: fx.users}, Owner: pfOwner, Params: params,
		Space: ModelAuraFaceV1, Home: func() *time.Location { return fx.home }, Workers: 2})
	fx.recluster(t)
	places := pfPlaces{}
	for _, id := range fx.photos['a'][11:] {
		places[id] = [2]string{"挪威·奥斯陆·维格朗雕塑公园", "挪威·奥斯陆"}
	}
	fx.svc = NewService(ServiceConfig{Index: fx.idx, Library: fx.db, Files: fx.files, Owner: pfOwner,
		Home: func() *time.Location { return fx.home }, Info: DefaultInfo, Enabled: true, StateDir: t.TempDir(),
		Grouper: fx.g, Users: fx.users, Places: places, Wechat: func() *wechat.Store { return fx.wc }})
	fx.svc.views.now = fx.now

	// Hide D, name E 李雷 (称呼 雷子), merge E into D: three changes written
	// straight to the people store, as the service's 隐藏, 起名 and 合并
	// write them (rows, and anchors on each group's exemplars).
	gD := pfItoa(fx.group(t, 'D'))
	d := personal.Person{ID: pfPersonD, Aliases: []string{}, Hidden: true}
	fx.apply(t, personal.PeopleChange{Kind: "hide", Summary: "隐藏：未命名 #" + gD,
		Upsert: []personal.Person{d}, Labels: fx.anchorsOn(t, 'D', d.ID)})
	e := personal.Person{ID: pfPersonE, Name: "李雷", Aliases: []string{"雷子"}}
	fx.apply(t, personal.PeopleChange{Kind: "name", Summary: "起名：李雷；改称呼：李雷",
		Upsert: []personal.Person{e}, Labels: fx.anchorsOn(t, 'E', e.ID)})
	e.MergedInto = d.ID
	fx.apply(t, personal.PeopleChange{Kind: "merge", Summary: "合并：李雷 → 未命名 #" + gD, Upsert: []personal.Person{e}})
	return fx
}

func pfPtr[T any](v T) *T { return &v }

// now is the fixture clock: the next tick (the service's view clock too).
func (fx *peopleFixture) now() time.Time {
	return pfStart.Add(time.Duration(fx.tick.Add(1)) * time.Second)
}

// apply writes c to the owner's people data at the next tick, then re-maps
// the faces and drops the view, as a service write does (without its Touch).
func (fx *peopleFixture) apply(t *testing.T, c personal.PeopleChange) {
	t.Helper()
	if _, err := fx.users.ApplyPeopleChange(pfOwner, fx.now(), c); err != nil {
		t.Fatalf("apply %s: %v", c.Kind, err)
	}
	if err := fx.g.Remap(); err != nil {
		t.Fatalf("Remap: %v", err)
	}
	fx.svc.views.drop()
}

// undo undoes the owner's latest people change in the store, then re-maps.
func (fx *peopleFixture) undo(t *testing.T) {
	t.Helper()
	if _, err := fx.users.UndoPeopleChange(pfOwner, fx.now()); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if err := fx.g.Remap(); err != nil {
		t.Fatalf("Remap: %v", err)
	}
	fx.svc.views.drop()
}

// pin makes who's group the new person p (p.ID is set here) in one change, as
// the service's first write on a group does: p's row plus anchors on the
// group's exemplars. It returns p's key.
func (fx *peopleFixture) pin(t *testing.T, who rune, p personal.Person, kind, summary string) string {
	t.Helper()
	p.ID = uuid.NewString()
	fx.apply(t, personal.PeopleChange{Kind: kind, Summary: summary, Upsert: []personal.Person{p}, Labels: fx.anchorsOn(t, who, p.ID)})
	return grouping.PersonKey(p.ID)
}

// anchorsOn is is labels for pid on the stored boxes of the exemplars of the
// cluster holding who's last face (at most 12), as the service writes anchors.
func (fx *peopleFixture) anchorsOn(t *testing.T, who rune, pid string) []personal.PeopleLabel {
	t.Helper()
	v := fx.view(t)
	var out []personal.PeopleLabel
	for _, id := range fx.exemplarsOf(t, who) {
		if len(out) == 12 {
			break
		}
		f := v.faces[id]
		out = append(out, personal.PeopleLabel{PhotoID: f.PhotoID, X: f.Box.X, Y: f.Box.Y, W: f.Box.W, H: f.Box.H,
			Verdict: personal.LabelIs, PersonID: pid, Source: personal.SourceAnchor})
	}
	if len(out) == 0 {
		t.Fatalf("%c's cluster has no exemplars", who)
	}
	return out
}

// exemplarsOf is the exemplar face ids of the cluster holding who's last face.
func (fx *peopleFixture) exemplarsOf(t *testing.T, who rune) []int64 {
	t.Helper()
	group := fx.group(t, who)
	groups, err := fx.idx.Groups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.GroupID == group {
			return g.Exemplars
		}
	}
	return nil
}

// store writes shots into the main database (photos, the 自拍 album) and
// their faces into the index, as the worker would.
func (fx *peopleFixture) store(t *testing.T, shots []pfShot) {
	t.Helper()
	for i := range shots {
		s := &shots[i]
		at := s.at
		if err := fx.db.CreatePhoto(&model.Photo{ID: s.id, Filename: "IMG_" + s.id[:8] + ".HEIC", MimeType: "image/heic", Size: 2_481_152,
			Checksum: s.id[:16], DeviceID: s.device, TakenAt: &at, OwnerUserID: pfOwner}); err != nil {
			t.Fatal(err)
		}
		if s.selfie {
			if err := fx.db.SaveLocalAlbumMemberships(s.device, s.id, "", []model.LocalAlbum{{LocalID: "B7E3D1C2-9A4F-4E8B-A1C3-5D7F9B2E4A6C/L0/040", Name: "自拍"}}); err != nil {
				t.Fatal(err)
			}
		}
		fx.saveFaces(t, s, 0)
		if s.front {
			if err := fx.idx.SetFrontCamera(s.id, true); err != nil {
				t.Fatal(err)
			}
		}
		fx.photos[pfLetter(s.id)] = append(fx.photos[pfLetter(s.id)], s.id)
	}
}

// saveFaces stores shot s's faces (boxes moved right by dx), recording the new face ids.
func (fx *peopleFixture) saveFaces(t *testing.T, s *pfShot, dx float64) {
	t.Helper()
	r := ImageFaces{OK: true, Width: 1080, Height: 1440}
	for _, f := range s.faces {
		box := grouping.Box{X: f.x + dx, Y: 0.30, W: f.w, H: f.w}
		cx, cy := box.X+box.W/2, box.Y+box.H/2
		r.Faces = append(r.Faces, Detected{
			Box:        box,
			Landmarks:  [][2]float64{{cx - box.W/5, cy - box.H/6}, {cx + box.W/5, cy - box.H/6}, {cx, cy}, {cx - box.W/6, cy + box.H/4}, {cx + box.W/6, cy + box.H/4}},
			Confidence: 0.99, Quality: f.quality, Norm: 21.5,
			Embedding: fx.vec(s.id, f),
		})
	}
	ids, err := fx.idx.SaveFaces(s.id, DefaultInfo.Pipeline(), ModelAuraFaceV1, r, s.at)
	if err != nil {
		t.Fatal(err)
	}
	fx.faceOf[s.id] = map[rune]int64{}
	for i, f := range s.faces {
		fx.faceOf[s.id][f.who] = ids[i]
	}
}

// faceAxis is the private axis of who's face in photo (from 300 up, under
// the 512 dimensions); the same face keeps its axis when stored again.
func (fx *peopleFixture) faceAxis(photo string, who rune) int {
	k := photo + string(who)
	if a, ok := fx.axes[k]; ok {
		return a
	}
	fx.axes[k] = 300 + len(fx.axes)
	return fx.axes[k]
}

// vec is f's embedding in photo: its identity axis alone when ρ = 1.
func (fx *peopleFixture) vec(photo string, f pfFace) []float32 {
	if f.rho >= 1 {
		return pfVec(int(f.who-'A'), 0, 1)
	}
	return pfVec(int(f.who-'A'), fx.faceAxis(photo, f.who), f.rho)
}

// recluster runs a full grouping and drops the service's view (an index
// change alone would wait out viewTTL).
func (fx *peopleFixture) recluster(t *testing.T) {
	t.Helper()
	if _, err := fx.g.Recluster(context.Background()); err != nil {
		t.Fatalf("Recluster: %v", err)
	}
	if fx.svc != nil {
		fx.svc.views.drop()
	}
}

// view is a freshly built people view.
func (fx *peopleFixture) view(t *testing.T) *peopleView {
	t.Helper()
	fx.svc.views.drop()
	v, err := fx.svc.currentView()
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	return v
}

// face is who's face id in the fixture's photo n of letter.
func (fx *peopleFixture) face(t *testing.T, letter byte, n int, who rune) int64 {
	t.Helper()
	id, ok := fx.faceOf[fx.photos[letter][n]][who]
	if !ok {
		t.Fatalf("no face of %c in %c%d", who, letter, n)
	}
	return id
}

// key is the identity key who's faces carry now (read through the view).
func (fx *peopleFixture) key(t *testing.T, who rune) string {
	t.Helper()
	letter := byte(who - 'A' + 'a')
	f := fx.view(t).faces[fx.face(t, letter, len(fx.photos[letter])-1, who)]
	if f == nil || f.key == "" {
		t.Fatalf("%c has no identity", who)
	}
	return f.key
}

// group is the group number of the cluster holding who's last face.
func (fx *peopleFixture) group(t *testing.T, who rune) int64 {
	t.Helper()
	letter := byte(who - 'A' + 'a')
	f := fx.view(t).faces[fx.face(t, letter, len(fx.photos[letter])-1, who)]
	groups, err := fx.idx.Groups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.ClusterID == f.ClusterID {
			return g.GroupID
		}
	}
	t.Fatalf("%c is in no cluster", who)
	return 0
}

// labels is the owner's people labels.
func (fx *peopleFixture) labels(t *testing.T) []personal.PeopleLabel {
	t.Helper()
	ls, err := fx.users.PeopleLabels(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

// lastOp is the owner's latest live people op.
func (fx *peopleFixture) lastOp(t *testing.T) personal.PeopleOp {
	t.Helper()
	op, ok, err := fx.users.LastPeopleOp(pfOwner)
	if err != nil || !ok {
		t.Fatalf("LastPeopleOp = %v, %v", ok, err)
	}
	return op
}

// person is the owner's person row id.
func (fx *peopleFixture) person(t *testing.T, id string) (personal.Person, bool) {
	t.Helper()
	people, err := fx.users.People(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range people {
		if p.ID == id {
			return p, true
		}
	}
	return personal.Person{}, false
}

// rawIdents is face_assign's idents and face_groups' person ids as stored.
func (fx *peopleFixture) rawIdents(t *testing.T) (faces map[int64]string, groups map[int64]string) {
	t.Helper()
	faces, groups = map[int64]string{}, map[int64]string{}
	rows, err := fx.idx.Assignments()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		faces[r.FaceID] = r.Ident
	}
	gs, err := fx.idx.Groups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		groups[g.GroupID] = g.PersonID
	}
	return faces, groups
}

func TestPeopleFixtureHasSixIdentities(t *testing.T) {
	fx := newPeopleFixture(t)
	v := fx.view(t)
	want := map[rune]struct {
		photos, support int
		named, hidden   bool
	}{
		'A': {16, 16, false, false},
		'B': {8, 6, false, false}, // the burst counts once
		'C': {2, 2, false, false},
		'F': {8, 8, false, false},
		'D': {11, 11, true, true}, // D and E are one hidden person, named 李雷 through E
		'E': {11, 11, true, true},
	}
	for who, w := range want {
		id := v.byKey[fx.key(t, who)]
		if id == nil || len(id.photos) != w.photos || id.support != w.support || id.named != w.named || id.hidden != w.hidden {
			t.Errorf("%c = %+v, want %+v", who, id, w)
		}
	}
	for _, who := range "ABCF" {
		if !strings.HasPrefix(fx.key(t, who), "g-") {
			t.Errorf("%c is %s, want an unnamed group", who, fx.key(t, who))
		}
	}
	if fx.key(t, 'D') != grouping.PersonKey(pfPersonD) || fx.key(t, 'E') != fx.key(t, 'D') {
		t.Errorf("D is %s, E is %s: both should be the hidden person %s", fx.key(t, 'D'), fx.key(t, 'E'), grouping.PersonKey(pfPersonD))
	}
}

func pfItoa(n int64) string { return strconv.FormatInt(n, 10) }
