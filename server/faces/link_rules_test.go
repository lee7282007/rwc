package faces

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// Synthetic WeChat ids (contract §0): the node's own account as its folder
// is named and as its messages carry it, and the friends of the fixture.
const (
	lrAccount = "wxid_test_self_9f3a"
	lrSelf    = "wxid_test_self"
	lrMom     = "wxid_test_mom"
	lrLilei   = "wxid_test_lilei"
	lrNobody  = "wxid_test_nobody"
	lrGroup   = "1001@chatroom"
)

// lrWechat gives the fixture's WeChat store two friends and a group.
func lrWechat(t *testing.T, fx *peopleFixture) {
	t.Helper()
	if err := fx.wc.UpsertContacts([]wechat.Contact{
		{WxID: lrMom, Remark: "老妈", Nick: "测试妈妈"},
		{WxID: lrLilei, Nick: "雷子"},
		{WxID: lrGroup, Nick: "测试家族群", IsGroup: true},
	}); err != nil {
		t.Fatal(err)
	}
}

// lrSetSelf stores one message the node's own account sent and records the
// account, so the store's Self() knows its wxid.
func lrSetSelf(t *testing.T, fx *peopleFixture) {
	t.Helper()
	if _, err := fx.wc.InsertMessages([]wechat.Message{{ChatID: lrMom, LocalID: 1, Sender: lrSelf, Kind: "text",
		Text: "测试消息", SentAt: time.Date(2026, 10, 1, 2, 0, 0, 0, time.UTC)}}); err != nil {
		t.Fatal(err)
	}
	if err := fx.wc.SetSelf(lrAccount); err != nil {
		t.Fatal(err)
	}
	if _, wxid, err := fx.wc.Self(); err != nil || wxid != lrSelf {
		t.Fatalf("Self() wxid = %q, %v; want %s", wxid, err, lrSelf)
	}
}

// lrRejects is the owner's 不是 rows as "<person id> <kind> <ref>".
func lrRejects(t *testing.T, fx *peopleFixture) []string {
	t.Helper()
	rows, err := fx.users.PeopleLinkRejects(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, r := range rows {
		out = append(out, r.PersonID+" "+r.Kind+" "+r.Ref)
	}
	return out
}

func TestLinkRefusesAWechatContactAnotherPersonHolds(t *testing.T) {
	fx := newPeopleFixture(t)
	lrWechat(t, fx)
	mom, err := fx.svc.Rename(pfOwner, fx.key(t, 'B'), "测试妈妈")
	if err != nil {
		t.Fatal(err)
	}
	wx := func(ref string) LinkRef { return LinkRef{Kind: personal.LinkWechat, Ref: ref} }
	if _, err := fx.svc.Link(pfOwner, mom.Key, wx(lrMom)); err != nil {
		t.Fatal(err)
	}
	// The same person may link it again, as before.
	if _, err := fx.svc.Link(pfOwner, mom.Key, wx(lrMom)); err != nil {
		t.Fatalf("link to the same person again: %v", err)
	}

	before := fx.lastOp(t)
	group := fx.key(t, 'F')
	_, err = fx.svc.Link(pfOwner, group, wx(" "+lrMom+" "))
	var held LinkedElsewhereError
	if !errors.As(err, &held) || held.Other != "测试妈妈" || !errors.Is(err, ErrLinkedElsewhere) || !IsRefusal(err) {
		t.Fatalf("link to F = %v, want LinkedElsewhereError naming 测试妈妈", err)
	}
	if want := "这个微信联系人已经对上了“测试妈妈”，一个微信联系人只能对上一个人；要改，先在测试妈妈那里取消对应"; err.Error() != want {
		t.Fatalf("text = %q\nwant %q", err.Error(), want)
	}
	if fx.lastOp(t) != before || fx.key(t, 'F') != group {
		t.Fatal("a refused link wrote, or made F a person")
	}

	// E (李雷, merged into the hidden D) holds 雷子: the holder is the person
	// E is merged into, named by its effective name.
	fx.apply(t, personal.PeopleChange{Kind: "link", Summary: "对上联系人：李雷 ↔ 雷子",
		Link: []personal.PersonLink{{PersonID: pfPersonE, Kind: personal.LinkWechat, Ref: lrLilei}}})
	_, err = fx.svc.Link(pfOwner, mom.Key, wx(lrLilei))
	if want := "这个微信联系人已经对上了“李雷”，一个微信联系人只能对上一个人；要改，先在李雷那里取消对应"; err == nil || err.Error() != want {
		t.Fatalf("link 雷子 to 测试妈妈 = %v\nwant %q", err, want)
	}
	// D itself holds it through E: no conflict.
	if _, err := fx.svc.Link(pfOwner, fx.key(t, 'D'), wx(lrLilei)); err != nil {
		t.Fatalf("link 雷子 to the person E is merged into: %v", err)
	}

	// Phone contacts keep their rule: one contact may stand for two persons.
	contact := personal.ContactItem{Key: "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson", FP: strings.Repeat("cd", 32), DisplayName: "测试阿姨"}
	if _, _, err := fx.users.SaveContacts(pfOwner, pfPhone, []personal.ContactItem{contact}, pfStart); err != nil {
		t.Fatal(err)
	}
	found, _, err := fx.users.SearchContacts(personal.ContactFilter{Owner: pfOwner, Query: "测试阿姨"})
	if err != nil || len(found) != 1 {
		t.Fatalf("contact = %v, %v", found, err)
	}
	ct := LinkRef{Kind: personal.LinkPhoneContact, Ref: pfItoa(found[0].ID)}
	for _, key := range []string{mom.Key, fx.key(t, 'D')} {
		if _, err := fx.svc.Link(pfOwner, key, ct); err != nil {
			t.Fatalf("phone link to %s: %v", key, err)
		}
	}
}

func TestTheSelfAccountIsMesAlone(t *testing.T) {
	fx := newPeopleFixture(t)
	lrWechat(t, fx)
	me, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("测试本人"), IsMe: pfPtr(true)})
	if err != nil {
		t.Fatal(err)
	}
	mom, err := fx.svc.Rename(pfOwner, fx.key(t, 'B'), "测试妈妈")
	if err != nil {
		t.Fatal(err)
	}
	// Before the self wxid is known there is no automatic link.
	if d, err := fx.svc.Detail(pfOwner, me.Key); err != nil || len(d.Links) != 0 {
		t.Fatalf("me's links with the self wxid unknown = %+v, %v; want none", d.Links, err)
	}

	lrSetSelf(t, fx)
	d, err := fx.svc.Detail(pfOwner, me.Key)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(d.Links); string(raw) != `[{"kind":"wechat","ref":"wxid_test_self","name":"本人账号","subtitle":"","auto":true}]` {
		t.Fatalf("me's links = %s", raw)
	}
	auto := []LinkInfo{{Kind: personal.LinkWechat, Ref: lrSelf, Name: "本人账号", Auto: true}}
	list, err := fx.svc.ListPeople(pfOwner, false)
	if err != nil || len(list) == 0 || list[0].Key != me.Key || !reflect.DeepEqual(list[0].Links, auto) {
		t.Fatalf("list_people's me = %+v, %v; want the automatic link", list, err)
	}
	if card, err := fx.svc.PersonCard(pfOwner, me.Key, 1); err != nil || !reflect.DeepEqual(card.Links, auto) {
		t.Fatalf("get_person's me links = %+v, %v", card.Links, err)
	}

	// Another person has none; a stored link's JSON carries no "auto".
	if _, err := fx.svc.Link(pfOwner, mom.Key, LinkRef{Kind: personal.LinkWechat, Ref: lrMom}); err != nil {
		t.Fatal(err)
	}
	d, _ = fx.svc.Detail(pfOwner, mom.Key)
	if raw, _ := json.Marshal(d.Links); string(raw) != `[{"kind":"wechat","ref":"wxid_test_mom","name":"老妈","subtitle":"测试妈妈"}]` {
		t.Fatalf("测试妈妈's links = %s", raw)
	}

	// Nobody may link, unlink or reject it, me included; nothing is written.
	before := fx.lastOp(t)
	self := LinkRef{Kind: personal.LinkWechat, Ref: " " + lrSelf}
	group := fx.key(t, 'F')
	for name, call := range map[string]func() error{
		"link to me":       func() error { _, err := fx.svc.Link(pfOwner, me.Key, self); return err },
		"link to 测试妈妈":     func() error { _, err := fx.svc.Link(pfOwner, mom.Key, self); return err },
		"link to a group":  func() error { _, err := fx.svc.Link(pfOwner, group, self); return err },
		"unlink from me":   func() error { _, err := fx.svc.Unlink(pfOwner, me.Key, self); return err },
		"reject on 测试妈妈":   func() error { _, err := fx.svc.RejectLink(pfOwner, mom.Key, self); return err },
		"unlink from 测试妈妈": func() error { _, err := fx.svc.Unlink(pfOwner, mom.Key, self); return err },
	} {
		if err := call(); !errors.Is(err, ErrSelfAccount) || err.Error() != "这是本人的微信号，已经自动对上“我”" || !IsRefusal(err) {
			t.Errorf("%s: %v, want ErrSelfAccount", name, err)
		}
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused write changed the people data")
	}
	links, err := fx.users.PeopleLinks(pfOwner)
	if err != nil || len(links) != 1 || links[0].Ref != lrMom {
		t.Fatalf("stored links = %+v, %v; want only 测试妈妈's: the automatic link is never stored", links, err)
	}

	// Undo cannot take it away: it is not in the op log.
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	if d, _ := fx.svc.Detail(pfOwner, me.Key); len(d.Links) != 1 || !d.Links[0].Auto {
		t.Fatalf("me's links after an undo = %+v, want the automatic link", d.Links)
	}

	// WeChat off: no automatic link.
	off := NewService(ServiceConfig{Index: fx.idx, Library: fx.db, Files: fx.files, Owner: pfOwner, Info: DefaultInfo, Users: fx.users, Grouper: fx.g})
	if d, err := off.Detail(pfOwner, me.Key); err != nil || len(d.Links) != 0 {
		t.Fatalf("me's links with WeChat off = %+v, %v; want none", d.Links, err)
	}
}

func TestRejectLinkRecordsNotAndUndoes(t *testing.T) {
	fx := newPeopleFixture(t)
	lrWechat(t, fx)
	mom, err := fx.svc.Rename(pfOwner, fx.key(t, 'B'), "测试妈妈")
	if err != nil {
		t.Fatal(err)
	}
	res, err := fx.svc.RejectLink(pfOwner, mom.Key, LinkRef{Kind: personal.LinkWechat, Ref: " " + lrMom + " "})
	if want := (WriteResult{Key: mom.Key, Summary: "不是：测试妈妈 ↔ 老妈（微信）", Label: "老妈"}); err != nil || res != want {
		t.Fatalf("RejectLink = %+v, %v; want %+v", res, err, want)
	}
	if op := fx.lastOp(t); op.Kind != "reject_link" || op.Summary != "不是：测试妈妈 ↔ 老妈（微信）" {
		t.Fatalf("op = %+v, want kind reject_link", op)
	}
	pid := strings.TrimPrefix(mom.Key, "p-")
	if got := lrRejects(t, fx); !reflect.DeepEqual(got, []string{pid + " wechat " + lrMom}) {
		t.Fatalf("rejects = %v", got)
	}
	if links, _ := fx.users.PeopleLinks(pfOwner); len(links) != 0 {
		t.Fatalf("不是 wrote links: %+v", links)
	}
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：不是：测试妈妈 ↔ 老妈（微信）" {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	if got := lrRejects(t, fx); len(got) != 0 {
		t.Fatalf("rejects after undo = %v, want none", got)
	}

	// An unnamed group becomes a person first, as Link makes it one.
	g := pfItoa(fx.group(t, 'F'))
	res, err = fx.svc.RejectLink(pfOwner, "g-"+g, LinkRef{Kind: personal.LinkWechat, Ref: lrMom})
	if err != nil || !strings.HasPrefix(res.Key, "p-") || res.Summary != "不是：未命名 #"+g+" ↔ 老妈（微信）" {
		t.Fatalf("RejectLink on a group = %+v, %v", res, err)
	}
	if got := lrRejects(t, fx); !reflect.DeepEqual(got, []string{strings.TrimPrefix(res.Key, "p-") + " wechat " + lrMom}) {
		t.Fatalf("rejects = %v", got)
	}

	before := fx.lastOp(t)
	for _, c := range []struct {
		l    LinkRef
		want error
	}{
		{LinkRef{Kind: personal.LinkPhoneContact, Ref: "12"}, ErrBadLinkKind},
		{LinkRef{Kind: "email", Ref: "mom@example.com"}, ErrBadLinkKind},
		{LinkRef{Kind: personal.LinkWechat, Ref: "  "}, ErrNoContact},
		{LinkRef{Kind: personal.LinkWechat, Ref: lrNobody}, ErrNoContact},
		{LinkRef{Kind: personal.LinkWechat, Ref: lrGroup}, ErrNoContact},
	} {
		if _, err := fx.svc.RejectLink(pfOwner, mom.Key, c.l); !errors.Is(err, c.want) {
			t.Errorf("RejectLink(%+v) = %v, want %v", c.l, err, c.want)
		}
	}
	if _, err := fx.svc.RejectLink(pfOther, mom.Key, LinkRef{Kind: personal.LinkWechat, Ref: lrMom}); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("RejectLink for another account = %v", err)
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused 不是 changed the people data")
	}
}

func TestLinkClearsTheNotOfThePersonAndItsMembers(t *testing.T) {
	fx := newPeopleFixture(t)
	lrWechat(t, fx)
	mom, err := fx.svc.Rename(pfOwner, fx.key(t, 'B'), "测试妈妈")
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimPrefix(mom.Key, "p-")
	wx := func(ref string) LinkRef { return LinkRef{Kind: personal.LinkWechat, Ref: ref} }
	if _, err := fx.svc.RejectLink(pfOwner, mom.Key, wx(lrMom)); err != nil {
		t.Fatal(err)
	}
	// 是 after 不是: the link clears the 不是, and 撤销 puts it back.
	if _, err := fx.svc.Link(pfOwner, mom.Key, wx(lrMom)); err != nil {
		t.Fatal(err)
	}
	if got := lrRejects(t, fx); len(got) != 0 {
		t.Fatalf("rejects after the link = %v, want none", got)
	}
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	if got := lrRejects(t, fx); !reflect.DeepEqual(got, []string{pid + " wechat " + lrMom}) {
		t.Fatalf("rejects after undoing the link = %v", got)
	}

	// E said 不是 to 雷子 before it was merged into D: linking 雷子 to D clears it.
	fx.apply(t, personal.PeopleChange{Kind: "reject_link", Summary: "不是：李雷 ↔ 雷子（微信）",
		Reject: []personal.PersonLink{{PersonID: pfPersonE, Kind: personal.LinkWechat, Ref: lrLilei}}})
	if _, err := fx.svc.Link(pfOwner, fx.key(t, 'D'), wx(lrLilei)); err != nil {
		t.Fatal(err)
	}
	// Another person's 不是 stays when someone else is linked.
	if _, err := fx.svc.Link(pfOwner, fx.key(t, 'F'), wx(lrMom)); err != nil {
		t.Fatal(err)
	}
	if got := lrRejects(t, fx); !reflect.DeepEqual(got, []string{pid + " wechat " + lrMom}) {
		t.Fatalf("rejects = %v; want only 测试妈妈's", got)
	}
}
