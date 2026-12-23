package faces

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
)

func TestViewFoldsAMergedPersonIntoTheOneItWasMergedInto(t *testing.T) {
	fx := newPeopleFixture(t)
	hiddenKey := fx.key(t, 'D')
	if hiddenKey != grouping.PersonKey(pfPersonD) || fx.key(t, 'E') != hiddenKey {
		t.Fatalf("D's faces carry %s, E's %s: merged faces should count for the person merged into", hiddenKey, fx.key(t, 'E'))
	}
	// D was hidden with no name; E (李雷, 称呼 雷子) was merged into it.
	id := fx.view(t).byKey[hiddenKey]
	if id.name != "李雷" || !reflect.DeepEqual(id.aliases, []string{"雷子"}) || !id.hidden || !id.named || len(id.photos) != 11 {
		t.Fatalf("folded = name %q aliases %v hidden %v named %v photos %d; want 李雷, [雷子], hidden, named, 11",
			id.name, id.aliases, id.hidden, id.named, len(id.photos))
	}
	if len(id.others) != 1 || id.others[0].ID != pfPersonE {
		t.Fatalf("members = %+v, want E", id.others)
	}
	if _, ok := fx.view(t).byKey[grouping.PersonKey(pfPersonE)]; ok {
		t.Fatal("the merged person is an identity of its own")
	}

	// A name of its own wins; the merged person's name becomes a 称呼.
	d, _ := fx.person(t, pfPersonD)
	d.Name = "韩梅梅"
	fx.apply(t, personal.PeopleChange{Kind: "name", Summary: "起名：韩梅梅", Upsert: []personal.Person{d}})
	if id = fx.view(t).byKey[hiddenKey]; id.name != "韩梅梅" || !reflect.DeepEqual(id.aliases, []string{"李雷", "雷子"}) {
		t.Fatalf("after naming the target: name %q aliases %v; want 韩梅梅 and [李雷 雷子]", id.name, id.aliases)
	}
	// 我 folds in from any member; hidden stays the target's own.
	e, _ := fx.person(t, pfPersonE)
	e.IsMe, e.Hidden = true, false
	fx.apply(t, personal.PeopleChange{Kind: "me", Summary: "设为我：李雷", Upsert: []personal.Person{e}})
	if v := fx.view(t); !v.byKey[hiddenKey].me || v.me != v.byKey[hiddenKey] || !v.byKey[hiddenKey].hidden {
		t.Fatalf("me %v (view me %v), hidden %v; want the hidden target to be me", v.byKey[hiddenKey].me, v.me != nil, v.byKey[hiddenKey].hidden)
	}
}

func TestViewOrdersMergedMembersNewestChangeFirst(t *testing.T) {
	fx := newPeopleFixture(t)
	gC := pfItoa(fx.group(t, 'C'))
	// B is named first and F second; then C's group becomes a person, B is
	// merged into it, and F is merged into it last.
	b := strings.TrimPrefix(fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰"), "p-")
	f := strings.TrimPrefix(fx.pin(t, 'F', personal.Person{Name: "张伟"}, "name", "起名：张伟"), "p-")
	c := uuid.NewString()
	bRow, _ := fx.person(t, b)
	bRow.MergedInto = c
	fx.apply(t, personal.PeopleChange{Kind: "merge", Summary: "合并：王秀兰 → 未命名 #" + gC,
		Upsert: []personal.Person{{ID: c, Aliases: []string{}}, bRow}, Labels: fx.anchorsOn(t, 'C', c)})
	fRow, _ := fx.person(t, f)
	fRow.MergedInto = c
	fx.apply(t, personal.PeopleChange{Kind: "merge", Summary: "合并：张伟 → 王秀兰", Upsert: []personal.Person{fRow}})

	id := fx.view(t).byKey[grouping.PersonKey(c)]
	if id == nil || len(id.photos) != 18 {
		t.Fatalf("merged person = %+v; want C's, B's and F's 18 photos", id)
	}
	// Members newest change first: F, then B. The name is F's, B's is a 称呼.
	if len(id.others) != 2 || id.others[0].ID != f || id.others[1].ID != b {
		t.Fatalf("members = %+v; want F, then B", id.others)
	}
	if id.name != "张伟" || !reflect.DeepEqual(id.aliases, []string{"王秀兰"}) {
		t.Fatalf("name %q aliases %v; want 张伟 and [王秀兰]", id.name, id.aliases)
	}
}

func TestClusterKeyPrefersTheClustersOwnPerson(t *testing.T) {
	const (
		kid   = "2c7e9a4b-5d1f-4b3a-8e6c-9a0d3f7b1e52"
		mum   = "7b3f1d6e-9a2c-4e5b-b8d4-1f6a3c9e2d07"
		older = "e5a2c8f4-1b7d-4c9e-a3f6-8d2b5e1a9c34" // merged into mum
		gone  = "a9d4b7e1-3c6f-4a2d-9b8e-5f1c7a3d6e29" // a person an undo deleted
	)
	v := &peopleView{canon: map[string]string{older: mum, mum: mum, kid: kid}}
	for _, c := range []struct {
		g     GroupRow
		count map[string]int
		want  string
	}{
		{GroupRow{GroupID: 4, PersonID: older}, nil, "p-" + mum},                                   // through merged_into
		{GroupRow{GroupID: 4, PersonID: older}, map[string]int{"g-4": 5}, "p-" + mum},              // the person wins
		{GroupRow{GroupID: 4}, map[string]int{"p-" + mum: 3, "g-4": 1}, "p-" + mum},                // faces all pinned
		{GroupRow{GroupID: 4}, map[string]int{"p-" + mum: 1, "g-4": 1}, "g-4"},                     // a tie keeps the group
		{GroupRow{GroupID: 4, PersonID: gone}, nil, "g-4"},                                         // undone: no such person
		{GroupRow{GroupID: 4}, map[string]int{"p-" + mum: 1, "p-" + kid: 1, "g-4": 0}, "p-" + kid}, // a tie of persons: the smaller key
	} {
		if got := v.clusterKey(c.g, c.count); got != c.want {
			t.Errorf("clusterKey(%+v, %v) = %s, want %s", c.g, c.count, got, c.want)
		}
	}
}

func TestFoldAliasesKeepsOrderAndDropsRepeatsIgnoringCase(t *testing.T) {
	c := personal.Person{ID: "1e4b7d2a-9c5f-4a8e-b3d6-0f2c5a8e1b74", Aliases: []string{" Mom ", ""}}
	others := []personal.Person{ // members, newest change first
		{ID: "8f2d5a9c-3e6b-4d1a-9c7e-4b0a6d3f8e15", Name: "王秀兰", Aliases: []string{"mom", "老妈"}},
		{ID: "5a9c3e7b-1d4f-4b6a-8e2c-7f3d9b5a1c86", Name: "Wang Xiulan", Aliases: []string{"老妈", "妈"}},
	}
	name := foldName(c, others)
	if name != "王秀兰" {
		t.Fatalf("foldName = %q, want the first named member's", name)
	}
	if got := foldAliases(c, others, name); !reflect.DeepEqual(got, []string{"Mom", "老妈", "Wang Xiulan", "妈"}) {
		t.Fatalf("foldAliases = %q", got)
	}
}

func TestViewRebuildsForPeopleChangesButNotForEveryIndexWrite(t *testing.T) {
	fx := newPeopleFixture(t)
	now := pfStart.Add(time.Hour)
	fx.svc.views.now = func() time.Time { return now }
	first, err := fx.svc.currentView()
	if err != nil {
		t.Fatal(err)
	}
	// Backfill writes move the index generation; the view waits out its TTL.
	if err := fx.idx.SetMeta("new_since_cluster", "7"); err != nil {
		t.Fatal(err)
	}
	if again, _ := fx.svc.currentView(); again != first {
		t.Fatal("an index write alone rebuilt the view before viewTTL")
	}
	now = now.Add(viewTTL)
	afterTTL, _ := fx.svc.currentView()
	if afterTTL == first {
		t.Fatal("the view was not rebuilt after viewTTL")
	}
	// A people change (here straight through the store) rebuilds it at once.
	if _, err := fx.users.ApplyPeopleChange(pfOwner, now, personal.PeopleChange{Kind: "me_prompt", Summary: "回答“这是你吗？”：不是",
		Prefs: map[string]string{personal.PrefMePrompt: "declined"}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := fx.svc.currentView(); v == afterTTL || v.prefs[personal.PrefMePrompt] != "declined" {
		t.Fatal("a people change did not rebuild the view")
	}
}

func TestStatusCountsShownAndNamedPeopleFromTheView(t *testing.T) {
	fx := newPeopleFixture(t)
	fx.pin(t, 'B', personal.Person{Name: "王秀兰"}, "name", "起名：王秀兰")
	// Shown: A, B (named) and F; C has support 2; D and E are one hidden person.
	st := fx.svc.Status()
	if st.People != 3 || st.Named != 1 || !st.Clustered {
		t.Fatalf("status people=%d named=%d clustered=%v; want 3, 1, true", st.People, st.Named, st.Clustered)
	}
}

func TestDeleteIndexDropsThePeopleView(t *testing.T) {
	fx := newPeopleFixture(t)
	before, err := fx.svc.currentView() // cached: the clock is well inside viewTTL
	if err != nil || len(before.faces) == 0 {
		t.Fatalf("view before = %d faces, %v", len(before.faces), err)
	}
	if _, err := fx.svc.DeleteIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	after, err := fx.svc.currentView()
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatal("DeleteIndex kept the cached view")
	}
	// Only the named (hidden) person is left, with no photos.
	if len(after.faces) != 0 || len(after.idents) != 1 || after.idents[0].key != grouping.PersonKey(pfPersonD) ||
		!after.idents[0].hidden || len(after.idents[0].photos) != 0 {
		t.Fatalf("view after delete: %d faces, identities %+v", len(after.faces), after.idents)
	}
}
