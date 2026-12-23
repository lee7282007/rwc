package faces

import (
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
)

// Update changes a person's fields; nil fields stay as they are. Aliases is
// the whole 称呼 list the person shows, merged members' included (§6.10.4).
type Update struct {
	Name    *string
	Aliases *[]string
	Hidden  *bool
	IsMe    *bool
}

const (
	anchorTop      = 12  // anchor labels kept per person
	anchorIoU      = 0.6 // a label this close to a face is on that face
	faceRefIoU     = 0.5 // a FaceRef whose id is gone matches a face this close
	maxNameRunes   = 40
	maxAliases     = 8
	maxAliasRunes  = 20
	undonePrefix   = "已撤销："
	meNoSummary    = "回答“这是你吗？”：不是"
	prefMeAnswered = "answered"
	prefMeDeclined = "declined"
)

// errNoPeopleStore: a write on a service built without a people store.
var errNoPeopleStore = errors.New("faces: no people store")

// peopleEdit is one write being planned on a fresh view.
type peopleEdit struct {
	v      *peopleView
	labels []personal.PeopleLabel // the owner's labels before this write
	change personal.PeopleChange
	rows   map[string]int    // person id → its row in change.Upsert
	sides  map[string]int    // person id → its row in change.Side
	made   map[string]string // identity key → person materialised for it
	label  string            // WriteResult.Label
}

// edit runs one write (contract §6.10.4): owner check, a fresh view, plan,
// apply as one change, then re-map, touch and drop the view. plan returns
// the canonical person id of the result ("" for none).
func (s *Service) edit(owner string, plan func(e *peopleEdit) (string, error)) (WriteResult, error) {
	if owner != s.c.Owner {
		return WriteResult{}, ErrOtherAccount
	}
	if s.c.Users == nil {
		return WriteResult{}, errNoPeopleStore
	}
	s.views.edit.Lock()
	defer s.views.edit.Unlock()
	s.views.drop()
	v, err := s.currentView()
	if err != nil {
		return WriteResult{}, err
	}
	labels, err := s.c.Users.PeopleLabels(owner)
	if err != nil {
		return WriteResult{}, err
	}
	e := &peopleEdit{v: v, labels: labels, rows: map[string]int{}, sides: map[string]int{}, made: map[string]string{}}
	pid, err := plan(e)
	if err != nil {
		return WriteResult{}, err
	}
	if _, err := s.c.Users.ApplyPeopleChange(owner, s.views.clock(), e.change); err != nil {
		return WriteResult{}, storeRefusal(err)
	}
	s.afterPeopleChange()
	res := WriteResult{Summary: e.change.Summary, Label: e.label}
	if pid != "" {
		res.Key = grouping.PersonKey(pid)
	}
	return res, nil
}

// afterPeopleChange re-maps faces to the changed people at once, asks for a
// re-cluster later, and drops the view.
func (s *Service) afterPeopleChange() {
	if g := s.c.Grouper; g != nil {
		if err := g.Remap(); err != nil {
			log.Printf("faces: people re-map: %v", err)
		}
		g.Touch()
	}
	s.views.drop()
}

// storeRefusal maps the people store's refusals to the service's.
func storeRefusal(err error) error {
	switch {
	case errors.Is(err, personal.ErrMergeCycle):
		return ErrMergeCycle
	case errors.Is(err, personal.ErrUnknownPerson):
		return ErrNotFound
	case errors.Is(err, personal.ErrBadLabel):
		return ErrBadBox
	}
	return err
}

// row is person pid's row in this change, a copy of its stored row on first use.
func (e *peopleEdit) row(pid string) *personal.Person {
	i, ok := e.rows[pid]
	if !ok {
		p := e.v.people[pid]
		p.Aliases = append([]string{}, p.Aliases...)
		e.change.Upsert = append(e.change.Upsert, p)
		i = len(e.change.Upsert) - 1
		e.rows[pid] = i
	}
	return &e.change.Upsert[i]
}

// find is the identity key names in this write's view (contract §6.10.4
// rule 2). Before the first full grouping no group exists yet, so a group
// key that names nothing is ErrNotReady, not ErrNotFound.
func (e *peopleEdit) find(key string) (*identity, error) {
	if id, ok := e.v.lookup(key); ok {
		return id, nil
	}
	if _, group, ok := grouping.ParseKey(key); ok && group != 0 && !e.v.clustered {
		return nil, ErrNotReady
	}
	return nil, ErrNotFound
}

// side is member pid's row in this change's Side list, a copy of its stored
// row on first use: a row changed only as a side effect (its 称呼 or 我
// cleared), whose updated_at stays, so the fold's member order and with it
// the effective name (§6.10.3) do not move.
func (e *peopleEdit) side(pid string) *personal.Person {
	i, ok := e.sides[pid]
	if !ok {
		p := e.v.people[pid]
		p.Aliases = append([]string{}, p.Aliases...)
		e.change.Side = append(e.change.Side, p)
		i = len(e.change.Side) - 1
		e.sides[pid] = i
	}
	return &e.change.Side[i]
}

// personID is the canonical person of id. An unnamed group is materialised:
// a new person, with anchors on the group's exemplars (except skip).
func (e *peopleEdit) personID(id *identity, skip map[int64]bool) string {
	if id.person != nil {
		return id.person.ID
	}
	if pid, ok := e.made[id.key]; ok {
		return pid
	}
	pid := uuid.NewString()
	e.change.Upsert = append(e.change.Upsert, personal.Person{ID: pid, Aliases: []string{}})
	e.rows[pid] = len(e.change.Upsert) - 1
	e.made[id.key] = pid
	e.anchors(id, pid, skip)
	return pid
}

// newPerson adds a person with no name to the change (a split's target).
func (e *peopleEdit) newPerson() string {
	pid := uuid.NewString()
	e.change.Upsert = append(e.change.Upsert, personal.Person{ID: pid, Aliases: []string{}})
	e.rows[pid] = len(e.change.Upsert) - 1
	return pid
}

// canonOf is a person's canonical id; a person new in this change is its own.
func (e *peopleEdit) canonOf(pid string) string {
	if c, ok := e.v.canon[pid]; ok {
		return c
	}
	return pid
}

// anchors tops pid's anchor labels up to anchorTop from the exemplars of id's
// clusters, taken round-robin (biggest cluster first). A face is skipped when
// it is in skip, no longer id's, or already carries an is or is_not label for
// this person. Each anchor carries the face's stored (clamped) box.
func (e *peopleEdit) anchors(id *identity, pid string, skip map[int64]bool) {
	have := 0
	for _, list := range [][]personal.PeopleLabel{e.labels, e.change.Labels} {
		for _, l := range list {
			if l.Source == personal.SourceAnchor && l.Verdict == personal.LabelIs && l.PersonID == pid {
				have++
			}
		}
	}
	need := anchorTop - have
	for round := 0; need > 0; round++ {
		more := false
		for _, c := range id.clusters {
			if round >= len(c.Exemplars) {
				continue
			}
			more = true
			f := e.v.faces[c.Exemplars[round]]
			if need == 0 || f == nil || f.key != id.key || skip[f.FaceID] || e.marked(f, pid) {
				continue
			}
			e.change.Labels = append(e.change.Labels, faceLabel(f, personal.LabelIs, pid, personal.SourceAnchor))
			need--
		}
		if !more {
			break
		}
	}
}

// marked reports whether f already has an is or is_not label for pid's
// canonical person.
func (e *peopleEdit) marked(f *viewFace, pid string) bool {
	want := e.canonOf(pid)
	for _, list := range [][]personal.PeopleLabel{e.labels, e.change.Labels} {
		for _, l := range list {
			if l.PhotoID != f.PhotoID || l.Verdict == personal.LabelNotFace || e.canonOf(l.PersonID) != want {
				continue
			}
			if grouping.IoU(grouping.Box{X: l.X, Y: l.Y, W: l.W, H: l.H}, f.Box) >= anchorIoU {
				return true
			}
		}
	}
	return false
}

// faceLabel is a label on f with f's stored box.
func faceLabel(f *viewFace, verdict, pid, source string) personal.PeopleLabel {
	return personal.PeopleLabel{PhotoID: f.PhotoID, X: f.Box.X, Y: f.Box.Y, W: f.Box.W, H: f.Box.H, Verdict: verdict, PersonID: pid, Source: source}
}

// validName trims a name and checks it has 1–40 characters.
func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxNameRunes {
		return "", ErrBadName
	}
	return name, nil
}

// aliasList trims a 称呼 list and drops empties and repeats (ignoring
// case). An entry longer than a name can be is refused at once; the limits
// for a person's own 称呼 (validAliases) apply once the list is split up
// (ownAliases), since the list may hold merged members' names and 称呼.
func aliasList(in []string) ([]string, error) {
	out := []string{}
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" || slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, a) }) {
			continue
		}
		if utf8.RuneCountInString(a) > maxNameRunes {
			return nil, ErrBadAliases
		}
		out = append(out, a)
	}
	return out, nil
}

// validAliases checks a person's own 称呼: at most 8, of at most 20 characters each.
func validAliases(own []string) error {
	if len(own) > maxAliases {
		return ErrBadAliases
	}
	for _, a := range own {
		if utf8.RuneCountInString(a) > maxAliasRunes {
			return ErrBadAliases
		}
	}
	return nil
}

// hasAlias reports whether list holds a, ignoring case and spaces around.
func hasAlias(list []string, a string) bool {
	return slices.ContainsFunc(list, func(have string) bool { return strings.EqualFold(strings.TrimSpace(have), a) })
}

// ownAliases splits list, the whole 称呼 list an identity is to show, over
// its rows (contract §6.10.4, Update Aliases): c is the canonical row as this
// write leaves its name, others its merged members. A member keeps those of
// its own 称呼 still in list; kept has a member only when it loses one. c's
// own 称呼 are the rest: what it had and list keeps, and each new entry,
// except a member's name or 称呼, or the effective name, which fold in at
// read time (§6.10.3). So 分开 gives each member back its own, and the fold
// shows list again.
func ownAliases(c personal.Person, others []personal.Person, list []string) (own []string, kept map[string][]string) {
	kept = map[string][]string{}
	for _, m := range others {
		var keep []string
		for _, a := range m.Aliases {
			if hasAlias(list, strings.TrimSpace(a)) {
				keep = append(keep, a)
			}
		}
		if len(keep) != len(m.Aliases) {
			kept[m.ID] = append([]string{}, keep...)
		}
	}
	name := foldName(c, others)
	own = []string{}
	for _, a := range list {
		folds := strings.EqualFold(a, name) || slices.ContainsFunc(others, func(m personal.Person) bool {
			return strings.EqualFold(strings.TrimSpace(m.Name), a) || hasAlias(m.Aliases, a)
		})
		if hasAlias(c.Aliases, a) || !folds {
			own = append(own, a)
		}
	}
	return own, kept
}

// Update changes a person's name, 称呼, "me" or hidden state; an unnamed
// group becomes a person first. Summaries join in the order name, 称呼, me,
// hidden (contract §9.4).
func (s *Service) Update(owner, key string, u Update) (WriteResult, error) {
	return s.update(owner, key, u, false, "")
}

// Rename is Update{Name} for the AI: a hidden identity is not found.
func (s *Service) Rename(owner, key, name string) (WriteResult, error) {
	return s.update(owner, key, Update{Name: &name}, true, "")
}

// SetAliases is Update{Aliases} for the AI: a hidden identity is not found.
func (s *Service) SetAliases(owner, key string, aliases []string) (WriteResult, error) {
	return s.update(owner, key, Update{Aliases: &aliases}, true, "")
}

func (s *Service) update(owner, key string, u Update, forAI bool, mePref string) (WriteResult, error) {
	if owner != s.c.Owner {
		return WriteResult{}, ErrOtherAccount
	}
	var name string
	var aliases []string
	var err error
	if u.Name != nil {
		if name, err = validName(*u.Name); err != nil {
			return WriteResult{}, err
		}
	}
	if u.Aliases != nil {
		if aliases, err = aliasList(*u.Aliases); err != nil {
			return WriteResult{}, err
		}
	}
	if u.Name == nil && u.Aliases == nil && u.IsMe == nil && u.Hidden == nil {
		return WriteResult{}, ErrBadName
	}
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		id, err := e.find(key)
		if err != nil {
			return "", err
		}
		if forAI && id.hidden {
			return "", ErrNotFound
		}
		pid := e.personID(id, nil)
		e.anchors(id, pid, nil)
		// c points into e.change.Upsert: nothing below may add an Upsert
		// row (e.row of another person, personID, newPerson), or c would
		// edit a stale copy. Members' rows go through e.side.
		c := e.row(pid)
		var parts []string
		if u.Name != nil {
			if id.name == "" {
				parts = append(parts, "起名："+name)
			} else {
				parts = append(parts, "改名："+id.name+" → "+name)
			}
			// Without a name of its own C shows a member's (§6.10.3). That
			// name sent back as it is stays the member's: written on C, it
			// would stay on both after 分开.
			if strings.TrimSpace(c.Name) != "" || name != id.name {
				c.Name = name
			}
			e.change.Kind = "name"
		}
		label := summaryLabel(foldName(*c, id.others), id.group)
		if u.Aliases != nil {
			own, kept := ownAliases(*c, id.others, aliases)
			if err := validAliases(own); err != nil {
				return "", err
			}
			c.Aliases = own
			for _, m := range id.others {
				if keep, ok := kept[m.ID]; ok {
					e.side(m.ID).Aliases = keep
				}
			}
			parts = append(parts, "改称呼："+label)
			if e.change.Kind == "" {
				e.change.Kind = "aliases"
			}
		}
		if u.IsMe != nil {
			if *u.IsMe {
				c.IsMe = true
				parts = append(parts, "设为我："+label)
				if e.change.Kind == "" {
					e.change.Kind = "me"
				}
			} else {
				c.IsMe = false
				for _, m := range id.others {
					if m.IsMe {
						e.side(m.ID).IsMe = false
					}
				}
				parts = append(parts, "取消“我”："+label)
				if e.change.Kind == "" {
					e.change.Kind = "unme"
				}
			}
		}
		if u.Hidden != nil {
			c.Hidden = *u.Hidden
			if *u.Hidden {
				parts = append(parts, "隐藏："+label)
				if e.change.Kind == "" {
					e.change.Kind = "hide"
				}
			} else {
				parts = append(parts, "取消隐藏："+label)
				if e.change.Kind == "" {
					e.change.Kind = "unhide"
				}
			}
		}
		if mePref != "" {
			e.change.Prefs = map[string]string{personal.PrefMePrompt: mePref}
		}
		e.change.Summary = strings.Join(parts, "；")
		me := c.IsMe
		for _, m := range id.others {
			me = me || (m.IsMe && (u.IsMe == nil || *u.IsMe))
		}
		// The members' order is unchanged (their rows are Side rows), so
		// id.others is the order after the write too.
		e.label = labelAfter(foldName(*c, id.others), id, me)
		return pid, nil
	})
}

// labelAfter is an identity's PersonSummary label after a write.
func labelAfter(name string, id *identity, me bool) string {
	switch {
	case name != "":
		return name
	case me:
		return "我"
	}
	return summaryLabel("", id.group)
}

// Merge merges key's person into into's (both materialised when unnamed
// groups). Nothing is copied: reads fold the merged person in (§6.10.3).
func (s *Service) Merge(owner, key, into string) (WriteResult, error) {
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		from, err := e.find(key)
		if err != nil {
			return "", err
		}
		to, err := e.find(into)
		if err != nil {
			return "", err
		}
		if from == to {
			return "", ErrSamePerson
		}
		e.change.Kind = "merge"
		e.change.Summary = "合并：" + summaryLabel(from.name, from.group) + " → " + summaryLabel(to.name, to.group)
		fid, tid := e.personID(from, nil), e.personID(to, nil)
		e.anchors(from, fid, nil)
		e.anchors(to, tid, nil)
		e.row(fid).MergedInto = tid
		// The label afterwards: into's own name, else the first named member,
		// from (changed now) being the newest member.
		var fromRow, toRow personal.Person
		if from.person != nil {
			fromRow = *from.person
		}
		if to.person != nil {
			toRow = *to.person
		}
		rest := append(append([]personal.Person{}, from.others...), to.others...)
		sortMembers(rest)
		e.label = labelAfter(foldName(toRow, append([]personal.Person{fromRow}, rest...)), to, to.me || from.me)
		return tid, nil
	})
}

// Unmerge separates from (a person merged, directly or not, into key's
// person) again; it gets back everything that was folded in through it.
func (s *Service) Unmerge(owner, key, from string) (WriteResult, error) {
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		id, err := e.find(key)
		if err != nil {
			return "", err
		}
		fid, _, ok := grouping.ParseKey(from)
		if !ok || fid == "" {
			return "", ErrNotMerged
		}
		f, ok := e.v.people[fid]
		if !ok || id.person == nil || fid == id.person.ID || e.v.canon[fid] != id.person.ID {
			return "", ErrNotMerged
		}
		e.row(fid).MergedInto = ""
		f.MergedInto = ""
		name := foldName(f, e.v.under(fid, id.person.ID))
		e.change.Kind = "unmerge"
		e.change.Summary = "分开：" + summaryLabel(name, 0)
		e.label = summaryLabel(name, 0)
		return fid, nil
	})
}

// under lists the persons whose merged_into chain reaches fid before
// canonical, newest change first: what a split-off fid takes along.
func (v *peopleView) under(fid, canonical string) []personal.Person {
	var out []personal.Person
	for _, p := range v.people {
		if p.ID == fid || v.canon[p.ID] != canonical {
			continue
		}
		for cur, n := p.MergedInto, 0; cur != "" && cur != canonical && n < len(v.people); cur, n = v.people[cur].MergedInto, n+1 {
			if cur == fid {
				out = append(out, p)
				break
			}
		}
	}
	sortMembers(out)
	return out
}

// sortMembers orders merged persons updated_at desc, then id asc.
func sortMembers(ps []personal.Person) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && memberBefore(ps[j], ps[j-1]); j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}

func memberBefore(a, b personal.Person) bool {
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	return a.ID < b.ID
}

// RemoveFaces marks faces as not key's person (移出).
func (s *Service) RemoveFaces(owner, key string, faces []FaceRef) (WriteResult, error) {
	return s.moveFaces(owner, key, faces, false)
}

// SplitFaces moves faces to a new person (移到新人物); the result is the new person.
func (s *Service) SplitFaces(owner, key string, faces []FaceRef) (WriteResult, error) {
	return s.moveFaces(owner, key, faces, true)
}

func (s *Service) moveFaces(owner, key string, refs []FaceRef, split bool) (WriteResult, error) {
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		id, err := e.find(key)
		if err != nil {
			return "", err
		}
		picked := e.v.pick(id, refs)
		if len(picked) == 0 {
			return "", ErrNoFaces
		}
		skip := map[int64]bool{}
		for _, f := range picked {
			skip[f.FaceID] = true
		}
		label := summaryLabel(id.name, id.group)
		pid := e.personID(id, skip)
		n := strconv.Itoa(len(picked))
		if !split {
			held := e.memberIs(id)
			for _, f := range picked {
				e.change.Labels = append(e.change.Labels, faceLabel(f, personal.LabelIsNot, pid, personal.SourceUser))
				for _, m := range id.others {
					if held[f.PhotoID][m.ID] {
						e.change.Labels = append(e.change.Labels, faceLabel(f, personal.LabelIsNot, m.ID, personal.SourceUser))
					}
				}
			}
			e.change.Kind, e.change.Summary = "remove", "移出 "+n+" 张脸："+label
			e.label = id.label()
			return pid, nil
		}
		nid := e.newPerson()
		for _, f := range picked {
			e.change.Labels = append(e.change.Labels,
				faceLabel(f, personal.LabelIs, nid, personal.SourceUser),
				faceLabel(f, personal.LabelIsNot, pid, personal.SourceUser))
		}
		e.change.Kind, e.change.Summary = "split", "移到新人物："+n+" 张脸"
		e.label = "未命名"
		return nid, nil
	})
}

// memberIs is, by photo, the members merged into id's person that hold an
// is label there. Reattach resolves a face's labels by raw person id
// (§12.11): on a face whose newest is label names a member (its anchors, or
// an is from before the merge), an is_not for the canonical person alone
// leaves that is standing, and the face stays. 移出 therefore also marks the
// face not each such member; Reattach folds those into the one canonical
// is_not, and the op's undo deletes them with it.
func (e *peopleEdit) memberIs(id *identity) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	member := map[string]bool{}
	for _, m := range id.others {
		member[m.ID] = true
	}
	if len(member) == 0 {
		return out
	}
	for _, l := range e.labels {
		if l.Verdict == personal.LabelIs && member[l.PersonID] {
			if out[l.PhotoID] == nil {
				out[l.PhotoID] = map[string]bool{}
			}
			out[l.PhotoID][l.PersonID] = true
		}
	}
	return out
}

// pick resolves FaceRefs to id's current faces: by face id when it is still
// in that photo, else by the face of that photo whose box overlaps most (IoU
// ≥ 0.5). Faces not id's are dropped; each face counts once.
func (v *peopleView) pick(id *identity, refs []FaceRef) []*viewFace {
	var out []*viewFace
	seen := map[int64]bool{}
	for _, r := range refs {
		f := v.faces[r.FaceID]
		if f == nil || f.PhotoID != r.PhotoID {
			f = nil
			box := grouping.Box{X: r.Box[0], Y: r.Box[1], W: r.Box[2], H: r.Box[3]}
			best := faceRefIoU
			for _, c := range v.byPhoto[r.PhotoID] {
				if iou := grouping.IoU(box, c.Box); iou >= best {
					f, best = c, iou
				}
			}
		}
		if f == nil || f.key != id.key || seen[f.FaceID] {
			continue
		}
		seen[f.FaceID] = true
		out = append(out, f)
	}
	return out
}

// normLink checks a link's kind and normalises its ref (a phone contact id as
// plain decimal, a wxid trimmed); ok is false for a ref that cannot name a contact.
func normLink(l LinkRef) (LinkRef, bool, error) {
	switch l.Kind {
	case personal.LinkPhoneContact:
		id, err := strconv.ParseInt(strings.TrimSpace(l.Ref), 10, 64)
		if err != nil || id <= 0 {
			return l, false, nil
		}
		return LinkRef{Kind: l.Kind, Ref: strconv.FormatInt(id, 10)}, true, nil
	case personal.LinkWechat:
		ref := strings.TrimSpace(l.Ref)
		return LinkRef{Kind: l.Kind, Ref: ref}, ref != "", nil
	}
	return l, false, ErrBadLinkKind
}

// Link links key's person to a phone contact or a WeChat contact (not a
// group). A WeChat contact must not be the node's own account
// (ErrSelfAccount) nor held by another person (LinkedElsewhereError);
// linking it also clears the 不是 rows key's person and its merged members
// have for it (contract D22).
func (s *Service) Link(owner, key string, l LinkRef) (WriteResult, error) {
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		l, ok, err := normLink(l)
		if err != nil {
			return "", err
		}
		id, err := e.find(key)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrNoContact
		}
		var unreject []personal.PersonLink
		if l.Kind == personal.LinkWechat {
			if unreject, err = s.wechatLinkable(e.v, id, l.Ref); err != nil {
				return "", err
			}
		}
		name, err := s.linkable(owner, l)
		if err != nil {
			return "", err
		}
		label := summaryLabel(id.name, id.group)
		pid := e.personID(id, nil)
		e.anchors(id, pid, nil)
		e.change.Link = []personal.PersonLink{{PersonID: pid, Kind: l.Kind, Ref: l.Ref}}
		e.change.Unreject = unreject
		e.change.Kind, e.change.Summary = "link", "对上联系人："+label+" ↔ "+name
		e.label = name
		return pid, nil
	})
}

// linkable is the name of the contact l names; ErrNoContact when there is
// none (or it is a WeChat group, or WeChat is off).
func (s *Service) linkable(owner string, l LinkRef) (string, error) {
	switch l.Kind {
	case personal.LinkPhoneContact:
		id, _ := strconv.ParseInt(l.Ref, 10, 64)
		c, err := s.c.Users.GetContact(owner, id)
		if err != nil {
			return "", err
		}
		if c == nil {
			return "", ErrNoContact
		}
		return c.DisplayName, nil
	default:
		if s.c.Wechat == nil || s.c.Wechat() == nil {
			return "", ErrNoContact
		}
		c, ok, err := s.c.Wechat().ContactByID(l.Ref)
		if err != nil {
			return "", err
		}
		if !ok || c.IsGroup {
			return "", ErrNoContact
		}
		switch {
		case c.Remark != "":
			return c.Remark, nil
		case c.Nick != "":
			return c.Nick, nil
		}
		return c.WxID, nil
	}
}

// Unlink removes a contact link from whichever member of key's person holds
// it. The node's own WeChat account is never unlinked (ErrSelfAccount).
func (s *Service) Unlink(owner, key string, l LinkRef) (WriteResult, error) {
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		l, ok, err := normLink(l)
		if err != nil {
			return "", err
		}
		id, err := e.find(key)
		if err != nil {
			return "", err
		}
		if s.isSelfWechat(l) {
			return "", ErrSelfAccount
		}
		if !ok || id.person == nil {
			return "", ErrNoContact
		}
		for _, m := range append([]personal.Person{*id.person}, id.others...) {
			for _, have := range e.v.linksOf[m.ID] {
				if have.Kind == l.Kind && have.Ref == l.Ref {
					e.change.Unlink = append(e.change.Unlink, personal.PersonLink{PersonID: m.ID, Kind: l.Kind, Ref: l.Ref})
				}
			}
		}
		if len(e.change.Unlink) == 0 {
			return "", ErrNoContact
		}
		name, _, err := s.contactName(owner, l.Kind, l.Ref)
		if err != nil {
			return "", err
		}
		if name == "" {
			name = l.Ref
		}
		e.change.Kind = "unlink"
		e.change.Summary = "取消对上：" + summaryLabel(id.name, id.group) + " ↔ " + name
		e.label = name
		return id.person.ID, nil
	})
}

// Undo undoes the owner's latest live people change (a stack) and returns "已撤销：<summary>".
func (s *Service) Undo(owner string) (string, error) {
	if owner != s.c.Owner {
		return "", ErrOtherAccount
	}
	if s.c.Users == nil {
		return "", errNoPeopleStore
	}
	s.views.edit.Lock()
	defer s.views.edit.Unlock()
	op, err := s.c.Users.UndoPeopleChange(owner, s.views.clock())
	if errors.Is(err, personal.ErrNothingToUndo) {
		return "", ErrNothingToUndo
	}
	if err != nil {
		return "", err
	}
	s.afterPeopleChange()
	return undonePrefix + op.Summary, nil
}

// AnswerMePrompt records the answer to "这是你吗？": yes makes key's person
// me (one change with the answer); no only records the answer.
func (s *Service) AnswerMePrompt(owner, key string, yes bool) error {
	if yes {
		me := true
		_, err := s.update(owner, key, Update{IsMe: &me}, false, prefMeAnswered)
		return err
	}
	_, err := s.edit(owner, func(e *peopleEdit) (string, error) {
		e.change.Kind, e.change.Summary = "me_prompt", meNoSummary
		e.change.Prefs = map[string]string{personal.PrefMePrompt: prefMeDeclined}
		return "", nil
	})
	return err
}
