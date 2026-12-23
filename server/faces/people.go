package faces

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
)

// UndoJSON names the change 撤销 would undo.
type UndoJSON struct {
	Summary string `json:"summary"`
}

// ProgressJSON is detection progress on the 人物 page.
type ProgressJSON struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// Overview is the 人物 page.
type Overview struct {
	Enabled         bool             `json:"enabled"`
	Ready           bool             `json:"ready"`
	Progress        ProgressJSON     `json:"progress"`
	MePrompt        *MePromptJSON    `json:"me_prompt"`
	UnnamedFrequent int              `json:"unnamed_frequent"`
	People          []PersonCardJSON `json:"people"`
	Others          []PersonCardJSON `json:"others"`
	OthersTotal     int              `json:"others_total"`
	Hidden          []PersonCardJSON `json:"hidden"`
	Undo            *UndoJSON        `json:"undo"`
	// WechatSuggestionPeople counts the visible named persons (not me, not
	// hidden) with at least one WeChat suggestion; WechatSuggestionFirst is
	// the first of them in People order ("" when none).
	WechatSuggestionPeople int    `json:"wechat_suggestion_people"`
	WechatSuggestionFirst  string `json:"wechat_suggestion_first"`
}

// LinkJSON is one contact a person is linked to (or may be).
type LinkJSON struct {
	Kind     string `json:"kind"`
	Ref      string `json:"ref"`
	Name     string `json:"name"`
	Subtitle string `json:"subtitle"`
	Auto     bool   `json:"auto,omitempty"` // the "me" person's own WeChat account, linked by the node (contract D21)
}

// YearJSON is how many photos of a person a year holds (home zone).
type YearJSON struct {
	Year  int `json:"year"`
	Count int `json:"count"`
}

// Detail is one person's page.
type Detail struct {
	PersonCardJSON
	Faces       []FaceRef        `json:"faces"`
	FaceTotal   int              `json:"face_total"`
	FirstAt     *time.Time       `json:"first_at"`
	Years       []YearJSON       `json:"years"`
	Links       []LinkJSON       `json:"links"`
	Suggestions []LinkJSON       `json:"suggestions"`
	MergedFrom  []PersonCardJSON `json:"merged_from"`
	// "可能是微信里的：" (wechat_suggest.go): never nil; Partial when the
	// timeline is not ready (or absent) and only cue (a) was used.
	WechatSuggestions        []WechatSuggestion `json:"wechat_suggestions"`
	WechatSuggestionsPartial bool               `json:"wechat_suggestions_partial"`
	WechatSameNameMore       int                `json:"wechat_same_name_more"`
}

const facePageSize, facePageMax = 200, 500

// othersShown caps the 其他人 list; OthersTotal counts them all.
const othersShown = 200

// PhotoRef is one photo as the AI tools describe it.
type PhotoRef struct {
	ID      string
	At      time.Time // capture instant UTC
	Kind    string    // "photo" | "video"
	Spot    string    // place label, "" unknown
	City    string
	Preview string // absolute preview path
	SameDay int    // photos of this identity on that home-zone day (first/last/with-me only)
}

// LinkInfo is a linked contact; Name is "" when the contact is unknown. Auto
// marks the "me" person's own WeChat account, linked by the node and never
// stored (contract D21).
type LinkInfo struct {
	Kind, Ref, Name string
	Auto            bool
}

// PersonSummary is one person or unnamed group as the AI tools list it.
type PersonSummary struct {
	Key     string
	Name    string
	Aliases []string
	IsMe    bool
	// Group > 0 for an unnamed identity: an unnamed group's number, or, for an unnamed person
	// (no effective name, aliases or me), the group_id of its largest cluster; 0 when it has none.
	Group  int64
	Photos int
	First  PhotoRef // zero when none
	Last   PhotoRef
	Links  []LinkInfo
	Cover  PhotoRef // representative photo
}

// Label: Name; else IsMe → "我"; else Group > 0 → "未命名 #<Group>"; else "未命名".
func (p PersonSummary) Label() string {
	switch {
	case p.Name != "":
		return p.Name
	case p.IsMe:
		return "我"
	case p.Group > 0:
		return "未命名 #" + strconv.FormatInt(p.Group, 10)
	}
	return "未命名"
}

type YearCount struct{ Year, Count int }
type PlaceCount struct {
	Label string
	Count int
}

// Companion is someone often in the same photos; Label per Label(), me as "我".
type Companion struct {
	Label string
	Count int
}

// PersonCard is get_person's answer.
type PersonCard struct {
	PersonSummary
	Years      []YearCount
	HasMe      bool      // a (visible) me person exists
	LastWithMe *PhotoRef // nil when none (or this is me)
	Places     []PlaceCount
	Together   []Companion
	Recent     []PhotoRef // newest first
}

// Resolution is what a name, 称呼, "我" or number given by the AI means. Key
// is set for exactly one match; Candidates for an ambiguous one. Both empty
// (and no error) answer a "我" query when no person is me yet.
type Resolution struct {
	Key        string
	Label      string
	Candidates []PersonSummary
}

// LinkRef names a contact: kind personal.LinkPhoneContact (ref = id) or personal.LinkWechat (ref = wxid).
type LinkRef struct{ Kind, Ref string }

// WriteResult is a people write's outcome. Label is, for Link and Unlink, the
// contact's name; for every other write, the identity's label afterwards.
type WriteResult struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Label   string `json:"-"`
}

// readView checks the owner and returns the view; nil (no error) without a people store.
func (s *Service) readView(owner string) (*peopleView, error) {
	if owner != s.c.Owner {
		return nil, ErrOtherAccount
	}
	if s.c.Users == nil {
		return nil, nil
	}
	return s.currentView()
}

// Overview is the 人物 page: people, 其他人, hidden people, the me prompt and the undo hint.
func (s *Service) Overview(owner string) (Overview, error) {
	if owner != s.c.Owner {
		return Overview{}, ErrOtherAccount
	}
	st := s.Status()
	out := Overview{
		Enabled:  st.Enabled,
		Ready:    st.Clustered,
		Progress: ProgressJSON{Done: st.Done, Total: st.Total},
		People:   []PersonCardJSON{},
		Others:   []PersonCardJSON{},
		Hidden:   []PersonCardJSON{},
	}
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return out, err
	}
	var people, others, hidden []*identity
	for _, id := range v.idents {
		switch {
		case id.hidden:
			hidden = append(hidden, id)
		case id.visible:
			people = append(people, id)
		default:
			others = append(others, id)
		}
	}
	sortPeople(people)
	sortPeople(hidden)
	slices.SortStableFunc(others, func(a, b *identity) int {
		if a.support != b.support {
			return cmp.Compare(b.support, a.support)
		}
		if c := newerFirst(firstPhoto(a), firstPhoto(b)); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	})
	for _, id := range people {
		out.People = append(out.People, v.card(id))
		if !id.named && id.support >= v.params.FrequentSupport {
			out.UnnamedFrequent++
		}
	}
	if set := s.wechatSuggestionSet(owner); set != nil {
		for _, id := range people {
			if len(set.byKey[id.key].shown) == 0 {
				continue
			}
			if out.WechatSuggestionPeople == 0 {
				out.WechatSuggestionFirst = id.key
			}
			out.WechatSuggestionPeople++
		}
	}
	out.OthersTotal = len(others)
	for i, id := range others {
		if i == othersShown {
			break
		}
		out.Others = append(out.Others, v.card(id))
	}
	for _, id := range hidden {
		out.Hidden = append(out.Hidden, v.card(id))
	}
	out.MePrompt = v.mePrompt()
	op, ok, err := s.c.Users.LastPeopleOp(owner)
	if err != nil {
		return Overview{}, err
	}
	if ok {
		out.Undo = &UndoJSON{Summary: op.Summary}
	}
	return out, nil
}

// firstPhoto is an identity's newest photo; an empty photo when it has none.
func firstPhoto(id *identity) *model.Photo {
	if len(id.photos) == 0 {
		return &model.Photo{}
	}
	return id.photos[0]
}

// Detail is one person's page; key may be redirected (Detail.Key is current).
func (s *Service) Detail(owner, key string) (Detail, error) {
	d, err := s.baseDetail(owner, key)
	if err != nil {
		return d, err
	}
	d.Suggestions = s.avatarSuggestions(owner, d)
	d.WechatSuggestions = []WechatSuggestion{}
	if set := s.wechatSuggestionSet(owner); set != nil {
		pick := set.byKey[d.Key]
		d.WechatSuggestions = append(d.WechatSuggestions, pick.shown...)
		d.WechatSuggestionsPartial, d.WechatSameNameMore = set.partial, pick.more
	}
	return d, nil
}

// baseDetail is Detail without the avatar suggestions: Task 7's read, which
// leaves Suggestions empty.
func (s *Service) baseDetail(owner, key string) (Detail, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return Detail{}, err
	}
	id, ok := v.lookup(key)
	if !ok {
		return Detail{}, ErrNotFound
	}
	d := Detail{
		PersonCardJSON: v.card(id),
		Faces:          pageFaces(id, 0, facePageSize),
		FaceTotal:      len(id.faces),
		Years:          []YearJSON{},
		Links:          []LinkJSON{},
		Suggestions:    []LinkJSON{},
		MergedFrom:     []PersonCardJSON{},
	}
	if n := len(id.photos); n > 0 {
		at := photoTime(id.photos[n-1]).UTC()
		d.FirstAt = &at
	}
	for _, y := range v.years(id) {
		d.Years = append(d.Years, YearJSON{Year: y.Year, Count: y.Count})
	}
	for _, l := range id.links {
		name, sub, err := s.contactName(owner, l.Kind, l.Ref)
		if err != nil {
			return Detail{}, err
		}
		d.Links = append(d.Links, LinkJSON{Kind: l.Kind, Ref: l.Ref, Name: name, Subtitle: sub})
	}
	if auto, ok := s.autoLink(v, id); ok {
		d.Links = append(d.Links, LinkJSON{Kind: auto.Kind, Ref: auto.Ref, Name: auto.Name, Auto: true})
	}
	for _, m := range id.others {
		d.MergedFrom = append(d.MergedFrom, v.memberCard(m))
	}
	return d, nil
}

// memberCard is a person merged into another, with its own name and only the
// faces still stored under its own key (usually none, so no cover).
func (v *peopleView) memberCard(m personal.Person) PersonCardJSON {
	own := &identity{key: "p-" + m.ID, name: strings.TrimSpace(m.Name), aliases: append([]string{}, m.Aliases...), me: m.IsMe, hidden: m.Hidden}
	own.named = own.name != "" || len(own.aliases) > 0 || own.me
	for _, f := range v.faces {
		if f.Ident == own.key {
			own.faces = append(own.faces, f)
		}
	}
	v.fill(own)
	return v.card(own)
}

// pageFaces is faces [offset, offset+limit) of id in Detail order.
func pageFaces(id *identity, offset, limit int) []FaceRef {
	out := []FaceRef{}
	for i := offset; i < len(id.faces) && i < offset+limit; i++ {
		out = append(out, faceRef(id.faces[i]))
	}
	return out
}

// years counts id's photos per home-zone year, ascending.
func (v *peopleView) years(id *identity) []YearCount {
	count := map[int]int{}
	for _, p := range id.photos {
		count[photoTime(p).In(v.home).Year()]++
	}
	out := make([]YearCount, 0, len(count))
	for y, n := range count {
		out = append(out, YearCount{Year: y, Count: n})
	}
	slices.SortFunc(out, func(a, b YearCount) int { return cmp.Compare(a.Year, b.Year) })
	return out
}

// PersonFaces pages an identity's faces in Detail order: newest photo first
// (photoTime desc, photo id desc), then face id asc. offset < 0 → 0;
// limit ≤ 0 → facePageSize; > facePageMax → facePageMax. total = all faces.
func (s *Service) PersonFaces(owner, key string, offset, limit int) ([]FaceRef, int, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return []FaceRef{}, 0, err
	}
	id, ok := v.lookup(key)
	if !ok {
		return nil, 0, ErrNotFound
	}
	offset = max(offset, 0)
	if limit <= 0 {
		limit = facePageSize
	}
	limit = min(limit, facePageMax)
	return pageFaces(id, offset, limit), len(id.faces), nil
}

// PersonPhotos pages an identity's photos newest first (photoTime desc, id
// desc), resuming after (before, beforeID); times compare at microseconds.
// limit ≤ 0 → 100; > 200 → 200. total = all its photos.
func (s *Service) PersonPhotos(owner, key string, before time.Time, beforeID string, limit int) ([]*model.Photo, int, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return []*model.Photo{}, 0, err
	}
	id, ok := v.lookup(key)
	if !ok {
		return nil, 0, ErrNotFound
	}
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 200)
	cut := before.Truncate(time.Microsecond)
	out := []*model.Photo{}
	for _, p := range id.photos {
		if !before.IsZero() {
			at := photoTime(p).Truncate(time.Microsecond)
			if at.After(cut) || (at.Equal(cut) && (beforeID == "" || p.ID >= beforeID)) {
				continue
			}
		}
		if len(out) == limit {
			break
		}
		out = append(out, p)
	}
	return out, len(id.photos), nil
}

// ListPeople is list_people: me, named persons by photos then name, then
// (includeUnnamed) visible unnamed identities with support ≥ FrequentSupport
// by support then group. Hidden identities are never listed.
func (s *Service) ListPeople(owner string, includeUnnamed bool) ([]PersonSummary, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return []PersonSummary{}, err
	}
	var named, unnamed []*identity
	for _, id := range v.idents {
		switch {
		case id.hidden:
		case id.named:
			named = append(named, id)
		case includeUnnamed && id.visible && id.support >= v.params.FrequentSupport:
			unnamed = append(unnamed, id)
		}
	}
	sortPeople(named)
	slices.SortStableFunc(unnamed, func(a, b *identity) int {
		if a.support != b.support {
			return cmp.Compare(b.support, a.support)
		}
		if c := cmp.Compare(a.group, b.group); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	})
	out := []PersonSummary{}
	for _, id := range append(named, unnamed...) {
		ps, err := s.personSummary(v, id)
		if err != nil {
			return nil, err
		}
		out = append(out, ps)
	}
	return out, nil
}

// personSummary is an identity as the AI tools see it.
func (s *Service) personSummary(v *peopleView, id *identity) (PersonSummary, error) {
	ps := PersonSummary{
		Key:     id.key,
		Name:    id.name,
		Aliases: append([]string{}, id.aliases...),
		IsMe:    id.me,
		Photos:  len(id.photos),
		Links:   []LinkInfo{},
	}
	if !id.named {
		ps.Group = id.group
	}
	if n := len(id.photos); n > 0 {
		ps.Last = s.photoRef(v, id.photos[0], id)
		ps.First = s.photoRef(v, id.photos[n-1], id)
	}
	if id.cover != nil {
		ps.Cover = s.photoRef(v, id.cover.photo, nil)
	}
	for _, l := range id.links {
		name, _, err := s.contactName(s.c.Owner, l.Kind, l.Ref)
		if err != nil {
			return PersonSummary{}, err
		}
		ps.Links = append(ps.Links, LinkInfo{Kind: l.Kind, Ref: l.Ref, Name: name})
	}
	if auto, ok := s.autoLink(v, id); ok {
		ps.Links = append(ps.Links, auto)
	}
	return ps, nil
}

// photoRef describes p; with sameDayOf, SameDay counts that identity's photos
// on p's home-zone day.
func (s *Service) photoRef(v *peopleView, p *model.Photo, sameDayOf *identity) PhotoRef {
	r := PhotoRef{ID: p.ID, At: photoTime(p).UTC(), Kind: "photo", Spot: v.spot[p.ID], City: v.city[p.ID]}
	if isVideo(p) {
		r.Kind = "video"
	}
	if s.c.Files != nil {
		r.Preview = s.c.Files.ThumbnailPath(p.ID, "preview")
	}
	if sameDayOf != nil {
		day := photoTime(p).In(v.home).Format(time.DateOnly)
		for _, q := range sameDayOf.photos {
			if photoTime(q).In(v.home).Format(time.DateOnly) == day {
				r.SameDay++
			}
		}
	}
	return r
}

// contactName names a linked contact: phone → display name and first phone
// (else company); WeChat → remark else nick, and nick (when remarked) else
// wxid. Unknown contacts have empty names.
func (s *Service) contactName(owner, kind, ref string) (name, subtitle string, err error) {
	switch kind {
	case personal.LinkPhoneContact:
		id, perr := strconv.ParseInt(ref, 10, 64)
		if perr != nil || s.c.Users == nil {
			return "", "", nil
		}
		c, err := s.c.Users.GetContact(owner, id)
		if err != nil || c == nil {
			return "", "", err
		}
		name = c.DisplayName
		switch {
		case len(c.Phones) > 0:
			subtitle = c.Phones[0].Value
		case len(c.Organizations) > 0:
			subtitle = c.Organizations[0].Company
		}
		return name, subtitle, nil
	case personal.LinkWechat:
		if s.c.Wechat == nil {
			return "", "", nil
		}
		st := s.c.Wechat()
		if st == nil {
			return "", "", nil
		}
		c, ok, err := st.ContactByID(ref)
		if err != nil || !ok {
			return "", "", err
		}
		if c.Remark != "" {
			return c.Remark, c.Nick, nil
		}
		return c.Nick, c.WxID, nil
	}
	return "", "", nil
}

// visibleIdentity is lookup for the AI: a hidden identity does not exist.
func (v *peopleView) visibleIdentity(key string) (*identity, error) {
	id, ok := v.lookup(key)
	if !ok || id.hidden {
		return nil, ErrNotFound
	}
	return id, nil
}

// PersonCard is get_person. recent is clamped 1..20 (default 5).
func (s *Service) PersonCard(owner, key string, recent int) (PersonCard, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return PersonCard{}, err
	}
	id, err := v.visibleIdentity(key)
	if err != nil {
		return PersonCard{}, err
	}
	if recent <= 0 {
		recent = 5
	}
	recent = min(recent, 20)
	ps, err := s.personSummary(v, id)
	if err != nil {
		return PersonCard{}, err
	}
	card := PersonCard{PersonSummary: ps, Years: v.years(id), Places: []PlaceCount{}, Together: []Companion{}, Recent: []PhotoRef{}}
	card.HasMe = v.me != nil && !v.me.hidden
	if card.HasMe && v.me != id {
		withMe := map[string]bool{}
		for _, p := range v.me.photos {
			withMe[p.ID] = true
		}
		for _, p := range id.photos {
			if withMe[p.ID] {
				r := s.photoRef(v, p, id)
				card.LastWithMe = &r
				break
			}
		}
	}
	cities := map[string]int{}
	together := map[*identity]int{}
	for _, p := range id.photos {
		if c := v.city[p.ID]; c != "" {
			cities[c]++
		}
		seen := map[*identity]bool{}
		for _, f := range v.byPhoto[p.ID] {
			other := v.byKey[f.key]
			if other == nil || other == id || seen[other] || other.hidden || !other.visible {
				continue
			}
			seen[other] = true
			together[other]++
		}
	}
	for c, n := range cities {
		card.Places = append(card.Places, PlaceCount{Label: c, Count: n})
	}
	slices.SortFunc(card.Places, func(a, b PlaceCount) int {
		if a.Count != b.Count {
			return cmp.Compare(b.Count, a.Count)
		}
		return strings.Compare(a.Label, b.Label)
	})
	card.Places = card.Places[:min(5, len(card.Places))]
	for other, n := range together {
		label := other.label()
		if other.me {
			label = "我"
		}
		card.Together = append(card.Together, Companion{Label: label, Count: n})
	}
	slices.SortFunc(card.Together, func(a, b Companion) int {
		if a.Count != b.Count {
			return cmp.Compare(b.Count, a.Count)
		}
		return strings.Compare(a.Label, b.Label)
	})
	card.Together = card.Together[:min(5, len(card.Together))]
	for _, p := range id.photos[:min(recent, len(id.photos))] {
		card.Recent = append(card.Recent, s.photoRef(v, p, nil))
	}
	return card, nil
}

var (
	meQuery     = map[string]bool{"我": true, "自己": true, "本人": true, "me": true}
	groupQuery  = regexp.MustCompile(`^(?:(?:未命名\s*)?#?(\d+)|g-(\d+))$`)
	personQuery = regexp.MustCompile(`^p-[0-9a-f-]{36}$`)
)

// Resolve finds who query means (contract §10.6): "我"; a group number; a
// person key; an exact name or 称呼; a part of one. Hidden identities are
// never found (ErrNotFound), and never offered as candidates.
func (s *Service) Resolve(owner, query string) (Resolution, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return Resolution{}, err
	}
	q := strings.TrimSpace(query)
	if meQuery[strings.ToLower(q)] {
		switch {
		case v.me == nil:
			return Resolution{}, nil
		case v.me.hidden:
			return Resolution{}, ErrNotFound
		}
		return Resolution{Key: v.me.key, Label: v.me.label()}, nil
	}
	if m := groupQuery.FindStringSubmatch(q); m != nil {
		n, _ := strconv.ParseInt(m[1]+m[2], 10, 64)
		id, ok := v.groupIdentity(n)
		if !ok || id.hidden {
			return Resolution{}, ErrNotFound
		}
		return Resolution{Key: id.key, Label: id.label()}, nil
	}
	if personQuery.MatchString(q) {
		id, err := v.visibleIdentity(q)
		if err != nil {
			return Resolution{}, err
		}
		return Resolution{Key: id.key, Label: id.label()}, nil
	}
	for _, match := range []func(field string) bool{
		func(field string) bool { return strings.EqualFold(field, q) },
		func(field string) bool {
			return q != "" && strings.Contains(strings.ToLower(field), strings.ToLower(q))
		},
	} {
		var found []*identity
		for _, id := range v.idents {
			if id.hidden || !id.named {
				continue
			}
			hit := id.name != "" && match(id.name)
			for _, a := range id.aliases {
				hit = hit || match(a)
			}
			if hit {
				found = append(found, id)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return Resolution{Key: found[0].key, Label: found[0].label()}, nil
		}
		sortPeople(found)
		res := Resolution{}
		for _, id := range found {
			ps, err := s.personSummary(v, id)
			if err != nil {
				return Resolution{}, err
			}
			res.Candidates = append(res.Candidates, ps)
		}
		return res, nil
	}
	return Resolution{}, ErrNotFound
}

// PhotosWith is the photos that hold every one of keys; a hidden or unknown key is ErrNotFound.
func (s *Service) PhotosWith(owner string, keys []string) (map[string]bool, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return map[string]bool{}, err
	}
	var out map[string]bool
	for _, key := range keys {
		id, err := v.visibleIdentity(key)
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for _, p := range id.photos {
			if out == nil || out[p.ID] {
				set[p.ID] = true
			}
		}
		out = set
	}
	if out == nil {
		out = map[string]bool{}
	}
	return out, nil
}

// NamesIn names the people in each photo: "我" first, then named persons by
// name, then visible unnamed identities by number (bare 未命名 last). Hidden
// people never appear; photos with nobody to name are absent.
func (s *Service) NamesIn(owner string, photoIDs []string) (map[string][]string, error) {
	v, err := s.readView(owner)
	if err != nil || v == nil {
		return map[string][]string{}, err
	}
	out := map[string][]string{}
	for _, pid := range photoIDs {
		var ids []*identity
		seen := map[*identity]bool{}
		for _, f := range v.byPhoto[pid] {
			id := v.byKey[f.key]
			if id == nil || seen[id] || id.hidden || !id.visible {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			continue
		}
		rank := func(id *identity) int {
			switch {
			case id.me:
				return 0
			case id.named:
				return 1
			case id.group > 0:
				return 2
			}
			return 3
		}
		slices.SortFunc(ids, func(a, b *identity) int {
			if c := cmp.Compare(rank(a), rank(b)); c != 0 {
				return c
			}
			if rank(a) == 2 {
				return cmp.Compare(a.group, b.group)
			}
			if c := strings.Compare(a.label(), b.label()); c != 0 {
				return c
			}
			return strings.Compare(a.key, b.key)
		})
		for _, id := range ids {
			if id.me {
				out[pid] = append(out[pid], "我")
			} else {
				out[pid] = append(out[pid], id.label())
			}
		}
	}
	return out, nil
}

// Progress is the detection and grouping progress (= Status).
func (s *Service) Progress() Status { return s.Status() }
