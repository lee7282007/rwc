package wechat

import "testing"

func TestContactByIDIsAnExactLookup(t *testing.T) {
	s := testStore(t)
	if err := s.UpsertContacts([]Contact{
		{WxID: "wxid_k3l9m2p8q1", Remark: "妈", Nick: "秀兰"},
		{WxID: "wxid_k3l9m2p8q12", Nick: "王秀兰的同事"},
		{WxID: "20761385942@chatroom", Nick: "相亲相爱一家人", IsGroup: true},
	}); err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.ContactByID("wxid_k3l9m2p8q1")
	if err != nil || !ok || c != (Contact{WxID: "wxid_k3l9m2p8q1", Remark: "妈", Nick: "秀兰"}) {
		t.Fatalf("ContactByID = %+v, %v, %v", c, ok, err)
	}
	if c, ok, err := s.ContactByID("20761385942@chatroom"); err != nil || !ok || !c.IsGroup {
		t.Fatalf("group = %+v, %v, %v; want it found and marked a group", c, ok, err)
	}
	// Exact: no prefix, no LIKE wildcards, no case folding.
	for _, id := range []string{"wxid_k3l9m2p8q", "wxid_k3l9m2p8q_", "wxid_k3l9m2p8q%", "WXID_K3L9M2P8Q1", ""} {
		if c, ok, err := s.ContactByID(id); err != nil || ok {
			t.Errorf("ContactByID(%q) = %+v, %v, %v; want not found", id, c, ok, err)
		}
	}
}

// pickerContacts is a WeChat contact list as sync stores it: remarked
// friends, a friend known only by nickname, a group, official accounts, and
// a custom wxid that merely starts with "gh".
func pickerContacts(t *testing.T) *Store {
	t.Helper()
	s := testStore(t)
	if err := s.UpsertContacts([]Contact{
		{WxID: "wxid_8k2m4n6p8q1r21", Remark: "王秀兰", Nick: "兰兰"},
		{WxID: "wxid_3c5e7g9i1k3m22", Remark: "王建国", Nick: "建国"},
		{WxID: "wxid_9z8y7x6w5v4u22", Nick: "小王同学"},
		{WxID: "25984984325@chatroom", Nick: "王家亲戚群", IsGroup: true},
		{WxID: "gh_3dfda90e39d6", Nick: "王府井百货"},
		{WxID: "ghost_wang", Nick: "王二"},
		{WxID: "wxid_1a2b3c4d5e6f22", Remark: "赵老师", Nick: "zhao"},
		{WxID: "wxid_0p9o8i7u6y5t22", Nick: "100%靠谱"},
	}); err != nil {
		t.Fatalf("UpsertContacts: %v", err)
	}
	return s
}

func pickerIDs(cs []Contact) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.WxID)
	}
	return out
}

func pickerSame(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestPersonContactsLeavesOutGroupsAndOfficialAccounts(t *testing.T) {
	s := pickerContacts(t)
	got, err := s.PersonContacts("王", 20)
	if err != nil {
		t.Fatalf("PersonContacts: %v", err)
	}
	// Remarked first, by remark (王建国 < 王秀兰 in code point order), then
	// the rest by nick (小王同学 < 王二). "ghost_wang" is a person: only
	// "gh_" marks an official account.
	want := []string{"wxid_3c5e7g9i1k3m22", "wxid_8k2m4n6p8q1r21", "wxid_9z8y7x6w5v4u22", "ghost_wang"}
	if ids := pickerIDs(got); !pickerSame(ids, want) {
		t.Fatalf("PersonContacts(王) = %v, want %v", ids, want)
	}
	if got[1].Remark != "王秀兰" || got[1].Nick != "兰兰" || got[3].Remark != "" || got[3].Nick != "王二" {
		t.Fatalf("PersonContacts(王) rows = %+v, want remark and nick read back", got)
	}
}

func TestPersonContactsMatchesWxidRemarkAndNickLiterally(t *testing.T) {
	s := pickerContacts(t)
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"8k2m4n6p", []string{"wxid_8k2m4n6p8q1r21"}}, // wxid
		{"赵", []string{"wxid_1a2b3c4d5e6f22"}},        // remark
		{"兰兰", []string{"wxid_8k2m4n6p8q1r21"}},       // nick
		{"%", []string{"wxid_0p9o8i7u6y5t22"}},        // a literal %, not "anything"
		{"王_", []string{}},                            // a literal _: no name holds "王_"
		{"  赵老师  ", []string{"wxid_1a2b3c4d5e6f22"}},  // trimmed
		{"李", []string{}},                             // nobody
	} {
		got, err := s.PersonContacts(c.query, 20)
		if err != nil {
			t.Fatalf("PersonContacts(%q): %v", c.query, err)
		}
		if ids := pickerIDs(got); !pickerSame(ids, c.want) {
			t.Errorf("PersonContacts(%q) = %v, want %v", c.query, ids, c.want)
		}
	}
}

func TestPersonContactsListsEveryPersonForAnEmptyQueryUpToTheLimit(t *testing.T) {
	s := pickerContacts(t)
	all, err := s.PersonContacts("", 20)
	if err != nil {
		t.Fatalf("PersonContacts: %v", err)
	}
	want := []string{"wxid_3c5e7g9i1k3m22", "wxid_8k2m4n6p8q1r21", "wxid_1a2b3c4d5e6f22",
		"wxid_0p9o8i7u6y5t22", "wxid_9z8y7x6w5v4u22", "ghost_wang"}
	if ids := pickerIDs(all); !pickerSame(ids, want) {
		t.Fatalf("PersonContacts(\"\") = %v, want %v", ids, want)
	}
	two, err := s.PersonContacts("", 2)
	if err != nil || !pickerSame(pickerIDs(two), want[:2]) {
		t.Fatalf("PersonContacts(\"\", 2) = %v, %v; want %v", pickerIDs(two), err, want[:2])
	}
	none, err := s.PersonContacts("王", 0)
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("PersonContacts(王, 0) = %#v, %v; want an empty list", none, err)
	}
}
