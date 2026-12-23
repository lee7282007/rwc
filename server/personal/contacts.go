package personal

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Contact is one address-book entry as the node holds it. The avatar bytes
// are never read here; HasAvatar says whether there are any.
type Contact struct {
	ID            int64
	DeviceID      string
	Key           string
	DisplayName   string
	Name          Name
	Phones        []LabeledValue // all slices never nil
	Emails        []LabeledValue
	Addresses     []Address
	Organizations []Organization
	Dates         []ContactDate
	Websites      []LabeledValue
	Social        []LabeledValue
	Relations     []LabeledValue
	Groups        []string
	HasAvatar     bool // avatar IS NOT NULL AND length(avatar) > 0
	PhonesNorm    string
	FirstSyncedAt time.Time
	UpdatedAt     time.Time
	DeletedAt     time.Time // zero when live
}

// ContactFilter selects the contacts SearchContacts returns.
type ContactFilter struct {
	Owner          string
	Query          string // "" lists everyone
	IncludeDeleted bool   // also deleted rows and stale devices' rows (D40)
	Limit          int    // <= 0 means 20
}

// contactSelectColumns is what the contact queries read, in scanContactRow's
// order. It leaves out the avatar bytes.
const contactSelectColumns = `id, device_id, item_key, display_name, name_json, phones, emails, addresses,
	organizations, dates, websites, social, relations, contact_groups,
	(avatar IS NOT NULL AND length(avatar) > 0), phones_norm, first_synced_at, updated_at, COALESCE(deleted_at, '')`

// scanContactRow reads one row selected with contactSelectColumns.
func scanContactRow(r interface{ Scan(...any) error }) (Contact, error) {
	var c Contact
	var name, phones, emails, addresses, orgs, dates, websites, social, relations, groups string
	var hasAvatar int
	var firstSynced, updated, deleted string
	if err := r.Scan(&c.ID, &c.DeviceID, &c.Key, &c.DisplayName, &name, &phones, &emails, &addresses,
		&orgs, &dates, &websites, &social, &relations, &groups,
		&hasAvatar, &c.PhonesNorm, &firstSynced, &updated, &deleted); err != nil {
		return Contact{}, err
	}
	decodeStoredJSON(name, &c.Name)
	decodeStoredJSON(phones, &c.Phones)
	decodeStoredJSON(emails, &c.Emails)
	decodeStoredJSON(addresses, &c.Addresses)
	decodeStoredJSON(orgs, &c.Organizations)
	decodeStoredJSON(dates, &c.Dates)
	decodeStoredJSON(websites, &c.Websites)
	decodeStoredJSON(social, &c.Social)
	decodeStoredJSON(relations, &c.Relations)
	decodeStoredJSON(groups, &c.Groups)
	c.Phones = nonNil(c.Phones)
	c.Emails = nonNil(c.Emails)
	c.Addresses = nonNil(c.Addresses)
	c.Organizations = nonNil(c.Organizations)
	c.Dates = nonNil(c.Dates)
	c.Websites = nonNil(c.Websites)
	c.Social = nonNil(c.Social)
	c.Relations = nonNil(c.Relations)
	c.Groups = nonNil(c.Groups)
	c.HasAvatar = hasAvatar != 0
	c.FirstSyncedAt = parseUTC(firstSynced)
	c.UpdatedAt = parseUTC(updated)
	c.DeletedAt = parseUTC(deleted)
	return c, nil
}

// contactDedupeKey is D17's identity: the same name with the same numbers
// is one person however many devices hold it.
func contactDedupeKey(c Contact) string {
	return c.DisplayName + "\x00" + c.PhonesNorm
}

// SearchContacts finds owner's contacts whose names, nickname, company,
// department, job title or email contain Query, or, when Query holds at
// least minPhoneQueryDigits digits, whose numbers contain those digits.
// Results are deduped (D17), live ones first, by name.
func (s *Store) SearchContacts(f ContactFilter) (contacts []Contact, more bool, err error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	// Read before the query: the main database has one connection.
	var stale map[string]bool
	if !f.IncludeDeleted {
		if stale, err = s.StaleDevices(f.Owner, KindContacts); err != nil {
			return nil, false, err
		}
	}
	q := `SELECT ` + contactSelectColumns + ` FROM phone_contacts WHERE owner_user_id = ?`
	args := []any{f.Owner}
	if !f.IncludeDeleted {
		q += ` AND deleted_at IS NULL`
	}
	if query := strings.TrimSpace(f.Query); query != "" {
		like := "%" + escapeLike(query) + "%"
		if digits := NormalizePhone(query); len(digits) >= minPhoneQueryDigits {
			q += ` AND (search_text LIKE ? ESCAPE '\' OR phones_norm LIKE ? ESCAPE '\')`
			args = append(args, like, "%"+digits+"%")
		} else {
			q += ` AND (search_text LIKE ? ESCAPE '\')`
			args = append(args, like)
		}
	}
	q += ` ORDER BY (deleted_at IS NOT NULL), display_name, id`

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	contacts = []Contact{}
	seen := map[string]bool{}
	for rows.Next() {
		c, err := scanContactRow(rows)
		if err != nil {
			return nil, false, err
		}
		// Stale rows go before dedupe, so they never hide a fresh copy.
		if stale[c.DeviceID] {
			continue
		}
		key := contactDedupeKey(c)
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(contacts) == limit {
			more = true
			break
		}
		contacts = append(contacts, c)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return contacts, more, nil
}

// GetContact returns one of owner's contacts by id, deleted or not and from
// a stale device or not; nil, nil when there is none or it is another
// account's.
func (s *Store) GetContact(owner string, id int64) (*Contact, error) {
	c, err := scanContactRow(s.db.QueryRow(`SELECT `+contactSelectColumns+`
		FROM phone_contacts WHERE owner_user_id = ? AND id = ?`, owner, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// DatedContacts returns the owner's live contacts that have at least one
// date (ID, DeviceID, DisplayName, Dates filled), leaving out stale devices
// (D40).
func (s *Store) DatedContacts(owner string) ([]Contact, error) {
	stale, err := s.StaleDevices(owner, KindContacts)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+contactSelectColumns+` FROM phone_contacts
		WHERE owner_user_id = ? AND deleted_at IS NULL AND dates <> '[]' ORDER BY id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Contact{}
	for rows.Next() {
		c, err := scanContactRow(rows)
		if err != nil {
			return nil, err
		}
		if stale[c.DeviceID] || len(c.Dates) == 0 {
			continue
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
