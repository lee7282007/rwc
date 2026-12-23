package faces

import (
	"errors"
	"sort"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
)

// The rules of 人物 ↔ 微信 (spec §5.1, contract D21–D23): a WeChat contact is
// linked to at most one person; the node's own WeChat account belongs to
// "我" without a stored link and is never linked, unlinked or rejected by
// hand; 不是 records that a contact is not a person.

// ErrLinkedElsewhere: Link refuses a WeChat contact another person holds.
// Link returns it as a LinkedElsewhereError, which names that person.
var ErrLinkedElsewhere = errors.New("这个微信联系人已经对上了别的人物")

// ErrSelfAccount: the node's own WeChat account is "我"'s automatically.
var ErrSelfAccount = errors.New("这是本人的微信号，已经自动对上“我”")

// LinkedElsewhereError is Link's refusal of a wxid another person holds;
// errors.Is(err, ErrLinkedElsewhere) is true.
type LinkedElsewhereError struct{ Other string } // Other: the holder's label (name, else 称呼, else 未命名)

func (e LinkedElsewhereError) Error() string {
	return "这个微信联系人已经对上了“" + e.Other + "”，一个微信联系人只能对上一个人；要改，先在" + e.Other + "那里取消对应"
}

// Is makes errors.Is(err, ErrLinkedElsewhere) true for every LinkedElsewhereError.
func (e LinkedElsewhereError) Is(target error) bool { return target == ErrLinkedElsewhere }

// selfLinkName names the "me" person's automatic link.
const selfLinkName = "本人账号"

// selfWxid is the WeChat store's Self() wxid; "" when WeChat is off or the id
// is unknown. A read error also gives "" and is not logged: every read of
// the "me" person asks.
func (s *Service) selfWxid() string {
	if s.c.Wechat == nil {
		return ""
	}
	st := s.c.Wechat()
	if st == nil {
		return ""
	}
	_, wxid, err := st.Self()
	if err != nil {
		return ""
	}
	return wxid
}

// isSelfWechat reports whether l is a WeChat link to the node's own account.
func (s *Service) isSelfWechat(l LinkRef) bool {
	if l.Kind != personal.LinkWechat || l.Ref == "" {
		return false
	}
	return l.Ref == s.selfWxid()
}

// autoLink is the "me" person's link to the node's own WeChat account
// (contract D21): ok only for the effective me while the self wxid is known.
// It is never stored, so no undo takes it away.
func (s *Service) autoLink(v *peopleView, id *identity) (LinkInfo, bool) {
	if v.me != id {
		return LinkInfo{}, false
	}
	wxid := s.selfWxid()
	if wxid == "" {
		return LinkInfo{}, false
	}
	return LinkInfo{Kind: personal.LinkWechat, Ref: wxid, Name: selfLinkName, Auto: true}, true
}

// wechatLinkable checks that the WeChat contact ref may be linked to id
// (contract D22): not the node's own account (ErrSelfAccount), not held by
// another canonical person (LinkedElsewhereError). It returns the 不是 rows
// the link clears: ref on id's person and on each merged member (the store
// skips the ones that are not there). An unnamed group has no person yet,
// so nothing to clear.
func (s *Service) wechatLinkable(v *peopleView, id *identity, ref string) ([]personal.PersonLink, error) {
	if s.isSelfWechat(LinkRef{Kind: personal.LinkWechat, Ref: ref}) {
		return nil, ErrSelfAccount
	}
	own := ""
	if id.person != nil {
		own = id.person.ID
	}
	if holder := v.wxidHolder(ref, own); holder != "" {
		return nil, LinkedElsewhereError{Other: v.holderLabel(holder)}
	}
	if id.person == nil {
		return nil, nil
	}
	out := []personal.PersonLink{{PersonID: id.person.ID, Kind: personal.LinkWechat, Ref: ref}}
	for _, m := range id.others {
		out = append(out, personal.PersonLink{PersonID: m.ID, Kind: personal.LinkWechat, Ref: ref})
	}
	return out, nil
}

// wxidHolder is the canonical id of a person other than own whose link
// rows (its own or a merged member's) hold the WeChat contact ref; "" when
// none does. Rows written before this rule may name several: the smallest
// person id decides.
func (v *peopleView) wxidHolder(ref, own string) string {
	pids := make([]string, 0, len(v.linksOf))
	for pid := range v.linksOf {
		pids = append(pids, pid)
	}
	sort.Strings(pids)
	for _, pid := range pids {
		c, ok := v.canon[pid]
		if !ok || c == own {
			continue
		}
		for _, l := range v.linksOf[pid] {
			if l.Kind == personal.LinkWechat && l.Ref == ref {
				return c
			}
		}
	}
	return ""
}

// holderLabel names a canonical person in a LinkedElsewhereError: its
// effective name, else its first 称呼, else 未命名.
func (v *peopleView) holderLabel(canonical string) string {
	if id := v.byKey[grouping.PersonKey(canonical)]; id != nil {
		switch {
		case id.name != "":
			return id.name
		case len(id.aliases) > 0:
			return id.aliases[0]
		}
	}
	return "未命名"
}

// RejectLink records 不是 for a WeChat contact on key's person (kind must be
// personal.LinkWechat: else ErrBadLinkKind; the self wxid: ErrSelfAccount).
// One op, kind "reject_link", summary "不是：<label> ↔ <contact name>（微信）".
// The contact must be a WeChat friend (not a group) while WeChat is on
// (ErrNoContact), as for Link. An unnamed group becomes a person first, as
// Link makes it one.
func (s *Service) RejectLink(owner, key string, l LinkRef) (WriteResult, error) {
	return s.edit(owner, func(e *peopleEdit) (string, error) {
		l, ok, err := normLink(l)
		if err != nil {
			return "", err
		}
		if l.Kind != personal.LinkWechat {
			return "", ErrBadLinkKind
		}
		id, err := e.find(key)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrNoContact
		}
		if s.isSelfWechat(l) {
			return "", ErrSelfAccount
		}
		name, err := s.linkable(owner, l)
		if err != nil {
			return "", err
		}
		label := summaryLabel(id.name, id.group)
		pid := e.personID(id, nil)
		e.change.Reject = []personal.PersonLink{{PersonID: pid, Kind: l.Kind, Ref: l.Ref}}
		e.change.Kind, e.change.Summary = "reject_link", "不是："+label+" ↔ "+name+"（微信）"
		e.label = name
		return pid, nil
	})
}
