package personal

import (
	"database/sql"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Synthetic WeChat ids (contract §0): the accounts of 测试妈妈 and 测试爸爸.
const (
	wxidTestMom = "wxid_test_mom"
	wxidTestDad = "wxid_test_dad"
)

// rejectRows dumps people_link_rejects as SQL literals, by person, kind and ref.
func rejectRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	return peopleRows(t, db, "people_link_rejects", "owner_user_id, person_id, kind, ref, op_id, created_at", "person_id, kind, ref")
}

func TestPeopleLinkRejectsAreWrittenOnceAndUndone(t *testing.T) {
	s, db := openRawStore(t)
	var cols int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('people_link_rejects')`).Scan(&cols); err != nil || cols != 6 {
		t.Fatalf("people_link_rejects columns = %d, %v; want 6", cols, err)
	}
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []Person{{ID: personMama, Name: "测试妈妈"}, {ID: personWang, Name: "测试爸爸"}}})
	first := applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "reject_link", Summary: "不是：测试妈妈 ↔ 老爸（微信）",
		Reject: []PersonLink{{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestDad}}})
	firstRow := "people_link_rejects: '" + rawOwner + "'|'" + personMama + "'|'wechat'|'" + wxidTestDad + "'|" +
		strconv.FormatInt(first.ID, 10) + "|'2026-10-04T13:31:00Z'"
	if got := rejectRows(t, db); !reflect.DeepEqual(got, []string{firstRow}) {
		t.Fatalf("rows = %v\nwant [%s]", got, firstRow)
	}

	// The same row again is skipped: it keeps its op and its time. A new row is added.
	second := applyPeople(t, s, rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "reject_link", Summary: "不是：测试爸爸 ↔ 老妈（微信）",
		Reject: []PersonLink{
			{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestDad},
			{PersonID: personWang, Kind: LinkWechat, Ref: wxidTestMom},
		}})
	want := []PersonLink{
		{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestDad, CreatedAt: peopleNow.Add(time.Minute).UTC()},
		{PersonID: personWang, Kind: LinkWechat, Ref: wxidTestMom, CreatedAt: peopleNow.Add(2 * time.Minute).UTC()},
	}
	if got, err := s.PeopleLinkRejects(rawOwner); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("PeopleLinkRejects = %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := s.PeopleLinkRejects(rawOwner2); err != nil || len(got) != 0 {
		t.Fatalf("another owner's rejects = %+v, %v; want none", got, err)
	}

	// Undo is a stack: undoing the second op takes only the row it added.
	if op, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(3*time.Minute)); err != nil || op.ID != second.ID {
		t.Fatalf("undo = %+v, %v; want op %d undone", op, err, second.ID)
	}
	if got := rejectRows(t, db); !reflect.DeepEqual(got, []string{firstRow}) {
		t.Fatalf("rows after undoing the second op = %v\nwant [%s]", got, firstRow)
	}
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := rejectRows(t, db); len(got) != 0 {
		t.Fatalf("rows after undoing both = %v, want none", got)
	}
}

func TestUnrejectDeletesARejectAndUndoPutsItBack(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []Person{{ID: personMama, Name: "测试妈妈"}}})
	applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "reject_link", Summary: "不是：测试妈妈 ↔ 老妈（微信）",
		Reject: []PersonLink{{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestMom}}})
	before := append(peopleState(t, db), rejectRows(t, db)...)

	applyPeople(t, s, rawOwner, peopleNow.Add(2*time.Minute), PeopleChange{Kind: "link", Summary: "对上联系人：测试妈妈 ↔ 老妈",
		Link: []PersonLink{{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestMom}},
		Unreject: []PersonLink{
			{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestMom},
			{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestDad}, // not there: skipped
		}})
	if got, err := s.PeopleLinkRejects(rawOwner); err != nil || len(got) != 0 {
		t.Fatalf("rejects after the link = %+v, %v; want none", got, err)
	}
	if links, err := s.PeopleLinks(rawOwner); err != nil || len(links) != 1 || links[0].Ref != wxidTestMom {
		t.Fatalf("links after the link = %+v, %v", links, err)
	}

	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// The reject is back as it was, with its own op_id and created_at, and the link is gone.
	if after := append(peopleState(t, db), rejectRows(t, db)...); !reflect.DeepEqual(after, before) {
		t.Fatalf("after undo:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}

func TestRejectsRefuseBadRowsAndWriteNothing(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []Person{{ID: personMama, Name: "测试妈妈"}}})
	applyPeople(t, s, rawOwner2, peopleNow, PeopleChange{Kind: "name", Summary: "起名：测试爸爸",
		Upsert: []Person{{ID: personWang, Name: "测试爸爸"}}})
	last, _, err := s.LastPeopleOp(rawOwner)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change PeopleChange
		want   error
	}{
		"a phone contact":          {PeopleChange{Reject: []PersonLink{{PersonID: personMama, Kind: LinkPhoneContact, Ref: "12"}}}, ErrBadLabel},
		"no ref":                   {PeopleChange{Reject: []PersonLink{{PersonID: personMama, Kind: LinkWechat}}}, ErrBadLabel},
		"an unknown kind":          {PeopleChange{Reject: []PersonLink{{PersonID: personMama, Kind: "email", Ref: "mom@example.com"}}}, ErrBadLabel},
		"no such person":           {PeopleChange{Reject: []PersonLink{{PersonID: personHeWei, Kind: LinkWechat, Ref: wxidTestMom}}}, ErrUnknownPerson},
		"another owner's person":   {PeopleChange{Reject: []PersonLink{{PersonID: personWang, Kind: LinkWechat, Ref: wxidTestMom}}}, ErrUnknownPerson},
		"unreject a phone contact": {PeopleChange{Unreject: []PersonLink{{PersonID: personMama, Kind: LinkPhoneContact, Ref: "12"}}}, ErrBadLabel},
	} {
		c.change.Kind, c.change.Summary = "reject_link", "不是：测试妈妈 ↔ 老妈（微信）"
		if _, err := s.ApplyPeopleChange(rawOwner, peopleNow.Add(time.Minute), c.change); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if got := rejectRows(t, db); len(got) != 0 {
		t.Fatalf("refused changes wrote %v", got)
	}
	if now, _, err := s.LastPeopleOp(rawOwner); err != nil || now != last {
		t.Fatalf("last op after the refusals = %+v, %v; want %+v: a refused change logs nothing", now, err, last)
	}
}

// Ops logged before people_link_rejects existed carry no rejects keys in
// their undo record; they undo as before.
func TestUndoRecordsWithoutRejectsStillUndo(t *testing.T) {
	s, db := openRawStore(t)
	applyPeople(t, s, rawOwner, peopleNow, PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []Person{{ID: personMama, Name: "测试妈妈"}}})
	before := peopleState(t, db)
	op := applyPeople(t, s, rawOwner, peopleNow.Add(time.Minute), PeopleChange{Kind: "link", Summary: "对上联系人：测试妈妈 ↔ 老妈",
		Link: []PersonLink{{PersonID: personMama, Kind: LinkWechat, Ref: wxidTestMom}}})
	var hadKeys int
	if err := db.QueryRow(`SELECT json_type(undo, '$.rejects_added') = 'array' AND json_type(undo, '$.rejects_removed') = 'array'
		FROM people_ops WHERE id = ?`, op.ID).Scan(&hadKeys); err != nil || hadKeys != 1 {
		t.Fatalf("a new undo record holds both rejects arrays: %d, %v; want 1", hadKeys, err)
	}
	if _, err := db.Exec(`UPDATE people_ops SET undo = json_remove(undo, '$.rejects_added', '$.rejects_removed') WHERE id = ?`, op.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UndoPeopleChange(rawOwner, peopleNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("undo of a record without the rejects keys: %v", err)
	}
	if after := peopleState(t, db); !reflect.DeepEqual(after, before) {
		t.Fatalf("after undo:\n%s\nwant:\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}
