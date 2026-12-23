package faces

import (
	"strconv"
	"strings"

	"github.com/lee7282007/rwc/server/personal"
)

// pickerLimit is how many matches each half of the 对上联系人 picker shows.
const pickerLimit = 20

// ContactCandidate is one row of the 对上联系人 picker; its JSON is a picker
// result (contract §9.3).
type ContactCandidate struct {
	Kind     string `json:"kind"` // personal.LinkPhoneContact | personal.LinkWechat
	Ref      string `json:"ref"`  // phone_contacts.id as decimal text | wxid
	Name     string `json:"name"`
	Subtitle string `json:"subtitle"`
}

// ContactSearch is the picker's two halves. Both lists are never nil.
type ContactSearch struct {
	PhoneAvailable  bool               // Users != nil
	Phone           []ContactCandidate // SearchContacts{Owner, Query, Limit: 20}; Subtitle = first phone, else company
	WechatAvailable bool               // Wechat() != nil
	Wechat          []ContactCandidate // PersonContacts(q, 20); Name = remark else nick; Subtitle = nick when a remark exists, else wxid
}

// SearchContacts is the 对上联系人 picker (D30): phone contacts and, when
// WeChat sync runs, WeChat people (never groups or official accounts) whose
// names contain query; an empty query lists the first of each.
func (s *Service) SearchContacts(owner, query string) (ContactSearch, error) {
	if owner != s.Owner() {
		return ContactSearch{}, ErrOtherAccount
	}
	query = strings.TrimSpace(query)
	out := ContactSearch{Phone: []ContactCandidate{}, Wechat: []ContactCandidate{}}
	if users := s.c.Users; users != nil {
		out.PhoneAvailable = true
		found, _, err := users.SearchContacts(personal.ContactFilter{Owner: owner, Query: query, Limit: pickerLimit})
		if err != nil {
			return ContactSearch{}, err
		}
		for _, c := range found {
			out.Phone = append(out.Phone, ContactCandidate{
				Kind:     personal.LinkPhoneContact,
				Ref:      strconv.FormatInt(c.ID, 10),
				Name:     c.DisplayName,
				Subtitle: pickerPhoneSubtitle(c),
			})
		}
	}
	if s.c.Wechat == nil {
		return out, nil
	}
	store := s.c.Wechat()
	if store == nil {
		return out, nil
	}
	out.WechatAvailable = true
	found, err := store.PersonContacts(query, pickerLimit)
	if err != nil {
		return ContactSearch{}, err
	}
	for _, c := range found {
		name, subtitle := c.Remark, c.WxID
		if name == "" {
			name = c.Nick
		} else {
			subtitle = c.Nick
		}
		if name == "" {
			name = c.WxID
		}
		out.Wechat = append(out.Wechat, ContactCandidate{Kind: personal.LinkWechat, Ref: c.WxID, Name: name, Subtitle: subtitle})
	}
	return out, nil
}

// pickerPhoneSubtitle is a phone contact's second line: its first number,
// else its first company.
func pickerPhoneSubtitle(c personal.Contact) string {
	if len(c.Phones) > 0 && c.Phones[0].Value != "" {
		return c.Phones[0].Value
	}
	if len(c.Organizations) > 0 {
		return c.Organizations[0].Company
	}
	return ""
}
