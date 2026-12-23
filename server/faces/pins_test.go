package faces

import (
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/personal"
)

func TestUsersPinsGivesLabelsInGroupingTermsAndCanonicalPeople(t *testing.T) {
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	const (
		owner = "3f2b8c1e-7a4d-4e21-9b6f-0c5d8e7a1b23" // registry account ids are lowercase UUIDs
		other = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
		photo = "7c1e4b2a-9d3f-4e8a-b6c5-2f0a1d9e8b37"
		mum   = "0f6c2b8e-1d4a-4c3b-9e7f-2a5d8c1b6e40"
		older = "5b9e3d7a-2c4f-4a1e-8d6b-3f7a9c2e5d10"
		kid   = "8a1d4f6b-3e5c-4b2a-9f8e-6d2c7b1a4e90"
	)
	at := time.Date(2026, 10, 4, 8, 0, 0, 0, time.UTC)
	gen := UsersPins{Users: users}.Gen()
	if _, err := users.ApplyPeopleChange(owner, at, personal.PeopleChange{Kind: "name", Summary: "起名：王秀兰",
		Upsert: []personal.Person{{ID: mum, Name: "王秀兰"}, {ID: older, MergedInto: mum}, {ID: kid, MergedInto: older}},
		Labels: []personal.PeopleLabel{{PhotoID: photo, X: 0.2, Y: 0.3, W: 0.12, H: 0.12, Verdict: personal.LabelIs, PersonID: kid, Source: personal.SourceAnchor}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := (UsersPins{Users: users}).Gen(); got == gen {
		t.Fatalf("Gen = %d after a change, want it to move from %d", got, gen)
	}

	labels, canon, err := UsersPins{Users: users}.Pins(owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(labels) != 1 {
		t.Fatalf("labels = %+v, want 1", labels)
	}
	l := labels[0]
	if l.PhotoID != photo || l.Box.X != 0.2 || l.Box.W != 0.12 || l.Verdict != "is" || l.PersonID != kid || l.Source != "anchor" || l.CreatedAt != at.Unix() || l.ID == 0 {
		t.Errorf("label = %+v", l)
	}
	for id, want := range map[string]string{mum: mum, older: mum, kid: mum} {
		if canon[id] != want {
			t.Errorf("canon[%s] = %q, want %q (merged_into followed to the end)", id, canon[id], want)
		}
	}
	if labels, canon, err := (UsersPins{Users: users}).Pins(other); err != nil || len(labels) != 0 || len(canon) != 0 {
		t.Errorf("another account's pins = %v, %v, %v; want none", labels, canon, err)
	}
	if labels, canon, err := (UsersPins{}).Pins(owner); err != nil || labels != nil || canon == nil || len(canon) != 0 {
		t.Errorf("no store: %v, %v, %v; want no labels and an empty canon", labels, canon, err)
	}
}

func TestCanonPeopleIsOrderFreeOnBrokenRows(t *testing.T) {
	const (
		c1   = "1b0e7c4d-2a6f-4e8b-9c3d-5f7a1e2b4c60" // the smallest id of the cycle
		c2   = "6d3a9f2e-8b1c-4d7e-a5f0-2c9e4b7a1d83"
		c3   = "c8f2a5b1-4e7d-4a9c-b3e6-7d1f0a2c5e94"
		x    = "3e9a6c1f-5b2d-4f8a-9e7c-1d4b8a2f6c05"
		gone = "9f1c4e7a-2d5b-4c8e-a6f3-0b7d2e9c5a18" // no such person
		y    = "e2b7d4a9-6c1f-4e3b-8d5a-9f0c3b6e2a71"
	)
	rows := []personal.Person{
		{ID: c3, MergedInto: c1}, {ID: c1, MergedInto: c2}, {ID: c2, MergedInto: c3}, // a cycle the store would refuse
		{ID: x, MergedInto: gone}, // merged into a person that no longer exists
		{ID: y, MergedInto: x},
	}
	for _, order := range [][]int{{0, 1, 2, 3, 4}, {4, 3, 2, 1, 0}, {2, 0, 4, 1, 3}} {
		var in []personal.Person
		for _, i := range order {
			in = append(in, rows[i])
		}
		canon := canonPeople(in)
		for id, want := range map[string]string{c1: c1, c2: c1, c3: c1, x: x, y: x} {
			if canon[id] != want {
				t.Errorf("order %v: canon[%s] = %q, want %q", order, id, canon[id], want)
			}
		}
	}
}
