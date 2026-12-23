// Package personal keeps the phone's calendar and contacts in the node's main
// database: the manifest diff that tells the phone what to upload, the
// uploaded items, and the queries the MCP tools answer. It also keeps what
// the user says about the people in their photos (people.go). It imports
// only the standard library and works on the *sql.DB it is given.
package personal

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Store reads and writes the phone_* and people* tables. Its *sql.DB is the
// main database's single connection: inside a transaction only the tx is
// used, and rows are read and closed before the next statement.
type Store struct {
	db *sql.DB
	// home is the owner's home zone setting (SetHomeZone); nil when unset.
	home func() *time.Location
	// peopleGen counts committed people changes and undos (PeopleGen).
	peopleGen atomic.Int64
	// onPeopleChange runs after each of them (SetOnPeopleChange); nil when unset.
	onPeopleChange atomic.Pointer[func()]
	// peopleHooks run after onPeopleChange, in the order added
	// (AddOnPeopleChange); hooksMu guards the slice.
	hooksMu     sync.Mutex
	peopleHooks []func()
	// onEventsChange runs after events are saved or a calendar manifest is
	// applied (SetOnEventsChange); nil when unset.
	onEventsChange atomic.Pointer[func()]
}

// Kind is one kind of phone data; each kind syncs on its own.
type Kind string

const (
	KindCalendar Kind = "calendar"
	KindContacts Kind = "contacts"
)

// table is the kind's item table, "" for an unknown kind.
func (k Kind) table() string {
	switch k {
	case KindCalendar:
		return "phone_events"
	case KindContacts:
		return "phone_contacts"
	}
	return ""
}

// MaxBatchItems caps one items upload (spec: 每批 500 条).
const MaxBatchItems = 500

// storeTimeLayout is how every instant is stored: fixed-width UTC text, so
// text order is time order. Always formatted from a UTC time.
const storeTimeLayout = "2006-01-02T15:04:05Z"

// dateLayout is how all-day dates are stored.
const dateLayout = "2006-01-02"

// phoneSchema is the whole phone-data schema. Every time column is TEXT (never
// DATE or DATETIME), so the driver hands back exactly the text written.
const phoneSchema = `
CREATE TABLE IF NOT EXISTS phone_events (
	id              INTEGER PRIMARY KEY,
	owner_user_id   TEXT NOT NULL DEFAULT '',
	device_id       TEXT NOT NULL,
	item_key        TEXT NOT NULL,
	calendar_id     TEXT NOT NULL DEFAULT '',
	calendar_name   TEXT NOT NULL DEFAULT '',
	account_name    TEXT NOT NULL DEFAULT '',
	title           TEXT NOT NULL DEFAULT '',
	all_day         INTEGER NOT NULL DEFAULT 0,
	start_at        TEXT NOT NULL DEFAULT '',   -- timed: UTC "2006-01-02T15:04:05Z"; all-day: ''
	end_at          TEXT NOT NULL DEFAULT '',
	time_zone       TEXT NOT NULL DEFAULT '',   -- IANA id of a timed event; '' when unknown / all-day
	start_date      TEXT NOT NULL DEFAULT '',   -- all-day: "2006-01-02"; timed: ''
	end_date        TEXT NOT NULL DEFAULT '',   -- all-day: inclusive last day
	sort_at         TEXT NOT NULL DEFAULT '',   -- UTC instant for ordering (D6)
	location        TEXT NOT NULL DEFAULT '',
	notes           TEXT NOT NULL DEFAULT '',
	attendees       TEXT NOT NULL DEFAULT '[]', -- JSON []Attendee
	recurring       INTEGER NOT NULL DEFAULT 0,
	recurrence_rule TEXT NOT NULL DEFAULT '',
	url             TEXT NOT NULL DEFAULT '',
	fingerprint     TEXT NOT NULL DEFAULT '',
	first_synced_at TEXT NOT NULL DEFAULT '',
	updated_at      TEXT NOT NULL DEFAULT '',
	deleted_at      TEXT,                       -- NULL = live
	UNIQUE (owner_user_id, device_id, item_key)
);
CREATE INDEX IF NOT EXISTS idx_phone_events_owner_sort ON phone_events(owner_user_id, sort_at);

CREATE TABLE IF NOT EXISTS phone_contacts (
	id              INTEGER PRIMARY KEY,
	owner_user_id   TEXT NOT NULL DEFAULT '',
	device_id       TEXT NOT NULL,
	item_key        TEXT NOT NULL,
	display_name    TEXT NOT NULL DEFAULT '',
	given_name      TEXT NOT NULL DEFAULT '',
	family_name     TEXT NOT NULL DEFAULT '',
	nickname        TEXT NOT NULL DEFAULT '',
	name_json       TEXT NOT NULL DEFAULT '{}',  -- JSON Name (all name parts)
	company         TEXT NOT NULL DEFAULT '',    -- first organization
	department      TEXT NOT NULL DEFAULT '',
	job_title       TEXT NOT NULL DEFAULT '',
	organizations   TEXT NOT NULL DEFAULT '[]',
	phones          TEXT NOT NULL DEFAULT '[]',
	emails          TEXT NOT NULL DEFAULT '[]',
	addresses       TEXT NOT NULL DEFAULT '[]',
	dates           TEXT NOT NULL DEFAULT '[]',  -- birthdays and other dates
	websites        TEXT NOT NULL DEFAULT '[]',
	social          TEXT NOT NULL DEFAULT '[]',
	relations       TEXT NOT NULL DEFAULT '[]',
	contact_groups  TEXT NOT NULL DEFAULT '[]',  -- JSON []string ("groups" is an SQL keyword)
	avatar          BLOB,                        -- thumbnail bytes as sent; NULL = none
	phones_norm     TEXT NOT NULL DEFAULT '',    -- " n1 n2 " (§9.1)
	search_text     TEXT NOT NULL DEFAULT '',    -- §9.2
	fingerprint     TEXT NOT NULL DEFAULT '',
	first_synced_at TEXT NOT NULL DEFAULT '',
	updated_at      TEXT NOT NULL DEFAULT '',
	deleted_at      TEXT,
	UNIQUE (owner_user_id, device_id, item_key)
);
CREATE INDEX IF NOT EXISTS idx_phone_contacts_owner_name ON phone_contacts(owner_user_id, display_name);

CREATE TABLE IF NOT EXISTS phone_sync_state (
	owner_user_id    TEXT NOT NULL DEFAULT '',
	device_id        TEXT NOT NULL,
	kind             TEXT NOT NULL,              -- 'calendar' | 'contacts'
	last_manifest_at TEXT NOT NULL DEFAULT '',
	item_count       INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (owner_user_id, device_id, kind)
);
`

// Open makes sure the phone_* and people* tables exist in db, the node's main
// database, and returns the store. It is safe to run on every start.
func Open(db *sql.DB) (*Store, error) {
	if err := migrate(db); err != nil {
		return nil, fmt.Errorf("personal: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// migrate creates the tables and indexes; every statement is IF NOT EXISTS.
func migrate(db *sql.DB) error {
	if _, err := db.Exec(phoneSchema); err != nil {
		return err
	}
	_, err := db.Exec(peopleSchema)
	return err
}

// fmtUTC formats t in storeTimeLayout.
func fmtUTC(t time.Time) string { return t.UTC().Format(storeTimeLayout) }

// parseUTC reads a storeTimeLayout value; "" or anything else unreadable
// gives the zero time.
func parseUTC(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(storeTimeLayout, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// escapeLike makes s match literally in a LIKE ... ESCAPE '\' pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// marshalJSON encodes v for a JSON column: "<", ">" and "&" stay as they are
// and there is no trailing newline. The store only passes plain structs and
// slices, which always encode; a failure gives "".
func marshalJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// nonNil turns a nil slice into an empty one, so it encodes as [] not null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
