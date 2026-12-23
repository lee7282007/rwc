package personal

import (
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
)

// Person ids are lowercase uuid v4 (github.com/google/uuid in the faces
// service), photo ids are the node's lowercase uuids, a phone contact link
// holds phone_contacts.id as decimal text, and a WeChat link holds a wxid.
const (
	personHeWei = "0b6f3c1e-8d2a-4f5b-9c7e-3a1d2e4f5a6b"
	personLiNa  = "7c2e9a41-5b3d-4e8f-a1c6-2d4b6f8e0a13"
	personMama  = "c4d8e2f6-1a3b-4c5d-8e9f-0a1b2c3d4e5f"
	personWang  = "3e7a9c1b-6d2f-4a8e-b5c3-9f1d7e2a4b6c"
	photoBeach  = "5f0c8e2a-9b1d-4c3e-8f7a-6b5c4d3e2f10"
	photoDinner = "e93b1a7c-2d4f-4b6e-9a8c-1f3e5d7b9c20"
	wxidLiNa    = "wxid_8k2m4n6p8q0r12"
)

// peopleNow is when the user edits: 2026-10-04 21:30 in Beijing.
var peopleNow = time.Date(2026, 10, 4, 21, 30, 0, 0, time.FixedZone("CST", 8*3600))

// applyPeople applies c for owner at now and fails the test on an error.
func applyPeople(t *testing.T, s *Store, owner string, now time.Time, c PeopleChange) PeopleOp {
	t.Helper()
	op, err := s.ApplyPeopleChange(owner, now, c)
	if err != nil {
		t.Fatalf("ApplyPeopleChange(%s): %v", c.Kind, err)
	}
	return op
}

// peopleRows dumps cols of table, ordered by order, one line per row of SQL
// literals (quote()), so a comparison sees each value's type as well.
func peopleRows(t *testing.T, db *sql.DB, table, cols, order string) []string {
	t.Helper()
	quoted := strings.Split(cols, ", ")
	for i, c := range quoted {
		quoted[i] = "quote(" + c + ")"
	}
	rows, err := db.Query(`SELECT ` + strings.Join(quoted, ` || '|' || `) + ` FROM ` + table + ` ORDER BY ` + order)
	if err != nil {
		t.Fatalf("dump %s: %v", table, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, table+": "+line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// peopleState is every row a people change can touch, except the op log.
// Prefs leave out updated_at, which an undo stamps anew.
func peopleState(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var out []string
	out = append(out, peopleRows(t, db, "people",
		"id, owner_user_id, name, aliases, is_me, hidden, merged_into, created_at, updated_at", "id")...)
	out = append(out, peopleRows(t, db, "people_labels",
		"id, owner_user_id, photo_id, x, y, w, h, verdict, person_id, source, op_id, created_at", "id")...)
	out = append(out, peopleRows(t, db, "people_links",
		"owner_user_id, person_id, kind, ref, created_at", "person_id, kind, ref")...)
	out = append(out, peopleRows(t, db, "people_prefs", "owner_user_id, key, value", "owner_user_id, key")...)
	return out
}

func TestOpenCreatesThePeopleTablesAndKeepsThemOnEveryStart(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(db.SQL())
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := Open(db.SQL()); err != nil {
		t.Fatalf("second Open on the same database: %v", err)
	}
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟"}}})
	db.Close()

	db2, err := database.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	s2, err := Open(db2.SQL())
	if err != nil {
		t.Fatalf("Open after a restart: %v", err)
	}
	people, err := s2.People(rawOwner)
	if err != nil || len(people) != 1 || people[0].Name != "何伟" {
		t.Fatalf("People after a restart = %+v, %v; want 何伟 kept", people, err)
	}
	var n int
	if err := db2.SQL().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN
		('people', 'people_labels', 'people_links', 'people_ops', 'people_prefs',
		 'idx_people_owner', 'idx_people_labels_owner_photo', 'idx_people_ops_owner')`).Scan(&n); err != nil || n != 8 {
		t.Fatalf("schema objects = %d, %v; want 5 tables and 3 indexes", n, err)
	}
}

func TestUndoPeopleChangePutsBackEveryRowTheChangeTouched(t *testing.T) {
	s, db := openRawStore(t)
	first := applyPeople(t, s, rawOwner, peopleNow, PeopleChange{
		Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{
			{ID: personHeWei, Name: "何伟", Aliases: []string{"老何"}},
			{ID: personLiNa, Name: "李娜", IsMe: true},
		},
		Labels: []PeopleLabel{{PhotoID: photoBeach, X: 0.12, Y: 0.3, W: 0.08, H: 0.11,
			Verdict: LabelIs, PersonID: personHeWei, Source: SourceAnchor}},
		Link: []PersonLink{
			{PersonID: personHeWei, Kind: LinkPhoneContact, Ref: "12"},
			{PersonID: personLiNa, Kind: LinkPhoneContact, Ref: "31"},
		},
	})
	before := peopleState(t, db)

	later := peopleNow.Add(5 * time.Minute)
	op := applyPeople(t, s, rawOwner, later, PeopleChange{
		Kind: "merge", Summary: "合并：何伟 → 妈妈",
		Upsert: []Person{
			// merged into a person this same change creates, listed after it
			{ID: personHeWei, Name: "何伟", Aliases: []string{"老何", "何老师"}, Hidden: true, MergedInto: personMama},
			{ID: personMama, Name: "妈妈", IsMe: true},
		},
		Labels: []PeopleLabel{
			{PhotoID: photoDinner, X: 0.4, Y: 0.22, W: 0.1, H: 0.14, Verdict: LabelIsNot, PersonID: personHeWei, Source: SourceUser},
			{PhotoID: photoDinner, X: 0.4, Y: 0.22, W: 0.1, H: 0.14, Verdict: LabelIs, PersonID: personMama, Source: SourceUser},
			{PhotoID: photoBeach, X: 0.7, Y: 0.05, W: 0.06, H: 0.09, Verdict: LabelNotFace, Source: SourceUser},
		},
		Link: []PersonLink{
			{PersonID: personHeWei, Kind: LinkPhoneContact, Ref: "12"}, // already there: skipped
			{PersonID: personLiNa, Kind: LinkWechat, Ref: wxidLiNa},
		},
		Unlink: []PersonLink{
			{PersonID: personLiNa, Kind: LinkPhoneContact, Ref: "31"},
			{PersonID: personHeWei, Kind: LinkWechat, Ref: "wxid_absent00001"}, // not there: skipped
		},
		Prefs: map[string]string{PrefMePrompt: "answered"},
	})
	if op.Kind != "merge" || op.Summary != "合并：何伟 → 妈妈" || !op.CreatedAt.Equal(later) || !op.UndoneAt.IsZero() {
		t.Fatalf("op = %+v", op)
	}
	people, err := s.People(rawOwner)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Person{}
	for _, p := range people {
		byID[p.ID] = p
	}
	if p := byID[personHeWei]; p.MergedInto != personMama || !p.Hidden || !slices.Equal(p.Aliases, []string{"老何", "何老师"}) {
		t.Fatalf("何伟 after the change = %+v", p)
	}
	if p := byID[personHeWei]; !p.CreatedAt.Equal(peopleNow) || !p.UpdatedAt.Equal(later) {
		t.Fatalf("何伟 created %v, updated %v; want created_at kept (%v) and updated_at moved (%v)", p.CreatedAt, p.UpdatedAt, peopleNow, later)
	}
	if !byID[personMama].IsMe || byID[personLiNa].IsMe {
		t.Fatalf("me after the change: 妈妈 %v, 李娜 %v; want only 妈妈", byID[personMama].IsMe, byID[personLiNa].IsMe)
	}
	// The reads give back every field as stored. Labels come by created_at,
	// then id; links by created_at, then person, kind and ref.
	firstAt, laterAt := peopleNow.UTC(), later.UTC()
	wantLabels := []PeopleLabel{
		{ID: 1, PhotoID: photoBeach, X: 0.12, Y: 0.3, W: 0.08, H: 0.11, Verdict: LabelIs, PersonID: personHeWei, Source: SourceAnchor, OpID: first.ID, CreatedAt: firstAt},
		{ID: 2, PhotoID: photoDinner, X: 0.4, Y: 0.22, W: 0.1, H: 0.14, Verdict: LabelIsNot, PersonID: personHeWei, Source: SourceUser, OpID: op.ID, CreatedAt: laterAt},
		{ID: 3, PhotoID: photoDinner, X: 0.4, Y: 0.22, W: 0.1, H: 0.14, Verdict: LabelIs, PersonID: personMama, Source: SourceUser, OpID: op.ID, CreatedAt: laterAt},
		{ID: 4, PhotoID: photoBeach, X: 0.7, Y: 0.05, W: 0.06, H: 0.09, Verdict: LabelNotFace, Source: SourceUser, OpID: op.ID, CreatedAt: laterAt},
	}
	if labels, err := s.PeopleLabels(rawOwner); err != nil || !reflect.DeepEqual(labels, wantLabels) {
		t.Fatalf("labels after the change = %+v, %v\nwant %+v", labels, err, wantLabels)
	}
	wantLinks := []PersonLink{
		{PersonID: personHeWei, Kind: LinkPhoneContact, Ref: "12", CreatedAt: firstAt}, // the first change's, kept
		{PersonID: personLiNa, Kind: LinkWechat, Ref: wxidLiNa, CreatedAt: laterAt},
	}
	if links, err := s.PeopleLinks(rawOwner); err != nil || !reflect.DeepEqual(links, wantLinks) {
		t.Fatalf("links after the change = %+v, %v\nwant %+v", links, err, wantLinks)
	}
	if prefs, err := s.PeoplePrefs(rawOwner); err != nil || prefs[PrefMePrompt] != "answered" {
		t.Fatalf("prefs after the change = %v, %v", prefs, err)
	}
	wantOp := PeopleOp{ID: op.ID, Kind: "merge", Summary: "合并：何伟 → 妈妈", CreatedAt: laterAt}
	if last, ok, err := s.LastPeopleOp(rawOwner); err != nil || !ok || !reflect.DeepEqual(last, wantOp) {
		t.Fatalf("LastPeopleOp = %+v, %v, %v; want %+v", last, ok, err, wantOp)
	}

	undoneAt := peopleNow.Add(10 * time.Minute)
	undone, err := s.UndoPeopleChange(rawOwner, undoneAt)
	if err != nil {
		t.Fatalf("UndoPeopleChange: %v", err)
	}
	wantOp.UndoneAt = undoneAt.UTC()
	if !reflect.DeepEqual(undone, wantOp) {
		t.Fatalf("undone op = %+v, want %+v", undone, wantOp)
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, before) {
		t.Fatalf("after undo:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
	if prefs, err := s.PeoplePrefs(rawOwner); err != nil || prefs == nil || len(prefs) != 0 {
		t.Fatalf("prefs after undo = %#v, %v; want an empty, non-nil map", prefs, err)
	}
	var undoneText string
	if err := db.QueryRow(`SELECT undone_at FROM people_ops WHERE id = ?`, op.ID).Scan(&undoneText); err != nil ||
		undoneText != "2026-10-04T13:40:00Z" {
		t.Fatalf("undone_at = %q, %v; the op stays in the log, marked undone", undoneText, err)
	}
}

func TestApplyPeopleChangeKeepsOneMePerOwner(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "me", Summary: "设为我：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", IsMe: true}}})
	applyPeople(t, s, rawOwner2, peopleNow, PeopleChange{Kind: "me", Summary: "设为我：王芳",
		Upsert: []Person{{ID: personWang, Name: "王芳", IsMe: true}}})
	var heUpdated string
	if err := db.QueryRow(`SELECT updated_at FROM people WHERE id = ?`, personHeWei).Scan(&heUpdated); err != nil {
		t.Fatal(err)
	}

	applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "me", Summary: "设为我：李娜",
		Upsert: []Person{{ID: personLiNa, Name: "李娜", IsMe: true}}})
	me := func(owner string) []string {
		people, err := s.People(owner)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range people {
			if p.IsMe {
				out = append(out, p.Name)
			}
		}
		return out
	}
	if got := me(rawOwner); !slices.Equal(got, []string{"李娜"}) {
		t.Fatalf("me = %v, want only 李娜", got)
	}
	if got := me(rawOwner2); !slices.Equal(got, []string{"王芳"}) {
		t.Fatalf("other account's me = %v, want 王芳 untouched", got)
	}
	var updated string
	if err := db.QueryRow(`SELECT updated_at FROM people WHERE id = ?`, personHeWei).Scan(&updated); err != nil || updated != heUpdated {
		t.Fatalf("何伟 updated_at = %q, %v; taking 我 away is not an edit of 何伟 (want %q)", updated, err, heUpdated)
	}

	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := me(rawOwner); !slices.Equal(got, []string{"何伟"}) {
		t.Fatalf("me after undo = %v, want 何伟 back", got)
	}
	if people, err := s.People(rawOwner); err != nil || len(people) != 1 {
		t.Fatalf("people after undo = %+v, %v; want 李娜, whom the undone change created, gone", people, err)
	}
}

// A row the change touches twice (listed twice, or written and then losing
// 我 to a later row) comes back as it was before the change, not as the
// change's first write left it.
func TestUndoPeopleChangeRestoresARowTouchedTwice(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "me", Summary: "设为我：李娜",
		Upsert: []Person{{ID: personLiNa, Name: "李娜", IsMe: true}}})
	before := peopleState(t, db)

	applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "name", Summary: "改名：李娜 → 小娜",
		Upsert: []Person{
			{ID: personLiNa, Name: "娜娜", IsMe: true},
			{ID: personLiNa, Name: "小娜", IsMe: true},
		}})
	applyPeople(t, s, rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "me", Summary: "设为我：妈妈",
		Upsert: []Person{
			{ID: personLiNa, Name: "娜娜", IsMe: true},
			{ID: personMama, Name: "妈妈", IsMe: true},
		}})
	people, err := s.People(rawOwner)
	if err != nil || len(people) != 2 || people[0].Name != "娜娜" || people[0].IsMe || !people[1].IsMe {
		t.Fatalf("People = %+v, %v; want 娜娜 without 我, 妈妈 with it", people, err)
	}

	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	people, err = s.People(rawOwner)
	if err != nil || len(people) != 1 || people[0].Name != "小娜" || !people[0].IsMe {
		t.Fatalf("after one undo People = %+v, %v; want 小娜 as 我, as the second change left her", people, err)
	}
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, before) {
		t.Fatalf("after two undos:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}

// A row a change rewrites as a side effect (Side: a merged member's 称呼 or
// 我 cleared) is replaced like an Upsert row, but keeps its created_at and
// updated_at: the user did not edit it, and updated_at orders a merged
// person's members (D21). An undo restores it. A Side row must name a person
// the owner has.
func TestApplyPeopleChangeKeepsTheStampsOfSideRows(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "me", Summary: "起名：李娜；改称呼：李娜；设为我：李娜",
		Upsert: []Person{{ID: personLiNa, Name: "李娜", Aliases: []string{"娜娜"}, IsMe: true}}})
	applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "merge", Summary: "合并：李娜 → 何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", Aliases: []string{}},
			{ID: personLiNa, Name: "李娜", Aliases: []string{"娜娜"}, IsMe: true, MergedInto: personHeWei}}})
	before := peopleState(t, db)
	stamps := func(id string) string {
		t.Helper()
		var created, updated string
		if err := db.QueryRow(`SELECT created_at, updated_at FROM people WHERE id = ?`, id).Scan(&created, &updated); err != nil {
			t.Fatal(err)
		}
		return created + " " + updated
	}
	liNa, heWei := stamps(personLiNa), stamps(personHeWei)

	applyPeople(t, s, rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "aliases", Summary: "改称呼：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", Aliases: []string{"老何"}}},
		Side:   []Person{{ID: personLiNa, Name: "李娜", Aliases: []string{}, MergedInto: personHeWei}}})
	people, err := s.People(rawOwner)
	if err != nil || len(people) != 2 || people[0].ID != personLiNa || len(people[0].Aliases) != 0 || people[0].IsMe ||
		people[0].MergedInto != personHeWei || !slices.Equal(people[1].Aliases, []string{"老何"}) {
		t.Fatalf("People = %+v, %v; want 李娜 without 称呼 or 我, still merged, and 何伟 called 老何", people, err)
	}
	if got := stamps(personLiNa); got != liNa {
		t.Fatalf("李娜 created_at updated_at = %s; a side effect is not an edit of her (want %s)", got, liNa)
	}
	if got := stamps(personHeWei); got == heWei {
		t.Fatalf("何伟 created_at updated_at = %s; the edited row is stamped anew", got)
	}

	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, before) {
		t.Fatalf("after the undo:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}

	applyPeople(t, s, rawOwner2, peopleNow, PeopleChange{Kind: "name", Summary: "起名：王芳",
		Upsert: []Person{{ID: personWang, Name: "王芳", Aliases: []string{"芳芳"}}}})
	before = peopleState(t, db)
	for name, side := range map[string]Person{
		"nobody":                   {ID: personMama, Aliases: []string{}},
		"another account's person": {ID: personWang, Aliases: []string{}},
	} {
		_, err := s.ApplyPeopleChange(rawOwner, peopleNow.Add(4*time.Minute), PeopleChange{Kind: "aliases", Summary: "改称呼：何伟",
			Upsert: []Person{{ID: personHeWei, Name: "何伟", Aliases: []string{"老何"}}}, Side: []Person{side}})
		if !errors.Is(err, ErrUnknownPerson) {
			t.Fatalf("a Side row naming %s: %v; want ErrUnknownPerson", name, err)
		}
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, before) {
		t.Fatalf("a refused change wrote:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}

func TestApplyPeopleChangeRefusesMergeCycles(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟"}, {ID: personLiNa, Name: "李娜"}}})
	merged := applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "merge", Summary: "合并：何伟 → 李娜",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", MergedInto: personLiNa}}})
	state := peopleState(t, db)
	gen := s.PeopleGen()

	refused := []struct {
		name string
		rows []Person
		want error
	}{
		{"back into itself", []Person{{ID: personLiNa, Name: "李娜", MergedInto: personHeWei}}, ErrMergeCycle},
		{"into itself", []Person{{ID: personLiNa, Name: "李娜", MergedInto: personLiNa}}, ErrMergeCycle},
		{"a cycle of three made in one change", []Person{
			{ID: personLiNa, Name: "李娜", MergedInto: personMama},
			{ID: personMama, Name: "妈妈", MergedInto: personHeWei},
		}, ErrMergeCycle},
		{"into nobody", []Person{{ID: personMama, Name: "妈妈", MergedInto: personWang}}, ErrUnknownPerson},
	}
	for _, tc := range refused {
		_, err := s.ApplyPeopleChange(rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "merge", Summary: "合并：李娜 → 何伟", Upsert: tc.rows})
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	// A row without an id is the caller's bug: a plain error, not one of the
	// sentinels the service maps to a user message, and nothing written.
	if _, err := s.ApplyPeopleChange(rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{Name: "何伟"}}}); err == nil ||
		errors.Is(err, ErrUnknownPerson) || errors.Is(err, ErrMergeCycle) || errors.Is(err, ErrBadLabel) {
		t.Fatalf("a person without an id: err = %v, want a plain error", err)
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, state) {
		t.Fatalf("a refused change wrote rows:\n%s", strings.Join(after, "\n"))
	}
	if last, ok, err := s.LastPeopleOp(rawOwner); err != nil || !ok || last.ID != merged.ID {
		t.Fatalf("LastPeopleOp = %+v, %v, %v; a refused change must leave no op", last, ok, err)
	}
	if s.PeopleGen() != gen {
		t.Fatalf("PeopleGen moved on refused changes: %d, want %d", s.PeopleGen(), gen)
	}

	// A merge into a person created later in the same change is fine.
	applyPeople(t, s, rawOwner, peopleNow.Add(3*time.Minute), PeopleChange{Kind: "merge", Summary: "合并：王芳 → 妈妈",
		Upsert: []Person{{ID: personWang, Name: "王芳", MergedInto: personMama}, {ID: personMama, Name: "妈妈"}}})

	// People lists merged people too, by created_at, then id (王芳's id sorts
	// before 李娜's, but she was created later).
	people, err := s.People(rawOwner)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range people {
		names = append(names, p.Name)
	}
	if want := []string{"何伟", "李娜", "王芳", "妈妈"}; !slices.Equal(names, want) {
		t.Fatalf("People = %v, want %v", names, want)
	}
}

func TestApplyPeopleChangeRefusesBadLabelsAndLinks(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟"}}})
	state := peopleState(t, db)
	good := PeopleLabel{PhotoID: photoBeach, X: 0.12, Y: 0.3, W: 0.08, H: 0.11, Verdict: LabelIs, PersonID: personHeWei, Source: SourceUser}
	with := func(edit func(l *PeopleLabel)) PeopleLabel {
		l := good
		edit(&l)
		return l
	}
	refused := []struct {
		name  string
		label PeopleLabel
		want  error
	}{
		{"unknown verdict", with(func(l *PeopleLabel) { l.Verdict = "maybe" }), ErrBadLabel},
		{"unknown source", with(func(l *PeopleLabel) { l.Source = "auto" }), ErrBadLabel},
		{"no photo", with(func(l *PeopleLabel) { l.PhotoID = "" }), ErrBadLabel},
		{"left of the frame", with(func(l *PeopleLabel) { l.X = -0.01 }), ErrBadLabel},
		{"above the frame", with(func(l *PeopleLabel) { l.Y = -0.0002 }), ErrBadLabel},
		{"no width", with(func(l *PeopleLabel) { l.W = 0 }), ErrBadLabel},
		{"negative height", with(func(l *PeopleLabel) { l.H = -0.1 }), ErrBadLabel},
		{"past the right edge", with(func(l *PeopleLabel) { l.X, l.W = 0.95, 0.06 }), ErrBadLabel},
		{"past the bottom edge", with(func(l *PeopleLabel) { l.Y, l.H = 0.9, 0.1003 }), ErrBadLabel},
		{"NaN", with(func(l *PeopleLabel) { l.X = math.NaN() }), ErrBadLabel},
		{"not_face with a person", with(func(l *PeopleLabel) { l.Verdict = LabelNotFace }), ErrBadLabel},
		{"unknown person", with(func(l *PeopleLabel) { l.PersonID = personMama }), ErrUnknownPerson},
		{"is_not nobody", with(func(l *PeopleLabel) { l.Verdict, l.PersonID = LabelIsNot, "" }), ErrUnknownPerson},
	}
	for _, tc := range refused {
		// The new person in the same change must not be written either.
		_, err := s.ApplyPeopleChange(rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "remove", Summary: "移出 1 张脸：何伟",
			Upsert: []Person{{ID: personLiNa, Name: "李娜"}}, Labels: []PeopleLabel{tc.label}})
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	badLinks := []struct {
		name string
		link PersonLink
		want error
	}{
		{"unknown kind", PersonLink{PersonID: personHeWei, Kind: "email", Ref: "hewei@example.com"}, ErrBadLabel},
		{"no ref", PersonLink{PersonID: personHeWei, Kind: LinkPhoneContact}, ErrBadLabel},
		{"unknown person", PersonLink{PersonID: personMama, Kind: LinkPhoneContact, Ref: "12"}, ErrUnknownPerson},
	}
	for _, tc := range badLinks {
		_, err := s.ApplyPeopleChange(rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "link", Summary: "对上联系人：何伟 ↔ 何伟",
			Link: []PersonLink{tc.link}})
		if !errors.Is(err, tc.want) {
			t.Fatalf("link %s: err = %v, want %v", tc.name, err, tc.want)
		}
		if tc.want != ErrBadLabel {
			continue // an absent Unlink row is skipped without a person check
		}
		// A malformed Unlink row is refused too, though no such link can exist.
		_, err = s.ApplyPeopleChange(rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "unlink", Summary: "取消对上：何伟 ↔ 何伟",
			Unlink: []PersonLink{tc.link}})
		if !errors.Is(err, ErrBadLabel) {
			t.Fatalf("unlink %s: err = %v, want %v", tc.name, err, ErrBadLabel)
		}
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, state) {
		t.Fatalf("a refused change wrote rows:\n%s", strings.Join(after, "\n"))
	}

	// Clamped boxes round-tripped through 4 decimals stay within the slack.
	applyPeople(t, s, rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "remove", Summary: "移出 3 张脸：何伟",
		Labels: []PeopleLabel{
			with(func(l *PeopleLabel) { l.X, l.W = -0.00005, 0.1 }),
			with(func(l *PeopleLabel) { l.Y, l.H = 0.9, 0.10005 }),
			{PhotoID: photoDinner, X: 0.2, Y: 0.2, W: 0.1, H: 0.1, Verdict: LabelNotFace, Source: SourceUser},
		}})
	if labels, err := s.PeopleLabels(rawOwner); err != nil || len(labels) != 3 {
		t.Fatalf("labels = %+v, %v; want the 3 edge labels stored", labels, err)
	}

	// A later op dated earlier (the clock went back) lists its label first:
	// labels come by created_at, then id, not by id alone.
	applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "remove", Summary: "移出 1 张脸：何伟",
		Labels: []PeopleLabel{with(func(l *PeopleLabel) { l.PhotoID = photoDinner })}})
	labels, err := s.PeopleLabels(rawOwner)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, l := range labels {
		ids = append(ids, l.ID)
	}
	if want := []int64{4, 1, 2, 3}; !slices.Equal(ids, want) {
		t.Fatalf("label ids = %v, want %v (created_at first, then id)", ids, want)
	}
}

func TestPeopleStoreKeepsOwnersApart(t *testing.T) {
	s, _ := openRawStore(t)
	mine := applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟"}},
		Labels: []PeopleLabel{{PhotoID: photoBeach, X: 0.12, Y: 0.3, W: 0.08, H: 0.11, Verdict: LabelIs, PersonID: personHeWei, Source: SourceUser}},
		Link:   []PersonLink{{PersonID: personHeWei, Kind: LinkPhoneContact, Ref: "12"}},
		Prefs:  map[string]string{PrefMePrompt: "declined"},
	})
	applyPeople(t, s, rawOwner2, peopleNow, PeopleChange{Kind: "name", Summary: "起名：李娜",
		Upsert: []Person{{ID: personLiNa, Name: "李娜"}},
		Labels: []PeopleLabel{{PhotoID: photoDinner, X: 0.4, Y: 0.22, W: 0.1, H: 0.14, Verdict: LabelIs, PersonID: personLiNa, Source: SourceUser}},
	})

	people, err := s.People(rawOwner2)
	if err != nil || len(people) != 1 || people[0].ID != personLiNa {
		t.Fatalf("People(owner2) = %+v, %v; want only 李娜", people, err)
	}
	if labels, err := s.PeopleLabels(rawOwner2); err != nil || len(labels) != 1 || labels[0].PhotoID != photoDinner {
		t.Fatalf("PeopleLabels(owner2) = %+v, %v; want only its own", labels, err)
	}
	if links, err := s.PeopleLinks(rawOwner2); err != nil || len(links) != 0 {
		t.Fatalf("PeopleLinks(owner2) = %+v, %v; want none", links, err)
	}
	if prefs, err := s.PeoplePrefs(rawOwner2); err != nil || len(prefs) != 0 {
		t.Fatalf("PeoplePrefs(owner2) = %v, %v; want none", prefs, err)
	}

	// Another owner's person is no person at all.
	for name, c := range map[string]PeopleChange{
		"take over the id": {Upsert: []Person{{ID: personHeWei, Name: "冒名"}}},
		"label":            {Labels: []PeopleLabel{{PhotoID: photoBeach, X: 0.1, Y: 0.1, W: 0.1, H: 0.1, Verdict: LabelIs, PersonID: personHeWei, Source: SourceUser}}},
		"link":             {Link: []PersonLink{{PersonID: personHeWei, Kind: LinkWechat, Ref: wxidLiNa}}},
		"merge into":       {Upsert: []Person{{ID: personLiNa, Name: "李娜", MergedInto: personHeWei}}},
	} {
		c.Kind, c.Summary = "name", "起名：冒名"
		if _, err := s.ApplyPeopleChange(rawOwner2, peopleNow.Add(time.Minute), c); !errors.Is(err, ErrUnknownPerson) {
			t.Fatalf("%s: err = %v, want ErrUnknownPerson", name, err)
		}
	}

	if _, err := s.UndoPeopleChange(rawOwner2, peopleNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("owner2 undo: %v", err)
	}
	if _, err := s.UndoPeopleChange(rawOwner2, peopleNow.Add(3*time.Minute)); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("owner2 second undo err = %v, want ErrNothingToUndo (owner1's op is not theirs)", err)
	}
	if last, ok, err := s.LastPeopleOp(rawOwner); err != nil || !ok || last.ID != mine.ID {
		t.Fatalf("owner1 LastPeopleOp = %+v, %v, %v; want its op still live", last, ok, err)
	}
	people, err = s.People(rawOwner)
	if err != nil || len(people) != 1 || people[0].Name != "何伟" {
		t.Fatalf("People(owner1) = %+v, %v; want 何伟 untouched", people, err)
	}
	if prefs, err := s.PeoplePrefs(rawOwner); err != nil || prefs[PrefMePrompt] != "declined" {
		t.Fatalf("PeoplePrefs(owner1) = %v, %v", prefs, err)
	}

	// Unlinking another owner's link finds nothing to remove.
	applyPeople(t, s, rawOwner2, peopleNow.Add(4*time.Minute), PeopleChange{Kind: "unlink", Summary: "取消对上：何伟 ↔ 何伟",
		Unlink: []PersonLink{{PersonID: personHeWei, Kind: LinkPhoneContact, Ref: "12"}}})
	if links, err := s.PeopleLinks(rawOwner); err != nil || len(links) != 1 || links[0].Ref != "12" {
		t.Fatalf("PeopleLinks(owner1) = %+v, %v; another owner's unlink must leave it", links, err)
	}
}

func TestUndoPeopleChangeIsAStack(t *testing.T) {
	s, db := openRawStore(t)
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("undo on an empty log err = %v, want ErrNothingToUndo", err)
	}
	if _, ok, err := s.LastPeopleOp(rawOwner); err != nil || ok {
		t.Fatalf("LastPeopleOp on an empty log ok=%v err=%v", ok, err)
	}

	at := func(m int) time.Time { return peopleNow.Add(time.Duration(m) * time.Minute) }
	named := applyPeople(t, s, rawOwner, at(0), PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟"}}})
	// No 称呼 is stored as the JSON text [], as the DDL's default, never null.
	var stored string
	if err := db.QueryRow(`SELECT aliases FROM people WHERE id = ?`, personHeWei).Scan(&stored); err != nil || stored != "[]" {
		t.Fatalf("stored aliases of a person without 称呼 = %q, %v; want []", stored, err)
	}
	aliased := applyPeople(t, s, rawOwner, at(1), PeopleChange{Kind: "aliases", Summary: "改称呼：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", Aliases: []string{"老何"}}}})
	declined := applyPeople(t, s, rawOwner, at(2), PeopleChange{Kind: "me_prompt", Summary: "回答“这是你吗？”：不是",
		Prefs: map[string]string{PrefMePrompt: "declined"}})
	answered := applyPeople(t, s, rawOwner, at(3), PeopleChange{Kind: "me", Summary: "设为我：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", Aliases: []string{"老何"}, IsMe: true}},
		Prefs:  map[string]string{PrefMePrompt: "answered"}})

	he := func() (Person, bool) {
		people, err := s.People(rawOwner)
		if err != nil {
			t.Fatal(err)
		}
		if len(people) == 0 {
			return Person{}, false
		}
		return people[0], true
	}
	pref := func() string {
		prefs, err := s.PeoplePrefs(rawOwner)
		if err != nil {
			t.Fatal(err)
		}
		return prefs[PrefMePrompt]
	}
	steps := []struct {
		want    PeopleOp
		check   func() bool
		explain string
	}{
		{answered, func() bool { p, _ := he(); return !p.IsMe && pref() == "declined" }, "我 cleared, prompt back to declined"},
		{declined, func() bool { p, _ := he(); return slices.Equal(p.Aliases, []string{"老何"}) && pref() == "" }, "prompt unanswered"},
		{aliased, func() bool { p, _ := he(); return p.Aliases != nil && len(p.Aliases) == 0 }, "称呼 back to none"},
		{named, func() bool { _, ok := he(); return !ok }, "何伟 gone"},
	}
	for i, st := range steps {
		// Every field: id, kind, summary and created_at, as ApplyPeopleChange
		// returned them.
		if last, ok, err := s.LastPeopleOp(rawOwner); err != nil || !ok || !reflect.DeepEqual(last, st.want) {
			t.Fatalf("step %d: LastPeopleOp = %+v, %v, %v; want %+v", i, last, ok, err, st.want)
		}
		undone, err := s.UndoPeopleChange(rawOwner, at(10+i))
		want := st.want
		want.UndoneAt = at(10 + i).UTC()
		if err != nil || !reflect.DeepEqual(undone, want) {
			t.Fatalf("step %d: undo = %+v, %v; want %+v", i, undone, err, want)
		}
		if !st.check() {
			t.Fatalf("step %d: after undoing %q: want %s", i, st.want.Summary, st.explain)
		}
		if i == 0 {
			// The before-image is the value only, so the restored "declined"
			// is stamped with the undo time, at(10): 21:40 in Beijing.
			var updated string
			if err := db.QueryRow(`SELECT updated_at FROM people_prefs WHERE owner_user_id = ? AND key = ?`,
				rawOwner, PrefMePrompt).Scan(&updated); err != nil || updated != "2026-10-04T13:40:00Z" {
				t.Fatalf("step 0: restored me_prompt updated_at = %q, %v; want the undo time 2026-10-04T13:40:00Z", updated, err)
			}
		}
	}
	if _, err := s.UndoPeopleChange(rawOwner, at(20)); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("undo after the last op err = %v, want ErrNothingToUndo", err)
	}

	// A new op goes on top; undone ops never come back.
	again := applyPeople(t, s, rawOwner, at(21), PeopleChange{Kind: "name", Summary: "起名：李娜",
		Upsert: []Person{{ID: personLiNa, Name: "李娜"}}})
	if undone, err := s.UndoPeopleChange(rawOwner, at(22)); err != nil || undone.ID != again.ID {
		t.Fatalf("undo = %+v, %v; want the new op %d", undone, err, again.ID)
	}
	if _, err := s.UndoPeopleChange(rawOwner, at(23)); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("err = %v, want ErrNothingToUndo", err)
	}
}

func TestPeopleChangeHookRunsOncePerCommitAfterIt(t *testing.T) {
	s, _ := openRawStore(t)
	var calls int
	var seen []string
	var gens []int64
	s.SetOnPeopleChange(func() {
		calls++
		// PeopleGen has moved before the hook runs (§6.8 step 7).
		gens = append(gens, s.PeopleGen())
		// The change is committed and the connection free: a read works.
		if last, ok, err := s.LastPeopleOp(rawOwner); err == nil && ok {
			seen = append(seen, last.Summary)
		} else {
			seen = append(seen, "")
		}
	})
	apply := func(c PeopleChange) error {
		done := make(chan error, 1)
		go func() {
			_, err := s.ApplyPeopleChange(rawOwner, peopleNow, c)
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("ApplyPeopleChange hung: the hook must run after the commit, outside the transaction")
			return nil
		}
	}

	if err := apply(PeopleChange{Kind: "name", Summary: "起名：何伟", Upsert: []Person{{ID: personHeWei, Name: "何伟"}}}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !slices.Equal(seen, []string{"起名：何伟"}) {
		t.Fatalf("after one change: calls %d, seen %q; want 1 call that sees the committed op", calls, seen)
	}
	if !slices.Equal(gens, []int64{1}) {
		t.Fatalf("PeopleGen seen by the hook = %v, want [1]: it moves before the hook runs", gens)
	}
	if err := apply(PeopleChange{Kind: "remove", Summary: "移出 1 张脸：未命名 #7", Labels: []PeopleLabel{{PhotoID: photoBeach,
		X: 0.1, Y: 0.1, W: 0.1, H: 0.1, Verdict: LabelIsNot, PersonID: personMama, Source: SourceUser}}}); !errors.Is(err, ErrUnknownPerson) {
		t.Fatalf("err = %v, want ErrUnknownPerson", err)
	}
	if calls != 1 {
		t.Fatalf("calls after a refused change = %d, want still 1", calls)
	}
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !slices.Equal(gens, []int64{1, 2}) {
		t.Fatalf("after an undo: calls %d, PeopleGen seen by the hook %v; want 2 calls, seeing [1 2]", calls, gens)
	}
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(2*time.Minute)); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("err = %v, want ErrNothingToUndo", err)
	}
	if calls != 2 {
		t.Fatalf("calls after nothing to undo = %d, want still 2", calls)
	}

	s.SetOnPeopleChange(nil)
	if err := apply(PeopleChange{Kind: "name", Summary: "起名：李娜", Upsert: []Person{{ID: personLiNa, Name: "李娜"}}}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls after the hook was cleared = %d, want still 2", calls)
	}
}

func TestPeopleGenMovesOnEveryCommit(t *testing.T) {
	s, _ := openRawStore(t)
	if g := s.PeopleGen(); g != 0 {
		t.Fatalf("PeopleGen of a new store = %d, want 0", g)
	}
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟"}}})
	if g := s.PeopleGen(); g != 1 {
		t.Fatalf("PeopleGen after a change = %d, want 1", g)
	}
	if _, err := s.ApplyPeopleChange(rawOwner, peopleNow, PeopleChange{Kind: "merge", Summary: "合并：何伟 → 何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", MergedInto: personHeWei}}}); !errors.Is(err, ErrMergeCycle) {
		t.Fatalf("err = %v, want ErrMergeCycle", err)
	}
	if g := s.PeopleGen(); g != 1 {
		t.Fatalf("PeopleGen after a refused change = %d, want 1", g)
	}
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow); err != nil {
		t.Fatal(err)
	}
	if g := s.PeopleGen(); g != 2 {
		t.Fatalf("PeopleGen after an undo = %d, want 2", g)
	}
}

func TestContactAvatarsListsLiveContactsWithAPicture(t *testing.T) {
	s, db := openRawStore(t)
	const jpeg = "/9j/4AAQSkZJRgABAQAAAQABAAD/2Q==" // the phone's thumbnail of itemsWireContact
	he := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	he.Avatar = jpeg
	li := queryContact("8B1C2D3E-4F5A-4B6C-9D7E-0F1A2B3C4D5E", "李娜", "李", "娜", "+86 139-0013-9000")
	wang := queryContact("2C3D4E5F-6A7B-4C8D-9E0F-1A2B3C4D5E6F", "王芳", "王", "芳")
	wang.Avatar = jpeg
	zhao := queryContact("9D8C7B6A-5F4E-4D3C-8B2A-1F0E9D8C7B6A", "赵磊", "赵", "磊")
	zhao.Avatar = jpeg
	querySaveContacts(t, s, rawOwner, rawPhone, he, li, wang, zhao)
	other := queryContact("4E5F6A7B-8C9D-4E0F-9A1B-2C3D4E5F6A7B", "陈静", "陈", "静")
	other.Avatar = jpeg
	querySaveContacts(t, s, rawOwner2, rawPhone2, other)
	// 王芳 was deleted on the phone: the next manifest no longer lists her.
	if _, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, []ManifestItem{
		{Key: he.Key, FP: he.FP}, {Key: li.Key, FP: li.FP}, {Key: zhao.Key, FP: zhao.FP},
	}, queryNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// A stored empty blob is no picture, the same as for Contact.HasAvatar.
	// SaveContacts never writes one (it binds NULL for ""), so set it here.
	if res, err := db.Exec(`UPDATE phone_contacts SET avatar = X'' WHERE item_key = ?`, li.Key); err != nil {
		t.Fatal(err)
	} else if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("test data: gave %d rows an empty avatar, want 李娜's one row", n)
	}

	got, err := s.ContactAvatars(rawOwner)
	if err != nil {
		t.Fatal(err)
	}
	picture, _ := hex.DecodeString(itemsJPEGHex)
	if raw, _ := base64.StdEncoding.DecodeString(jpeg); !slices.Equal(raw, picture) {
		t.Fatal("test data: the base64 avatar is not itemsJPEGHex")
	}
	want := []ContactAvatar{
		{ID: queryContactID(t, s, rawOwner, rawPhone, he.Key), Fingerprint: he.FP, Avatar: picture},
		{ID: queryContactID(t, s, rawOwner, rawPhone, zhao.Key), Fingerprint: zhao.FP, Avatar: picture},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ContactAvatars = %+v\nwant %+v (live, with a non-empty picture, own rows, by id)", got, want)
	}
	var deleted sql.NullString
	if err := db.QueryRow(`SELECT deleted_at FROM phone_contacts WHERE item_key = ?`, wang.Key).Scan(&deleted); err != nil || !deleted.Valid {
		t.Fatalf("test data: 王芳 deleted_at = %v, %v; want her marked deleted", deleted, err)
	}
}

func TestPeopleTimesAreStoredAsUTCText(t *testing.T) {
	s, db := openRawStore(t)
	op := applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：何伟",
		Upsert: []Person{{ID: personHeWei, Name: "何伟", Aliases: []string{"老何", "<何>"}, IsMe: true}},
		Labels: []PeopleLabel{{PhotoID: photoBeach, X: 0.12, Y: 0.3, W: 0.08, H: 0.11, Verdict: LabelIs, PersonID: personHeWei, Source: SourceAnchor}},
		Link:   []PersonLink{{PersonID: personHeWei, Kind: LinkWechat, Ref: wxidLiNa}},
		Prefs:  map[string]string{PrefMePrompt: "answered"},
	})
	const stamp = "2026-10-04T13:30:00Z" // 21:30 in Beijing
	for _, q := range []string{
		`SELECT created_at FROM people`, `SELECT updated_at FROM people`,
		`SELECT created_at FROM people_labels`, `SELECT created_at FROM people_links`,
		`SELECT created_at FROM people_ops`, `SELECT updated_at FROM people_prefs`,
	} {
		var got string
		if err := db.QueryRow(q).Scan(&got); err != nil || got != stamp {
			t.Fatalf("%s = %q, %v; want %q", q, got, err, stamp)
		}
	}
	var aliases, isMe string
	if err := db.QueryRow(`SELECT aliases, typeof(is_me) FROM people`).Scan(&aliases, &isMe); err != nil ||
		aliases != `["老何","<何>"]` || isMe != "integer" {
		t.Fatalf("aliases %q, typeof(is_me) %q, %v; want plain JSON text and an integer flag", aliases, isMe, err)
	}
	people, err := s.People(rawOwner)
	if err != nil || len(people) != 1 || !people[0].CreatedAt.Equal(peopleNow) || people[0].CreatedAt.Location() != time.UTC {
		t.Fatalf("People = %+v, %v; want CreatedAt %v in UTC", people, err, peopleNow)
	}
	if !op.CreatedAt.Equal(peopleNow) || op.CreatedAt.Location() != time.UTC {
		t.Fatalf("op.CreatedAt = %v, want %v in UTC", op.CreatedAt, peopleNow)
	}

	var n int
	var notText string
	if err := db.QueryRow(`SELECT count(*), COALESCE(group_concat(
			CASE WHEN upper(p.type) <> 'TEXT' THEN m.name || '.' || p.name || ' ' || p.type END, ', '), '')
		FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table' AND m.name IN ('people', 'people_labels', 'people_links', 'people_ops', 'people_prefs')
		AND p.name IN ('created_at', 'updated_at', 'undone_at')`).Scan(&n, &notText); err != nil {
		t.Fatal(err)
	}
	if n != 7 || notText != "" {
		t.Fatalf("%d time columns, not TEXT: %q; want 7, all TEXT", n, notText)
	}
}
