package timeline

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// D13: the timeline folds merged people exactly as faces.foldName and
// faces.foldAliases do, so its 称呼 and names are the ones get_person shows.
func TestPeopleBookFoldsMergedPeopleLikeThePeopleView(t *testing.T) {
	q := newQuerySeed(t)
	q.family()
	// A wxid linked to 我 (say a second account) is never one of its wxids (D14).
	q.people(time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC), personal.PeopleChange{Kind: "link", Summary: "测试",
		Link: []personal.PersonLink{{PersonID: qsMe, Kind: personal.LinkWechat, Ref: "wxid_test_me2"}}})
	b, err := q.svc.people()
	if err != nil {
		t.Fatal(err)
	}
	mom := b.byID[qsMom]
	if mom == nil {
		t.Fatalf("no canonical 妈妈 in %v", b.byID)
	}
	// Name: the canonical row has none, so the member edited last gives it.
	// 称呼: its own, then each member (updated_at desc, id asc: A, C, B) with
	// its name unless it is the effective name; duplicates dropped.
	want := &person{ID: qsMom, Name: "测试妈妈", Aliases: []string{"妈妈", "老妈", "王秀兰", "妈"}, Label: "妈妈",
		Wxids: []string{"wxid_test_mom", "wxid_test_mom2"}}
	if !reflect.DeepEqual(mom, want) {
		t.Errorf("妈妈 = %+v\nwant %+v", *mom, *want)
	}
	for _, id := range []string{qsMom, qsMomA, qsMomB, qsMomC} {
		if b.canonical(id) != qsMom || b.get(id) != mom || b.label(id) != "妈妈" || !reflect.DeepEqual(b.wxids(id), want.Wxids) {
			t.Errorf("%s reads as %q, label %q, wxids %v; want the canonical 妈妈", id, b.canonical(id), b.label(id), b.wxids(id))
		}
	}
	if w := b.get(qsWife); w == nil || b.label(qsWife) != "测试老婆" || b.wxids(qsWife) != nil {
		t.Errorf("老婆 = %+v, label %q, wxids %v (label = the name without 称呼; a phone link is no wxid)", w, b.label(qsWife), b.wxids(qsWife))
	}
	if got := b.label(qsDaughter); got != "女儿" {
		t.Errorf("女儿 label = %q, want the first 称呼", got)
	}
	if me := b.get(qsMe); me == nil || !me.Me || me.Label != "测试我" || b.label(qsMe) != "" || b.wxids(qsMe) != nil {
		t.Errorf("我 = %+v, label %q, wxids %v: never labelled in lists, never wxids", me, b.label(qsMe), b.wxids(qsMe))
	}
	if h := b.get(qsHidden); h == nil || !h.Hidden || b.label(qsHidden) != "" {
		t.Errorf("hidden = %+v, label %q: never labelled", h, b.label(qsHidden))
	}
	if b.get("not-a-person") != nil || b.canonical("not-a-person") != "" || b.label("not-a-person") != "" || b.wxids("not-a-person") != nil {
		t.Error("an unknown id reads as a person")
	}
}

func TestPeopleBookIsCachedUntilPeopleChange(t *testing.T) {
	q := newQuerySeed(t)
	q.family()
	first, err := q.svc.people()
	if err != nil {
		t.Fatal(err)
	}
	again, _ := q.svc.people()
	if again != first {
		t.Error("a second read without a people change rebuilt the book")
	}
	q.people(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), personal.PeopleChange{Kind: "aliases", Summary: "测试",
		Upsert: []personal.Person{{ID: qsWife, Name: "测试老婆", Aliases: []string{"老婆"}}}})
	after, _ := q.svc.people()
	if after == first || after.label(qsWife) != "老婆" {
		t.Errorf("after a people change the label is %q, want 老婆", after.label(qsWife))
	}
}

func TestCountPeopleRanksListedPeopleByDays(t *testing.T) {
	q := newQuerySeed(t)
	q.family()
	b, _ := q.svc.people()
	got := countPeople(b, [][2]string{
		{"2025-04-01", qsMom}, {"2025-04-01", qsMomA}, // one day, two rows of one person
		{"2025-04-02", qsMomC},
		{"2025-04-01", qsWife}, {"2025-04-02", qsWife},
		{"2025-04-01", qsDaughter},
		{"2025-04-01", qsMe}, {"2025-04-02", qsHidden}, {"2025-04-02", "gone"},
	})
	want := []NameCount{{"妈妈", 2}, {"测试老婆", 2}, {"女儿", 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("countPeople = %v, want %v", got, want)
	}
}

func TestChatNamesFollowD12(t *testing.T) {
	q := newQuerySeed(t)
	if err := q.wc.UpsertChats([]wechat.Chat{{ID: "1001@chatroom", DisplayName: "测试家族群", LastAt: time.Unix(1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if err := q.wc.UpsertContacts([]wechat.Contact{
		{WxID: "wxid_test_mom", Remark: "测试妈妈备注", Nick: "秀兰"},
		{WxID: "wxid_test_nick", Nick: "测试昵称"},
	}); err != nil {
		t.Fatal(err)
	}
	ids := []string{"1001@chatroom", "wxid_test_mom", "wxid_test_nick", "wxid_test_none", "filehelper"}
	got, err := q.svc.chatNames(ids)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"1001@chatroom": "测试家族群", "wxid_test_mom": "测试妈妈备注", "wxid_test_nick": "测试昵称",
		"wxid_test_none": "wxid_test_none", "filehelper": "文件传输助手（发给自己）"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("chatNames = %v\nwant %v", got, want)
	}
	q.wechat = WechatState{On: true, Starting: true} // no store yet
	got, _ = q.svc.chatNames(ids)
	if got["wxid_test_mom"] != "wxid_test_mom" || got["filehelper"] != "文件传输助手（发给自己）" {
		t.Errorf("without a store: %v", got)
	}
}

func TestPlaceIndexIsReadAgainAfterItsTTL(t *testing.T) {
	q := newQuerySeed(t)
	q.place("31.230,121.470", library.Place{Country: "中国", Province: "上海市", City: "上海市"})
	if p := q.svc.placeIndex(); p["31.230,121.470"].City != "上海市" || q.places.reads != 1 {
		t.Fatalf("first read: %v, %d reads", p, q.places.reads)
	}
	q.now = q.now.Add(placeCacheTTL - time.Second)
	q.svc.placeIndex()
	if q.places.reads != 1 {
		t.Errorf("read again within the TTL: %d reads", q.places.reads)
	}
	q.now = q.now.Add(time.Second)
	q.places.err = errors.New("library index locked")
	if p := q.svc.placeIndex(); p["31.230,121.470"].City != "上海市" || q.places.reads != 2 {
		t.Errorf("a failed read after the TTL: %v, %d reads; want the last index kept", p, q.places.reads)
	}
	q.places.err = nil
	q.place("34.995,135.785", library.Place{Country: "日本", City: "京都市"})
	if p := q.svc.placeIndex(); len(p) != 2 || q.places.reads != 3 {
		t.Errorf("the next read after the failure: %d places, %d reads", len(p), q.places.reads)
	}
}

func TestTopPlaceTakesTheNamedKeyWithTheMostPhotos(t *testing.T) {
	places := map[string]library.Place{"b": {City: "B"}, "c": {City: "C"}}
	p, ok := topPlace([]spotTally{{"d", "a", 9}, {"d", "c", 4}, {"d", "b", 4}}, places)
	if !ok || p.City != "B" {
		t.Errorf("topPlace = %v %v, want B (an unnamed key never wins; ties go to the smaller key)", p, ok)
	}
	if _, ok := topPlace([]spotTally{{"d", "a", 9}}, places); ok {
		t.Error("a day with only unnamed keys has a top place")
	}
}
