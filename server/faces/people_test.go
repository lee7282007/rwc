package faces

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
)

// pfCardKeys is the keys of cards, in order.
func pfCardKeys(cards []PersonCardJSON) []string {
	var out []string
	for _, c := range cards {
		out = append(out, c.Key)
	}
	return out
}

func TestOverviewOrdersPeopleAndCountsTheFrequentUnnamed(t *testing.T) {
	fx := newPeopleFixture(t)
	a, b, f := fx.key(t, 'A'), fx.key(t, 'B'), fx.key(t, 'F')
	gA := pfItoa(fx.group(t, 'A'))
	o, err := fx.svc.Overview(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	// Unnamed, nobody is me yet: by support (A 16, F 8, B 6).
	if got := pfCardKeys(o.People); !reflect.DeepEqual(got, []string{a, f, b}) {
		t.Fatalf("people = %v, want A, F, B", got)
	}
	if !o.Ready || !o.Enabled || o.Progress != (ProgressJSON{Done: 42, Total: 42}) || o.UnnamedFrequent != 1 {
		t.Fatalf("overview = ready %v enabled %v progress %+v unnamed_frequent %d", o.Ready, o.Enabled, o.Progress, o.UnnamedFrequent)
	}
	if got := pfCardKeys(o.Others); !reflect.DeepEqual(got, []string{fx.key(t, 'C')}) || o.OthersTotal != 1 {
		t.Fatalf("others = %v (total %d), want C", got, o.OthersTotal)
	}
	if len(o.Hidden) != 1 || o.Hidden[0].Name != "李雷" {
		t.Fatalf("hidden = %+v", o.Hidden)
	}
	if o.Undo == nil || o.Undo.Summary != "合并：李雷 → 未命名 #"+strconv.FormatInt(fx.group(t, 'D'), 10) {
		t.Fatalf("undo = %+v", o.Undo)
	}
	if o.MePrompt == nil || o.MePrompt.Key != a || o.MePrompt.Faces[0] != *o.People[0].Cover {
		t.Fatalf("me prompt = %+v; want A, its cover first", o.MePrompt)
	}
	card := o.People[0]
	if card.PhotoCount != 16 || card.FaceCount != 16 || card.Named || card.Cover == nil || card.LastAt == nil ||
		!card.LastAt.Equal(time.Date(2025, 11, 10, 2, 0, 0, 0, time.UTC)) || card.Aliases == nil {
		t.Fatalf("A's card = %+v", card)
	}

	// A is me, B is named: me first, then named, then unnamed. With me
	// known, unnamed ones rank by support + 3·co_me.
	fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+gA)
	fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰")
	if o, err = fx.svc.Overview(pfOwner); err != nil {
		t.Fatal(err)
	}
	if got := pfCardKeys(o.People); len(got) != 3 || !o.People[0].IsMe || o.People[1].Name != "王秀兰" || got[2] != f {
		t.Fatalf("people = %+v", o.People)
	}
	if o.People[1].CoMe != 3 || o.People[2].CoMe != 0 {
		t.Fatalf("co_me B=%d F=%d; want 3 and 0", o.People[1].CoMe, o.People[2].CoMe)
	}
	raw, _ := json.Marshal(o)
	for _, want := range []string{`"others":[{`, `"hidden":[{`, `"me_prompt":null`, `"undo":{"summary":"起名：王秀兰"}`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("overview JSON lacks %s: %s", want, raw)
		}
	}
}

func TestOverviewRanksUnnamedByCoMe(t *testing.T) {
	fx := newPeopleFixture(t)
	me := fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(fx.group(t, 'A')))
	o, err := fx.svc.Overview(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	// B: support 6 + 3·3 shared moments with me = 15; F: 8 + 0.
	if got := pfCardKeys(o.People); !reflect.DeepEqual(got, []string{me, fx.key(t, 'B'), fx.key(t, 'F')}) {
		t.Fatalf("people = %v, want me, B, F", got)
	}
}

func TestOverviewShowsAtMost200Others(t *testing.T) {
	fx := newPeopleFixture(t)
	// 201 people seen once each: their own identity axis (10..210), alone in a photo.
	var shots []pfShot
	for i := 0; i < 201; i++ {
		at := time.Date(2017, 1, 1, 0, 0, i, 0, time.UTC).Add(time.Duration(i) * time.Hour)
		shots = append(shots, pfShot{id: pfPhotoID('s', i), at: at, device: pfCamera, faces: []pfFace{{who: 'A' + 10 + rune(i), x: 0.4, w: 0.1, rho: 1, quality: 0.6}}})
	}
	fx.store(t, shots)
	fx.recluster(t)
	o, err := fx.svc.Overview(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Others) != 200 || o.OthersTotal != 202 {
		t.Fatalf("others = %d of %d; want 200 of 202", len(o.Others), o.OthersTotal)
	}
	if o.Others[0].Key != fx.key(t, 'C') {
		t.Fatalf("first of the others = %s, want C (support 2 before the singles)", o.Others[0].Key)
	}
	// Among equal support, the latest seen comes first.
	if o.Others[1].LastAt == nil || !o.Others[1].LastAt.After(*o.Others[2].LastAt) {
		t.Fatalf("others not by last_at desc: %v then %v", o.Others[1].LastAt, o.Others[2].LastAt)
	}
}

func TestDetailOfAGroup(t *testing.T) {
	pfNewYork(t)
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	d, err := fx.svc.Detail(pfOwner, a)
	if err != nil {
		t.Fatal(err)
	}
	// Years in the home zone: 2024-12-31 16:30 UTC is 2025 in Shanghai.
	if want := []YearJSON{{2022, 4}, {2023, 4}, {2024, 3}, {2025, 5}}; !reflect.DeepEqual(d.Years, want) {
		t.Fatalf("years = %v, want %v", d.Years, want)
	}
	if d.Key != a || d.FaceTotal != 16 || len(d.Faces) != 16 || d.FirstAt == nil || !d.FirstAt.Equal(time.Date(2022, 2, 10, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("detail = key %s faces %d/%d first %v", d.Key, len(d.Faces), d.FaceTotal, d.FirstAt)
	}
	if d.Faces[0].PhotoID != fx.photos['a'][15] || d.Faces[15].PhotoID != fx.photos['a'][0] {
		t.Fatalf("faces not newest photo first: %s … %s", d.Faces[0].PhotoID, d.Faces[15].PhotoID)
	}
	if d.Faces[0].Box != [4]float64{0.2, 0.3, 0.12, 0.12} {
		t.Fatalf("face box = %v", d.Faces[0].Box)
	}
	raw, _ := json.Marshal(d)
	for _, want := range []string{`"links":[]`, `"suggestions":[]`, `"merged_from":[]`, `"aliases":[]`, `"face_total":16`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("detail JSON lacks %s", want)
		}
	}

	// A retired group number still finds the group, under its current key.
	if _, err := fx.idx.DB().Exec(`INSERT INTO group_redirects (old_group, new_group) VALUES (97, ?)`, fx.group(t, 'A')); err != nil {
		t.Fatal(err)
	}
	fx.svc.views.drop() // a re-cluster writes redirects; here the row is written by hand
	if d, err := fx.svc.Detail(pfOwner, "g-97"); err != nil || d.Key != a {
		t.Fatalf("Detail(g-97) = %s, %v; want %s", d.Key, err, a)
	}
	for _, key := range []string{"g-9999", "p-00000000-0000-4000-8000-000000000000", "A"} {
		if _, err := fx.svc.Detail(pfOwner, key); !errors.Is(err, ErrNotFound) {
			t.Errorf("Detail(%s) = %v, want ErrNotFound", key, err)
		}
	}
}

func TestDetailOfAMergedPerson(t *testing.T) {
	fx := newPeopleFixture(t)
	hidden := fx.key(t, 'D')
	d, err := fx.svc.Detail(pfOwner, hidden)
	if err != nil {
		t.Fatal(err)
	}
	// D was hidden with no name; E (李雷, 称呼 雷子) was merged into it.
	if d.Name != "李雷" || !reflect.DeepEqual(d.Aliases, []string{"雷子"}) || !d.Hidden || !d.Named || d.PhotoCount != 11 {
		t.Fatalf("folded card = %+v; want name 李雷, aliases [雷子], hidden, 11 photos", d.PersonCardJSON)
	}
	// E's own card: its own name and 称呼, and no faces (they count for D now).
	e := grouping.PersonKey(pfPersonE)
	if len(d.MergedFrom) != 1 || d.MergedFrom[0].Key != e || d.MergedFrom[0].Name != "李雷" || !reflect.DeepEqual(d.MergedFrom[0].Aliases, []string{"雷子"}) ||
		d.MergedFrom[0].Hidden || d.MergedFrom[0].PhotoCount != 0 || d.MergedFrom[0].Cover != nil {
		t.Fatalf("merged_from = %+v; want E's own card", d.MergedFrom)
	}
	// The merged person's own key opens the person it was merged into.
	if d, err := fx.svc.Detail(pfOwner, e); err != nil || d.Key != hidden {
		t.Fatalf("Detail(E) = %s, %v; want %s", d.Key, err, hidden)
	}
}

func TestPersonFacesPagesInDetailOrder(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	all, total, err := fx.svc.PersonFaces(pfOwner, a, 0, 0)
	if err != nil || total != 16 || len(all) != 16 {
		t.Fatalf("PersonFaces(0, 0) = %d faces, total %d, %v", len(all), total, err)
	}
	d, _ := fx.svc.Detail(pfOwner, a)
	if !reflect.DeepEqual(all, d.Faces) {
		t.Fatal("PersonFaces is not in Detail's order")
	}
	var paged []FaceRef
	for off := 0; off < total; off += 5 {
		page, n, err := fx.svc.PersonFaces(pfOwner, a, off, 5)
		if err != nil || n != 16 || len(page) != min(5, 16-off) {
			t.Fatalf("page at %d = %d faces, total %d, %v", off, len(page), n, err)
		}
		paged = append(paged, page...)
	}
	if !reflect.DeepEqual(paged, all) {
		t.Fatal("pages do not add up to the whole list in order")
	}
	if page, _, _ := fx.svc.PersonFaces(pfOwner, a, -4, 2); !reflect.DeepEqual(page, all[:2]) {
		t.Fatal("a negative offset is not 0")
	}
	if page, n, err := fx.svc.PersonFaces(pfOwner, a, 16, 5); err != nil || n != 16 || page == nil || len(page) != 0 {
		t.Fatalf("past the end = %v, %d, %v; want an empty page", page, n, err)
	}
	if _, _, err := fx.svc.PersonFaces(pfOwner, "g-9999", 0, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}
}

func TestPersonPhotosPagesWithACursor(t *testing.T) {
	fx := newPeopleFixture(t)
	b := fx.key(t, 'B')
	page, total, err := fx.svc.PersonPhotos(pfOwner, b, time.Time{}, "", 3)
	if err != nil || total != 8 {
		t.Fatalf("first page: total %d, %v", total, err)
	}
	// The burst's three shots share one second: id breaks the tie, descending.
	var got []string
	for _, p := range page {
		got = append(got, p.ID)
	}
	if want := []string{fx.photos['b'][4], fx.photos['b'][3], fx.photos['b'][2]}; !reflect.DeepEqual(got, want) {
		t.Fatalf("first page = %v, want %v", got, want)
	}
	// Resume inside the shared second: the time carries sub-microsecond noise.
	last := page[0]
	next, _, err := fx.svc.PersonPhotos(pfOwner, b, last.TakenAt.Add(400*time.Nanosecond), last.ID, 2)
	if err != nil || len(next) != 2 || next[0].ID != fx.photos['b'][3] || next[1].ID != fx.photos['b'][2] {
		t.Fatalf("after %s = %v, %v", last.ID, next, err)
	}
	seen := map[string]bool{}
	var before time.Time
	beforeID := ""
	for {
		page, _, err := fx.svc.PersonPhotos(pfOwner, b, before, beforeID, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, p := range page {
			if seen[p.ID] {
				t.Fatalf("%s returned twice", p.ID)
			}
			seen[p.ID] = true
		}
		l := page[len(page)-1]
		before, beforeID = *l.TakenAt, l.ID
	}
	if len(seen) != 8 {
		t.Fatalf("paging saw %d photos, want 8", len(seen))
	}
}

func TestReadsClampTheirPageSizes(t *testing.T) {
	fx := newPeopleFixture(t)
	// R: 510 photos, one face each, all on R's identity axis (ρ = 1: one group).
	var shots []pfShot
	for i := 0; i < 510; i++ {
		at := time.Date(2016, 3, 1, 9, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Hour)
		shots = append(shots, pfShot{id: pfPhotoID('r', i), at: at, device: pfCamera, faces: []pfFace{{who: 'R', x: 0.4, w: 0.1, rho: 1, quality: 0.6}}})
	}
	fx.store(t, shots)
	fx.recluster(t)
	r := fx.key(t, 'R')
	for _, c := range []struct{ offset, limit, want int }{
		{0, 0, facePageSize},   // the default page
		{0, 900, facePageMax},  // capped
		{0, 501, facePageMax},  // capped just over the cap
		{0, 500, 500},          // the cap itself
		{505, 900, 5},          // the rest
		{-1, 3, 3},             // a negative offset is 0
		{0, 7, 7},              // as asked
		{10, -1, facePageSize}, // a negative limit is the default
	} {
		page, total, err := fx.svc.PersonFaces(pfOwner, r, c.offset, c.limit)
		if err != nil || total != 510 || len(page) != c.want {
			t.Errorf("PersonFaces(%d, %d) = %d faces of %d, %v; want %d", c.offset, c.limit, len(page), total, err, c.want)
		}
	}
	for _, c := range []struct{ limit, want int }{{0, 100}, {-3, 100}, {150, 150}, {200, 200}, {201, 200}, {900, 200}} {
		photos, total, err := fx.svc.PersonPhotos(pfOwner, r, time.Time{}, "", c.limit)
		if err != nil || total != 510 || len(photos) != c.want {
			t.Errorf("PersonPhotos(limit %d) = %d photos of %d, %v; want %d", c.limit, len(photos), total, err, c.want)
		}
	}
	for _, c := range []struct{ recent, want int }{{0, 5}, {-2, 5}, {1, 1}, {20, 20}, {21, 20}, {50, 20}} {
		card, err := fx.svc.PersonCard(pfOwner, r, c.recent)
		if err != nil || len(card.Recent) != c.want || card.Recent[0].ID != pfPhotoID('r', 509) {
			t.Errorf("PersonCard(recent %d) = %d recent, %v; want %d, newest first", c.recent, len(card.Recent), err, c.want)
		}
	}
	if d, err := fx.svc.Detail(pfOwner, r); err != nil || len(d.Faces) != facePageSize || d.FaceTotal != 510 {
		t.Fatalf("Detail = %d faces of %d, %v; want the first page of %d", len(d.Faces), d.FaceTotal, err, facePageSize)
	}
}

func TestListPeopleForTheAI(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	list, err := fx.svc.ListPeople(pfOwner, false)
	if err != nil || len(list) != 0 {
		t.Fatalf("named people = %+v, %v; want none (the only named person is hidden)", list, err)
	}
	if list, _ = fx.svc.ListPeople(pfOwner, true); len(list) != 1 || list[0].Key != a || list[0].Label() != "未命名 #"+strconv.FormatInt(fx.group(t, 'A'), 10) {
		t.Fatalf("with unnamed = %+v; want only A (support ≥ 10)", list)
	}
	if list[0].Cover.ID == "" || !strings.HasSuffix(list[0].Cover.Preview, list[0].Cover.ID+".jpg") || !strings.Contains(list[0].Cover.Preview, "preview") {
		t.Fatalf("A's cover = %+v", list[0].Cover)
	}

	fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(fx.group(t, 'A')))
	fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	list, err = fx.svc.ListPeople(pfOwner, true)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	me, mum := list[0], list[1]
	if !me.IsMe || me.Label() != "我" || me.Group != 0 || me.Photos != 16 {
		t.Fatalf("me = %+v", me)
	}
	if mum.Name != "王秀兰" || !reflect.DeepEqual(mum.Aliases, []string{"妈妈"}) || mum.Photos != 8 || mum.Group != 0 {
		t.Fatalf("mum = %+v", mum)
	}
	// B's first photo is a0 (2022-02-10), its last the burst (three that day).
	if mum.First.ID != fx.photos['a'][0] || mum.First.SameDay != 1 || mum.Last.SameDay != 3 || mum.Last.Kind != "photo" {
		t.Fatalf("first %+v last %+v", mum.First, mum.Last)
	}
	if !me.Last.At.Equal(time.Date(2025, 11, 10, 2, 0, 0, 0, time.UTC)) || me.Last.City != "挪威·奥斯陆" || me.Last.Spot != "挪威·奥斯陆·维格朗雕塑公园" {
		t.Fatalf("me last = %+v", me.Last)
	}
}

func TestPersonCardForTheAI(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(fx.group(t, 'A')))
	b := fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰")
	card, err := fx.svc.PersonCard(pfOwner, b, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !card.HasMe || card.LastWithMe == nil || card.LastWithMe.ID != fx.photos['a'][2] || card.LastWithMe.SameDay != 1 {
		t.Fatalf("last with me = %+v (has me %v)", card.LastWithMe, card.HasMe)
	}
	if !reflect.DeepEqual(card.Together, []Companion{{Label: "我", Count: 3}}) || len(card.Places) != 0 || len(card.Recent) != 5 {
		t.Fatalf("together %v places %v recent %d", card.Together, card.Places, len(card.Recent))
	}
	if want := []YearCount{{2022, 3}, {2023, 5}}; !reflect.DeepEqual(card.Years, want) {
		t.Fatalf("years = %v, want %v", card.Years, want)
	}
	mine, err := fx.svc.PersonCard(pfOwner, a, 20)
	if err != nil {
		t.Fatal(err)
	}
	if mine.LastWithMe != nil || len(mine.Recent) != 16 || !reflect.DeepEqual(mine.Places, []PlaceCount{{Label: "挪威·奥斯陆", Count: 5}}) ||
		!reflect.DeepEqual(mine.Together, []Companion{{Label: "王秀兰", Count: 3}}) {
		t.Fatalf("me card: with me %v recent %d places %v together %v", mine.LastWithMe, len(mine.Recent), mine.Places, mine.Together)
	}
	if one, _ := fx.svc.PersonCard(pfOwner, a, 1); len(one.Recent) != 1 || one.Recent[0].ID != fx.photos['a'][15] {
		t.Fatalf("recent 1 = %+v", one.Recent)
	}
}

func TestResolveFollowsTheRulesAndNeverFindsHiddenPeople(t *testing.T) {
	fx := newPeopleFixture(t)
	gA, gD, gF := fx.group(t, 'A'), fx.group(t, 'D'), fx.group(t, 'F')
	f := fx.key(t, 'F')
	resolve := func(q string) (Resolution, error) { return fx.svc.Resolve(pfOwner, q) }

	// Rule 1 before anyone is me: an empty resolution, no error.
	if r, err := resolve("我"); err != nil || r.Key != "" || r.Candidates != nil {
		t.Fatalf("我 with no me = %+v, %v", r, err)
	}
	a := fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(gA)) // A is a person now
	for _, q := range []string{"我", " 自己 ", "本人", "ME"} {
		if r, err := resolve(q); err != nil || r.Key != a || r.Label != "我" {
			t.Errorf("%q = %+v, %v", q, r, err)
		}
	}
	// Rule 2: numbers, also a group that has become a person.
	n := strconv.FormatInt(gF, 10)
	for _, q := range []string{"#" + n, "未命名 #" + n, "未命名" + n, n, "g-" + n} {
		if r, err := resolve(q); err != nil || r.Key != f || r.Label != "未命名 #"+n {
			t.Errorf("%q = %+v, %v", q, r, err)
		}
	}
	if r, err := resolve("#" + strconv.FormatInt(gA, 10)); err != nil || r.Key != a {
		t.Errorf("#A = %+v, %v; want me's key", r, err)
	}
	// Rules 3–5.
	b := fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	if r, err := resolve(b); err != nil || r.Key != b || r.Label != "王秀兰" {
		t.Errorf("%s = %+v, %v", b, r, err)
	}
	for _, q := range []string{"王秀兰", "妈妈", "秀"} {
		if r, err := resolve(q); err != nil || r.Key != b {
			t.Errorf("%q = %+v, %v", q, r, err)
		}
	}
	f = fx.pin(t, 'F', personal.Person{Name: "王老五", Aliases: []string{"妈妈"}}, "name", "起名：王老五；改称呼：王老五")
	for _, q := range []string{"妈妈", "王"} {
		r, err := resolve(q)
		if err != nil || r.Key != "" || len(r.Candidates) != 2 {
			t.Fatalf("%q = %+v, %v; want two candidates", q, r, err)
		}
		keys := []string{r.Candidates[0].Key, r.Candidates[1].Key}
		slices.Sort(keys)
		want := []string{b, f}
		slices.Sort(want)
		if !reflect.DeepEqual(keys, want) {
			t.Fatalf("%q candidates = %v", q, keys)
		}
	}
	// Hidden: D and E (李雷, merged into D) under every rule.
	hidden, e := fx.key(t, 'D'), grouping.PersonKey(pfPersonE)
	d := strconv.FormatInt(gD, 10)
	for _, q := range []string{"李雷", "雷子", "雷", hidden, e, "#" + d, "g-" + d, d, "没有这个人", "p-00000000-0000-4000-8000-000000000000", "#9999"} {
		if r, err := resolve(q); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q = %+v, %v; want ErrNotFound", q, r, err)
		}
	}
	for _, q := range []string{"李", "雷子"} {
		if r, _ := resolve(q); r.Key == hidden {
			t.Errorf("%q found the hidden person", q)
		}
	}
	// A hidden me is not found either (not "nobody is me").
	row, _ := fx.person(t, pfPersonD)
	row.IsMe = true
	fx.apply(t, personal.PeopleChange{Kind: "me", Summary: "设为我：李雷", Upsert: []personal.Person{row}})
	if r, err := resolve("我"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("我 when me is hidden = %+v, %v", r, err)
	}
	for _, err := range []error{
		func() error { _, err := fx.svc.PersonCard(pfOwner, hidden, 5); return err }(),
		func() error { _, err := fx.svc.PersonCard(pfOwner, e, 5); return err }(),
		func() error { _, err := fx.svc.PhotosWith(pfOwner, []string{a, e}); return err }(),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("a hidden key: %v, want ErrNotFound", err)
		}
	}
}

func TestPhotosWithAndNamesIn(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(fx.group(t, 'A')))
	b := fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰")
	f := fx.key(t, 'F')
	both, err := fx.svc.PhotosWith(pfOwner, []string{a, b})
	if err != nil || len(both) != 3 || !both[fx.photos['a'][0]] || !both[fx.photos['a'][2]] {
		t.Fatalf("PhotosWith(me, B) = %v, %v", both, err)
	}
	if mine, _ := fx.svc.PhotosWith(pfOwner, []string{a}); len(mine) != 16 {
		t.Fatalf("PhotosWith(me) = %d photos", len(mine))
	}
	if none, err := fx.svc.PhotosWith(pfOwner, []string{a, f}); err != nil || len(none) != 0 || none == nil {
		t.Fatalf("PhotosWith(me, F) = %v, %v; want an empty set", none, err)
	}
	if _, err := fx.svc.PhotosWith(pfOwner, []string{a, "g-9999"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}

	// One photo of me, B, F, the hidden person D and H, a stranger seen only
	// here (support 1: under 其他人).
	group := pfShot{id: pfPhotoID('x', 0), at: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC), device: pfCamera, faces: []pfFace{
		{who: 'F', x: 0.05, w: 0.1, rho: 0.7, quality: 0.6}, {who: 'D', x: 0.25, w: 0.1, rho: 0.7, quality: 0.6},
		{who: 'B', x: 0.45, w: 0.1, rho: 0.7, quality: 0.6}, {who: 'A', x: 0.65, w: 0.12, rho: 0.7, quality: 0.6},
		{who: 'H', x: 0.82, w: 0.1, rho: 1, quality: 0.6}}}
	fx.store(t, []pfShot{group})
	fx.recluster(t)
	stranger := fx.view(t).faces[fx.faceOf[group.id]['H']]
	if id := fx.view(t).byKey[stranger.key]; id == nil || id.visible {
		t.Fatalf("fixture: the stranger is %+v, want an identity under 其他人", id)
	}
	names, err := fx.svc.NamesIn(pfOwner, []string{group.id, fx.photos['a'][0], fx.photos['c'][0], fx.photos['d'][0], pfPhotoID('z', 0)})
	if err != nil {
		t.Fatal(err)
	}
	unnamedF := "未命名 #" + strconv.FormatInt(fx.group(t, 'F'), 10)
	want := map[string][]string{
		group.id:          {"我", "王秀兰", unnamedF},
		fx.photos['a'][0]: {"我", "王秀兰"},
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("NamesIn = %v, want %v (C and the stranger are under 其他人, D is hidden)", names, want)
	}
	// 常一起出现 leaves out the hidden person and the stranger under 其他人 too.
	card, err := fx.svc.PersonCard(pfOwner, a, 1)
	if err != nil || !reflect.DeepEqual(card.Together, []Companion{{Label: "王秀兰", Count: 4}, {Label: unnamedF, Count: 1}}) {
		t.Fatalf("together = %+v, %v", card.Together, err)
	}
}

func TestReadsRefuseAnotherAccountAndAreEmptyWithoutAStore(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	for name, err := range map[string]error{
		"Overview":     func() error { _, err := fx.svc.Overview(pfOther); return err }(),
		"Detail":       func() error { _, err := fx.svc.Detail(pfOther, a); return err }(),
		"PersonFaces":  func() error { _, _, err := fx.svc.PersonFaces(pfOther, a, 0, 5); return err }(),
		"PersonPhotos": func() error { _, _, err := fx.svc.PersonPhotos(pfOther, a, time.Time{}, "", 5); return err }(),
		"ListPeople":   func() error { _, err := fx.svc.ListPeople(pfOther, true); return err }(),
		"PersonCard":   func() error { _, err := fx.svc.PersonCard(pfOther, a, 5); return err }(),
		"Resolve":      func() error { _, err := fx.svc.Resolve(pfOther, "我"); return err }(),
		"PhotosWith":   func() error { _, err := fx.svc.PhotosWith(pfOther, []string{a}); return err }(),
		"NamesIn":      func() error { _, err := fx.svc.NamesIn(pfOther, []string{fx.photos['a'][0]}); return err }(),
	} {
		if !errors.Is(err, ErrOtherAccount) {
			t.Errorf("%s for another account: %v", name, err)
		}
	}

	bare := NewService(ServiceConfig{Index: fx.idx, Library: fx.db, Files: fx.files, Owner: pfOwner, Info: DefaultInfo, Enabled: true})
	o, err := bare.Overview(pfOwner)
	if err != nil || len(o.People) != 0 || o.People == nil || o.Undo != nil {
		t.Fatalf("Overview without a store = %+v, %v", o, err)
	}
	if list, err := bare.ListPeople(pfOwner, true); err != nil || len(list) != 0 {
		t.Fatalf("ListPeople without a store = %v, %v", list, err)
	}
	if names, err := bare.NamesIn(pfOwner, []string{fx.photos['a'][0]}); err != nil || len(names) != 0 {
		t.Fatalf("NamesIn without a store = %v, %v", names, err)
	}
	if d, err := bare.Detail(pfOwner, a); err != nil || d.Key != "" {
		t.Fatalf("Detail without a store = %+v, %v", d, err)
	}
	if r, err := bare.Resolve(pfOwner, "我"); err != nil || r.Key != "" || r.Candidates != nil {
		t.Fatalf("Resolve without a store = %+v, %v", r, err)
	}
}
