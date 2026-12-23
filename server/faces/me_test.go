package faces

import (
	"testing"

	"github.com/lee7282007/rwc/server/personal"
)

func TestMePhotosCarryFrontCameraSelfiesAndShownFaces(t *testing.T) {
	fx := newPeopleFixture(t)
	v := fx.view(t)
	byID := map[string]int{}
	photos := v.mePhotos()
	for i, p := range photos {
		byID[p.PhotoID] = i
	}
	if len(photos) != 42 {
		t.Fatalf("me photos = %d, want one per library photo with a face (42)", len(photos))
	}
	for i, id := range fx.photos['a'] {
		p := photos[byID[id]]
		if p.Front != (i < 6) || p.Selfie != (i == 6 || i == 7) || p.DeviceID != pfPhone {
			t.Errorf("a%d: front %v selfie %v device %s", i, p.Front, p.Selfie, p.DeviceID)
		}
		if len(p.Faces) == 0 || p.Faces[0].Key != fx.key(t, 'A') || p.Faces[0].WidthPx < 129 {
			t.Errorf("a%d faces = %+v", i, p.Faces)
		}
	}
	// The hidden person's faces are left out, its photos are not.
	if p := photos[byID[fx.photos['d'][0]]]; len(p.Faces) != 0 {
		t.Errorf("hidden person's face offered as me: %+v", p.Faces)
	}
}

func TestMePromptAsksAboutTheFrontCameraHolder(t *testing.T) {
	fx := newPeopleFixture(t)
	v := fx.view(t)
	a := v.byKey[fx.key(t, 'A')]
	// 6 front-camera shots and 2 in 自拍 (8, the minimum per device): A is in all of them.
	p := v.mePrompt()
	if p == nil || p.Key != a.key || len(p.Faces) != mePromptFaces || p.Faces[0] != faceRef(a.cover) {
		t.Fatalf("me prompt = %+v; want A's key and 5 faces, its cover first", p)
	}
	seen := map[int64]bool{}
	for _, f := range p.Faces {
		if seen[f.FaceID] || fx.view(t).faces[f.FaceID].key != a.key {
			t.Fatalf("prompt faces %+v: each once, all A's", p.Faces)
		}
		seen[f.FaceID] = true
	}

	// Asked once: an answer (here "no", straight to the store) ends it, and
	// undoing the answer brings it back.
	fx.apply(t, personal.PeopleChange{Kind: "me_prompt", Summary: "回答“这是你吗？”：不是",
		Prefs: map[string]string{personal.PrefMePrompt: "declined"}})
	if p := fx.view(t).mePrompt(); p != nil {
		t.Fatalf("asked again after an answer: %+v", p)
	}
	fx.undo(t)
	if fx.view(t).mePrompt() == nil {
		t.Fatal("undoing the answer did not bring the question back")
	}
	// Not once anybody is me (here B, not the candidate).
	fx.pin(t, 'B', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(fx.group(t, 'B')))
	if p := fx.view(t).mePrompt(); p != nil {
		t.Fatalf("asked with B as me: %+v", p)
	}
	fx.undo(t)
	if fx.view(t).mePrompt() == nil {
		t.Fatal("undoing me did not bring the question back")
	}
	// Never before the first grouping.
	if err := fx.idx.SetMeta("clustered_at", ""); err != nil {
		t.Fatal(err)
	}
	if p := fx.view(t).mePrompt(); p != nil {
		t.Fatalf("asked before the index was clustered: %+v", p)
	}
}

func TestNoMePromptWithoutEnoughSelfies(t *testing.T) {
	fx := newPeopleFixture(t)
	// Without the 自拍 album, the phone has only 6 front-camera shots (< 8).
	if _, err := fx.db.SQL().Exec(`DELETE FROM local_album_photos`); err != nil {
		t.Fatal(err)
	}
	if v := fx.view(t); v.mePrompt() != nil {
		t.Fatalf("prompt from 6 shots: %+v", v.mePrompt())
	}
}
