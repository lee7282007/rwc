package personal

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// queryContact is a contact as the phone sends it (§7.3): an iOS
// CNContact identifier as key, every list present, phones labelled mobile.
func queryContact(uuid, display, family, given string, phones ...string) ContactItem {
	c := ContactItem{
		Key: uuid + ":ABPerson", DisplayName: display, Name: Name{Given: given, Family: family},
		Phones: []LabeledValue{}, Emails: []LabeledValue{}, Addresses: []Address{}, Organizations: []Organization{},
		Dates: []ContactDate{}, Websites: []LabeledValue{}, Social: []LabeledValue{}, Relations: []LabeledValue{},
		Groups: []string{},
	}
	for _, p := range phones {
		c.Phones = append(c.Phones, LabeledValue{Value: p, Label: "mobile"})
	}
	c.FP = queryFP(c.Key)
	return c
}

func querySaveContacts(t *testing.T, s *Store, owner, device string, items ...ContactItem) {
	t.Helper()
	saved, rejected, err := s.SaveContacts(owner, device, items, queryNow)
	if err != nil || len(rejected) != 0 || saved != len(items) {
		t.Fatalf("SaveContacts = %d, %v, %v; want all %d saved", saved, rejected, err, len(items))
	}
}

func queryContactID(t *testing.T, s *Store, owner, device, key string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM phone_contacts WHERE owner_user_id = ? AND device_id = ? AND item_key = ?`,
		owner, device, key).Scan(&id); err != nil {
		t.Fatalf("contact %s: %v", key, err)
	}
	return id
}

func queryContactNames(contacts []Contact) []string {
	var out []string
	for _, c := range contacts {
		out = append(out, c.DisplayName)
	}
	return out
}

func TestSearchContactsMatchesNamesCompanyEmailAndPhone(t *testing.T) {
	s := queryStore(t)
	hewei := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	hewei.Phones = append(hewei.Phones, LabeledValue{Value: "010-12345678", Label: "custom", CustomLabel: "工作2"})
	hewei.Name.Nickname = "阿伟"
	hewei.Emails = []LabeledValue{{Value: "hewei@example.com", Label: "work"}}
	hewei.Organizations = []Organization{{Company: "某某科技", Department: "产品部", JobTitle: "产品经理"}}
	yang := queryContact("8C2D6A1E-7B3F-4E9A-A5C4-2F1D0B9E8A76", "杨云鹏", "杨", "云鹏", "139 1234 5678")
	yang.Emails = []LabeledValue{{Value: "yunpeng.yang@example.org", Label: "home"}}
	// Contacts typed given-name first show that way.
	wang := queryContact("E3A9B7C1-2D4F-4A6B-8C0E-5F7A9B1D3C2E", "小明 王", "王", "小明", "+86 186 0000 1111")
	tom := queryContact("5D8F1A3C-9E2B-4C7D-B6A0-1E3F5A7C9B2D", "Tom Smith", "Smith", "Tom", "+1 (415) 555-0132")
	sf := queryContact("B1C3E5A7-9D2F-4B6E-8A0C-3E5F7A9B1C4D", "顺丰速运", "", "", "95338")
	sf.Organizations = []Organization{{Company: "顺丰速运"}}
	querySaveContacts(t, s, "u-1", queryPhoneA, hewei, yang, wang, tom, sf)

	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"", []string{"Tom Smith", "何伟", "小明 王", "杨云鹏", "顺丰速运"}},
		{"何伟", []string{"何伟"}},
		{"王小明", []string{"小明 王"}}, // family + given
		{"阿伟", []string{"何伟"}},    // nickname
		{"某某科技", []string{"何伟"}},
		{"产品经理", []string{"何伟"}},
		{"smith", []string{"Tom Smith"}},
		{"HEWEI@example.com", []string{"何伟"}},
		{"hewei_example", nil}, // "_" is literal, not a wildcard
		{"+86 138-0013-8000", []string{"何伟"}},
		{"13800138000", []string{"何伟"}},
		{"0013 8000", []string{"何伟"}},
		{"8000", []string{"何伟"}}, // 4 digits: matched as a phone
		{"800", nil},             // 3 digits: not a phone query
		{"12345678", []string{"何伟", "杨云鹏"}},
		{"95338", []string{"顺丰速运"}},
		{"4155550132", []string{"Tom Smith"}},
	} {
		got, more, err := s.SearchContacts(ContactFilter{Owner: "u-1", Query: tc.query})
		if err != nil || more {
			t.Fatalf("query %q: more=%v err=%v", tc.query, more, err)
		}
		if names := queryContactNames(got); !slices.Equal(names, tc.want) {
			t.Errorf("query %q: %v, want %v", tc.query, names, tc.want)
		}
	}
}

func TestSearchContactsShowsAPersonOnTwoDevicesOnce(t *testing.T) {
	s := queryStore(t)
	phone := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	querySaveContacts(t, s, "u-1", queryPhoneA, phone)
	// The iPad has the same person with the number typed differently, and a
	// namesake with another number.
	pad := queryContact("7A1B2C3D-4E5F-4A6B-9C8D-0E1F2A3B4C5D", "何伟", "何", "伟", "138 0013 8000")
	namesake := queryContact("9E8D7C6B-5A4F-4E3D-8C2B-1A0F9E8D7C6B", "何伟", "何", "伟", "+86 137-0000-1234")
	querySaveContacts(t, s, "u-1", queryPhoneB, pad, namesake)

	got, more, err := s.SearchContacts(ContactFilter{Owner: "u-1", Query: "何伟"})
	if err != nil || more || len(got) != 2 {
		t.Fatalf("SearchContacts = %+v, more=%v, %v; want the person once and the namesake", got, more, err)
	}
	if got[0].DeviceID != queryPhoneA || got[1].Phones[0].Value != "+86 137-0000-1234" {
		t.Fatalf("got %s / %+v", got[0].DeviceID, got[1].Phones)
	}
	if got, more, err := s.SearchContacts(ContactFilter{Owner: "u-1", Query: "何伟", Limit: 1}); err != nil || len(got) != 1 || !more {
		t.Fatalf("limit 1: %d contacts, more=%v, %v", len(got), more, err)
	}
	// The iPad's copy of the person is not "more".
	if got, more, err := s.SearchContacts(ContactFilter{Owner: "u-1", Query: "何伟", Limit: 2}); err != nil || len(got) != 2 || more {
		t.Fatalf("limit 2: %d contacts, more=%v, %v; want 2 and no more", len(got), more, err)
	}

	// Deleted on the phone (its manifest now lists someone else): with
	// include_deleted the iPad's live copy is the one shown.
	querySync(t, s, KindContacts, "u-1", queryPhoneA, queryNow.Add(time.Hour), "C0FFEE00-1111-4222-8333-444455556666:ABPerson")
	got, _, err = s.SearchContacts(ContactFilter{Owner: "u-1", Query: "何伟", IncludeDeleted: true})
	if err != nil || len(got) != 2 || got[0].DeviceID != queryPhoneB || !got[0].DeletedAt.IsZero() {
		t.Fatalf("include_deleted: %+v, %v; want the iPad's live copy first", got, err)
	}
}

func TestSearchContactsDefaultsToTwentyResults(t *testing.T) {
	s := queryStore(t)
	var items []ContactItem
	for i := 1; i <= 21; i++ {
		items = append(items, queryContact(fmt.Sprintf("%08X-4C2B-4E8A-9D3F-%012X", i, i), fmt.Sprintf("客户%02d", i), "", "",
			fmt.Sprintf("+86 139-0000-%04d", i)))
	}
	querySaveContacts(t, s, "u-1", queryPhoneA, items...)
	got, more, err := s.SearchContacts(ContactFilter{Owner: "u-1"})
	if err != nil || len(got) != 20 || !more || got[0].DisplayName != "客户01" || got[19].DisplayName != "客户20" {
		t.Fatalf("default: %v, more=%v, %v; want 客户01..客户20 and more", queryContactNames(got), more, err)
	}
	if got, more, err := s.SearchContacts(ContactFilter{Owner: "u-1", Limit: 21}); err != nil || len(got) != 21 || more {
		t.Fatalf("limit 21: %d, more=%v, %v", len(got), more, err)
	}
}

func TestSearchContactsHidesDeletedContactsUnlessAsked(t *testing.T) {
	s := queryStore(t)
	keep := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	gone := queryContact("2F4E6A8C-1B3D-4F5A-9E7C-6D8B0A2C4E6F", "丁一", "丁", "一", "+86 139-0000-0000")
	querySaveContacts(t, s, "u-1", queryPhoneA, keep, gone)
	deletedAt := queryNow.Add(time.Hour)
	querySync(t, s, KindContacts, "u-1", queryPhoneA, deletedAt, keep.Key)

	got, _, err := s.SearchContacts(ContactFilter{Owner: "u-1"})
	if err != nil || !slices.Equal(queryContactNames(got), []string{"何伟"}) {
		t.Fatalf("default: %v, %v", queryContactNames(got), err)
	}
	// Live first, then deleted, even though 丁一 sorts before 何伟 by name.
	got, _, err = s.SearchContacts(ContactFilter{Owner: "u-1", IncludeDeleted: true})
	if err != nil || !slices.Equal(queryContactNames(got), []string{"何伟", "丁一"}) {
		t.Fatalf("include_deleted: %v, %v", queryContactNames(got), err)
	}
	if !got[0].DeletedAt.IsZero() || !got[1].DeletedAt.Equal(deletedAt) {
		t.Fatalf("DeletedAt = %v / %v", got[0].DeletedAt, got[1].DeletedAt)
	}
	if got, _, _ := s.SearchContacts(ContactFilter{Owner: "u-1", Query: "丁一"}); len(got) != 0 {
		t.Fatalf("a deleted contact matched by default: %v", queryContactNames(got))
	}
}

func TestContactQueriesSeeOnlyTheOwnersRows(t *testing.T) {
	s := queryStore(t)
	mine := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	mine.Dates = []ContactDate{{Year: 1992, Month: 2, Day: 29, Label: "birthday"}}
	theirs := queryContact("8C2D6A1E-7B3F-4E9A-A5C4-2F1D0B9E8A76", "杨云鹏", "杨", "云鹏", "139 1234 5678")
	theirs.Dates = []ContactDate{{Year: 1988, Month: 10, Day: 3, Label: "birthday"}}
	querySaveContacts(t, s, "u-1", queryPhoneA, mine)
	querySaveContacts(t, s, "u-2", queryPhoneB, theirs)

	if got, _, err := s.SearchContacts(ContactFilter{Owner: "u-2", IncludeDeleted: true}); err != nil ||
		!slices.Equal(queryContactNames(got), []string{"杨云鹏"}) {
		t.Fatalf("u-2 sees %v, %v", queryContactNames(got), err)
	}
	if got, _, _ := s.SearchContacts(ContactFilter{Owner: "u-2", Query: "13800138000"}); len(got) != 0 {
		t.Fatalf("u-2 found u-1's contact by phone: %v", queryContactNames(got))
	}
	if got, _, _ := s.SearchContacts(ContactFilter{Owner: ""}); len(got) != 0 {
		t.Fatalf("an unbound token sees %v", queryContactNames(got))
	}
	id := queryContactID(t, s, "u-1", queryPhoneA, mine.Key)
	if c, err := s.GetContact("u-2", id); err != nil || c != nil {
		t.Fatalf("GetContact(u-2, u-1's id) = %+v, %v; want nil, nil", c, err)
	}
	if got, err := s.DatedContacts("u-2"); err != nil || !slices.Equal(queryContactNames(got), []string{"杨云鹏"}) {
		t.Fatalf("DatedContacts(u-2) = %v, %v", queryContactNames(got), err)
	}
}

func TestContactQueriesLeaveOutDevicesThatStoppedSyncing(t *testing.T) {
	s := queryStore(t)
	// The old iPhone (A) last synced its contacts 31 days before the new
	// one (B). A's copies are saved first, so they have the lower ids.
	oldSync := queryNow.AddDate(0, 0, -31)
	oldHewei := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	oldHewei.Dates = []ContactDate{{Year: 1990, Month: 10, Day: 3, Label: "birthday"}}
	colleague := queryContact("3C5E7A9B-2D4F-4A6C-8E0B-7F9A1C3E5B7D", "旧同事", "", "", "+86 135-0000-2222")
	colleague.Dates = []ContactDate{{Year: 1985, Month: 10, Day: 5, Label: "birthday"}}
	querySync(t, s, KindContacts, "u-1", queryPhoneA, oldSync, oldHewei.Key, colleague.Key)
	querySaveContacts(t, s, "u-1", queryPhoneA, oldHewei, colleague)
	newHewei := queryContact("D4E6F8A0-3B5C-4D7E-9F1A-8B0C2D4E6F8A", "何伟", "何", "伟", "+86 138-0013-8000")
	newHewei.Dates = []ContactDate{{Year: 1990, Month: 10, Day: 3, Label: "birthday"}}
	querySync(t, s, KindContacts, "u-1", queryPhoneB, queryNow, newHewei.Key)
	querySaveContacts(t, s, "u-1", queryPhoneB, newHewei)
	// A still syncs its calendar: staleness is per kind.
	querySync(t, s, KindCalendar, "u-1", queryPhoneA, queryNow, "CAL-1|EV-1|2026-10-02T01:20:00Z")

	got, _, err := s.SearchContacts(ContactFilter{Owner: "u-1"})
	if err != nil || !slices.Equal(queryContactNames(got), []string{"何伟"}) || got[0].DeviceID != queryPhoneB {
		t.Fatalf("default: %+v, %v; want only the new phone's 何伟", got, err)
	}
	got, _, err = s.SearchContacts(ContactFilter{Owner: "u-1", IncludeDeleted: true})
	if err != nil || !slices.Equal(queryContactNames(got), []string{"何伟", "旧同事"}) {
		t.Fatalf("include_deleted: %v, %v", queryContactNames(got), err)
	}
	colleagueID := queryContactID(t, s, "u-1", queryPhoneA, colleague.Key)
	if c, err := s.GetContact("u-1", colleagueID); err != nil || c == nil || c.DeviceID != queryPhoneA {
		t.Fatalf("GetContact of a stale device's row = %+v, %v", c, err)
	}
	dated, err := s.DatedContacts("u-1")
	if err != nil || len(dated) != 1 || dated[0].DeviceID != queryPhoneB {
		t.Fatalf("DatedContacts = %+v, %v; want only the new phone's 何伟", dated, err)
	}
}

func TestGetContactReturnsTheWholeCard(t *testing.T) {
	s := queryStore(t)
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	item := ContactItem{
		Key:         "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson",
		DisplayName: "何伟",
		Name:        Name{Given: "伟", Family: "何", PhoneticGiven: "wei", PhoneticFamily: "he"},
		Phones: []LabeledValue{
			{Value: "+86 138-0013-8000", Label: "mobile"},
			{Value: "010-12345678", Label: "custom", CustomLabel: "工作2"},
		},
		Emails: []LabeledValue{{Value: "hewei@example.com", Label: "work"}},
		Addresses: []Address{{Street: "中关村大街 1 号", City: "北京", State: "北京", PostalCode: "100080",
			Country: "中国", Label: "work"}},
		Organizations: []Organization{{Company: "某某科技", Department: "产品部", JobTitle: "产品经理"}},
		Dates: []ContactDate{
			{Year: 1992, Month: 2, Day: 29, Label: "birthday"},
			{Year: 0, Month: 5, Day: 20, Label: "anniversary"},
		},
		Websites:  []LabeledValue{},
		Social:    []LabeledValue{{Value: "12345", Label: "qq"}},
		Relations: []LabeledValue{},
		Groups:    []string{"朋友", "同事"},
		Avatar:    base64.StdEncoding.EncodeToString(jpeg),
	}
	item.FP = queryFP(item.Key + "v1")
	firstSync := queryNow.Add(-48 * time.Hour)
	if _, _, err := s.SaveContacts("u-1", queryPhoneA, []ContactItem{item}, firstSync); err != nil {
		t.Fatal(err)
	}
	item.Name.Nickname, item.FP = "阿伟", queryFP(item.Key+"v2")
	plain := queryContact("8C2D6A1E-7B3F-4E9A-A5C4-2F1D0B9E8A76", "杨云鹏", "杨", "云鹏", "139 1234 5678")
	querySaveContacts(t, s, "u-1", queryPhoneA, item, plain)
	id := queryContactID(t, s, "u-1", queryPhoneA, item.Key)

	c, err := s.GetContact("u-1", id)
	if err != nil || c == nil {
		t.Fatalf("GetContact = %v, %v", c, err)
	}
	got := *c
	if !got.FirstSyncedAt.Equal(firstSync) || !got.UpdatedAt.Equal(queryNow) || !got.DeletedAt.IsZero() {
		t.Fatalf("times: first %v updated %v deleted %v", got.FirstSyncedAt, got.UpdatedAt, got.DeletedAt)
	}
	got.FirstSyncedAt, got.UpdatedAt = time.Time{}, time.Time{}
	want := Contact{
		ID: id, DeviceID: queryPhoneA, Key: item.Key, DisplayName: "何伟", Name: item.Name,
		Phones: item.Phones, Emails: item.Emails, Addresses: item.Addresses, Organizations: item.Organizations,
		Dates: item.Dates, Websites: []LabeledValue{}, Social: item.Social, Relations: []LabeledValue{},
		Groups: []string{"同事", "朋友"}, HasAvatar: true, PhonesNorm: " 13800138000 01012345678 ",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GetContact =\n%+v\nwant\n%+v", got, want)
	}

	pid := queryContactID(t, s, "u-1", queryPhoneA, plain.Key)
	p, err := s.GetContact("u-1", pid)
	if err != nil || p == nil || p.HasAvatar || p.Emails == nil || p.Dates == nil || p.Groups == nil {
		t.Fatalf("contact without avatar = %+v, %v", p, err)
	}

	// Deleted on the phone: still readable, with the time it went.
	querySync(t, s, KindContacts, "u-1", queryPhoneA, queryNow.Add(time.Hour), plain.Key)
	if c, err := s.GetContact("u-1", id); err != nil || c == nil || !c.DeletedAt.Equal(queryNow.Add(time.Hour)) {
		t.Fatalf("deleted GetContact = %+v, %v", c, err)
	}
	if c, err := s.GetContact("u-1", id+1000); err != nil || c != nil {
		t.Fatalf("missing id: %+v, %v; want nil, nil", c, err)
	}
}

func TestDatedContactsListsLiveContactsThatHaveDates(t *testing.T) {
	s := queryStore(t)
	hewei := queryContact("410FE041-5C4E-48DA-B4DE-04C15EA3DBAC", "何伟", "何", "伟", "+86 138-0013-8000")
	hewei.Dates = []ContactDate{{Year: 1992, Month: 2, Day: 29, Label: "birthday"}, {Year: 0, Month: 5, Day: 20, Label: "anniversary"}}
	noDates := queryContact("8C2D6A1E-7B3F-4E9A-A5C4-2F1D0B9E8A76", "杨云鹏", "杨", "云鹏", "139 1234 5678")
	gone := queryContact("2F4E6A8C-1B3D-4F5A-9E7C-6D8B0A2C4E6F", "丁一", "丁", "一", "+86 139-0000-0000")
	gone.Dates = []ContactDate{{Year: 1988, Month: 10, Day: 1, Label: "birthday"}}
	wed := queryContact("E3A9B7C1-2D4F-4A6B-8C0E-5F7A9B1D3C2E", "王小明", "王", "小明", "+86 186 0000 1111")
	wed.Dates = []ContactDate{{Year: 2016, Month: 6, Day: 18, Label: "custom", CustomLabel: "结婚纪念日"}}
	querySaveContacts(t, s, "u-1", queryPhoneA, hewei, noDates, gone, wed)
	querySync(t, s, KindContacts, "u-1", queryPhoneA, queryNow.Add(time.Hour), hewei.Key, noDates.Key, wed.Key)

	got, err := s.DatedContacts("u-1")
	if err != nil || !slices.Equal(queryContactNames(got), []string{"何伟", "王小明"}) {
		t.Fatalf("DatedContacts = %v, %v; want the live contacts with dates, by id", queryContactNames(got), err)
	}
	if !reflect.DeepEqual(got[0].Dates, hewei.Dates) || got[1].Dates[0].CustomLabel != "结婚纪念日" || got[0].ID == 0 {
		t.Fatalf("dates = %+v / %+v", got[0].Dates, got[1].Dates)
	}
}
