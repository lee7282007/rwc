package timeline

import (
	"cmp"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// placeCacheTTL is how long the queries reuse the place index (D12).
const placeCacheTTL = 5 * time.Minute

// fileHelperName is how 文件传输助手 is named everywhere (contract §7.2).
const fileHelperName = "文件传输助手（发给自己）"

// queryCache is what the queries keep between calls (D12): the owner's
// people, rebuilt when Users.PeopleGen moves, and the place index, read
// again after placeCacheTTL. Its zero value is ready.
type queryCache struct {
	mu       sync.Mutex
	bookSet  bool
	bookGen  int64
	book     *peopleBook
	placesAt time.Time
	places   map[string]library.Place
}

// person is one canonical person as the timeline names it (D13, D14).
type person struct {
	ID      string   // the canonical people.id
	Name    string   // effective name (foldName)
	Aliases []string // effective 称呼 (foldAliases)
	Label   string   // the first 称呼, else the name
	Me      bool     // it, or a person merged into it, is 我
	Hidden  bool     // the canonical row's Hidden
	Wxids   []string // WeChat links of it and its merged members (D14), distinct, sorted
}

// listed reports a person the timeline names in its answers: one with a
// label, not hidden, not 我 (D13).
func (p *person) listed() bool {
	return p != nil && p.Label != "" && !p.Hidden && !p.Me
}

// peopleBook is the owner's people as the queries read them.
type peopleBook struct {
	byID  map[string]*person // canonical people.id → the person
	canon map[string]string  // every people.id → its canonical id
}

func emptyBook() *peopleBook {
	return &peopleBook{byID: map[string]*person{}, canon: map[string]string{}}
}

// canonical is the id a stored people.id reads as (merged_into followed to
// the end); "" for an id the book does not hold.
func (b *peopleBook) canonical(id string) string {
	return b.canon[id]
}

// get is the canonical person a stored people.id reads as; nil when the id
// is unknown.
func (b *peopleBook) get(id string) *person {
	return b.byID[b.canon[id]]
}

// label is the label of id's canonical person (D13); "" for 我, a hidden
// person, one with neither name nor 称呼, and an unknown id.
func (b *peopleBook) label(id string) string {
	if p := b.get(id); p.listed() {
		return p.Label
	}
	return ""
}

// wxids is the WeChat ids linked to id's canonical person or to a person
// merged into it (D14), sorted; nil for 我, an unknown id and a person
// without one.
func (b *peopleBook) wxids(id string) []string {
	if p := b.get(id); p != nil && !p.Me {
		return p.Wxids
	}
	return nil
}

// people reads the owner's people and links (D12, D13), cached by
// Users.PeopleGen; without Users the book is empty.
func (s *Service) people() (*peopleBook, error) {
	if s.c.Users == nil {
		return emptyBook(), nil
	}
	c := &s.q
	gen := s.c.Users.PeopleGen()
	c.mu.Lock()
	if c.bookSet && c.bookGen == gen {
		b := c.book
		c.mu.Unlock()
		return b, nil
	}
	c.mu.Unlock()
	people, err := s.c.Users.People(s.c.Owner)
	if err != nil {
		return nil, err
	}
	links, err := s.c.Users.PeopleLinks(s.c.Owner)
	if err != nil {
		return nil, err
	}
	b := buildPeopleBook(people, links)
	c.mu.Lock()
	c.book, c.bookGen, c.bookSet = b, gen, true
	c.mu.Unlock()
	return b, nil
}

// buildPeopleBook folds every canonical person with its merged members,
// exactly as the people view does (server/faces/view.go buildView): members
// in updated_at desc, id asc order, foldName and foldAliases, 我 from any
// member, Hidden from the canonical row, WeChat links of all of them.
func buildPeopleBook(people []personal.Person, links []personal.PersonLink) *peopleBook {
	b := &peopleBook{byID: map[string]*person{}, canon: canonPeople(people)}
	members := map[string][]personal.Person{}
	for _, p := range people {
		if c := b.canon[p.ID]; c != p.ID {
			members[c] = append(members[c], p)
		}
	}
	wxids := map[string]map[string]bool{}
	for _, l := range links {
		c, ok := b.canon[l.PersonID]
		if !ok || l.Kind != personal.LinkWechat || l.Ref == "" {
			continue
		}
		if wxids[c] == nil {
			wxids[c] = map[string]bool{}
		}
		wxids[c][l.Ref] = true
	}
	for _, p := range people {
		if b.canon[p.ID] != p.ID {
			continue
		}
		others := members[p.ID]
		slices.SortFunc(others, func(x, y personal.Person) int {
			if c := y.UpdatedAt.Compare(x.UpdatedAt); c != 0 {
				return c
			}
			return cmp.Compare(x.ID, y.ID)
		})
		name := foldName(p, others)
		aliases := foldAliases(p, others, name)
		info := &person{ID: p.ID, Name: name, Aliases: aliases, Label: name, Me: p.IsMe, Hidden: p.Hidden}
		if len(aliases) > 0 {
			info.Label = aliases[0]
		}
		for _, m := range others {
			info.Me = info.Me || m.IsMe
		}
		for wxid := range wxids[p.ID] {
			info.Wxids = append(info.Wxids, wxid)
		}
		sort.Strings(info.Wxids)
		b.byID[p.ID] = info
	}
	return b
}

// canonPeople maps every person to the end of its merged_into chain, as
// faces.canonPeople does (a cycle ends at its smallest id).
func canonPeople(people []personal.Person) map[string]string {
	into := make(map[string]string, len(people))
	for _, p := range people {
		into[p.ID] = p.MergedInto
	}
	canon := make(map[string]string, len(people))
	for _, p := range people {
		path := []string{p.ID}
		at := map[string]int{p.ID: 0}
		cur := p.ID
		for {
			next := into[cur]
			if _, exists := into[next]; next == "" || !exists {
				break
			}
			if i, seen := at[next]; seen {
				cur = path[i]
				for _, id := range path[i:] {
					cur = min(cur, id)
				}
				break
			}
			at[next] = len(path)
			path = append(path, next)
			cur = next
		}
		canon[p.ID] = cur
	}
	return canon
}

// foldName is a canonical person's effective name: its own, else the first
// named member's (faces.foldName).
func foldName(c personal.Person, others []personal.Person) string {
	if n := strings.TrimSpace(c.Name); n != "" {
		return n
	}
	for _, m := range others {
		if n := strings.TrimSpace(m.Name); n != "" {
			return n
		}
	}
	return ""
}

// foldAliases is a canonical person's effective 称呼: its own, then each
// member's name (unless it is the effective name) and 称呼; trimmed, empties
// dropped, de-duplicated ignoring case, in that order (faces.foldAliases).
func foldAliases(c personal.Person, others []personal.Person, name string) []string {
	out := []string{}
	add := func(a string) {
		a = strings.TrimSpace(a)
		if a == "" {
			return
		}
		for _, have := range out {
			if strings.EqualFold(have, a) {
				return
			}
		}
		out = append(out, a)
	}
	for _, a := range c.Aliases {
		add(a)
	}
	for _, m := range others {
		if n := strings.TrimSpace(m.Name); n != "" && !strings.EqualFold(n, name) {
			add(n)
		}
		for _, a := range m.Aliases {
			add(a)
		}
	}
	return out
}

// countPeople ranks the listed people of rows (day, people.id) by distinct
// days, then label: a merged member counts as its canonical person.
func countPeople(b *peopleBook, rows [][2]string) []NameCount {
	days := map[string]map[string]bool{}
	for _, r := range rows {
		id := b.canonical(r[1])
		if b.label(id) == "" {
			continue
		}
		if days[id] == nil {
			days[id] = map[string]bool{}
		}
		days[id][r[0]] = true
	}
	var out []NameCount
	for id, set := range days {
		out = append(out, NameCount{Name: b.label(id), Count: len(set)})
	}
	sortCounts(out)
	return out
}

// sortCounts orders by count desc, then name.
func sortCounts(list []NameCount) {
	slices.SortFunc(list, func(a, b NameCount) int {
		if a.Count != b.Count {
			return cmp.Compare(b.Count, a.Count)
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// queryWechat is WeChat as the queries see it now (WechatState{} when off).
func (s *Service) queryWechat() WechatState {
	if s.c.Wechat == nil {
		return WechatState{}
	}
	return s.c.Wechat()
}

// chatNames names chat ids (D12, contract §7.2): chats.display_name, else
// the contact's remark, else nick, else the id; filehelper is always
// fileHelperName. Without a WeChat store every chat is named by its id.
func (s *Service) chatNames(ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	var named, contacts map[string]string
	if st := s.queryWechat().Store; st != nil && len(ids) > 0 {
		var err error
		if named, err = st.ChatNames(ids); err != nil {
			return nil, err
		}
		var rest []string
		for _, id := range ids {
			if named[id] == "" {
				rest = append(rest, id)
			}
		}
		if contacts, err = st.ContactNames(rest); err != nil {
			return nil, err
		}
	}
	for _, id := range ids {
		switch {
		case id == wechat.FileHelper:
			out[id] = fileHelperName
		case named[id] != "":
			out[id] = named[id]
		case contacts[id] != "":
			out[id] = contacts[id]
		default:
			out[id] = id
		}
	}
	return out, nil
}

// placeIndex is the named positions (D12), read again after placeCacheTTL.
// A failed read logs and keeps the last good index (none at first), so a
// place name is missing for a while rather than the whole answer.
func (s *Service) placeIndex() map[string]library.Place {
	if s.c.Places == nil {
		return map[string]library.Place{}
	}
	now := time.Now()
	if s.c.Now != nil {
		now = s.c.Now()
	}
	c := &s.q
	c.mu.Lock()
	if c.places != nil && !now.Before(c.placesAt) && now.Sub(c.placesAt) < placeCacheTTL {
		p := c.places
		c.mu.Unlock()
		return p
	}
	last := c.places
	c.mu.Unlock()
	p, err := s.c.Places.PlaceIndex()
	if err != nil {
		log.Printf("timeline: places: %v", err)
		if last == nil {
			return map[string]library.Place{}
		}
		return last
	}
	if p == nil {
		p = map[string]library.Place{}
	}
	c.mu.Lock()
	c.places, c.placesAt = p, now
	c.mu.Unlock()
	return p
}

// homeCountry is the owner's country as the last rehome found it (meta
// home_country, "" while unknown); place labels leave it out.
func (s *Service) homeCountry() (string, error) {
	return s.c.Index.Meta(MetaHomeCountry)
}

// topPlace is the named place among spots with the most photos (ties: the
// smaller key): a day's "top cell" (contract §6.7.9 TripDay.City, DayRow.City).
func topPlace(spots []spotTally, places map[string]library.Place) (library.Place, bool) {
	var best spotTally
	found := false
	for _, sp := range spots {
		if _, ok := places[sp.key]; !ok {
			continue
		}
		if !found || sp.photos > best.photos || (sp.photos == best.photos && sp.key < best.key) {
			best, found = sp, true
		}
	}
	return places[best.key], found
}
