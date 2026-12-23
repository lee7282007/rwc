package personal

import (
	"encoding/base64"
	"slices"
	"strings"
	"time"
)

// Wire types of POST /api/calendar/items and /api/contacts/items. The JSON
// tags are the wire format: the phone sends every key, with "", false or []
// for unused fields.

// Attendee is one invitee of an event. The plugin never includes the
// organizer, so "chair" does not arrive in practice.
type Attendee struct {
	Name   string `json:"name"`
	Email  string `json:"email"`
	Status string `json:"status"` // accepted|declined|tentative|pending|delegated|completed|inProcess|none
	Role   string `json:"role"`   // required|optional|chair|nonParticipant
}

// EventItem is one calendar event occurrence as the phone sends it.
type EventItem struct {
	Key            string     `json:"key"`
	FP             string     `json:"fp"`
	CalendarID     string     `json:"calendar_id"`
	CalendarName   string     `json:"calendar_name"`
	AccountName    string     `json:"account_name"`
	Title          string     `json:"title"`
	AllDay         bool       `json:"all_day"`
	Start          string     `json:"start"` // timed: RFC3339 (phone sends UTC "…Z"); all-day: ""
	End            string     `json:"end"`
	TimeZone       string     `json:"time_zone"`
	StartDate      string     `json:"start_date"` // all-day: "2006-01-02"; timed: ""
	EndDate        string     `json:"end_date"`   // all-day: inclusive last day
	Location       string     `json:"location"`
	Notes          string     `json:"notes"`
	Attendees      []Attendee `json:"attendees"`
	Recurring      bool       `json:"recurring"`
	RecurrenceRule string     `json:"recurrence_rule"`
	URL            string     `json:"url"`
}

// Name holds every name part of a contact.
type Name struct {
	Given          string `json:"given"`
	Middle         string `json:"middle"`
	Family         string `json:"family"`
	Prefix         string `json:"prefix"`
	Suffix         string `json:"suffix"`
	Nickname       string `json:"nickname"`
	PhoneticGiven  string `json:"phonetic_given"`
	PhoneticMiddle string `json:"phonetic_middle"`
	PhoneticFamily string `json:"phonetic_family"`
}

// LabeledValue is one phone (value = number as typed), email (address),
// website (url), social account (username) or relation (name).
type LabeledValue struct {
	Value       string `json:"value"`
	Label       string `json:"label"`        // plugin enum name, e.g. "mobile", "work", "custom"
	CustomLabel string `json:"custom_label"` // user-typed label, "" if none
}

// Address is one postal address of a contact.
type Address struct {
	Formatted   string `json:"formatted"`
	Street      string `json:"street"`
	City        string `json:"city"`
	State       string `json:"state"`
	PostalCode  string `json:"postal_code"`
	Country     string `json:"country"`
	Label       string `json:"label"`
	CustomLabel string `json:"custom_label"`
}

// Organization is one company entry of a contact.
type Organization struct {
	Company    string `json:"company"`
	Department string `json:"department"`
	JobTitle   string `json:"job_title"`
}

// ContactDate is a birthday or another yearly date of a contact.
type ContactDate struct {
	Year        int    `json:"year"` // 0 = unknown
	Month       int    `json:"month"`
	Day         int    `json:"day"`
	Label       string `json:"label"` // birthday|anniversary|other|custom
	CustomLabel string `json:"custom_label"`
}

// ContactItem is one address-book contact as the phone sends it.
type ContactItem struct {
	Key           string         `json:"key"`
	FP            string         `json:"fp"`
	DisplayName   string         `json:"display_name"`
	Name          Name           `json:"name"`
	Phones        []LabeledValue `json:"phones"`
	Emails        []LabeledValue `json:"emails"`
	Addresses     []Address      `json:"addresses"`
	Organizations []Organization `json:"organizations"`
	Dates         []ContactDate  `json:"dates"`
	Websites      []LabeledValue `json:"websites"`
	Social        []LabeledValue `json:"social"`
	Relations     []LabeledValue `json:"relations"`
	Groups        []string       `json:"groups"`
	Avatar        string         `json:"avatar"` // base64.StdEncoding of the thumbnail; "" = none
}

const upsertEventSQL = `
INSERT INTO phone_events (owner_user_id, device_id, item_key, calendar_id, calendar_name, account_name, title,
  all_day, start_at, end_at, time_zone, start_date, end_date, sort_at, location, notes, attendees,
  recurring, recurrence_rule, url, fingerprint, first_synced_at, updated_at, deleted_at)
VALUES (?,?,?,?,?,?,?, ?,?,?,?,?,?,?,?,?,?, ?,?,?,?,?,?,NULL)
ON CONFLICT(owner_user_id, device_id, item_key) DO UPDATE SET
  calendar_id=excluded.calendar_id, calendar_name=excluded.calendar_name, account_name=excluded.account_name,
  title=excluded.title, all_day=excluded.all_day, start_at=excluded.start_at, end_at=excluded.end_at,
  time_zone=excluded.time_zone, start_date=excluded.start_date, end_date=excluded.end_date, sort_at=excluded.sort_at,
  location=excluded.location, notes=excluded.notes, attendees=excluded.attendees, recurring=excluded.recurring,
  recurrence_rule=excluded.recurrence_rule, url=excluded.url, fingerprint=excluded.fingerprint,
  updated_at=excluded.updated_at, deleted_at=NULL`

const upsertContactSQL = `
INSERT INTO phone_contacts (owner_user_id, device_id, item_key, display_name, given_name, family_name, nickname,
  name_json, company, department, job_title, organizations, phones, emails, addresses, dates, websites, social,
  relations, contact_groups, avatar, phones_norm, search_text, fingerprint, first_synced_at, updated_at, deleted_at)
VALUES (?,?,?,?,?,?,?, ?,?,?,?,?,?,?,?,?,?,?, ?,?,?,?,?,?,?,?,NULL)
ON CONFLICT(owner_user_id, device_id, item_key) DO UPDATE SET
  display_name=excluded.display_name, given_name=excluded.given_name, family_name=excluded.family_name,
  nickname=excluded.nickname, name_json=excluded.name_json, company=excluded.company,
  department=excluded.department, job_title=excluded.job_title, organizations=excluded.organizations,
  phones=excluded.phones, emails=excluded.emails, addresses=excluded.addresses, dates=excluded.dates,
  websites=excluded.websites, social=excluded.social, relations=excluded.relations,
  contact_groups=excluded.contact_groups, avatar=excluded.avatar, phones_norm=excluded.phones_norm,
  search_text=excluded.search_text, fingerprint=excluded.fingerprint,
  updated_at=excluded.updated_at, deleted_at=NULL`

// eventTimeCols are an event's stored time columns.
type eventTimeCols struct {
	startAt, endAt, timeZone, startDate, endDate, sortAt string
}

// normalizeEventTimes checks an item's times and turns them into the stored
// columns. A timed event keeps its instants in UTC ("2006-01-02T15:04:05Z")
// and its time zone, and sorts at its start. An all-day event keeps its dates
// and sorts at node-local midnight of its first day (D6). ok is false when a
// time or date is unreadable or the event ends before it starts; zero-length
// events are fine.
func normalizeEventTimes(it EventItem) (cols eventTimeCols, ok bool) {
	if it.AllDay {
		first, err1 := time.ParseInLocation(dateLayout, it.StartDate, time.Local)
		last, err2 := time.ParseInLocation(dateLayout, it.EndDate, time.Local)
		if err1 != nil || err2 != nil || last.Before(first) {
			return eventTimeCols{}, false
		}
		return eventTimeCols{
			startDate: first.Format(dateLayout),
			endDate:   last.Format(dateLayout),
			sortAt:    fmtUTC(first),
		}, true
	}
	start, err1 := time.Parse(time.RFC3339, it.Start)
	end, err2 := time.Parse(time.RFC3339, it.End)
	if err1 != nil || err2 != nil || end.Before(start) {
		return eventTimeCols{}, false
	}
	return eventTimeCols{
		startAt:  fmtUTC(start),
		endAt:    fmtUTC(end),
		timeZone: it.TimeZone,
		sortAt:   fmtUTC(start),
	}, true
}

// SaveEvents upserts a batch. It returns how many were stored and the keys
// of items it refused (never nil): no key or fingerprint, an unreadable time
// or date, or an end before the start. A row already stored for the same
// owner, device and key keeps its id and first_synced_at, takes every other
// field from the item, and loses its deleted mark. One transaction.
func (s *Store) SaveEvents(owner, device string, items []EventItem, now time.Time) (saved int, rejected []string, err error) {
	rejected = []string{}
	stamp := fmtUTC(now)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, rejected, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(upsertEventSQL)
	if err != nil {
		return 0, rejected, err
	}
	defer stmt.Close()
	for _, it := range items {
		times, ok := normalizeEventTimes(it)
		if !ok || it.Key == "" || it.FP == "" {
			rejected = append(rejected, it.Key)
			continue
		}
		if _, err := stmt.Exec(owner, device, it.Key, it.CalendarID, it.CalendarName, it.AccountName, it.Title,
			it.AllDay, times.startAt, times.endAt, times.timeZone, times.startDate, times.endDate, times.sortAt,
			it.Location, it.Notes, marshalJSON(nonNil(it.Attendees)),
			it.Recurring, it.RecurrenceRule, it.URL, it.FP, stamp, stamp); err != nil {
			return 0, rejected, err
		}
		saved++
	}
	if err := tx.Commit(); err != nil {
		return 0, rejected, err
	}
	if saved > 0 {
		s.eventsChanged()
	}
	return saved, rejected, nil
}

// SetOnEventsChange sets fn to run after a SaveEvents call that saved at
// least one item, and after an ApplyManifest of KindCalendar that returned no
// error, outside the transaction, on the caller's goroutine; nil clears.
func (s *Store) SetOnEventsChange(fn func()) {
	if fn == nil {
		s.onEventsChange.Store(nil)
		return
	}
	s.onEventsChange.Store(&fn)
}

// eventsChanged runs the SetOnEventsChange hook, if one is set.
func (s *Store) eventsChanged() {
	if fn := s.onEventsChange.Load(); fn != nil {
		(*fn)()
	}
}

// SaveContacts upserts a batch of contacts, like SaveEvents. An item with no
// key or fingerprint, or an avatar that is not standard base64, is refused.
// The avatar is stored as the decoded bytes (NULL when there is none), the
// first organization fills company, department and job_title, groups are
// stored sorted, and phones_norm and search_text are derived for search.
func (s *Store) SaveContacts(owner, device string, items []ContactItem, now time.Time) (saved int, rejected []string, err error) {
	rejected = []string{}
	stamp := fmtUTC(now)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, rejected, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(upsertContactSQL)
	if err != nil {
		return 0, rejected, err
	}
	defer stmt.Close()
	for _, it := range items {
		if it.Key == "" || it.FP == "" {
			rejected = append(rejected, it.Key)
			continue
		}
		var avatar any // nil binds NULL: no picture
		if it.Avatar != "" {
			raw, decErr := base64.StdEncoding.DecodeString(it.Avatar)
			if decErr != nil {
				rejected = append(rejected, it.Key)
				continue
			}
			avatar = raw
		}
		var org Organization
		if len(it.Organizations) > 0 {
			org = it.Organizations[0]
		}
		groups := slices.Clone(it.Groups)
		slices.Sort(groups)
		if _, err := stmt.Exec(owner, device, it.Key, it.DisplayName, it.Name.Given, it.Name.Family, it.Name.Nickname,
			marshalJSON(it.Name), org.Company, org.Department, org.JobTitle,
			marshalJSON(nonNil(it.Organizations)), marshalJSON(nonNil(it.Phones)), marshalJSON(nonNil(it.Emails)),
			marshalJSON(nonNil(it.Addresses)), marshalJSON(nonNil(it.Dates)), marshalJSON(nonNil(it.Websites)),
			marshalJSON(nonNil(it.Social)), marshalJSON(nonNil(it.Relations)), marshalJSON(nonNil(groups)),
			avatar, phonesNorm(it.Phones), contactSearchText(it), it.FP, stamp, stamp); err != nil {
			return 0, rejected, err
		}
		saved++
	}
	if err := tx.Commit(); err != nil {
		return 0, rejected, err
	}
	return saved, rejected, nil
}

// contactSearchText is the search_text column, one value per line. It holds
// the values §9.2 lists: the display name, the name parts, both joined
// orders of the name and of its phonetic spelling, every organization's
// company, department and job title, and every email address. Empty values
// are left out. This task adds one rule that §9.2 does not state: each value
// is trimmed first, so a joined form that is missing one part is stored as
// the other part, never as " 何" or " ".
func contactSearchText(it ContactItem) string {
	var parts []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	n := it.Name
	add(it.DisplayName)
	add(n.Family + n.Given)
	add(n.Given + " " + n.Family)
	add(n.Given)
	add(n.Middle)
	add(n.Family)
	add(n.Nickname)
	add(n.PhoneticFamily + n.PhoneticGiven)
	add(n.PhoneticGiven + " " + n.PhoneticFamily)
	for _, o := range it.Organizations {
		add(o.Company)
		add(o.Department)
		add(o.JobTitle)
	}
	for _, e := range it.Emails {
		add(e.Value)
	}
	return strings.Join(parts, "\n")
}
