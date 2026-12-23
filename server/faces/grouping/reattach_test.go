package grouping

import (
	"math"
	"reflect"
	"testing"
)

// reattachT0 is 2026-10-04T00:00:00Z: labels store unix seconds.
const reattachT0 = 1791072000

// reattachCanon is every person canonical to itself.
var reattachCanon = map[string]string{synthP: synthP, synthQ: synthQ, synthZ: synthZ}

// reattachLabel is a user label on photo tag at box, made k seconds after reattachT0.
func reattachLabel(id int64, photo string, box Box, verdict, person string, k int64) Label {
	return Label{ID: id, PhotoID: synthPhotoID(photo), Box: box, Verdict: verdict, PersonID: person, Source: "user", CreatedAt: reattachT0 + k}
}

func TestIoU(t *testing.T) {
	a := Box{X: 0.1, Y: 0.1, W: 0.2, H: 0.2}
	cases := []struct {
		b    Box
		want float64
	}{
		{a, 1},
		{Box{X: 0.14, Y: 0.1, W: 0.2, H: 0.2}, 0.032 / 0.048},
		{Box{X: 0.5, Y: 0.5, W: 0.1, H: 0.1}, 0},
		{Box{X: 0.15, Y: 0.15, W: 0.1, H: 0.1}, 0.25},
		{Box{}, 0},
	}
	for _, c := range cases {
		if got := IoU(a, c.b); math.Abs(got-c.want) > 1e-12 {
			t.Errorf("IoU(%v, %v) = %v, want %v", a, c.b, got, c.want)
		}
	}
}

// Item 12: a detection shifted to IoU ≈ 0.67 matches; two adjacent faces
// match 1:1; a merged person is canonicalized; anchors count like user labels.
func TestReattachMatchesShiftedAndAdjacentFaces(t *testing.T) {
	labels := []Label{
		reattachLabel(1, "p1", Box{X: 0.10, Y: 0.30, W: 0.20, H: 0.20}, "is", synthP, 0),
		reattachLabel(2, "p1", Box{X: 0.25, Y: 0.30, W: 0.20, H: 0.20}, "is", synthQ, 1),
		reattachLabel(3, "p2", Box{X: 0.40, Y: 0.40, W: 0.20, H: 0.20}, "is", synthZ, 2),
	}
	labels[2].Source = "anchor"
	dets := []Det{
		{FaceID: 501, PhotoID: synthPhotoID("p1"), Box: Box{X: 0.12, Y: 0.30, W: 0.20, H: 0.20}},
		{FaceID: 502, PhotoID: synthPhotoID("p1"), Box: Box{X: 0.24, Y: 0.30, W: 0.20, H: 0.20}},
		{FaceID: 601, PhotoID: synthPhotoID("p2"), Box: Box{X: 0.44, Y: 0.40, W: 0.20, H: 0.20}},
	}
	canon := map[string]string{synthP: synthP, synthQ: synthQ, synthZ: synthP} // Z was merged into P
	pins, dormant := Reattach(labels, dets, canon)
	want := []Pin{{FaceID: 501, PersonID: synthP}, {FaceID: 502, PersonID: synthQ}, {FaceID: 601, PersonID: synthP}}
	if !reflect.DeepEqual(pins, want) || len(dormant) != 0 {
		t.Errorf("pins %+v, dormant %v; want %+v and none", pins, dormant, want)
	}
}

// Item 12: IoU in [0.3, 0.5) matches only through the centre-containment
// fallback (each centre inside the other box, area ratio in [0.5, 2]), and
// nothing below IoU 0.3 or with a larger area ratio below IoU 0.5 matches.
func TestReattachFallsBackOnCentreContainment(t *testing.T) {
	label := reattachLabel(1, "p1", Box{X: 0.30, Y: 0.30, W: 0.20, H: 0.20}, "is", synthP, 0)
	shifted := Det{FaceID: 7, PhotoID: synthPhotoID("p1"), Box: Box{X: 0.39, Y: 0.30, W: 0.20, H: 0.20}}
	if iou := IoU(label.Box, shifted.Box); iou < 0.3 || iou >= 0.5 {
		t.Fatalf("fixture: IoU %v, want in [0.3, 0.5)", iou)
	}
	pins, dormant := Reattach([]Label{label}, []Det{shifted}, reattachCanon)
	if !reflect.DeepEqual(pins, []Pin{{FaceID: 7, PersonID: synthP}}) || dormant != nil {
		t.Errorf("fallback: pins %+v, dormant %v; want face 7 on P", pins, dormant)
	}
	// Concentric but 2.8× smaller: IoU 0.36, centres contained, area ratio fails.
	small := Det{FaceID: 8, PhotoID: synthPhotoID("p1"), Box: Box{X: 0.34, Y: 0.34, W: 0.12, H: 0.12}}
	pins, dormant = Reattach([]Label{label}, []Det{small}, reattachCanon)
	if pins != nil || !reflect.DeepEqual(dormant, []int64{1}) {
		t.Errorf("area ratio 2.8: pins %+v, dormant %v; want no pin and label 1 dormant", pins, dormant)
	}
	// IoU 1/3 and area ratio 1.25, but only one centre inside the other box:
	// on p2 the label's centre is inside the wider detection, whose centre
	// lies right of the label; on p3 the boxes are swapped.
	sq, wide := Box{X: 0.25, Y: 0.25, W: 0.25, H: 0.25}, Box{X: 0.359375, Y: 0.25, W: 0.3125, H: 0.25}
	if iou := IoU(sq, wide); math.Abs(iou-1.0/3) > 1e-12 {
		t.Fatalf("fixture: IoU %v, want 1/3", iou)
	}
	labels := []Label{reattachLabel(2, "p2", sq, "is", synthP, 1), reattachLabel(3, "p3", wide, "is", synthP, 2)}
	dets := []Det{{FaceID: 9, PhotoID: synthPhotoID("p2"), Box: wide}, {FaceID: 10, PhotoID: synthPhotoID("p3"), Box: sq}}
	pins, dormant = Reattach(labels, dets, reattachCanon)
	if pins != nil || !reflect.DeepEqual(dormant, []int64{2, 3}) {
		t.Errorf("one centre outside: pins %+v, dormant %v; want no pin and labels 2, 3 dormant", pins, dormant)
	}
	// The 0.30 floor, from both sides. Both centres lie inside the other box
	// and the area ratio is in [0.5, 2] each time: at IoU 0.320 the label
	// matches, at IoU 0.285 it stays dormant.
	square := reattachLabel(4, "p4", sq, "is", synthP, 3)
	cases := []struct {
		name    string
		det     Box
		iou     float64
		pins    []Pin
		dormant []int64
	}{
		{"IoU 0.320, area ratio 1.72", Box{X: 0.296875, Y: 0.296875, W: 0.328125, H: 0.328125}, 0.3201, []Pin{{FaceID: 11, PersonID: synthP}}, nil},
		{"IoU 0.285, area ratio 1.13", Box{X: 0.328125, Y: 0.328125, W: 0.265625, H: 0.265625}, 0.2854, nil, []int64{4}},
		// Concentric and 2.07× larger: IoU 0.484 is under the primary 0.5,
		// and the area ratio keeps it out of the fallback.
		{"IoU 0.484, area ratio 2.07", Box{X: 0.1953125, Y: 0.1953125, W: 0.359375, H: 0.359375}, 0.4839, nil, []int64{4}},
	}
	for _, c := range cases {
		if iou := IoU(sq, c.det); math.Abs(iou-c.iou) > 1e-4 {
			t.Fatalf("%s: fixture IoU %v, want %v", c.name, iou, c.iou)
		}
		pins, dormant = Reattach([]Label{square}, []Det{{FaceID: 11, PhotoID: synthPhotoID("p4"), Box: c.det}}, reattachCanon)
		if !reflect.DeepEqual(pins, c.pins) || !reflect.DeepEqual(dormant, c.dormant) {
			t.Errorf("%s: pins %+v, dormant %v; want %+v and %v", c.name, pins, dormant, c.pins, c.dormant)
		}
	}
}

// Item 12: matching is 1:1 on both sides. Labels is P (older) and is Q
// (newer) are two faces (IoU 1/3); one detection between them has IoU 0.6
// with each, an exact tie, so the newer label wins it and the older one is
// dormant. One label with two detections takes only its best one, and the
// lower face id on an exact tie. Labels at IoU 0.58, under the 0.6 that
// makes one face, stay two faces.
func TestReattachMatchesOneToOneAndPrefersTheNewerLabel(t *testing.T) {
	labels := []Label{
		reattachLabel(1, "p1", Box{X: 0.125, Y: 0.25, W: 0.25, H: 0.25}, "is", synthP, 0),
		reattachLabel(2, "p1", Box{X: 0.25, Y: 0.25, W: 0.25, H: 0.25}, "is", synthQ, 1),
	}
	between := Det{FaceID: 7, PhotoID: synthPhotoID("p1"), Box: Box{X: 0.1875, Y: 0.25, W: 0.25, H: 0.25}}
	if a, b := IoU(labels[0].Box, between.Box), IoU(labels[1].Box, between.Box); a != b || math.Abs(a-0.6) > 1e-12 {
		t.Fatalf("fixture: IoU %v and %v, want an exact tie at 0.6", a, b)
	}
	pins, dormant := Reattach(labels, []Det{between}, reattachCanon)
	if want := []Pin{{FaceID: 7, PersonID: synthQ}}; !reflect.DeepEqual(pins, want) || !reflect.DeepEqual(dormant, []int64{1}) {
		t.Errorf("pins %+v, dormant %v; want %+v and [1]", pins, dormant, want)
	}
	exact := Det{FaceID: 8, PhotoID: synthPhotoID("p1"), Box: labels[1].Box}
	pins, dormant = Reattach(labels[1:], []Det{between, exact}, reattachCanon)
	if want := []Pin{{FaceID: 8, PersonID: synthQ}}; !reflect.DeepEqual(pins, want) || dormant != nil {
		t.Errorf("one label, two detections: pins %+v, dormant %v; want %+v", pins, dormant, want)
	}
	right := Det{FaceID: 6, PhotoID: synthPhotoID("p1"), Box: Box{X: 0.3125, Y: 0.25, W: 0.25, H: 0.25}}
	if a, b := IoU(labels[1].Box, between.Box), IoU(labels[1].Box, right.Box); a != b {
		t.Fatalf("fixture: IoU %v and %v, want an exact tie", a, b)
	}
	pins, dormant = Reattach(labels[1:], []Det{between, right}, reattachCanon)
	if want := []Pin{{FaceID: 6, PersonID: synthQ}}; !reflect.DeepEqual(pins, want) || dormant != nil {
		t.Errorf("one label, two detections at an exact tie: pins %+v, dormant %v; want %+v (the lower face id)", pins, dormant, want)
	}
	near := []Label{
		reattachLabel(3, "p5", Box{X: 0.25, Y: 0.25, W: 0.25, H: 0.25}, "is", synthP, 0),
		reattachLabel(4, "p5", Box{X: 0.31640625, Y: 0.25, W: 0.25, H: 0.25}, "is", synthQ, 1),
	}
	if iou := IoU(near[0].Box, near[1].Box); math.Abs(iou-0.5803) > 1e-4 {
		t.Fatalf("fixture: IoU %v, want 0.5803", iou)
	}
	dets := []Det{{FaceID: 21, PhotoID: synthPhotoID("p5"), Box: near[0].Box}, {FaceID: 22, PhotoID: synthPhotoID("p5"), Box: near[1].Box}}
	pins, dormant = Reattach(near, dets, reattachCanon)
	if want := []Pin{{FaceID: 21, PersonID: synthP}, {FaceID: 22, PersonID: synthQ}}; !reflect.DeepEqual(pins, want) || dormant != nil {
		t.Errorf("labels at IoU 0.58: pins %+v, dormant %v; want %+v (two faces)", pins, dormant, want)
	}
}

// Item 12: no detection (photo not detected yet, or deleted) leaves the
// label dormant; so does a photo whose detections are elsewhere.
func TestReattachLeavesUnmatchedLabelsDormant(t *testing.T) {
	labels := []Label{
		reattachLabel(4, "p1", Box{X: 0.1, Y: 0.1, W: 0.2, H: 0.2}, "is", synthP, 0),
		reattachLabel(5, "p2", Box{X: 0.1, Y: 0.1, W: 0.2, H: 0.2}, "is", synthQ, 1),
	}
	dets := []Det{{FaceID: 9, PhotoID: synthPhotoID("p2"), Box: Box{X: 0.7, Y: 0.7, W: 0.2, H: 0.2}}}
	pins, dormant := Reattach(labels, dets, reattachCanon)
	if pins != nil || !reflect.DeepEqual(dormant, []int64{4, 5}) {
		t.Errorf("pins %+v, dormant %v; want none and [4 5]", pins, dormant)
	}
}

// Item 12: the history of one physical face resolves latest-wins.
func TestReattachResolvesHistoriesLatestWins(t *testing.T) {
	box := Box{X: 0.2, Y: 0.2, W: 0.2, H: 0.2}
	near := Box{X: 0.21, Y: 0.2, W: 0.2, H: 0.2} // IoU 0.90 with box: the same physical face
	det := []Det{{FaceID: 11, PhotoID: synthPhotoID("p1"), Box: box}}
	cases := []struct {
		name   string
		labels []Label
		want   []Pin
	}{
		{"is P then is_not P", []Label{
			reattachLabel(1, "p1", box, "is", synthP, 0),
			reattachLabel(2, "p1", near, "is_not", synthP, 5),
		}, []Pin{{FaceID: 11, IsNot: []string{synthP}}}},
		{"is P then is Q", []Label{
			reattachLabel(1, "p1", box, "is", synthP, 0),
			reattachLabel(2, "p1", near, "is", synthQ, 5),
		}, []Pin{{FaceID: 11, PersonID: synthQ}}},
		{"is_not P then is P", []Label{
			reattachLabel(1, "p1", box, "is_not", synthP, 0),
			reattachLabel(2, "p1", near, "is", synthP, 5),
		}, []Pin{{FaceID: 11, PersonID: synthP}}},
		{"is P then not_face", []Label{
			reattachLabel(1, "p1", box, "is", synthP, 0),
			reattachLabel(2, "p1", near, "not_face", "", 5),
		}, []Pin{{FaceID: 11, NotFace: true}}},
		{"same second: the higher label id is newer", []Label{
			reattachLabel(9, "p1", near, "is", synthQ, 5),
			reattachLabel(8, "p1", box, "is", synthP, 5),
		}, []Pin{{FaceID: 11, PersonID: synthQ}}},
	}
	for _, c := range cases {
		pins, dormant := Reattach(c.labels, det, reattachCanon)
		if !reflect.DeepEqual(pins, c.want) || dormant != nil {
			t.Errorf("%s: pins %+v, dormant %v; want %+v", c.name, pins, dormant, c.want)
		}
	}
}

// A face's box is its newest label's, and an unmatched face is dormant
// under its newest label id. The older and newer boxes are one face (IoU
// 0.61). On p1 the detection has IoU 0.52 with the newer box but 0.28 with
// the older one; on p2 the only detection is elsewhere.
func TestReattachUsesTheNewestLabelOfAFace(t *testing.T) {
	older, newer := Box{X: 0.200, Y: 0.2, W: 0.2, H: 0.2}, Box{X: 0.248, Y: 0.2, W: 0.2, H: 0.2}
	det := Box{X: 0.312, Y: 0.2, W: 0.2, H: 0.2}
	if a, b, c := IoU(older, newer), IoU(newer, det), IoU(older, det); a < 0.61 || b < 0.51 || c > 0.29 {
		t.Fatalf("fixture: IoU %v, %v, %v; want >= 0.61, >= 0.51, <= 0.29", a, b, c)
	}
	labels := []Label{
		reattachLabel(1, "p1", older, "is", synthP, 0),
		reattachLabel(2, "p1", newer, "is", synthQ, 5),
		reattachLabel(3, "p2", older, "is", synthP, 0),
		reattachLabel(4, "p2", newer, "is", synthQ, 5),
	}
	dets := []Det{
		{FaceID: 11, PhotoID: synthPhotoID("p1"), Box: det},
		{FaceID: 12, PhotoID: synthPhotoID("p2"), Box: Box{X: 0.7, Y: 0.7, W: 0.2, H: 0.2}},
	}
	pins, dormant := Reattach(labels, dets, reattachCanon)
	if want := []Pin{{FaceID: 11, PersonID: synthQ}}; !reflect.DeepEqual(pins, want) || !reflect.DeepEqual(dormant, []int64{4}) {
		t.Errorf("pins %+v, dormant %v; want %+v and [4]", pins, dormant, want)
	}
}

// Split then merge back: labels is N and is_not P, with N merged into P,
// give P with no IsNot (a Pin never bars its own person). A person missing
// from canon (deleted by undo) is dropped.
func TestReattachDropsIsNotOfItsOwnPersonAndDeletedPersons(t *testing.T) {
	box := Box{X: 0.2, Y: 0.2, W: 0.2, H: 0.2}
	det := []Det{{FaceID: 11, PhotoID: synthPhotoID("p1"), Box: box}}
	labels := []Label{
		reattachLabel(1, "p1", box, "is", synthQ, 0),
		reattachLabel(2, "p1", box, "is_not", synthP, 0),
	}
	pins, _ := Reattach(labels, det, map[string]string{synthP: synthP, synthQ: synthP})
	if len(pins) != 1 || pins[0].PersonID != synthP || len(pins[0].IsNot) != 0 {
		t.Errorf("pins %+v, want one Pin{PersonID: P, IsNot: []}", pins)
	}
	pins, dormant := Reattach(labels[:1], det, map[string]string{synthP: synthP})
	if pins != nil || dormant != nil {
		t.Errorf("a deleted person: pins %+v, dormant %v; want no pin and nothing dormant", pins, dormant)
	}
	twice := []Label{
		reattachLabel(1, "p1", box, "is_not", synthQ, 0),
		reattachLabel(2, "p1", box, "is_not", synthZ, 1),
	}
	pins, _ = Reattach(twice, det, map[string]string{synthP: synthP, synthQ: synthP, synthZ: synthP})
	if len(pins) != 1 || !reflect.DeepEqual(pins[0].IsNot, []string{synthP}) {
		t.Errorf("two is_not of persons merged into P: %+v, want IsNot [P] once", pins)
	}
}
