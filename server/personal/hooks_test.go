package personal

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// The hooks AddOnPeopleChange adds run after the SetOnPeopleChange hook, in
// the order added, once per committed change or undo, and see the commit.
func TestAddOnPeopleChangeRunsAfterTheSetHookInOrder(t *testing.T) {
	s, _ := openRawStore(t)
	var order []string
	s.SetOnPeopleChange(func() { order = append(order, "set") })
	s.AddOnPeopleChange(func() { order = append(order, "first") })
	s.AddOnPeopleChange(nil) // ignored
	s.AddOnPeopleChange(func() {
		// The change is committed and the connection free: a read works.
		if _, _, err := s.LastPeopleOp(rawOwner); err != nil {
			t.Errorf("LastPeopleOp in a hook: %v", err)
		}
		order = append(order, "second")
	})
	at := time.Date(2026, 10, 9, 21, 30, 0, 0, time.UTC)
	if _, err := s.ApplyPeopleChange(rawOwner, at, PeopleChange{Kind: "name", Summary: "起名：测试妈妈",
		Upsert: []Person{{ID: "0b6f3c1e-8d2a-4f5b-9c7e-000000000001", Name: "测试妈妈"}}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"set", "first", "second"}; !slices.Equal(order, want) {
		t.Fatalf("after a change: %v, want %v", order, want)
	}
	if _, err := s.ApplyPeopleChange(rawOwner, at, PeopleChange{Kind: "remove", Summary: "移出",
		Labels: []PeopleLabel{{PhotoID: "p1", X: 0.1, Y: 0.1, W: 0.1, H: 0.1, Verdict: LabelIsNot,
			PersonID: "0b6f3c1e-8d2a-4f5b-9c7e-00000000ffff", Source: SourceUser}}}); !errors.Is(err, ErrUnknownPerson) {
		t.Fatalf("err = %v, want ErrUnknownPerson", err)
	}
	if len(order) != 3 {
		t.Fatalf("a refused change ran hooks: %v", order)
	}
	if _, err := s.UndoPeopleChange(rawOwner, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"set", "first", "second", "set", "first", "second"}; !slices.Equal(order, want) {
		t.Fatalf("after an undo: %v, want %v", order, want)
	}
}

// The events hook follows saved events and calendar manifests only.
func TestSetOnEventsChangeFollowsSavedEventsAndCalendarManifests(t *testing.T) {
	s, _ := openRawStore(t)
	var calls int
	var listed []int
	s.SetOnEventsChange(func() {
		calls++
		// Committed: the hook reads what was saved.
		evs, _, err := s.ListEvents(EventFilter{Owner: rawOwner, From: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			To: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Limit: 10})
		if err != nil {
			t.Errorf("ListEvents in the hook: %v", err)
		}
		listed = append(listed, len(evs))
	})
	now := time.Date(2026, 10, 9, 8, 0, 0, 0, time.UTC)
	key := "CAL-1|EV-1|2026-09-30T06:00:00Z"
	event := EventItem{Key: key, FP: rawFP(key), CalendarID: "CAL-1", CalendarName: "工作", AccountName: "iCloud",
		Title: "周会", Start: "2026-09-30T06:00:00Z", End: "2026-09-30T07:00:00Z", TimeZone: "Asia/Shanghai", Attendees: []Attendee{}}

	if saved, _, err := s.SaveEvents(rawOwner, rawPhone, []EventItem{event}, now); err != nil || saved != 1 {
		t.Fatalf("SaveEvents = %d, %v", saved, err)
	}
	if calls != 1 || !slices.Equal(listed, []int{1}) {
		t.Fatalf("after a saved event: %d calls, the hook listed %v; want 1 call that sees the event", calls, listed)
	}
	if saved, rejected, err := s.SaveEvents(rawOwner, rawPhone, []EventItem{{Key: "", FP: rawFP("x")}}, now); err != nil || saved != 0 || len(rejected) != 1 {
		t.Fatalf("SaveEvents of a keyless item = %d, %v, %v", saved, rejected, err)
	}
	if calls != 1 {
		t.Fatal("a batch that saved nothing ran the hook")
	}
	if _, err := s.ApplyManifest(KindCalendar, rawOwner, rawPhone, []ManifestItem{{Key: key, FP: rawFP(key)}}, now); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("after a calendar manifest: %d calls, want 2", calls)
	}
	if _, err := s.ApplyManifest(KindContacts, rawOwner, rawPhone, []ManifestItem{{Key: "C-1", FP: rawFP("C-1")}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyManifest(Kind("notes"), rawOwner, rawPhone, nil, now); err == nil {
		t.Fatal("a manifest of an unknown kind was applied")
	}
	if calls != 2 {
		t.Fatalf("a contacts manifest or a failed one ran the hook (%d calls)", calls)
	}
	s.SetOnEventsChange(nil)
	if _, _, err := s.SaveEvents(rawOwner, rawPhone, []EventItem{event}, now); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("a cleared hook ran (%d calls)", calls)
	}
}
