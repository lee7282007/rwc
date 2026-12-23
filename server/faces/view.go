package faces

import (
	"cmp"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
)

// viewTTL bounds how stale the people view may get from index writes alone
// (backfill saves, re-clusters). A people change rebuilds it at once.
const viewTTL = 30 * time.Second

// selfieAlbums are the phone albums whose photos count as selfies for "me".
var selfieAlbums = []string{"Selfies", "自拍"}

// viewCache holds the people view (contract §6.10.3) and serialises writes.
type viewCache struct {
	mu   sync.Mutex
	v    *peopleView
	gen  int64     // Users.PeopleGen() when v was built
	at   time.Time // when v was built
	now  func() time.Time
	edit sync.Mutex // one people write at a time: read the view, change, re-map
}

// clock is the time writes stamp and the TTL measures; tests replace now.
func (c *viewCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// drop forgets the view, so the next read rebuilds it.
func (c *viewCache) drop() {
	c.mu.Lock()
	c.v = nil
	c.mu.Unlock()
}

// viewFace is a face of a library photo with its identity resolved.
type viewFace struct {
	IdentFace
	key   string // "p-<canonical id>" | "g-<n>" | "" (no identity)
	photo *model.Photo
}

// identity is one person or unnamed group as the people pages and tools see it.
type identity struct {
	key      string
	person   *personal.Person  // the canonical person row; nil for an unnamed group
	others   []personal.Person // rows merged into it, updated_at desc then id asc
	group    int64             // its group number, else its biggest cluster's; 0 when it has none
	name     string            // effective (folded) values, §6.10.3
	aliases  []string
	me       bool
	hidden   bool
	named    bool // effective name, aliases or me
	links    []personal.PersonLink
	clusters []GroupRow     // clusters mapped to it, most core faces first, then group asc
	faces    []*viewFace    // newest photo first, then face id asc
	photos   []*model.Photo // distinct, newest first (time desc, id desc)
	support  int            // distinct moments
	coMe     int            // moments shared with the me identity
	cover    *viewFace
	visible  bool
}

// peopleView is everything the people reads need, built in one pass.
type peopleView struct {
	params    grouping.Params
	clustered bool
	home      *time.Location
	photos    map[string]*model.Photo
	moment    map[string]string // photo → burst representative, else itself
	faces     map[int64]*viewFace
	byPhoto   map[string][]*viewFace // face id asc
	people    map[string]personal.Person
	canon     map[string]string
	linksOf   map[string][]personal.PersonLink // person id → its own link rows
	prefs     map[string]string
	groupKey  map[int64]string // group number → key of the identity its cluster maps to
	redirects map[int64]int64
	idents    []*identity // by key
	byKey     map[string]*identity
	me        *identity // effective me, hidden or not; nil when none
	front     map[string]bool
	selfie    map[string]string
	spot      map[string]string
	city      map[string]string
}

// currentView returns the cached people view, rebuilding it when the people data
// changed (Users.PeopleGen), when it was dropped, or after viewTTL.
func (s *Service) currentView() (*peopleView, error) {
	c := &s.views
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	gen := int64(0)
	if s.c.Users != nil {
		gen = s.c.Users.PeopleGen()
	}
	if c.v != nil && c.gen == gen && !now.Before(c.at) && now.Sub(c.at) < viewTTL {
		return c.v, nil
	}
	v, err := s.buildView()
	if err != nil {
		return nil, err
	}
	c.v, c.gen, c.at = v, gen, now
	return v, nil
}

// viewCounts is Status's People (visible identities) and Named (named
// persons), hidden excluded; ok is false without a people store.
func (s *Service) viewCounts() (people, named int, ok bool) {
	if s.c.Users == nil {
		return 0, 0, false
	}
	v, err := s.currentView()
	if err != nil {
		log.Printf("faces: status: %v", err)
		return 0, 0, false
	}
	for _, id := range v.idents {
		if id.hidden || !id.visible {
			continue
		}
		people++
		if id.named {
			named++
		}
	}
	return people, named, true
}

func (s *Service) peopleHome() *time.Location {
	if s.c.Home != nil {
		if loc := s.c.Home(); loc != nil {
			return loc
		}
	}
	return time.UTC
}

// buildView reads the library, the face index and the owner's people data
// and folds them into identities (contract §6.10.3).
func (s *Service) buildView() (*peopleView, error) {
	params, ok := grouping.ParamsFor(s.c.Info.Model)
	if !ok {
		params = grouping.ParamsAuraFaceV1
	}
	v := &peopleView{
		params:   params,
		home:     s.peopleHome(),
		photos:   map[string]*model.Photo{},
		moment:   map[string]string{},
		faces:    map[int64]*viewFace{},
		byPhoto:  map[string][]*viewFace{},
		people:   map[string]personal.Person{},
		linksOf:  map[string][]personal.PersonLink{},
		prefs:    map[string]string{},
		groupKey: map[int64]string{},
		byKey:    map[string]*identity{},
		spot:     map[string]string{},
		city:     map[string]string{},
	}
	photos, err := s.c.Library.LibraryPhotos()
	if err != nil {
		return nil, err
	}
	reps, err := s.c.Library.BurstReps()
	if err != nil {
		return nil, err
	}
	for _, p := range photos {
		v.photos[p.ID] = p
		v.moment[p.ID] = p.ID
		if rep, ok := reps[p.ID]; ok && rep != "" {
			v.moment[p.ID] = rep
		}
	}
	if v.selfie, err = s.c.Library.SmartAlbumPhotoIDs(selfieAlbums); err != nil {
		return nil, err
	}
	stored, err := s.c.Index.IdentFaces()
	if err != nil {
		return nil, err
	}
	groups, err := s.c.Index.Groups()
	if err != nil {
		return nil, err
	}
	if v.redirects, err = s.c.Index.Redirects(); err != nil {
		return nil, err
	}
	if v.front, err = s.c.Index.FrontCamera(); err != nil {
		return nil, err
	}
	clusteredAt, err := s.c.Index.Meta("clustered_at")
	if err != nil {
		return nil, err
	}
	v.clustered = clusteredAt != "" && clusteredAt != "0"
	var people []personal.Person
	if s.c.Users != nil {
		if people, err = s.c.Users.People(s.c.Owner); err != nil {
			return nil, err
		}
		links, err := s.c.Users.PeopleLinks(s.c.Owner)
		if err != nil {
			return nil, err
		}
		for _, l := range links {
			v.linksOf[l.PersonID] = append(v.linksOf[l.PersonID], l)
		}
		if v.prefs, err = s.c.Users.PeoplePrefs(s.c.Owner); err != nil {
			return nil, err
		}
	}
	if s.c.Places != nil {
		if v.spot, v.city, err = s.c.Places.PlaceLabels(photos); err != nil {
			return nil, err
		}
	}
	for _, p := range people {
		v.people[p.ID] = p
	}
	v.canon = canonPeople(people)

	for _, f := range stored {
		p := v.photos[f.PhotoID]
		if p == nil {
			continue
		}
		vf := &viewFace{IdentFace: f, key: v.canonKey(f.Ident), photo: p}
		v.faces[f.FaceID] = vf
		v.byPhoto[f.PhotoID] = append(v.byPhoto[f.PhotoID], vf)
	}
	for _, list := range v.byPhoto {
		slices.SortFunc(list, func(a, b *viewFace) int { return cmp.Compare(a.FaceID, b.FaceID) })
	}

	// Identities: every key a face carries, plus every canonical person
	// with an effective name, 称呼 or "me" (0 photos allowed).
	ensure := func(key string) *identity {
		id := v.byKey[key]
		if id == nil {
			id = &identity{key: key}
			v.byKey[key] = id
		}
		return id
	}
	for _, f := range v.faces {
		if f.key != "" {
			id := ensure(f.key)
			id.faces = append(id.faces, f)
		}
	}
	members := map[string][]personal.Person{}
	for _, p := range people {
		if c := v.canon[p.ID]; c != p.ID {
			members[c] = append(members[c], p)
		}
	}
	for _, p := range people {
		if v.canon[p.ID] != p.ID {
			continue
		}
		others := members[p.ID]
		slices.SortFunc(others, func(a, b personal.Person) int {
			if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		name := foldName(p, others)
		aliases := foldAliases(p, others, name)
		me := p.IsMe
		for _, m := range others {
			me = me || m.IsMe
		}
		key := grouping.PersonKey(p.ID)
		if v.byKey[key] == nil && name == "" && len(aliases) == 0 && !me {
			continue
		}
		row := p
		id := ensure(key)
		id.person, id.others = &row, others
		id.name, id.aliases, id.me, id.hidden = name, aliases, me, p.Hidden
		id.named = name != "" || len(aliases) > 0 || me
		id.links = v.foldLinks(p, others)
	}

	// Clusters → identity keys, then each identity's clusters.
	keysIn := map[int64]map[string]int{} // cluster → key → faces carrying it
	for _, f := range v.faces {
		if f.ClusterID != 0 && f.key != "" {
			if keysIn[f.ClusterID] == nil {
				keysIn[f.ClusterID] = map[string]int{}
			}
			keysIn[f.ClusterID][f.key]++
		}
	}
	for _, g := range groups {
		key := v.clusterKey(g, keysIn[g.ClusterID])
		v.groupKey[g.GroupID] = key
		if id := v.byKey[key]; id != nil {
			id.clusters = append(id.clusters, g)
		}
	}
	for _, id := range v.byKey {
		v.idents = append(v.idents, id)
	}
	slices.SortFunc(v.idents, func(a, b *identity) int { return strings.Compare(a.key, b.key) })
	for _, id := range v.idents {
		v.fill(id)
		if id.me && (v.me == nil || id.key < v.me.key) {
			v.me = id
		}
	}
	if v.me != nil {
		mine := v.moments(v.me)
		for _, id := range v.idents {
			if id == v.me {
				continue
			}
			for m := range v.moments(id) {
				if mine[m] {
					id.coMe++
				}
			}
		}
	}
	return v, nil
}

// canonKey is a stored ident as an identity key: a person ident through
// merged_into to its canonical person ("" when the person no longer exists),
// a group ident as it is.
func (v *peopleView) canonKey(ident string) string {
	pid, _, ok := grouping.ParseKey(ident)
	if !ok {
		return ""
	}
	if pid == "" {
		return ident
	}
	c, ok := v.canon[pid]
	if !ok {
		return ""
	}
	return grouping.PersonKey(c)
}

// clusterKey is the identity a cluster maps to: its person (canonical) when
// it has one; else the key most of its faces carry (count: key → faces of
// the cluster carrying it), which covers a cluster whose faces are all
// pinned to one person; else its group.
func (v *peopleView) clusterKey(g GroupRow, count map[string]int) string {
	if g.PersonID != "" {
		if c, ok := v.canon[g.PersonID]; ok {
			return grouping.PersonKey(c)
		}
	}
	own := grouping.GroupKey(g.GroupID)
	best, n := own, count[own]
	for key, c := range count {
		if c > n || (c == n && best != own && key < best) {
			best, n = key, c
		}
	}
	return best
}

// fill sorts an identity's faces and photos and works out its support,
// group number, cover and visibility.
func (v *peopleView) fill(id *identity) {
	slices.SortFunc(id.faces, func(a, b *viewFace) int {
		if c := newerFirst(a.photo, b.photo); c != 0 {
			return c
		}
		return cmp.Compare(a.FaceID, b.FaceID)
	})
	seen := map[string]bool{}
	for _, f := range id.faces {
		if !seen[f.PhotoID] {
			seen[f.PhotoID] = true
			id.photos = append(id.photos, f.photo)
		}
	}
	id.support = len(v.moments(id))
	slices.SortFunc(id.clusters, func(a, b GroupRow) int {
		if a.Core != b.Core {
			return cmp.Compare(b.Core, a.Core)
		}
		return cmp.Compare(a.GroupID, b.GroupID)
	})
	if _, n, _ := grouping.ParseKey(id.key); n > 0 {
		id.group = n
	} else if len(id.clusters) > 0 {
		id.group = id.clusters[0].GroupID
	}
	if len(id.clusters) > 0 {
		if f := v.faces[id.clusters[0].Cover]; f != nil && f.key == id.key {
			id.cover = f
		}
	}
	if id.cover == nil {
		for _, f := range id.faces {
			if id.cover == nil || f.Quality*f.WidthPx > id.cover.Quality*id.cover.WidthPx {
				id.cover = f
			}
		}
	}
	id.visible = id.named || id.support >= v.params.MinSupport
}

// moments is the set of distinct moments (burst representative or photo) of id.
func (v *peopleView) moments(id *identity) map[string]bool {
	out := map[string]bool{}
	for _, f := range id.faces {
		out[v.moment[f.PhotoID]] = true
	}
	return out
}

// newerFirst orders photos newest first, then by id descending (the timeline order).
func newerFirst(a, b *model.Photo) int {
	if c := photoTime(b).Compare(photoTime(a)); c != 0 {
		return c
	}
	return strings.Compare(b.ID, a.ID)
}

// foldName is a canonical person's effective name: its own, else the first
// named member's.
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
// dropped, de-duplicated ignoring case, in that order.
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

// foldLinks is the union of the members' contact links, one per kind and
// ref, oldest first.
func (v *peopleView) foldLinks(c personal.Person, others []personal.Person) []personal.PersonLink {
	var all []personal.PersonLink
	all = append(all, v.linksOf[c.ID]...)
	for _, m := range others {
		all = append(all, v.linksOf[m.ID]...)
	}
	slices.SortStableFunc(all, func(a, b personal.PersonLink) int { return a.CreatedAt.Compare(b.CreatedAt) })
	seen := map[string]bool{}
	out := []personal.PersonLink{}
	for _, l := range all {
		if k := l.Kind + "\x00" + l.Ref; !seen[k] {
			seen[k] = true
			out = append(out, l)
		}
	}
	return out
}

// lookup finds the identity a key names, hidden or not: a person key through
// merged_into, a group key through redirects and on to the person its
// cluster now maps to.
func (v *peopleView) lookup(key string) (*identity, bool) {
	pid, group, ok := grouping.ParseKey(key)
	if !ok {
		return nil, false
	}
	if pid == "" {
		return v.groupIdentity(group)
	}
	c, ok := v.canon[pid]
	if !ok {
		return nil, false
	}
	id := v.byKey[grouping.PersonKey(c)]
	return id, id != nil
}

// groupIdentity is the identity of group n, following redirects of retired groups.
func (v *peopleView) groupIdentity(n int64) (*identity, bool) {
	for i := 0; i < 32; i++ {
		if _, live := v.groupKey[n]; live {
			break
		}
		next, ok := v.redirects[n]
		if !ok || next == n {
			break
		}
		n = next
	}
	if key, ok := v.groupKey[n]; ok {
		if id := v.byKey[key]; id != nil {
			return id, true
		}
	}
	id := v.byKey[grouping.GroupKey(n)]
	return id, id != nil
}

// label is how an identity is named in answers (PersonSummary.Label rules).
func (id *identity) label() string {
	switch {
	case id.name != "":
		return id.name
	case id.me:
		return "我"
	case !id.named && id.group > 0:
		return "未命名 #" + strconv.FormatInt(id.group, 10)
	}
	return "未命名"
}

// summaryLabel is how op summaries name an identity (contract §9.4): the
// effective name, else 未命名 #n, else 未命名.
func summaryLabel(name string, group int64) string {
	switch {
	case name != "":
		return name
	case group > 0:
		return "未命名 #" + strconv.FormatInt(group, 10)
	}
	return "未命名"
}

// sortPeople orders the people list: me, then named persons by photos (most
// first) and name, then unnamed identities by support + 3·co_me, then group.
func sortPeople(ids []*identity) {
	rank := func(id *identity) int {
		switch {
		case id.me:
			return 0
		case id.named:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(ids, func(a, b *identity) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		if rank(a) == 1 {
			if c := cmp.Compare(len(b.photos), len(a.photos)); c != 0 {
				return c
			}
			if c := strings.Compare(a.name, b.name); c != 0 {
				return c
			}
		}
		if rank(a) == 2 {
			if c := cmp.Compare(b.support+3*b.coMe, a.support+3*a.coMe); c != 0 {
				return c
			}
			if c := cmp.Compare(a.group, b.group); c != 0 {
				return c
			}
		}
		return strings.Compare(a.key, b.key)
	})
}

// FaceRef is one face as the desktop sees and sends it.
type FaceRef struct {
	FaceID    int64      `json:"face_id"`
	PhotoID   string     `json:"photo_id"`
	Box       [4]float64 `json:"box"`                 // x, y, w, h rounded to 4 decimals on output
	Confirmed bool       `json:"confirmed,omitempty"` // how == 'pin'
}

// PersonCardJSON is one person or unnamed group on the desktop 人物 page.
type PersonCardJSON struct {
	Key        string     `json:"key"`
	Name       string     `json:"name"`
	Aliases    []string   `json:"aliases"`
	IsMe       bool       `json:"is_me"`
	Hidden     bool       `json:"hidden"`
	Named      bool       `json:"named"`
	PhotoCount int        `json:"photo_count"`
	FaceCount  int        `json:"face_count"`
	CoMe       int        `json:"co_me"`
	Cover      *FaceRef   `json:"cover"`
	LastAt     *time.Time `json:"last_at"` // RFC 3339 UTC
}

// card is an identity as the desktop shows it.
func (v *peopleView) card(id *identity) PersonCardJSON {
	c := PersonCardJSON{
		Key:        id.key,
		Name:       id.name,
		Aliases:    append([]string{}, id.aliases...),
		IsMe:       id.me,
		Hidden:     id.hidden,
		Named:      id.named,
		PhotoCount: len(id.photos),
		FaceCount:  len(id.faces),
		CoMe:       id.coMe,
	}
	if id.cover != nil {
		ref := faceRef(id.cover)
		c.Cover = &ref
	}
	if len(id.photos) > 0 {
		at := photoTime(id.photos[0]).UTC()
		c.LastAt = &at
	}
	return c
}

// faceRef is a face as the desktop gets it: the box rounded to 4 decimals.
func faceRef(f *viewFace) FaceRef {
	r := func(x float64) float64 { return math.Round(x*1e4) / 1e4 }
	return FaceRef{
		FaceID:    f.FaceID,
		PhotoID:   f.PhotoID,
		Box:       [4]float64{r(f.Box.X), r(f.Box.Y), r(f.Box.W), r(f.Box.H)},
		Confirmed: f.How == "pin",
	}
}
