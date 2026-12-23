package faces

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// wsFacts stands in for the timeline (TimelineFacts).
type wsFacts struct {
	mu     sync.Mutex
	ready  bool
	gen    int64
	photos map[string][]string // photo id → chat ids
	days   map[string][]string // private chat id → days
	totals map[string]int
	err    error
	reads  int // PhotoChats calls
}

func (f *wsFacts) Ready() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.ready }
func (f *wsFacts) Gen() int64  { f.mu.Lock(); defer f.mu.Unlock(); return f.gen }

func (f *wsFacts) PhotoChats() (map[string][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.photos, f.err
}

func (f *wsFacts) PrivateChatDays() (map[string][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.days, f.err
}

func (f *wsFacts) PrivateChatTotals() (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.totals, f.err
}

// set changes the fake under its lock and moves its generation.
func (f *wsFacts) set(change func(f *wsFacts)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
	f.gen++
}

// wsMomDays are B's photo days in Shanghai (newPeopleFixture): A's first
// three shots, which hold B, and B's own five photos (three in one burst).
var wsMomDays = []string{"2022-02-10", "2022-05-10", "2022-08-10", "2023-07-01", "2023-07-02", "2023-07-03"}

// wsFillerDays are 40 days 5 apart from 2022-09-01, none within a day of wsMomDays.
func wsFillerDays() []string {
	var out []string
	for i := 0; i < 40; i++ {
		out = append(out, time.Date(2022, 9, 1+5*i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
	}
	return out
}

// wsContacts stores WeChat contacts in the fixture's store.
func wsContacts(t *testing.T, fx *peopleFixture, cs ...wechat.Contact) {
	t.Helper()
	if err := fx.wc.UpsertContacts(cs); err != nil {
		t.Fatal(err)
	}
}

// wsDetail is Detail of key, failing the test on an error.
func wsDetail(t *testing.T, fx *peopleFixture, key string) Detail {
	t.Helper()
	d, err := fx.svc.Detail(pfOwner, key)
	if err != nil {
		t.Fatalf("Detail(%s): %v", key, err)
	}
	return d
}

// wsRefs is the suggested wxids, in order.
func wsRefs(d Detail) []string {
	out := []string{}
	for _, s := range d.WechatSuggestions {
		out = append(out, s.Ref)
	}
	return out
}

// wsLog is the standard logger's output for the test.
type wsLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *wsLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *wsLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// wsCaptureLog sends the standard logger to a buffer for the test.
func wsCaptureLog(t *testing.T) *wsLog {
	t.Helper()
	l := &wsLog{}
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return l
}

func TestSuggestFormsNormaliseAndFoldKinWords(t *testing.T) {
	for in, want := range map[string][]string{
		"妈妈":     {"妈"},
		"老妈":     {"妈"},
		" Mom ":  {"妈"},
		"MOTHER": {"妈"},
		"爱人":     {"老婆", "老公"},
		"闺女":     {"女儿"},
		"王 秀兰！":  {"王秀兰"},
		"秀兰🌸":    {"秀兰"},
		"🌸，。":    nil,
		"":       nil,
	} {
		if got := suggestForms(in); !slices.Equal(got, want) {
			t.Errorf("suggestForms(%q) = %q, want %q", in, got, want)
		}
	}
}

// Emoji sequences go whole, not only their symbol runes: the variation
// selector U+FE0F, the zero-width joiner U+200D, the keycap U+20E3, the
// zero-width space U+200B and the BOM U+FEFF are dropped too.
func TestSuggestFormsDropEmojiSequencesWhole(t *testing.T) {
	for in, want := range map[string][]string{
		"老妈\u2764\ufe0f": {"妈"},
		"老公\u2764\ufe0f": {"老公"},
		"秀兰\U0001f468\u200d\U0001f469\u200d\U0001f467": {"秀兰"},
		"秀兰#\ufe0f\u20e3":                              {"秀兰"},
		"\ufeff王\u200b秀兰":                              {"王秀兰"},
		"\u2764\ufe0f":                                 nil,
	} {
		if got := suggestForms(in); !slices.Equal(got, want) {
			t.Errorf("suggestForms(%+q) = %q, want %q", in, got, want)
		}
	}
}

func TestNameCueScoresAndReasons(t *testing.T) {
	name := func(s string) cueText { return newCueText(cueName, s) }
	alias := func(s string) cueText { return newCueText(cueAlias, s) }
	remark := func(s string) cueText { return newCueText(cueRemark, s) }
	nick := func(s string) cueText { return newCueText(cueNick, s) }
	for _, c := range []struct {
		person, contact []cueText
		score           int
		reason          string
	}{
		{[]cueText{name("王秀兰"), alias("妈妈")}, []cueText{remark("老妈")}, 50, `备注"老妈"和称呼"妈妈"是同一个称呼`},
		{[]cueText{alias("老婆")}, []cueText{remark("爱人")}, 50, `备注"爱人"和称呼"老婆"是同一个称呼`},
		{[]cueText{alias("老公")}, []cueText{nick("爱人")}, 35, `昵称"爱人"和称呼"老公"是同一个称呼`},
		{[]cueText{name("王秀兰")}, []cueText{remark("王秀兰")}, 50, `备注"王秀兰"和名字"王秀兰"相同`},
		{[]cueText{name("王秀兰")}, []cueText{remark("王秀兰🌸")}, 50, `备注"王秀兰🌸"和名字"王秀兰"相同`},
		{[]cueText{name("王秀兰")}, []cueText{remark("王秀兰\u2764\ufe0f")}, 50, "备注\"王秀兰\u2764\ufe0f\"和名字\"王秀兰\"相同"},
		{[]cueText{alias("老公")}, []cueText{remark("老公\u2764\ufe0f")}, 50, "备注\"老公\u2764\ufe0f\"和称呼\"老公\"相同"},
		{[]cueText{alias("妈妈")}, []cueText{remark("老妈\u2764\ufe0f")}, 50, "备注\"老妈\u2764\ufe0f\"和称呼\"妈妈\"是同一个称呼"},
		{[]cueText{name("Li Lei")}, []cueText{nick("li-lei!")}, 35, `昵称"li-lei!"和名字"Li Lei"相同`},
		{[]cueText{name("王秀兰")}, []cueText{nick("秀兰")}, 20, `昵称"秀兰"包含在名字"王秀兰"里`},
		{[]cueText{name("李雷")}, []cueText{remark("李雷同学")}, 30, `备注"李雷同学"包含名字"李雷"`},
		{[]cueText{name("李雷")}, []cueText{nick("雷")}, 0, ""},
		{[]cueText{alias("妈妈")}, []cueText{remark("王妈")}, 30, `备注"王妈"包含称呼"妈妈"`},
		{[]cueText{name("Li Lei"), alias("lilei")}, []cueText{remark("LiLei")}, 50, `备注"LiLei"和名字"Li Lei"相同`},
		{[]cueText{name("王秀兰"), alias("秀兰")}, []cueText{remark("王秀兰同学"), nick("秀兰")}, 35, `昵称"秀兰"和称呼"秀兰"相同`},
		{[]cueText{name("王秀兰")}, []cueText{remark("😀")}, 0, ""},
	} {
		score, reason := nameCue(c.person, c.contact)
		if score != c.score || reason != c.reason {
			t.Errorf("nameCue(%v, %v) = %d %q, want %d %q", c.person, c.contact, score, reason, c.score, c.reason)
		}
	}
}

func TestPhotoCueScores(t *testing.T) {
	for n, want := range map[int]int{0: 0, 1: 30, 2: 35, 3: 40, 4: 45, 9: 45} {
		if got := photoCue(n); got != want {
			t.Errorf("photoCue(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestChatCueComparesPhotoDaysWithEveryDay(t *testing.T) {
	days := []int{100, 110, 120, 130, 140} // 5 photo days over 41 calendar days
	for _, c := range []struct {
		days, chat []int
		score      int
		hits       int
		baseRate   float64
	}{
		{days, nil, 0, 0, 0},
		{days[:4], []int{100, 110, 120, 130}, 0, 0, 0},                    // 4 photo days: too few
		{days, []int{100, 111}, 0, 2, 0},                                  // 2 hits: too few
		{days, []int{100, 110, 120}, 20, 3, 8.0 / 41},                     // lift 3.08
		{days, []int{100, 110, 120, 125}, 10, 3, 11.0 / 41},               // lift 2.24
		{days, []int{100, 110, 120, 103, 106, 113, 116}, 0, 3, 20.0 / 41}, // lift 1.23
	} {
		score, hits, baseRate := chatCue(c.days, c.chat)
		if score != c.score || hits != c.hits || baseRate != c.baseRate {
			t.Errorf("chatCue(%v, %v) = %d, %d, %v; want %d, %d, %v", c.days, c.chat, score, hits, baseRate, c.score, c.hits, c.baseRate)
		}
	}
}

func TestWechatSuggestionJSON(t *testing.T) {
	s := WechatSuggestion{Kind: "wechat", Ref: "wxid_test_mom", Name: "老妈", NameKind: "remark", Subtitle: "昵称：秀兰",
		Reasons: []string{`备注"老妈"和称呼"妈妈"是同一个称呼`, "有 3 张妈妈的照片在你们的私聊里发过"}, Score: 90}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"wechat","ref":"wxid_test_mom","name":"老妈","name_kind":"remark","subtitle":"昵称：秀兰","reasons":["备注\"老妈\"和称呼\"妈妈\"是同一个称呼","有 3 张妈妈的照片在你们的私聊里发过"]}`
	if string(raw) != want {
		t.Fatalf("JSON = %s\nwant   %s", raw, want)
	}

	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰")
	raw, err = json.Marshal(wsDetail(t, fx, mom))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"wechat_suggestions":[],"wechat_suggestions_partial":true,"wechat_same_name_more":0`) {
		t.Fatalf("Detail JSON without suggestions = %s", raw)
	}
	ov, err := fx.svc.Overview(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ = json.Marshal(ov); !strings.Contains(string(raw), `"wechat_suggestion_people":0,"wechat_suggestion_first":""`) {
		t.Fatalf("Overview JSON = %s", raw)
	}
}

func TestWechatSuggestionsScoreTheThreeCues(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	wsContacts(t, fx,
		wechat.Contact{WxID: "wxid_test_mom", Remark: "老妈", Nick: "秀兰"},       // (a) 50 + (b) 2 photos 35 + (c) 20
		wechat.Contact{WxID: "wxid_test_aunt", Remark: "秀兰"},                  // (a) contained 30 + (c) 10 = 40
		wechat.Contact{WxID: "wxid_test_photos"},                              // (b) 3 photos = 40
		wechat.Contact{WxID: "wxid_test_chatty", Nick: "阿强"},                  // (c) 20 alone: never suggested
		wechat.Contact{WxID: "wxid_test_nick", Nick: "王秀兰"},                   // (a) nick 35 alone: under 40
		wechat.Contact{WxID: "1001@chatroom", Nick: "相亲相爱一家人", IsGroup: true}, // a group: never a candidate
	)
	facts := &wsFacts{ready: true, gen: 1,
		photos: map[string][]string{
			pfPhotoID('a', 0): {"wxid_test_mom"},
			pfPhotoID('b', 1): {"1001@chatroom", "wxid_test_mom"},
			pfPhotoID('b', 2): {"wxid_test_photos"},
			pfPhotoID('b', 3): {"wxid_test_photos"},
			pfPhotoID('b', 4): {"wxid_test_photos"},
		},
		days: map[string][]string{
			"wxid_test_mom":    wsMomDays,
			"wxid_test_chatty": wsMomDays,
			"wxid_test_aunt":   append(append([]string{}, wsMomDays[:3]...), wsFillerDays()...),
		},
		totals: map[string]int{"wxid_test_mom": 500, "wxid_test_aunt": 30, "wxid_test_chatty": 900},
	}
	fx.svc.SetTimeline(facts)

	d := wsDetail(t, fx, mom)
	want := []WechatSuggestion{
		{Kind: "wechat", Ref: "wxid_test_mom", Name: "老妈", NameKind: "remark", Subtitle: "昵称：秀兰", Score: 105, Reasons: []string{
			`备注"老妈"和称呼"妈妈"是同一个称呼`,
			"有 2 张王秀兰的照片在你们的私聊里发过",
			"王秀兰出现在照片里的 6 天中，有 6 天前后你们私聊过（平常只有 2% 的天）",
		}},
		{Kind: "wechat", Ref: "wxid_test_aunt", Name: "秀兰", NameKind: "remark", Score: 40, Reasons: []string{
			`备注"秀兰"包含在名字"王秀兰"里`,
			"王秀兰出现在照片里的 6 天中，有 3 天前后你们私聊过（平常只有 25% 的天）",
		}},
		{Kind: "wechat", Ref: "wxid_test_photos", Name: "wxid_test_photos", NameKind: "wxid", Score: 40, Reasons: []string{
			"有 3 张王秀兰的照片在你们的私聊里发过",
		}},
	}
	if !reflect.DeepEqual(d.WechatSuggestions, want) {
		t.Fatalf("suggestions =\n%+v\nwant\n%+v", d.WechatSuggestions, want)
	}
	if d.WechatSuggestionsPartial || d.WechatSameNameMore != 0 {
		t.Fatalf("partial = %v, same name more = %d", d.WechatSuggestionsPartial, d.WechatSameNameMore)
	}
}

func TestWechatSuggestionsLeaveOutContactsTheyMustNot(t *testing.T) {
	fx := newPeopleFixture(t)
	fx.pin(t, 'A', personal.Person{Name: "王秀兰", IsMe: true}, "me", "设为我：王秀兰")
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰")
	other := fx.pin(t, 'C', personal.Person{Name: "李华"}, "name", "起名：李华")
	member := fx.pin(t, 'F', personal.Person{Name: "秀兰"}, "name", "起名：秀兰")
	same := func(wxid string) wechat.Contact { return wechat.Contact{WxID: wxid, Remark: "王秀兰"} }
	wsContacts(t, fx, same("wxid_test_ok"), same("wxid_test_linked"), same("wxid_test_own"), same("wxid_test_no"),
		same("wxid_test_rejected"), same("wxid_test_self"),
		wechat.Contact{WxID: "filehelper", Nick: "王秀兰"},
		wechat.Contact{WxID: "1001@chatroom", Nick: "王秀兰"},
		wechat.Contact{WxID: "1002@chatroom", Nick: "王秀兰", IsGroup: true},
		wechat.Contact{WxID: "gh_test_news", Nick: "王秀兰"},
		wechat.Contact{WxID: "wxid_test_lilei", Remark: "李雷"}, // the hidden person D is named 李雷 (through E)
	)
	if _, err := fx.wc.InsertMessages([]wechat.Message{{ChatID: "wxid_test_ok", LocalID: 1, Sender: "wxid_test_self", Text: "x",
		Kind: "text", SentAt: time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC)}}); err != nil {
		t.Fatal(err)
	}
	if err := fx.wc.SetSelf("wxid_test_self"); err != nil {
		t.Fatal(err)
	}
	link := func(key, wxid string) {
		t.Helper()
		if _, err := fx.svc.Link(pfOwner, key, LinkRef{Kind: personal.LinkWechat, Ref: wxid}); err != nil {
			t.Fatalf("Link %s: %v", wxid, err)
		}
	}
	link(other, "wxid_test_linked")
	link(mom, "wxid_test_own")
	reject := func(key, wxid string) {
		t.Helper()
		if _, err := fx.svc.RejectLink(pfOwner, key, LinkRef{Kind: personal.LinkWechat, Ref: wxid}); err != nil {
			t.Fatalf("RejectLink %s: %v", wxid, err)
		}
	}
	reject(mom, "wxid_test_no")
	reject(member, "wxid_test_rejected") // F says 不是, then F is merged into 王秀兰
	if _, err := fx.svc.Merge(pfOwner, member, mom); err != nil {
		t.Fatal(err)
	}

	d := wsDetail(t, fx, mom)
	if got := wsRefs(d); !slices.Equal(got, []string{"wxid_test_ok"}) {
		t.Fatalf("suggested = %v, want only wxid_test_ok", got)
	}
	if want := []string{`备注"王秀兰"和名字"王秀兰"相同`}; d.WechatSuggestions[0].Score != 50 || !slices.Equal(d.WechatSuggestions[0].Reasons, want) {
		t.Fatalf("suggestion = %+v", d.WechatSuggestions[0])
	}
	if !d.WechatSuggestionsPartial {
		t.Fatal("no timeline: want partial")
	}
	for _, key := range []string{fx.key(t, 'A'), fx.key(t, 'D'), other} {
		if got := wsRefs(wsDetail(t, fx, key)); len(got) != 0 {
			t.Errorf("%s: suggested %v, want none (me, a hidden person, a person with no such contact)", key, got)
		}
	}

	// Unlinking records no 不是: the contact is suggested again.
	if _, err := fx.svc.Unlink(pfOwner, other, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_test_linked"}); err != nil {
		t.Fatal(err)
	}
	if got := wsRefs(wsDetail(t, fx, mom)); !slices.Equal(got, []string{"wxid_test_linked", "wxid_test_ok"}) {
		t.Fatalf("after unlink: suggested = %v", got)
	}
}

func TestWechatSuggestionsUseOnlyNamesUntilTheTimelineIsReady(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	wsContacts(t, fx, wechat.Contact{WxID: "wxid_test_mom", Remark: "老妈"}, wechat.Contact{WxID: "wxid_test_photos"})
	facts := &wsFacts{gen: 1, photos: map[string][]string{
		pfPhotoID('b', 2): {"wxid_test_photos"}, pfPhotoID('b', 3): {"wxid_test_photos"}, pfPhotoID('b', 4): {"wxid_test_photos"},
	}}
	check := func(when string, refs []string, partial bool) {
		t.Helper()
		d := wsDetail(t, fx, mom)
		if got := wsRefs(d); !slices.Equal(got, refs) || d.WechatSuggestionsPartial != partial {
			t.Fatalf("%s: suggested %v (partial %v), want %v (partial %v)", when, got, d.WechatSuggestionsPartial, refs, partial)
		}
	}
	check("no timeline", []string{"wxid_test_mom"}, true)
	fx.svc.SetTimeline(facts)
	check("timeline not ready", []string{"wxid_test_mom"}, true)
	if facts.reads != 0 {
		t.Fatalf("a timeline that is not ready was read %d times", facts.reads)
	}
	facts.set(func(f *wsFacts) { f.ready = true })
	check("timeline ready", []string{"wxid_test_mom", "wxid_test_photos"}, false)
	fx.svc.SetTimeline(nil)
	check("timeline cleared", []string{"wxid_test_mom"}, true)
}

// A ❤️ typed on a phone is U+2764 U+FE0F: the remark is still the same
// 称呼, so it is suggested on cue (a) alone before the timeline is ready.
func TestWechatSuggestionsSeeThroughEmojiSequences(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	wsContacts(t, fx, wechat.Contact{WxID: "wxid_test_mom", Remark: "老妈\u2764\ufe0f"})
	d := wsDetail(t, fx, mom)
	want := []WechatSuggestion{{Kind: "wechat", Ref: "wxid_test_mom", Name: "老妈\u2764\ufe0f", NameKind: "remark", Score: 50,
		Reasons: []string{"备注\"老妈\u2764\ufe0f\"和称呼\"妈妈\"是同一个称呼"}}}
	if !reflect.DeepEqual(d.WechatSuggestions, want) || !d.WechatSuggestionsPartial {
		t.Fatalf("suggestions = %+v (partial %v), want %+v (partial true)", d.WechatSuggestions, d.WechatSuggestionsPartial, want)
	}
}

func TestWechatSuggestionsAreCachedByPeopleGenAndTimelineGen(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	wsContacts(t, fx, wechat.Contact{WxID: "wxid_test_mom", Remark: "老妈"})
	facts := &wsFacts{ready: true, gen: 1}
	fx.svc.SetTimeline(facts)
	wsDetail(t, fx, mom)
	wsDetail(t, fx, mom)
	if _, err := fx.svc.Overview(pfOwner); err != nil {
		t.Fatal(err)
	}
	if facts.reads != 1 {
		t.Fatalf("reads after two details and an overview = %d, want 1", facts.reads)
	}
	facts.set(func(*wsFacts) {})
	wsDetail(t, fx, mom)
	if facts.reads != 2 {
		t.Fatalf("reads after the timeline moved = %d, want 2", facts.reads)
	}
	if _, err := fx.svc.SetAliases(pfOwner, mom, []string{"妈妈", "秀秀"}); err != nil {
		t.Fatal(err)
	}
	wsDetail(t, fx, mom)
	if facts.reads != 3 {
		t.Fatalf("reads after a people change = %d, want 3", facts.reads)
	}
}

func TestWechatSuggestionsShowThreeAndCountTheSameNameRest(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰", Aliases: []string{"妈妈"}}, "name", "起名：王秀兰；改称呼：王秀兰")
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		wsContacts(t, fx, wechat.Contact{WxID: "wxid_test_m" + n, Remark: "妈妈"})
	}
	facts := &wsFacts{ready: true, gen: 1, totals: map[string]int{"wxid_test_m4": 90, "wxid_test_m2": 50}}
	fx.svc.SetTimeline(facts)
	d := wsDetail(t, fx, mom)
	if got := wsRefs(d); !slices.Equal(got, []string{"wxid_test_m4", "wxid_test_m2", "wxid_test_m1"}) || d.WechatSameNameMore != 2 {
		t.Fatalf("suggested %v, same name more %d; want m4, m2, m1 and 2", got, d.WechatSameNameMore)
	}
	// A third with another name: the rest are not "the same name".
	wsContacts(t, fx, wechat.Contact{WxID: "wxid_test_m0", Remark: "老妈"})
	facts.set(func(f *wsFacts) { f.totals["wxid_test_m0"] = 10 })
	d = wsDetail(t, fx, mom)
	if got := wsRefs(d); !slices.Equal(got, []string{"wxid_test_m4", "wxid_test_m2", "wxid_test_m0"}) || d.WechatSameNameMore != 0 {
		t.Fatalf("suggested %v, same name more %d; want m4, m2, m0 and 0", got, d.WechatSameNameMore)
	}
}

func TestOverviewCountsPeopleWithWechatSuggestions(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰") // 8 photos: listed before C
	wei := fx.pin(t, 'C', personal.Person{Name: "张伟"}, "name", "起名：张伟")   // 2 photos
	wsContacts(t, fx, wechat.Contact{WxID: "wxid_test_mom", Remark: "王秀兰"}, wechat.Contact{WxID: "wxid_test_wei", Remark: "张伟"})
	overview := func() Overview {
		t.Helper()
		ov, err := fx.svc.Overview(pfOwner)
		if err != nil {
			t.Fatal(err)
		}
		return ov
	}
	if ov := overview(); ov.WechatSuggestionPeople != 2 || ov.WechatSuggestionFirst != mom {
		t.Fatalf("overview = %d, %q; want 2, %s", ov.WechatSuggestionPeople, ov.WechatSuggestionFirst, mom)
	}
	if _, err := fx.svc.Link(pfOwner, mom, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_test_mom"}); err != nil {
		t.Fatal(err)
	}
	if ov := overview(); ov.WechatSuggestionPeople != 1 || ov.WechatSuggestionFirst != wei {
		t.Fatalf("after linking 王秀兰: %d, %q; want 1, %s", ov.WechatSuggestionPeople, ov.WechatSuggestionFirst, wei)
	}
	if _, err := fx.svc.Link(pfOwner, wei, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_test_wei"}); err != nil {
		t.Fatal(err)
	}
	if ov := overview(); ov.WechatSuggestionPeople != 0 || ov.WechatSuggestionFirst != "" {
		t.Fatalf("after linking both: %d, %q; want 0, \"\"", ov.WechatSuggestionPeople, ov.WechatSuggestionFirst)
	}
}

func TestWechatSuggestionsLogOnlyCounts(t *testing.T) {
	fx := newPeopleFixture(t)
	mom := fx.pin(t, 'B', personal.Person{Name: "测试妈妈", Aliases: []string{"测试妈妈"}}, "name", "起名：测试妈妈；改称呼：测试妈妈")
	wsContacts(t, fx,
		wechat.Contact{WxID: "wxid_test_marker", Remark: "测试妈妈", Nick: "测试妈妈"},
		wechat.Contact{WxID: "marker@chatroom", Nick: "标记关键词", IsGroup: true})
	facts := &wsFacts{ready: true, gen: 1,
		photos: map[string][]string{
			pfPhotoID('b', 2): {"marker@chatroom", "wxid_test_marker"},
			pfPhotoID('b', 3): {"wxid_test_marker"},
			pfPhotoID('b', 4): {"wxid_test_marker"},
		},
		days:   map[string][]string{"wxid_test_marker": wsMomDays, "marker@chatroom": wsMomDays},
		totals: map[string]int{"wxid_test_marker": 12},
	}
	fx.svc.SetTimeline(facts)
	logged := wsCaptureLog(t)
	if _, err := fx.svc.Overview(pfOwner); err != nil {
		t.Fatal(err)
	}
	if got := wsRefs(wsDetail(t, fx, mom)); !slices.Equal(got, []string{"wxid_test_marker"}) {
		t.Fatalf("suggested %v", got)
	}
	want := "people: wechat suggestions: 1 people with suggestions, 1 suggestions, scores 40-49: 0, 50-69: 0, 70+: 1, partial false, in "
	out := logged.String()
	i := strings.LastIndex(out, want)
	if i < 0 || !strings.HasSuffix(out, "\n") || strings.Count(out, "people: wechat suggestions:") != 1 {
		t.Fatalf("log = %q, want one line ending %q and a duration", out, want)
	}
	if took, err := time.ParseDuration(strings.TrimSuffix(out[i+len(want):], "\n")); err != nil || took < 0 {
		t.Fatalf("log = %q: no duration at the end (%v)", out, err)
	}

	// A failed read is logged, and nobody has suggestions until it reads again.
	facts.set(func(f *wsFacts) { f.err = errors.New("timeline read failed") })
	if d := wsDetail(t, fx, mom); len(d.WechatSuggestions) != 0 {
		t.Fatalf("after a failed read: suggested %v", wsRefs(d))
	}
	if !strings.Contains(logged.String(), "people: wechat suggestions: timeline read failed\n") {
		t.Fatalf("log = %q, want the failure", logged.String())
	}
	for _, marker := range []string{"测试妈妈", "wxid_test_marker", "marker@chatroom", "标记关键词"} {
		if strings.Contains(logged.String(), marker) {
			t.Fatalf("log holds %q: %q", marker, logged.String())
		}
	}
}
