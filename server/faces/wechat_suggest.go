package faces

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// TimelineFacts is what the WeChat suggestions read from the timeline
// (implemented by *timeline.Service).
type TimelineFacts interface {
	Ready() bool                                   // the first build finished (meta.state ready)
	Gen() int64                                    // moves on every committed index write
	PhotoChats() (map[string][]string, error)      // library photo id → chat ids it was sent in (photo_wechat ∪ photo_chat_media), sorted
	PrivateChatDays() (map[string][]string, error) // private chat id → days (ascending) with a message (chat_days kind private)
	PrivateChatTotals() (map[string]int, error)    // private chat id → messages, all time
}

// timelineFactsBox carries the TimelineFacts SetTimeline was given (an
// atomic pointer cannot hold an interface itself).
type timelineFactsBox struct{ f TimelineFacts }

// SetTimeline hands the service the timeline; nil clears. Safe while reads run.
func (s *Service) SetTimeline(t TimelineFacts) {
	if t == nil {
		s.tl.Store(nil)
		return
	}
	s.tl.Store(&timelineFactsBox{f: t})
}

// timelineFacts is what SetTimeline last set; nil when none.
func (s *Service) timelineFacts() TimelineFacts {
	if b := s.tl.Load(); b != nil {
		return b.f
	}
	return nil
}

// WechatSuggestion is one "可能是微信里的：" row.
type WechatSuggestion struct {
	Kind     string   `json:"kind"`      // "wechat"
	Ref      string   `json:"ref"`       // wxid
	Name     string   `json:"name"`      // remark, else nick, else wxid
	NameKind string   `json:"name_kind"` // "remark" | "nick" | "wxid"
	Subtitle string   `json:"subtitle"`  // "昵称：<nick>" when Name is the remark and a nick exists; else ""
	Reasons  []string `json:"reasons"`   // contract §7.11, in cue order (a), (b), (c)
	Score    int      `json:"-"`
}

// The suggestion rules' numbers (contract §7.11, spec §5.2).
const (
	suggestShown    = 3  // suggestions shown per person
	suggestMinScore = 40 // the lowest total suggested (with cue (a) or (b))
	chatCueMinDays  = 5  // cue (c) needs this many photo days
	chatCueMinHits  = 3  // … and this many of them near a private chat
)

// Cue (a)'s field words, as the reasons print them.
const (
	cueRemark = "备注"
	cueNick   = "昵称"
	cueName   = "名字"
	cueAlias  = "称呼"
)

// kinTable is the kin words of contract §7.11 step 3: each canonical word
// and the variants that normalise to it.
var kinTable = []struct {
	canon    string
	variants []string
}{
	{"妈", []string{"妈妈", "老妈", "妈", "母亲", "娘", "老娘", "妈咪", "mom", "mum", "mother"}},
	{"爸", []string{"爸爸", "老爸", "爸", "父亲", "爹", "老爹", "爸比", "dad", "father"}},
	{"老婆", []string{"老婆", "媳妇", "媳妇儿", "夫人", "太太", "妻子", "爱人", "wife"}},
	{"老公", []string{"老公", "先生", "丈夫", "爱人", "husband"}},
	{"女儿", []string{"女儿", "闺女"}},
	{"儿子", []string{"儿子"}},
	{"爷爷", []string{"爷爷", "祖父"}},
	{"奶奶", []string{"奶奶", "祖母"}},
	{"外公", []string{"外公", "姥爷", "外祖父"}},
	{"外婆", []string{"外婆", "姥姥", "外祖母"}},
	{"哥", []string{"哥哥", "哥", "老哥"}},
	{"姐", []string{"姐姐", "姐", "老姐"}},
	{"弟", []string{"弟弟", "弟", "老弟"}},
	{"妹", []string{"妹妹", "妹", "老妹"}},
	{"岳父", []string{"岳父", "老丈人"}},
	{"岳母", []string{"岳母", "丈母娘"}},
	{"公公", []string{"公公"}},
	{"婆婆", []string{"婆婆"}},
}

// kinForms maps a variant to its canonical words (爱人 → 老婆, 老公);
// kinCanon holds the canonical words.
var kinForms, kinCanon = func() (map[string][]string, map[string]bool) {
	forms, canon := map[string][]string{}, map[string]bool{}
	for _, row := range kinTable {
		canon[row.canon] = true
		for _, v := range row.variants {
			forms[v] = append(forms[v], row.canon)
		}
	}
	return forms, canon
}()

// suggestNorm lower-cases s and drops spaces, punctuation and symbols, and
// with them the invisible parts of emoji sequences (contract §7.11 step 3):
// variation selectors (U+FE0F), format characters (Cf: the zero-width
// joiner, zero-width spaces, the BOM, tag characters) and enclosing marks
// (Me: the keycap U+20E3).
func suggestNorm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) ||
			unicode.Is(unicode.Variation_Selector, r) || unicode.In(r, unicode.Cf, unicode.Me) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// suggestForms is what cue (a) compares of a text: its kin words when its
// normal form is a kin variant, else the normal form itself; nil when
// nothing is left.
func suggestForms(s string) []string {
	n := suggestNorm(s)
	if n == "" {
		return nil
	}
	if k, ok := kinForms[n]; ok {
		return k
	}
	return []string{n}
}

// cueText is one text cue (a) compares: a person's name or 称呼, or a
// contact's remark or nick, trimmed, with its forms.
type cueText struct {
	field string // cueName | cueAlias | cueRemark | cueNick
	text  string
	forms []string
}

func newCueText(field, text string) cueText {
	text = strings.TrimSpace(text)
	return cueText{field: field, text: text, forms: suggestForms(text)}
}

// suggestContainable: a contained form counts with at least 2 runes, or as a kin word.
func suggestContainable(f string) bool {
	return utf8.RuneCountInString(f) >= 2 || kinCanon[f]
}

// pairCue scores one person text against one contact text (contract §7.11
// step 4) and words the reason (step 9).
func pairCue(p, c cueText) (int, string) {
	remark := c.field == cueRemark
	score := func(onRemark, onNick int) int {
		if remark {
			return onRemark
		}
		return onNick
	}
	contact := c.field + `"` + c.text + `"`
	person := p.field + `"` + p.text + `"`
	for _, f := range c.forms {
		if slices.Contains(p.forms, f) {
			if c.text != p.text && suggestNorm(c.text) != suggestNorm(p.text) {
				return score(50, 35), contact + "和" + person + "是同一个称呼"
			}
			return score(50, 35), contact + "和" + person + "相同"
		}
	}
	for _, cf := range c.forms {
		for _, pf := range p.forms {
			switch {
			case cf != pf && strings.Contains(pf, cf) && suggestContainable(cf):
				return score(30, 20), contact + "包含在" + person + "里"
			case cf != pf && strings.Contains(cf, pf) && suggestContainable(pf):
				return score(30, 20), contact + "包含" + person
			}
		}
	}
	return 0, ""
}

// nameCue is cue (a): the best pair of a person's texts (name first, then
// each 称呼) and a contact's (remark before nick); 0 and "" when none matches.
func nameCue(person, contact []cueText) (int, string) {
	best, reason := 0, ""
	for _, p := range person {
		for _, c := range contact {
			if s, why := pairCue(p, c); s > best {
				best, reason = s, why
			}
		}
	}
	return best, reason
}

// photoCue is cue (b): n of the person's photos sent in the private chat.
func photoCue(n int) int {
	if n <= 0 {
		return 0
	}
	return min(30+5*(n-1), 45)
}

// chatCue is cue (c) (contract §7.11 step 6) over day numbers: days are the
// person's distinct photo days, ascending; chat the contact's private chat
// days. hits and baseRate are what the reason prints.
func chatCue(days, chat []int) (score, hits int, baseRate float64) {
	if len(days) < chatCueMinDays || len(chat) == 0 {
		return 0, 0, 0
	}
	near := make(map[int]bool, 3*len(chat))
	for _, c := range chat {
		near[c-1], near[c], near[c+1] = true, true, true
	}
	for _, d := range days {
		if near[d] {
			hits++
		}
	}
	if hits < chatCueMinHits {
		return 0, hits, 0
	}
	first, last := days[0], days[len(days)-1]
	base := 0
	for d := range near {
		if d >= first && d <= last {
			base++
		}
	}
	baseRate = float64(base) / float64(last-first+1)
	lift := math.Inf(1)
	if baseRate > 0 {
		lift = float64(hits) / float64(len(days)) / baseRate
	}
	switch {
	case lift >= 2.5:
		return 20, hits, baseRate
	case lift >= 1.5:
		return 10, hits, baseRate
	}
	return 0, hits, baseRate
}

// suggestDayNumber is a "2006-01-02" day as days since 1970-01-01; ok false when malformed.
func suggestDayNumber(day string) (int, bool) {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return 0, false
	}
	return int(t.Unix() / 86400), true
}

// suggestPhotoDays is the distinct home-zone days of photos, ascending.
func suggestPhotoDays(photos []*model.Photo, home *time.Location) []int {
	seen := map[int]bool{}
	for _, p := range photos {
		y, m, d := photoTime(p).In(home).Date()
		seen[int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()/86400)] = true
	}
	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// suggestContact is a WeChat contact that may be suggested.
type suggestContact struct {
	wxid, remark, nick string
	texts              []cueText // remark, then nick; non-empty only
}

func newSuggestContact(c wechat.Contact) suggestContact {
	sc := suggestContact{wxid: c.WxID, remark: strings.TrimSpace(c.Remark), nick: strings.TrimSpace(c.Nick)}
	if sc.remark != "" {
		sc.texts = append(sc.texts, newCueText(cueRemark, sc.remark))
	}
	if sc.nick != "" {
		sc.texts = append(sc.texts, newCueText(cueNick, sc.nick))
	}
	return sc
}

// suggestion is the row the 人物 page shows for this contact.
func (c suggestContact) suggestion(score int, reasons []string) WechatSuggestion {
	w := WechatSuggestion{Kind: personal.LinkWechat, Ref: c.wxid, Reasons: reasons, Score: score}
	switch {
	case c.remark != "":
		w.Name, w.NameKind = c.remark, "remark"
		if c.nick != "" {
			w.Subtitle = "昵称：" + c.nick
		}
	case c.nick != "":
		w.Name, w.NameKind = c.nick, "nick"
	default:
		w.Name, w.NameKind = c.wxid, "wxid"
	}
	return w
}

// wechatPick is one person's suggestions: the shown ones and how many
// same-name contacts with the third's score were left out.
type wechatPick struct {
	shown []WechatSuggestion
	more  int
}

// wechatSuggestSet is every person's suggestions at one cache key.
type wechatSuggestSet struct {
	byKey   map[string]wechatPick // identity key → its pick; persons without suggestions are absent
	partial bool                  // no ready timeline: only cue (a) was used
	counts  suggestCounts
}

// suggestCounts is the aggregate the log line prints: persons with a
// suggestion, and every suggested contact (shown or not) by score band.
type suggestCounts struct {
	people, suggested, band40, band50, band70 int
}

// wechatSuggestKey is what a computed set depends on: the people data and
// the timeline (contract D20), plus the WeChat store and the self wxid,
// which can appear after the first read without moving either generation.
type wechatSuggestKey struct {
	people   int64         // Users.PeopleGen()
	timeline int64         // TimelineFacts.Gen(); -1 without a timeline
	ready    bool          // TimelineFacts.Ready()
	store    *wechat.Store // nil while WeChat is off or starting
	self     string        // the self wxid
}

// wechatSuggestCache holds the last computed set. One computation at a time.
type wechatSuggestCache struct {
	mu  sync.Mutex
	key wechatSuggestKey
	set *wechatSuggestSet // nil: nothing cached
}

// linkRejecter reads the 不是 records (*personal.Store.PeopleLinkRejects,
// Task 10). It is asserted on the people store, so this file works whether
// or not UserStore lists the method.
type linkRejecter interface {
	PeopleLinkRejects(owner string) ([]personal.PersonLink, error)
}

var _ linkRejecter = (*personal.Store)(nil)

// wechatSuggestionSet is every person's WeChat suggestions, or nil after a
// failure, which it logs (no names, contract §0).
func (s *Service) wechatSuggestionSet(owner string) *wechatSuggestSet {
	set, err := s.wechatSuggestions(owner)
	if err != nil {
		log.Printf("people: wechat suggestions: %v", err)
		return nil
	}
	return set
}

// wechatSuggestions returns the cached set, computing it again when its key
// moved (contract §7.11 step 10). The key is read before the data, so a
// change that lands meanwhile moves the key again and is picked up next time.
func (s *Service) wechatSuggestions(owner string) (*wechatSuggestSet, error) {
	if owner != s.c.Owner {
		return nil, ErrOtherAccount
	}
	c := &s.wechatSug
	c.mu.Lock()
	defer c.mu.Unlock()
	key := wechatSuggestKey{timeline: -1}
	if s.c.Users != nil {
		key.people = s.c.Users.PeopleGen()
	}
	tl := s.timelineFacts()
	if tl != nil {
		key.timeline, key.ready = tl.Gen(), tl.Ready()
	}
	if s.c.Wechat != nil {
		key.store = s.c.Wechat()
	}
	key.self = s.selfWxid()
	if c.set != nil && c.key == key {
		return c.set, nil
	}
	began := time.Now()
	set, err := s.computeWechatSuggestions(owner, key, tl)
	if err != nil {
		return nil, err
	}
	n := set.counts
	log.Printf("people: wechat suggestions: %d people with suggestions, %d suggestions, scores 40-49: %d, 50-69: %d, 70+: %d, partial %v, in %s",
		n.people, n.suggested, n.band40, n.band50, n.band70, set.partial, time.Since(began).Round(time.Millisecond))
	c.key, c.set = key, set
	return set, nil
}

// computeWechatSuggestions runs contract §7.11 steps 1–8 for every named
// person. Without a people store or a WeChat store nobody has suggestions.
func (s *Service) computeWechatSuggestions(owner string, key wechatSuggestKey, tl TimelineFacts) (*wechatSuggestSet, error) {
	set := &wechatSuggestSet{byKey: map[string]wechatPick{}, partial: !key.ready}
	v, err := s.readView(owner)
	if err != nil || v == nil || key.store == nil {
		return set, err
	}
	contacts, err := key.store.PersonContacts("", math.MaxInt32)
	if err != nil {
		return nil, err
	}
	linked := map[string]bool{}
	for _, links := range v.linksOf {
		for _, l := range links {
			if l.Kind == personal.LinkWechat {
				linked[l.Ref] = true
			}
		}
	}
	var cands []suggestContact
	for _, c := range contacts {
		if kind, _ := wechat.ChatKindOf(c.WxID); kind != wechat.ChatPrivate || c.WxID == key.self || linked[c.WxID] {
			continue
		}
		cands = append(cands, newSuggestContact(c))
	}
	rr, ok := s.c.Users.(linkRejecter)
	if !ok {
		return nil, errors.New("the people store keeps no rejects")
	}
	rejects, err := rr.PeopleLinkRejects(owner)
	if err != nil {
		return nil, err
	}
	rejectedBy := map[string]map[string]bool{} // person id → wxids it was told 不是
	for _, r := range rejects {
		if r.Kind != personal.LinkWechat {
			continue
		}
		if rejectedBy[r.PersonID] == nil {
			rejectedBy[r.PersonID] = map[string]bool{}
		}
		rejectedBy[r.PersonID][r.Ref] = true
	}
	var photoChats, chatDays map[string][]string
	var totals map[string]int
	if key.ready {
		if photoChats, err = tl.PhotoChats(); err != nil {
			return nil, err
		}
		if chatDays, err = tl.PrivateChatDays(); err != nil {
			return nil, err
		}
		if totals, err = tl.PrivateChatTotals(); err != nil {
			return nil, err
		}
	}
	chatNums := map[string][]int{}
	chatDayNumbers := func(wxid string) []int {
		if nums, ok := chatNums[wxid]; ok {
			return nums
		}
		var nums []int
		for _, d := range chatDays[wxid] {
			if n, ok := suggestDayNumber(d); ok {
				nums = append(nums, n)
			}
		}
		chatNums[wxid] = nums
		return nums
	}
	for _, id := range v.idents {
		if id.person == nil || !id.named || id.me || id.hidden {
			continue
		}
		rejected := map[string]bool{}
		for _, pid := range append([]string{id.person.ID}, suggestMembers(id)...) {
			for wxid := range rejectedBy[pid] {
				rejected[wxid] = true
			}
		}
		var texts []cueText
		if id.name != "" {
			texts = append(texts, newCueText(cueName, id.name))
		}
		for _, a := range id.aliases {
			texts = append(texts, newCueText(cueAlias, a))
		}
		label := id.name
		if label == "" && len(id.aliases) > 0 {
			label = id.aliases[0]
		}
		sent := map[string]int{}
		var days []int
		if key.ready {
			for _, p := range id.photos {
				for _, chat := range photoChats[p.ID] {
					sent[chat]++
				}
			}
			days = suggestPhotoDays(id.photos, v.home)
		}
		var found []WechatSuggestion
		for _, c := range cands {
			if rejected[c.wxid] {
				continue
			}
			a, why := nameCue(texts, c.texts)
			b := photoCue(sent[c.wxid])
			if a == 0 && b == 0 {
				continue
			}
			chat, hits, baseRate := 0, 0, 0.0
			if key.ready {
				chat, hits, baseRate = chatCue(days, chatDayNumbers(c.wxid))
			}
			total := a + b + chat
			if total < suggestMinScore {
				continue
			}
			var reasons []string
			if a > 0 {
				reasons = append(reasons, why)
			}
			if b > 0 {
				reasons = append(reasons, fmt.Sprintf("有 %d 张%s的照片在你们的私聊里发过", sent[c.wxid], label))
			}
			if chat > 0 {
				reasons = append(reasons, fmt.Sprintf("%s出现在照片里的 %d 天中，有 %d 天前后你们私聊过（平常只有 %d%% 的天）",
					label, len(days), hits, int(math.Round(baseRate*100))))
			}
			found = append(found, c.suggestion(total, reasons))
		}
		if len(found) == 0 {
			continue
		}
		slices.SortFunc(found, func(x, y WechatSuggestion) int {
			if c := cmp.Compare(y.Score, x.Score); c != 0 {
				return c
			}
			if c := cmp.Compare(totals[y.Ref], totals[x.Ref]); c != 0 {
				return c
			}
			return strings.Compare(x.Ref, y.Ref)
		})
		pick := wechatPick{shown: found[:min(suggestShown, len(found))]}
		if len(found) > suggestShown {
			third := found[suggestShown-1]
			for _, f := range found[suggestShown:] {
				if f.Score == third.Score && f.Name == third.Name {
					pick.more++
				}
			}
		}
		set.byKey[id.key] = pick
		set.counts.people++
		for _, f := range found {
			set.counts.suggested++
			switch {
			case f.Score >= 70:
				set.counts.band70++
			case f.Score >= 50:
				set.counts.band50++
			default:
				set.counts.band40++
			}
		}
	}
	return set, nil
}

// suggestMembers is the person ids merged into id.
func suggestMembers(id *identity) []string {
	out := make([]string, 0, len(id.others))
	for _, m := range id.others {
		out = append(out, m.ID)
	}
	return out
}
