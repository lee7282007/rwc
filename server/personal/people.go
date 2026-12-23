package personal

// What the user says about the people in their photos: persons with a name,
// 称呼 and the 我 mark, face labels keyed by photo and box (never by an id of
// the rebuildable face index), contact links, the answer to 这是你吗？, and an
// undo log. Each change is one transaction and one undoable op.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

const (
	LabelIs          = "is"
	LabelIsNot       = "is_not"
	LabelNotFace     = "not_face"
	SourceUser       = "user"
	SourceAnchor     = "anchor"
	LinkPhoneContact = "phone_contact"
	LinkWechat       = "wechat"
	PrefMePrompt     = "me_prompt" // values "answered" | "declined"
)

// peopleSchema is the user-authored people data. Like phoneSchema, every
// time column is TEXT holding UTC "2006-01-02T15:04:05Z".
const peopleSchema = `
CREATE TABLE IF NOT EXISTS people (
	id            TEXT PRIMARY KEY,           -- uuid v4, lowercase with dashes (github.com/google/uuid, vendored)
	owner_user_id TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL DEFAULT '',
	aliases       TEXT NOT NULL DEFAULT '[]', -- JSON []string, 称呼
	is_me         INTEGER NOT NULL DEFAULT 0,
	hidden        INTEGER NOT NULL DEFAULT 0,
	merged_into   TEXT NOT NULL DEFAULT '',   -- '' = not merged; else a people.id of the same owner
	created_at    TEXT NOT NULL,              -- UTC 2006-01-02T15:04:05Z
	updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_people_owner ON people(owner_user_id);
CREATE TABLE IF NOT EXISTS people_labels (
	id            INTEGER PRIMARY KEY,
	owner_user_id TEXT NOT NULL DEFAULT '',
	photo_id      TEXT NOT NULL,
	x             REAL NOT NULL,              -- normalized [0,1], top-left origin, oriented preview frame
	y             REAL NOT NULL,
	w             REAL NOT NULL,
	h             REAL NOT NULL,
	verdict       TEXT NOT NULL,              -- 'is' | 'is_not' | 'not_face'
	person_id     TEXT NOT NULL DEFAULT '',   -- '' only for 'not_face'
	source        TEXT NOT NULL,              -- 'user' | 'anchor'
	op_id         INTEGER NOT NULL,           -- people_ops.id that wrote it
	created_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_people_labels_owner_photo ON people_labels(owner_user_id, photo_id);
CREATE TABLE IF NOT EXISTS people_links (
	owner_user_id TEXT NOT NULL DEFAULT '',
	person_id     TEXT NOT NULL,
	kind          TEXT NOT NULL,              -- 'phone_contact' | 'wechat'
	ref           TEXT NOT NULL,              -- phone_contacts.id as decimal text | wxid
	created_at    TEXT NOT NULL,
	PRIMARY KEY (person_id, kind, ref)
);
CREATE TABLE IF NOT EXISTS people_ops (
	id            INTEGER PRIMARY KEY,
	owner_user_id TEXT NOT NULL DEFAULT '',
	kind          TEXT NOT NULL,              -- see PeopleChange.Kind values (§6.8)
	summary       TEXT NOT NULL,              -- shown by 撤销 (§9.4)
	undo          TEXT NOT NULL,              -- JSON undoRecord (§6.8)
	created_at    TEXT NOT NULL,
	undone_at     TEXT                        -- NULL = live
);
CREATE INDEX IF NOT EXISTS idx_people_ops_owner ON people_ops(owner_user_id, id);
CREATE TABLE IF NOT EXISTS people_prefs (
	owner_user_id TEXT NOT NULL DEFAULT '',
	key           TEXT NOT NULL,              -- 'me_prompt'
	value         TEXT NOT NULL,              -- 'answered' | 'declined'
	updated_at    TEXT NOT NULL,
	PRIMARY KEY (owner_user_id, key)
);
CREATE TABLE IF NOT EXISTS people_link_rejects (
  owner_user_id TEXT NOT NULL DEFAULT '',
  person_id     TEXT NOT NULL,   -- the canonical people.id when 不是 was clicked
  kind          TEXT NOT NULL,   -- 'wechat'
  ref           TEXT NOT NULL,   -- wxid
  op_id         INTEGER NOT NULL,-- the people_ops.id that wrote it
  created_at    TEXT NOT NULL,   -- UTC 2006-01-02T15:04:05Z
  PRIMARY KEY (person_id, kind, ref)
);
`

// Person is a person the user named or acted on.
type Person struct {
	ID         string
	Name       string
	Aliases    []string // 称呼; never nil when read
	IsMe       bool
	Hidden     bool
	MergedInto string // "" when not merged
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// PeopleLabel is one verdict on a face, keyed by photo and box.
type PeopleLabel struct {
	ID         int64
	PhotoID    string
	X, Y, W, H float64
	Verdict    string // LabelIs | LabelIsNot | LabelNotFace
	PersonID   string // "" only for LabelNotFace
	Source     string // SourceUser | SourceAnchor
	OpID       int64
	CreatedAt  time.Time
}

// PersonLink ties a person to a phone contact (Ref = phone_contacts.id as
// decimal text) or a WeChat contact (Ref = wxid).
type PersonLink struct {
	PersonID, Kind, Ref string
	CreatedAt           time.Time
}

// PeopleChange is one user action, applied atomically and undoable as a whole.
type PeopleChange struct {
	Kind     string            // "name","aliases","me","unme","hide","unhide","merge","unmerge","remove","split","link","unlink","reject_link","me_prompt"
	Summary  string            // §9.4
	Upsert   []Person          // full rows to create or replace; CreatedAt/UpdatedAt are set by the store
	Side     []Person          // existing rows rewritten as a side effect (a merged member's 称呼 or 我 cleared): replaced like Upsert rows, but their created_at and updated_at stay
	Labels   []PeopleLabel     // inserted; ID, OpID, CreatedAt set by the store
	Link     []PersonLink      // inserted; rows already present are skipped
	Unlink   []PersonLink      // deleted; rows absent are skipped
	Reject   []PersonLink      // inserted into people_link_rejects (Kind must be LinkWechat); rows already present are skipped
	Unreject []PersonLink      // deleted from people_link_rejects; rows absent are skipped
	Prefs    map[string]string // set
}

// PeopleOp is one entry of the undo log.
type PeopleOp struct {
	ID        int64
	Kind      string
	Summary   string
	CreatedAt time.Time
	UndoneAt  time.Time // zero = live
}

// ContactAvatar is a phone contact's picture, for matching it with faces.
type ContactAvatar struct {
	ID          int64
	Fingerprint string
	Avatar      []byte
}

var (
	ErrNothingToUndo = errors.New("personal: nothing to undo")
	ErrUnknownPerson = errors.New("personal: unknown person") // a label, link or merged_into names no person of the owner
	ErrMergeCycle    = errors.New("personal: merge would make a cycle")
	ErrBadLabel      = errors.New("personal: bad label") // bad verdict/source/kind, or box outside [0,1]
)

// boxSlack is how far a label's box may reach past the unit square. Stored
// face boxes are clamped (D36); this only absorbs 4-decimal round trips.
const boxSlack = 0.0001

// personColumns is what the people queries read, in scanPersonRow's order.
const personColumns = `id, name, aliases, is_me, hidden, merged_into, created_at, updated_at`

// personRow is a people row as stored: the before-image an undo writes back.
type personRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Aliases    string `json:"aliases"` // the stored JSON text
	IsMe       bool   `json:"is_me"`
	Hidden     bool   `json:"hidden"`
	MergedInto string `json:"merged_into"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// undoRecord is people_ops.undo: what one op changed. Records written before
// people_link_rejects existed have no rejects keys and undo as before.
type undoRecord struct {
	People         map[string]*personRow `json:"people"`          // before-image by id; nil = the op created the row
	Labels         []int64               `json:"labels"`          // label ids the op inserted
	LinksAdded     []PersonLink          `json:"links_added"`     // links the op inserted
	LinksRemoved   []PersonLink          `json:"links_removed"`   // links the op deleted, with their created_at
	Prefs          map[string]*string    `json:"prefs"`           // value before the op; nil = absent
	RejectsAdded   []rejectRow           `json:"rejects_added"`   // 不是 rows the op inserted
	RejectsRemoved []rejectRow           `json:"rejects_removed"` // 不是 rows the op deleted, as they were
}

// rejectRow is a people_link_rejects row as stored (owner aside): what an
// undo deletes or puts back.
type rejectRow struct {
	PersonID  string `json:"person_id"`
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	OpID      int64  `json:"op_id"`
	CreatedAt string `json:"created_at"`
}

// scanPersonRow reads one row selected with personColumns.
func scanPersonRow(r interface{ Scan(...any) error }) (personRow, error) {
	var p personRow
	err := r.Scan(&p.ID, &p.Name, &p.Aliases, &p.IsMe, &p.Hidden, &p.MergedInto, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// person turns a stored row into a Person.
func (p personRow) person() Person {
	out := Person{ID: p.ID, Name: p.Name, IsMe: p.IsMe, Hidden: p.Hidden, MergedInto: p.MergedInto,
		CreatedAt: parseUTC(p.CreatedAt), UpdatedAt: parseUTC(p.UpdatedAt)}
	decodeStoredJSON(p.Aliases, &out.Aliases)
	out.Aliases = nonNil(out.Aliases)
	return out
}

// ApplyPeopleChange applies c for owner as one transaction and logs it as one
// undoable op. Every row is written as owner's. A merge must name a person
// of owner (rows of this change count) and must not close a cycle
// (ErrMergeCycle); at most one person of owner is 我. Labels, links and
// 不是 rows (Reject) must name a person of owner (ErrUnknownPerson) and be
// well formed (ErrBadLabel; a 不是 or Unreject row is kind LinkWechat with a
// ref). A Side row must name an existing person of owner
// (ErrUnknownPerson). On any error nothing is written. After the commit
// PeopleGen moves and the SetOnPeopleChange hook runs.
func (s *Store) ApplyPeopleChange(owner string, now time.Time, c PeopleChange) (PeopleOp, error) {
	stamp := fmtUTC(now)
	tx, err := s.db.Begin()
	if err != nil {
		return PeopleOp{}, err
	}
	defer tx.Rollback()

	// The op row comes first: every label carries its id.
	res, err := tx.Exec(`INSERT INTO people_ops (owner_user_id, kind, summary, undo, created_at)
		VALUES (?, ?, ?, '{}', ?)`, owner, c.Kind, c.Summary, stamp)
	if err != nil {
		return PeopleOp{}, err
	}
	opID, err := res.LastInsertId()
	if err != nil {
		return PeopleOp{}, err
	}
	undo := undoRecord{People: map[string]*personRow{}, Labels: []int64{},
		LinksAdded: []PersonLink{}, LinksRemoved: []PersonLink{}, Prefs: map[string]*string{},
		RejectsAdded: []rejectRow{}, RejectsRemoved: []rejectRow{}}
	if err := upsertPeople(tx, owner, stamp, c.Upsert, false, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := upsertPeople(tx, owner, stamp, c.Side, true, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := insertLabels(tx, owner, stamp, opID, c.Labels, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := addLinks(tx, owner, stamp, c.Link, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := removeLinks(tx, owner, c.Unlink, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := addRejects(tx, owner, stamp, opID, c.Reject, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := removeRejects(tx, owner, c.Unreject, &undo); err != nil {
		return PeopleOp{}, err
	}
	if err := setPrefs(tx, owner, stamp, c.Prefs, &undo); err != nil {
		return PeopleOp{}, err
	}
	if _, err := tx.Exec(`UPDATE people_ops SET undo = ? WHERE id = ?`, marshalJSON(undo), opID); err != nil {
		return PeopleOp{}, err
	}
	if err := tx.Commit(); err != nil {
		return PeopleOp{}, err
	}
	s.peopleChanged()
	return PeopleOp{ID: opID, Kind: c.Kind, Summary: c.Summary, CreatedAt: parseUTC(stamp)}, nil
}

// upsertPeople writes rows in order (step 1). Each row's before-image is
// kept the first time the change touches it, and a row marked 我 takes it
// from every other person of owner, so the last such row wins. The merge
// checks run once every row is written, so a merge into a person this
// change creates is fine wherever that person stands in the list. Side rows
// (PeopleChange.Side) must exist and keep their updated_at, as clearOtherMe's
// do: the user did not edit them, and updated_at orders a merged person's
// members.
func upsertPeople(tx *sql.Tx, owner, stamp string, rows []Person, side bool, undo *undoRecord) error {
	for _, p := range rows {
		if p.ID == "" {
			return fmt.Errorf("personal: a person without an id")
		}
		before, err := txPerson(tx, owner, p.ID)
		if err != nil {
			return err
		}
		if side && before == nil {
			return ErrUnknownPerson
		}
		if _, seen := undo.People[p.ID]; !seen {
			undo.People[p.ID] = before
		}
		created, updated := stamp, stamp
		if before != nil {
			created = before.CreatedAt
		}
		if side {
			updated = before.UpdatedAt
		}
		if err := putPerson(tx, owner, personRow{ID: p.ID, Name: p.Name, Aliases: marshalJSON(nonNil(p.Aliases)),
			IsMe: p.IsMe, Hidden: p.Hidden, MergedInto: p.MergedInto, CreatedAt: created, UpdatedAt: updated}); err != nil {
			return err
		}
		if p.IsMe {
			if err := clearOtherMe(tx, owner, p.ID, undo); err != nil {
				return err
			}
		}
	}
	for _, p := range rows {
		if err := checkMerge(tx, owner, p.ID); err != nil {
			return err
		}
	}
	return nil
}

// txPerson reads person id in tx: nil when there is none. An id another
// owner holds is ErrUnknownPerson: it is never taken over.
func txPerson(tx *sql.Tx, owner, id string) (*personRow, error) {
	var rowOwner string
	var p personRow
	err := tx.QueryRow(`SELECT owner_user_id, `+personColumns+` FROM people WHERE id = ?`, id).
		Scan(&rowOwner, &p.ID, &p.Name, &p.Aliases, &p.IsMe, &p.Hidden, &p.MergedInto, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rowOwner != owner {
		return nil, ErrUnknownPerson
	}
	return &p, nil
}

// putPerson writes p as owner's row, replacing the row with its id.
func putPerson(tx *sql.Tx, owner string, p personRow) error {
	_, err := tx.Exec(`INSERT INTO people (id, owner_user_id, name, aliases, is_me, hidden, merged_into, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET owner_user_id = excluded.owner_user_id, name = excluded.name,
			aliases = excluded.aliases, is_me = excluded.is_me, hidden = excluded.hidden,
			merged_into = excluded.merged_into, created_at = excluded.created_at, updated_at = excluded.updated_at`,
		p.ID, owner, p.Name, p.Aliases, p.IsMe, p.Hidden, p.MergedInto, p.CreatedAt, p.UpdatedAt)
	return err
}

// checkMerge checks person id's merged_into as written: "" is fine; else it
// names a person of owner other than id, and following merged_into from
// there never comes back to id.
func checkMerge(tx *sql.Tx, owner, id string) error {
	var into string
	if err := tx.QueryRow(`SELECT merged_into FROM people WHERE id = ?`, id).Scan(&into); err != nil {
		return err
	}
	seen := map[string]bool{id: true}
	for at := into; at != ""; {
		if seen[at] {
			return ErrMergeCycle
		}
		seen[at] = true
		var next string
		err := tx.QueryRow(`SELECT merged_into FROM people WHERE id = ? AND owner_user_id = ?`, at, owner).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnknownPerson
		}
		if err != nil {
			return err
		}
		at = next
	}
	return nil
}

// clearOtherMe takes 我 from every other person of owner, keeping their
// before-images. Their updated_at stays: the user did not edit them.
func clearOtherMe(tx *sql.Tx, owner, id string, undo *undoRecord) error {
	rows, err := tx.Query(`SELECT `+personColumns+` FROM people WHERE owner_user_id = ? AND is_me = 1 AND id <> ?`, owner, id)
	if err != nil {
		return err
	}
	var others []personRow
	for rows.Next() {
		p, err := scanPersonRow(rows)
		if err != nil {
			rows.Close()
			return err
		}
		others = append(others, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, p := range others {
		if _, seen := undo.People[p.ID]; !seen {
			before := p
			undo.People[p.ID] = &before
		}
		if _, err := tx.Exec(`UPDATE people SET is_me = 0 WHERE id = ?`, p.ID); err != nil {
			return err
		}
	}
	return nil
}

// checkLabel refuses an unknown verdict or source, a label without a photo,
// a not_face label naming a person, and a box outside the unit square
// (boxSlack aside). The box test is written so that NaN fails it.
func checkLabel(l PeopleLabel) error {
	switch l.Verdict {
	case LabelIs, LabelIsNot:
	case LabelNotFace:
		if l.PersonID != "" {
			return ErrBadLabel
		}
	default:
		return ErrBadLabel
	}
	if l.Source != SourceUser && l.Source != SourceAnchor {
		return ErrBadLabel
	}
	if l.PhotoID == "" {
		return ErrBadLabel
	}
	if !(l.X >= -boxSlack && l.Y >= -boxSlack && l.W > 0 && l.H > 0 &&
		l.X+l.W <= 1+boxSlack && l.Y+l.H <= 1+boxSlack) {
		return ErrBadLabel
	}
	return nil
}

// personOf checks that id is a person of owner.
func personOf(tx *sql.Tx, owner, id string) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM people WHERE id = ? AND owner_user_id = ?`, id, owner).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrUnknownPerson
	}
	return nil
}

// insertLabels inserts labels under opID (step 2) and records their ids.
func insertLabels(tx *sql.Tx, owner, stamp string, opID int64, labels []PeopleLabel, undo *undoRecord) error {
	if len(labels) == 0 {
		return nil
	}
	stmt, err := tx.Prepare(`INSERT INTO people_labels
		(owner_user_id, photo_id, x, y, w, h, verdict, person_id, source, op_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, l := range labels {
		if err := checkLabel(l); err != nil {
			return err
		}
		if l.Verdict != LabelNotFace {
			if err := personOf(tx, owner, l.PersonID); err != nil {
				return err
			}
		}
		res, err := stmt.Exec(owner, l.PhotoID, l.X, l.Y, l.W, l.H, l.Verdict, l.PersonID, l.Source, opID, stamp)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		undo.Labels = append(undo.Labels, id)
	}
	return nil
}

// checkLink refuses an unknown kind or an empty ref.
func checkLink(l PersonLink) error {
	if (l.Kind != LinkPhoneContact && l.Kind != LinkWechat) || l.Ref == "" {
		return ErrBadLabel
	}
	return nil
}

// addLinks inserts each absent link of a person of owner (step 3) and
// records the ones it inserted.
func addLinks(tx *sql.Tx, owner, stamp string, links []PersonLink, undo *undoRecord) error {
	for _, l := range links {
		if err := checkLink(l); err != nil {
			return err
		}
		if err := personOf(tx, owner, l.PersonID); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO people_links (owner_user_id, person_id, kind, ref, created_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT(person_id, kind, ref) DO NOTHING`, owner, l.PersonID, l.Kind, l.Ref, stamp)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 1 {
			undo.LinksAdded = append(undo.LinksAdded,
				PersonLink{PersonID: l.PersonID, Kind: l.Kind, Ref: l.Ref, CreatedAt: parseUTC(stamp)})
		}
	}
	return nil
}

// removeLinks deletes each present link of owner (step 4) and records it
// with its created_at, so an undo puts back the same row.
func removeLinks(tx *sql.Tx, owner string, links []PersonLink, undo *undoRecord) error {
	for _, l := range links {
		if err := checkLink(l); err != nil {
			return err
		}
		var created string
		err := tx.QueryRow(`SELECT created_at FROM people_links
			WHERE owner_user_id = ? AND person_id = ? AND kind = ? AND ref = ?`, owner, l.PersonID, l.Kind, l.Ref).Scan(&created)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM people_links
			WHERE owner_user_id = ? AND person_id = ? AND kind = ? AND ref = ?`, owner, l.PersonID, l.Kind, l.Ref); err != nil {
			return err
		}
		undo.LinksRemoved = append(undo.LinksRemoved,
			PersonLink{PersonID: l.PersonID, Kind: l.Kind, Ref: l.Ref, CreatedAt: parseUTC(created)})
	}
	return nil
}

// checkReject refuses a 不是 row that is not a WeChat contact or has no ref.
func checkReject(r PersonLink) error {
	if r.Kind != LinkWechat || r.Ref == "" {
		return ErrBadLabel
	}
	return nil
}

// addRejects inserts each absent 不是 row of a person of owner under opID and
// records the ones it inserted.
func addRejects(tx *sql.Tx, owner, stamp string, opID int64, rejects []PersonLink, undo *undoRecord) error {
	for _, r := range rejects {
		if err := checkReject(r); err != nil {
			return err
		}
		if err := personOf(tx, owner, r.PersonID); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO people_link_rejects (owner_user_id, person_id, kind, ref, op_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(person_id, kind, ref) DO NOTHING`, owner, r.PersonID, r.Kind, r.Ref, opID, stamp)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 1 {
			undo.RejectsAdded = append(undo.RejectsAdded,
				rejectRow{PersonID: r.PersonID, Kind: r.Kind, Ref: r.Ref, OpID: opID, CreatedAt: stamp})
		}
	}
	return nil
}

// removeRejects deletes each present 不是 row of owner and records it as it
// was (its op_id and created_at), so an undo puts back the same row.
func removeRejects(tx *sql.Tx, owner string, rejects []PersonLink, undo *undoRecord) error {
	for _, r := range rejects {
		if err := checkReject(r); err != nil {
			return err
		}
		row := rejectRow{PersonID: r.PersonID, Kind: r.Kind, Ref: r.Ref}
		err := tx.QueryRow(`SELECT op_id, created_at FROM people_link_rejects
			WHERE owner_user_id = ? AND person_id = ? AND kind = ? AND ref = ?`, owner, r.PersonID, r.Kind, r.Ref).Scan(&row.OpID, &row.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM people_link_rejects
			WHERE owner_user_id = ? AND person_id = ? AND kind = ? AND ref = ?`, owner, r.PersonID, r.Kind, r.Ref); err != nil {
			return err
		}
		undo.RejectsRemoved = append(undo.RejectsRemoved, row)
	}
	return nil
}

// setPrefs sets each pref of owner (step 5), keeping its value before.
func setPrefs(tx *sql.Tx, owner, stamp string, prefs map[string]string, undo *undoRecord) error {
	keys := make([]string, 0, len(prefs))
	for k := range prefs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var old string
		err := tx.QueryRow(`SELECT value FROM people_prefs WHERE owner_user_id = ? AND key = ?`, owner, k).Scan(&old)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			undo.Prefs[k] = nil
		case err != nil:
			return err
		default:
			undo.Prefs[k] = &old
		}
		if err := putPref(tx, owner, k, prefs[k], stamp); err != nil {
			return err
		}
	}
	return nil
}

// putPref sets owner's pref key to value.
func putPref(tx *sql.Tx, owner, key, value, stamp string) error {
	_, err := tx.Exec(`INSERT INTO people_prefs (owner_user_id, key, value, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(owner_user_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		owner, key, value, stamp)
	return err
}

// UndoPeopleChange undoes owner's newest live op as one transaction: it
// deletes the labels, links and 不是 rows the op added, puts back the links
// and 不是 rows it removed, the people rows as they were (deleting the ones
// it created) and the prefs (a restored pref gets updated_at now), and marks
// the op undone.
// Undo is a stack: the undone op stays in the log and is never redone.
// ErrNothingToUndo when owner has no live op. After the commit PeopleGen
// moves and the SetOnPeopleChange hook runs.
func (s *Store) UndoPeopleChange(owner string, now time.Time) (PeopleOp, error) {
	stamp := fmtUTC(now)
	tx, err := s.db.Begin()
	if err != nil {
		return PeopleOp{}, err
	}
	defer tx.Rollback()

	var op PeopleOp
	var created, undoText string
	err = tx.QueryRow(`SELECT id, kind, summary, undo, created_at FROM people_ops
		WHERE owner_user_id = ? AND undone_at IS NULL ORDER BY id DESC LIMIT 1`, owner).
		Scan(&op.ID, &op.Kind, &op.Summary, &undoText, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return PeopleOp{}, ErrNothingToUndo
	}
	if err != nil {
		return PeopleOp{}, err
	}
	var undo undoRecord
	if err := json.Unmarshal([]byte(undoText), &undo); err != nil {
		return PeopleOp{}, fmt.Errorf("personal: undo record of op %d: %w", op.ID, err)
	}

	if err := execForIDs(tx, `DELETE FROM people_labels WHERE owner_user_id = ? AND id = ?`, undo.Labels, owner); err != nil {
		return PeopleOp{}, err
	}
	for _, l := range undo.LinksAdded {
		if _, err := tx.Exec(`DELETE FROM people_links WHERE owner_user_id = ? AND person_id = ? AND kind = ? AND ref = ?`,
			owner, l.PersonID, l.Kind, l.Ref); err != nil {
			return PeopleOp{}, err
		}
	}
	for _, l := range undo.LinksRemoved {
		if _, err := tx.Exec(`INSERT INTO people_links (owner_user_id, person_id, kind, ref, created_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT(person_id, kind, ref) DO NOTHING`,
			owner, l.PersonID, l.Kind, l.Ref, fmtUTC(l.CreatedAt)); err != nil {
			return PeopleOp{}, err
		}
	}
	for _, r := range undo.RejectsAdded {
		if _, err := tx.Exec(`DELETE FROM people_link_rejects WHERE owner_user_id = ? AND person_id = ? AND kind = ? AND ref = ?`,
			owner, r.PersonID, r.Kind, r.Ref); err != nil {
			return PeopleOp{}, err
		}
	}
	for _, r := range undo.RejectsRemoved {
		if _, err := tx.Exec(`INSERT INTO people_link_rejects (owner_user_id, person_id, kind, ref, op_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(person_id, kind, ref) DO NOTHING`,
			owner, r.PersonID, r.Kind, r.Ref, r.OpID, r.CreatedAt); err != nil {
			return PeopleOp{}, err
		}
	}
	ids := make([]string, 0, len(undo.People))
	for id := range undo.People {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if before := undo.People[id]; before == nil {
			_, err = tx.Exec(`DELETE FROM people WHERE owner_user_id = ? AND id = ?`, owner, id)
		} else {
			err = putPerson(tx, owner, *before)
		}
		if err != nil {
			return PeopleOp{}, err
		}
	}
	keys := make([]string, 0, len(undo.Prefs))
	for k := range undo.Prefs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if before := undo.Prefs[k]; before == nil {
			_, err = tx.Exec(`DELETE FROM people_prefs WHERE owner_user_id = ? AND key = ?`, owner, k)
		} else {
			err = putPref(tx, owner, k, *before, stamp)
		}
		if err != nil {
			return PeopleOp{}, err
		}
	}
	if _, err := tx.Exec(`UPDATE people_ops SET undone_at = ? WHERE id = ?`, stamp, op.ID); err != nil {
		return PeopleOp{}, err
	}
	if err := tx.Commit(); err != nil {
		return PeopleOp{}, err
	}
	s.peopleChanged()
	op.CreatedAt, op.UndoneAt = parseUTC(created), parseUTC(stamp)
	return op, nil
}

// People lists every person of owner, merged ones included, by created_at
// then id.
func (s *Store) People(owner string) ([]Person, error) {
	rows, err := s.db.Query(`SELECT `+personColumns+` FROM people WHERE owner_user_id = ? ORDER BY created_at, id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		p, err := scanPersonRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p.person())
	}
	return out, rows.Err()
}

// PeopleLabels lists owner's labels by created_at then id.
func (s *Store) PeopleLabels(owner string) ([]PeopleLabel, error) {
	rows, err := s.db.Query(`SELECT id, photo_id, x, y, w, h, verdict, person_id, source, op_id, created_at
		FROM people_labels WHERE owner_user_id = ? ORDER BY created_at, id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PeopleLabel
	for rows.Next() {
		var l PeopleLabel
		var created string
		if err := rows.Scan(&l.ID, &l.PhotoID, &l.X, &l.Y, &l.W, &l.H, &l.Verdict, &l.PersonID, &l.Source,
			&l.OpID, &created); err != nil {
			return nil, err
		}
		l.CreatedAt = parseUTC(created)
		out = append(out, l)
	}
	return out, rows.Err()
}

// PeopleLinks lists owner's contact links by created_at, then person, kind
// and ref.
func (s *Store) PeopleLinks(owner string) ([]PersonLink, error) {
	rows, err := s.db.Query(`SELECT person_id, kind, ref, created_at FROM people_links
		WHERE owner_user_id = ? ORDER BY created_at, person_id, kind, ref`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonLink
	for rows.Next() {
		var l PersonLink
		var created string
		if err := rows.Scan(&l.PersonID, &l.Kind, &l.Ref, &created); err != nil {
			return nil, err
		}
		l.CreatedAt = parseUTC(created)
		out = append(out, l)
	}
	return out, rows.Err()
}

// PeopleLinkRejects lists owner's 不是 rows (contacts the user said a person
// is not) by created_at, then person, kind and ref.
func (s *Store) PeopleLinkRejects(owner string) ([]PersonLink, error) {
	rows, err := s.db.Query(`SELECT person_id, kind, ref, created_at FROM people_link_rejects
		WHERE owner_user_id = ? ORDER BY created_at, person_id, kind, ref`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonLink
	for rows.Next() {
		var l PersonLink
		var created string
		if err := rows.Scan(&l.PersonID, &l.Kind, &l.Ref, &created); err != nil {
			return nil, err
		}
		l.CreatedAt = parseUTC(created)
		out = append(out, l)
	}
	return out, rows.Err()
}

// PeoplePrefs returns owner's people prefs; never nil.
func (s *Store) PeoplePrefs(owner string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM people_prefs WHERE owner_user_id = ?`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// LastPeopleOp is owner's newest live op, the one 撤销 would undo; ok false
// when there is none.
func (s *Store) LastPeopleOp(owner string) (PeopleOp, bool, error) {
	var op PeopleOp
	var created string
	err := s.db.QueryRow(`SELECT id, kind, summary, created_at FROM people_ops
		WHERE owner_user_id = ? AND undone_at IS NULL ORDER BY id DESC LIMIT 1`, owner).
		Scan(&op.ID, &op.Kind, &op.Summary, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return PeopleOp{}, false, nil
	}
	if err != nil {
		return PeopleOp{}, false, err
	}
	op.CreatedAt = parseUTC(created)
	return op, true, nil
}

// PeopleGen moves after every committed ApplyPeopleChange and
// UndoPeopleChange, so a reader can tell its cached view is stale.
func (s *Store) PeopleGen() int64 { return s.peopleGen.Load() }

// SetOnPeopleChange sets fn to run after every committed ApplyPeopleChange
// and UndoPeopleChange, outside the transaction, on the caller's goroutine.
// nil clears it.
func (s *Store) SetOnPeopleChange(fn func()) {
	if fn == nil {
		s.onPeopleChange.Store(nil)
		return
	}
	s.onPeopleChange.Store(&fn)
}

// AddOnPeopleChange adds fn to run after every committed ApplyPeopleChange
// and UndoPeopleChange, after the SetOnPeopleChange hook, in the order
// added, on the caller's goroutine. fn must not be nil (a nil fn is
// ignored).
func (s *Store) AddOnPeopleChange(fn func()) {
	if fn == nil {
		return
	}
	s.hooksMu.Lock()
	s.peopleHooks = append(s.peopleHooks, fn)
	s.hooksMu.Unlock()
}

// peopleChanged runs after a people commit: PeopleGen moves, then the
// SetOnPeopleChange hook runs, then the AddOnPeopleChange hooks in order.
func (s *Store) peopleChanged() {
	s.peopleGen.Add(1)
	if fn := s.onPeopleChange.Load(); fn != nil {
		(*fn)()
	}
	s.hooksMu.Lock()
	hooks := append([]func(){}, s.peopleHooks...)
	s.hooksMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

// ContactAvatars lists owner's live phone contacts that have a picture, by
// id, with the picture's bytes and the contact's fingerprint.
func (s *Store) ContactAvatars(owner string) ([]ContactAvatar, error) {
	rows, err := s.db.Query(`SELECT id, fingerprint, avatar FROM phone_contacts
		WHERE owner_user_id = ? AND deleted_at IS NULL AND avatar IS NOT NULL AND length(avatar) > 0
		ORDER BY id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContactAvatar
	for rows.Next() {
		var a ContactAvatar
		if err := rows.Scan(&a.ID, &a.Fingerprint, &a.Avatar); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
