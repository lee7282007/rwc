package personal

import (
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// ManifestItem is one record the phone holds: its key and fingerprint.
type ManifestItem struct {
	Key string `json:"key"`
	FP  string `json:"fp"`
}

// ManifestResult answers a manifest.
type ManifestResult struct {
	Need    []string `json:"need"`    // never nil
	Total   int      `json:"total"`   // live rows for owner+device+kind after this call
	Deleted int      `json:"deleted"` // rows newly marked deleted by this call
}

// calendarDeleteHorizon: a calendar row that ended longer ago than this is
// never marked deleted by a manifest; iOS drops old events from the phone
// (D41).
const calendarDeleteHorizon = 14 * 24 * time.Hour

// manifestRow is what ApplyManifest needs of a stored row.
type manifestRow struct {
	id      int64
	key     string
	fp      string
	deleted bool
	settled bool // a manifest may never mark it deleted (D41)
}

// ApplyManifest diffs a phone's full list against what the node holds for
// owner+device+kind. It marks live rows missing from a non-empty list
// deleted (except calendar rows that ended before now-calendarDeleteHorizon),
// clears the mark on listed rows, records the sync, and returns the keys the
// phone must upload. One transaction.
func (s *Store) ApplyManifest(kind Kind, owner, device string, items []ManifestItem, now time.Time) (ManifestResult, error) {
	table := kind.table()
	if table == "" {
		return ManifestResult{}, fmt.Errorf("personal: unknown kind %q", kind)
	}
	want := make(map[string]string, len(items))
	for _, it := range items {
		want[it.Key] = it.FP // a repeated key: the last one wins
	}
	missing := make(map[string]bool, len(want))
	for key := range want {
		missing[key] = true
	}

	tx, err := s.db.Begin()
	if err != nil {
		return ManifestResult{}, err
	}
	defer tx.Rollback()

	rows, err := manifestRows(tx, kind, owner, device, now)
	if err != nil {
		return ManifestResult{}, err
	}
	res := ManifestResult{Need: []string{}}
	var restore, remove []int64
	for _, r := range rows {
		if fp, listed := want[r.key]; listed {
			if r.deleted {
				restore = append(restore, r.id)
			}
			if r.fp != fp {
				res.Need = append(res.Need, r.key)
			}
			delete(missing, r.key)
			res.Total++
			continue
		}
		if r.deleted {
			continue
		}
		if len(want) > 0 && !r.settled {
			remove = append(remove, r.id)
			res.Deleted++
			continue
		}
		res.Total++
	}
	for key := range missing {
		res.Need = append(res.Need, key)
	}
	sort.Strings(res.Need)

	if err := execForIDs(tx, `UPDATE `+table+` SET deleted_at = NULL WHERE id = ?`, restore); err != nil {
		return ManifestResult{}, err
	}
	if err := execForIDs(tx, `UPDATE `+table+` SET deleted_at = ? WHERE id = ?`, remove, fmtUTC(now)); err != nil {
		return ManifestResult{}, err
	}
	if _, err := tx.Exec(`
		INSERT INTO phone_sync_state (owner_user_id, device_id, kind, last_manifest_at, item_count)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(owner_user_id, device_id, kind) DO UPDATE SET
			last_manifest_at = excluded.last_manifest_at, item_count = excluded.item_count`,
		owner, device, string(kind), fmtUTC(now), len(want)); err != nil {
		return ManifestResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ManifestResult{}, err
	}
	if kind == KindCalendar {
		s.eventsChanged()
	}
	return res, nil
}

// manifestRows reads every row owner+device holds for kind, live or not, and
// closes the rows before returning (the tx holds the only connection).
func manifestRows(tx *sql.Tx, kind Kind, owner, device string, now time.Time) ([]manifestRow, error) {
	var rows *sql.Rows
	var err error
	switch kind {
	case KindCalendar:
		// All-day rows compare dates in the node's time zone, timed rows
		// compare UTC instants.
		cut := now.Add(-calendarDeleteHorizon)
		rows, err = tx.Query(`SELECT id, item_key, fingerprint, deleted_at IS NOT NULL,
			CASE WHEN all_day = 1 THEN end_date < ? ELSE end_at < ? END
			FROM phone_events WHERE owner_user_id = ? AND device_id = ?`,
			cut.In(time.Local).Format(dateLayout), fmtUTC(cut), owner, device)
	case KindContacts:
		rows, err = tx.Query(`SELECT id, item_key, fingerprint, deleted_at IS NOT NULL, 0
			FROM phone_contacts WHERE owner_user_id = ? AND device_id = ?`, owner, device)
	default:
		return nil, fmt.Errorf("personal: unknown kind %q", kind)
	}
	if err != nil {
		return nil, err
	}
	var out []manifestRow
	for rows.Next() {
		var r manifestRow
		if err := rows.Scan(&r.id, &r.key, &r.fp, &r.deleted, &r.settled); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	return out, rows.Close()
}

// execForIDs runs one prepared statement per id; lead args come before the id.
func execForIDs(tx *sql.Tx, query string, ids []int64, lead ...any) error {
	if len(ids) == 0 {
		return nil
	}
	stmt, err := tx.Prepare(query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.Exec(append(append([]any{}, lead...), id)...); err != nil {
			return err
		}
	}
	return nil
}

// SyncState is one device's last manifest for a kind.
type SyncState struct {
	DeviceID       string
	Kind           Kind
	LastManifestAt time.Time // UTC
	Count          int       // keys in the last manifest
}

// SyncStates lists the owner's devices that sent a manifest for kind,
// ordered by device id.
func (s *Store) SyncStates(owner string, kind Kind) ([]SyncState, error) {
	rows, err := s.db.Query(`SELECT device_id, last_manifest_at, item_count FROM phone_sync_state
		WHERE owner_user_id = ? AND kind = ? ORDER BY device_id`, owner, string(kind))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncState
	for rows.Next() {
		st := SyncState{Kind: kind}
		var at string
		if err := rows.Scan(&st.DeviceID, &at, &st.Count); err != nil {
			return nil, err
		}
		st.LastManifestAt = parseUTC(at)
		out = append(out, st)
	}
	return out, rows.Err()
}

// StaleAfter: a device whose last manifest for a kind is this much older than
// the owner's newest one no longer shows by default (D40).
const StaleAfter = 30 * 24 * time.Hour

// StaleDevices returns the owner's devices whose last manifest for kind is
// more than StaleAfter before the newest device's. Never nil; a single
// device is never stale.
func (s *Store) StaleDevices(owner string, kind Kind) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT device_id, last_manifest_at FROM phone_sync_state
		WHERE owner_user_id = ? AND kind = ?`, owner, string(kind))
	if err != nil {
		return nil, err
	}
	type synced struct {
		device string
		at     time.Time
	}
	var all []synced
	for rows.Next() {
		var device, at string
		if err := rows.Scan(&device, &at); err != nil {
			rows.Close()
			return nil, err
		}
		if t := parseUTC(at); !t.IsZero() {
			all = append(all, synced{device, t})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var newest time.Time
	for _, d := range all {
		if d.at.After(newest) {
			newest = d.at
		}
	}
	stale := map[string]bool{}
	for _, d := range all {
		if newest.Sub(d.at) > StaleAfter {
			stale[d.device] = true
		}
	}
	return stale, nil
}
