package grouping

import (
	"fmt"
	"reflect"
	"testing"
)

// Device ids are the phones' identifierForVendor uuids.
const (
	meDevice1 = "6F1C2A9E-3B4D-4E5F-8A7B-9C0D1E2F3A4B"
	meDevice2 = "0B5E8D7C-1A2B-4C3D-8E9F-A0B1C2D3E4F5"
)

// meShots builds total front-camera shots of device (photo tags "<tag>-<i>").
// Shot i holds the holder when i < holderIn (200 px wide when i <
// holderWidest, else 120 px), the other identity when i >= total−otherIn
// (150 px), and a 300 px stranger with no identity when i >= holderWidest.
// So the holder has the widest face in exactly holderWidest shots and the
// other identity in none.
func meShots(device, tag string, total, holderIn, holderWidest, otherIn int, holder, other string) []MePhoto {
	var out []MePhoto
	for i := 0; i < total; i++ {
		var faces []MeFace
		if i < holderIn {
			w := 200.0
			if i >= holderWidest {
				w = 120
			}
			faces = append(faces, MeFace{Key: holder, WidthPx: w})
		}
		if i >= total-otherIn {
			faces = append(faces, MeFace{Key: other, WidthPx: 150})
		}
		if i >= holderWidest {
			faces = append(faces, MeFace{WidthPx: 300})
		}
		out = append(out, MePhoto{PhotoID: synthPhotoID(fmt.Sprintf("%s-%d", tag, i)), DeviceID: device, Front: true, Faces: faces})
	}
	return out
}

// Item 13: 20 front shots, the holder M in 18 (widest in 12) and a child K
// in 15 → M (score 18 + 0.5·12 = 24 >= 1.5 × 15).
func TestInferMeFindsTheHolder(t *testing.T) {
	m, k := PersonKey(synthP), GroupKey(4)
	got := InferMe(meShots(meDevice1, "front", 20, 18, 12, 15, m, k))
	want := []MeCandidate{{Key: m, Count: 18, Shots: 20, Devices: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("InferMe = %+v, want %+v", got, want)
	}
}

// Item 13: M in 10 and K in 9 of 12 shots, never the widest face:
// 10 < 1.5 × 9, so no candidate. M in 9 and K in 6: 9 = 1.5 × 6 exactly,
// which is enough.
func TestInferMeNeedsADominantHolder(t *testing.T) {
	if got := InferMe(meShots(meDevice1, "front", 12, 10, 0, 9, GroupKey(3), GroupKey(4))); got != nil {
		t.Errorf("InferMe = %+v, want no candidate", got)
	}
	want := []MeCandidate{{Key: PersonKey(synthP), Count: 9, Shots: 12, Devices: 1}}
	if got := InferMe(meShots(meDevice1, "front", 12, 9, 0, 6, PersonKey(synthP), GroupKey(4))); !reflect.DeepEqual(got, want) {
		t.Errorf("score 9 against 6: InferMe = %+v, want %+v", got, want)
	}
}

// Item 13: a device with fewer than 8 qualifying shots is skipped. Shots
// that are neither front nor in the Selfies album, or have no face with an
// identity, do not count; a Selfies-album photo does.
func TestInferMeSkipsDevicesWithFewShots(t *testing.T) {
	front := meShots(meDevice1, "front", 7, 7, 7, 0, GroupKey(3), "")
	rear := meShots(meDevice1, "rear", 5, 5, 5, 0, GroupKey(3), "")
	for i := range rear {
		rear[i].Front = false
	}
	blank := meShots(meDevice1, "blank", 3, 0, 0, 0, "", "")
	if got := InferMe(append(append(append([]MePhoto(nil), front...), rear...), blank...)); got != nil {
		t.Errorf("InferMe = %+v, want nothing from 7 qualifying shots", got)
	}
	selfie := meShots(meDevice1, "selfie", 1, 1, 1, 0, GroupKey(3), "")
	selfie[0].Front, selfie[0].Selfie = false, true
	want := []MeCandidate{{Key: GroupKey(3), Count: 8, Shots: 8, Devices: 1}}
	if got := InferMe(append(append([]MePhoto(nil), front...), selfie...)); !reflect.DeepEqual(got, want) {
		t.Errorf("with one Selfies-album photo: %+v, want %+v", got, want)
	}
}

// Item 13: two phones with different holders give two candidates, ordered
// by count; one holder on both phones is one candidate over both.
func TestInferMeCombinesDevices(t *testing.T) {
	a, b, kid := PersonKey(synthP), GroupKey(9), GroupKey(4)
	phone2 := meShots(meDevice2, "phone2", 30, 28, 22, 25, a, kid)
	got := InferMe(append(meShots(meDevice1, "phone1", 10, 10, 10, 0, b, ""), phone2...))
	want := []MeCandidate{{Key: a, Count: 28, Shots: 30, Devices: 1}, {Key: b, Count: 10, Shots: 10, Devices: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("InferMe = %+v, want %+v", got, want)
	}
	got = InferMe(append(meShots(meDevice1, "phone1", 10, 10, 10, 0, a, ""), phone2...))
	if want := []MeCandidate{{Key: a, Count: 38, Shots: 40, Devices: 2}}; !reflect.DeepEqual(got, want) {
		t.Errorf("one holder on two phones: %+v, want %+v", got, want)
	}
}

// Item 13's count rule: the holder must be in at least max(5, 0.25·shots)
// of the shots. A dominant holder in 4 of 8 shots (under 5) or in 9 of 40
// (under 10) is no candidate; in 5 of 8 or 10 of 40 it is. Each other shot
// holds one of the other identities, in turn.
func TestInferMeNeedsFiveShotsAndAQuarterOfThem(t *testing.T) {
	shots := func(total, holderIn, others int) []MePhoto {
		var out []MePhoto
		for i := 0; i < total; i++ {
			key := PersonKey(synthP)
			if i >= holderIn {
				key = GroupKey(int64(10 + (i-holderIn)%others))
			}
			out = append(out, MePhoto{PhotoID: synthPhotoID(fmt.Sprintf("count-%d", i)), DeviceID: meDevice1, Front: true, Faces: []MeFace{{Key: key, WidthPx: 150}}})
		}
		return out
	}
	for _, c := range []struct {
		total, holderIn, others int
		ok                      bool
	}{{8, 4, 4, false}, {8, 5, 3, true}, {40, 9, 8, false}, {40, 10, 8, true}} {
		var want []MeCandidate
		if c.ok {
			want = []MeCandidate{{Key: PersonKey(synthP), Count: c.holderIn, Shots: c.total, Devices: 1}}
		}
		if got := InferMe(shots(c.total, c.holderIn, c.others)); !reflect.DeepEqual(got, want) {
			t.Errorf("holder in %d of %d shots: %+v, want %+v", c.holderIn, c.total, got, want)
		}
	}
}
