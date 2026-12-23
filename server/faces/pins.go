package faces

import (
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
)

// UserStore is the user's people data in the main database (*personal.Store).
type UserStore interface {
	People(owner string) ([]personal.Person, error)
	PeopleLabels(owner string) ([]personal.PeopleLabel, error)
	PeopleLinks(owner string) ([]personal.PersonLink, error)
	PeoplePrefs(owner string) (map[string]string, error)
	LastPeopleOp(owner string) (personal.PeopleOp, bool, error)
	ApplyPeopleChange(owner string, now time.Time, c personal.PeopleChange) (personal.PeopleOp, error)
	UndoPeopleChange(owner string, now time.Time) (personal.PeopleOp, error)
	PeopleGen() int64
	GetContact(owner string, id int64) (*personal.Contact, error)
	SearchContacts(f personal.ContactFilter) ([]personal.Contact, bool, error)
	ContactAvatars(owner string) ([]personal.ContactAvatar, error)
}

var _ UserStore = (*personal.Store)(nil)

// PlaceNamer names where photos were taken (*library.Service).
type PlaceNamer interface {
	PlaceLabels(photos []*model.Photo) (spot, city map[string]string, err error)
}

// UsersPins adapts a UserStore to the grouper's PinSource: the user's face
// labels in grouping's terms, and every person's canonical id.
type UsersPins struct{ Users UserStore }

var _ PinSource = UsersPins{}

// Pins returns every one of owner's labels as a grouping.Label (Source copied,
// CreatedAt in unix seconds) and canon: every person of owner → its canonical
// id, following merged_into. A nil Users has no labels and no persons.
func (u UsersPins) Pins(owner string) ([]grouping.Label, map[string]string, error) {
	if u.Users == nil {
		return nil, map[string]string{}, nil
	}
	people, err := u.Users.People(owner)
	if err != nil {
		return nil, nil, err
	}
	labels, err := u.Users.PeopleLabels(owner)
	if err != nil {
		return nil, nil, err
	}
	out := make([]grouping.Label, 0, len(labels))
	for _, l := range labels {
		out = append(out, grouping.Label{
			ID:        l.ID,
			PhotoID:   l.PhotoID,
			Box:       grouping.Box{X: l.X, Y: l.Y, W: l.W, H: l.H},
			Verdict:   l.Verdict,
			PersonID:  l.PersonID,
			Source:    l.Source,
			CreatedAt: l.CreatedAt.Unix(),
		})
	}
	return out, canonPeople(people), nil
}

// Gen moves whenever Pins may have changed: Users.PeopleGen().
func (u UsersPins) Gen() int64 {
	if u.Users == nil {
		return 0
	}
	return u.Users.PeopleGen()
}

// canonPeople maps every person id to its canonical id: merged_into followed
// to a person that is not merged. The store refuses merges into a missing
// person and merge cycles; should one exist anyway, the walk stops at the
// last person that exists, and a cycle maps every member to its smallest id,
// so the result never depends on row order.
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
