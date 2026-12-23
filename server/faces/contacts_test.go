package faces

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// pickerNow is when the test phone synced its contacts.
var pickerNow = time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)

// Contact keys are iOS CNContact identifiers; the device is the phone's
// identifierForVendor.
const (
	pickerUUID1  = "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC"
	pickerUUID2  = "7B2D9E4F-1A3C-4E5B-8D6F-2C4A6E8B0D1F"
	pickerUUID3  = "C3E5A7B9-2D4F-4A6C-9E8B-1F3D5B7A9C2E"
	pickerUUID4  = "9A8B7C6D-5E4F-4A3B-8C2D-1E0F9A8B7C6D"
	pickerUUID5  = "1D2C3B4A-5F6E-4D7C-8B9A-0F1E2D3C4B5A"
	pickerUUID6  = "E5D4C3B2-A1F0-4E9D-8C7B-6A5F4E3D2C1B"
	pickerDevice = "6F1C2A4B-8D3E-4F5A-9B7C-1D2E3F4A5B6C"
)

// pickerFix is the main database with its personal store.
type pickerFix struct {
	db    *database.DB
	users *personal.Store
}

func newPickerFix(t *testing.T) *pickerFix {
	t.Helper()
	db, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	return &pickerFix{db: db, users: users}
}

// pickerContactItem is a phone contact as the phone sends it, with an avatar
// (nil = none) and a fingerprint that changes with the avatar.
func pickerContactItem(uuid, name, phone string, avatar []byte) personal.ContactItem {
	sum := sha256.Sum256(append([]byte(uuid+name), avatar...))
	c := personal.ContactItem{
		Key: uuid + ":ABPerson", FP: hex.EncodeToString(sum[:]), DisplayName: name,
		Phones: []personal.LabeledValue{}, Emails: []personal.LabeledValue{}, Addresses: []personal.Address{},
		Organizations: []personal.Organization{}, Dates: []personal.ContactDate{}, Websites: []personal.LabeledValue{},
		Social: []personal.LabeledValue{}, Relations: []personal.LabeledValue{}, Groups: []string{},
	}
	if phone != "" {
		c.Phones = []personal.LabeledValue{{Value: phone, Label: "mobile"}}
	}
	if avatar != nil {
		c.Avatar = base64.StdEncoding.EncodeToString(avatar)
	}
	return c
}

// save syncs contacts of owner u1 from the test phone.
func (f *pickerFix) save(t *testing.T, items ...personal.ContactItem) {
	t.Helper()
	if saved, rejected, err := f.users.SaveContacts("u1", pickerDevice, items, pickerNow); err != nil || saved != len(items) {
		t.Fatalf("SaveContacts = %d, %v, %v", saved, rejected, err)
	}
}

// id is a saved contact's ct id.
func (f *pickerFix) id(t *testing.T, name string) int64 {
	t.Helper()
	found, _, err := f.users.SearchContacts(personal.ContactFilter{Owner: "u1", Query: name})
	if err != nil || len(found) != 1 {
		t.Fatalf("contact %s: %v, %v", name, found, err)
	}
	return found[0].ID
}

// pickerWechat is a WeChat store as sync fills it: a remarked friend, a
// friend known by nickname, a group and an official account.
func pickerWechat(t *testing.T) *wechat.Store {
	t.Helper()
	ws, err := wechat.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	if err := ws.UpsertContacts([]wechat.Contact{
		{WxID: "wxid_8k2m4n6p8q1r21", Remark: "王秀兰", Nick: "兰兰"},
		{WxID: "wxid_9z8y7x6w5v4u22", Nick: "小王同学"},
		{WxID: "25984984325@chatroom", Nick: "王家亲戚群", IsGroup: true},
		{WxID: "gh_3dfda90e39d6", Nick: "王府井百货"},
	}); err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestSearchContactsWithNoPhoneContactsAndWechatOff(t *testing.T) {
	f := newPickerFix(t)
	svc := NewService(ServiceConfig{Owner: "u1", Users: f.users})
	got, err := svc.SearchContacts("u1", "王")
	if err != nil {
		t.Fatalf("SearchContacts: %v", err)
	}
	if !got.PhoneAvailable || got.Phone == nil || len(got.Phone) != 0 {
		t.Fatalf("phone half = %v %#v, want available and empty (not nil)", got.PhoneAvailable, got.Phone)
	}
	if got.WechatAvailable || got.Wechat == nil || len(got.Wechat) != 0 {
		t.Fatalf("WeChat half = %v %#v, want unavailable and empty (not nil)", got.WechatAvailable, got.Wechat)
	}
	// No personal store, and WeChat on but not started yet (no store).
	svc = NewService(ServiceConfig{Owner: "u1", Wechat: func() *wechat.Store { return nil }})
	got, err = svc.SearchContacts("u1", "王")
	if err != nil || got.PhoneAvailable || got.WechatAvailable || got.Phone == nil || got.Wechat == nil {
		t.Fatalf("no stores: %+v, %v; want both halves unavailable and empty", got, err)
	}
}

func TestSearchContactsFindsPhoneAndWechatPeople(t *testing.T) {
	f := newPickerFix(t)
	boss := pickerContactItem(pickerUUID2, "王建国", "", nil)
	boss.Organizations = []personal.Organization{{Company: "某某科技", Department: "产品部", JobTitle: "产品经理"}}
	f.save(t, pickerContactItem(pickerUUID1, "王秀兰", "+86 138 0013 8000", nil), boss,
		pickerContactItem(pickerUUID3, "李雷", "+86 137 0013 7000", nil))
	momID, bossID := f.id(t, "王秀兰"), f.id(t, "王建国")
	ws := pickerWechat(t)
	svc := NewService(ServiceConfig{Owner: "u1", Users: f.users, Wechat: func() *wechat.Store { return ws }})

	got, err := svc.SearchContacts("u1", " 王 ")
	if err != nil {
		t.Fatalf("SearchContacts: %v", err)
	}
	wantPhone := []ContactCandidate{
		{Kind: "phone_contact", Ref: strconv.FormatInt(bossID, 10), Name: "王建国", Subtitle: "某某科技"},
		{Kind: "phone_contact", Ref: strconv.FormatInt(momID, 10), Name: "王秀兰", Subtitle: "+86 138 0013 8000"},
	}
	if !got.PhoneAvailable || len(got.Phone) != 2 || got.Phone[0] != wantPhone[0] || got.Phone[1] != wantPhone[1] {
		t.Fatalf("phone half = %+v, want %+v", got.Phone, wantPhone)
	}
	wantWechat := []ContactCandidate{
		{Kind: "wechat", Ref: "wxid_8k2m4n6p8q1r21", Name: "王秀兰", Subtitle: "兰兰"},
		{Kind: "wechat", Ref: "wxid_9z8y7x6w5v4u22", Name: "小王同学", Subtitle: "wxid_9z8y7x6w5v4u22"},
	}
	if !got.WechatAvailable || len(got.Wechat) != 2 || got.Wechat[0] != wantWechat[0] || got.Wechat[1] != wantWechat[1] {
		t.Fatalf("WeChat half = %+v, want %+v (no group, no official account)", got.Wechat, wantWechat)
	}
	got, err = svc.SearchContacts("u1", "13800138000")
	if err != nil || len(got.Phone) != 1 || got.Phone[0].Name != "王秀兰" {
		t.Fatalf("SearchContacts(13800138000) phone half = %+v, %v; want 王秀兰", got.Phone, err)
	}
}

func TestSearchContactsIsTheNodeAccountsOnly(t *testing.T) {
	f := newPickerFix(t)
	svc := NewService(ServiceConfig{Owner: "u1", Users: f.users})
	if _, err := svc.SearchContacts("u2", "王"); !errors.Is(err, ErrOtherAccount) {
		t.Fatalf("SearchContacts as u2 = %v, want ErrOtherAccount", err)
	}
}
