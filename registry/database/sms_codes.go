package database

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// maxCodeAttempts is how many guesses one login code survives. A code has
// six digits, so without a limit it can simply be tried out.
const maxCodeAttempts = 5

// codeLimit allows max codes per window among the rows that match where.
type codeLimit struct {
	where  string
	arg    string
	max    int
	window time.Duration
}

// IssueSMSCode stores a new login code for a phone and voids the earlier ones.
// When too many codes were asked for it stores nothing and returns how long to
// wait. ip may be empty when the caller's address is not known.
func (db *DB) IssueSMSCode(phone, code, ip string, ttl time.Duration) (time.Duration, error) {
	limits := []codeLimit{
		// The clients count down 60 seconds; leave a little slack.
		{"phone = ?", phone, 1, 55 * time.Second},
		{"phone = ?", phone, 5, time.Hour},
		{"phone = ?", phone, 10, 24 * time.Hour},
		// Bounds the bill when many numbers and addresses are used at once.
		{"'' = ?", "", 500, 24 * time.Hour},
	}
	if ip != "" {
		// Generous, because mobile carriers put many phones behind one address.
		limits = append(limits,
			codeLimit{"ip = ?", ip, 30, time.Hour},
			codeLimit{"ip = ?", ip, 100, 24 * time.Hour})
	}

	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var wait time.Duration
	for _, l := range limits {
		// The max-th newest code in the window is the one that has to age out.
		var left int64
		err := tx.QueryRow(`
			SELECT CAST(strftime('%s', created_at) AS INTEGER) + ? - CAST(strftime('%s', 'now') AS INTEGER)
			FROM sms_codes
			WHERE `+l.where+` AND created_at > datetime('now', ?)
			ORDER BY created_at DESC LIMIT 1 OFFSET ?`,
			int(l.window.Seconds()), l.arg, sqlSeconds(-l.window), l.max-1).Scan(&left)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		wait = max(wait, time.Duration(max(left, 1))*time.Second)
	}
	if wait > 0 {
		return wait, nil
	}

	if _, err := tx.Exec(`UPDATE sms_codes SET used = 1 WHERE phone = ? AND used = 0`, phone); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`
		INSERT INTO sms_codes (phone, code, ip, expires_at)
		VALUES (?, ?, ?, datetime('now', ?))`, phone, code, ip, sqlSeconds(ttl)); err != nil {
		return 0, err
	}
	return 0, tx.Commit()
}

// VerifySMSCode checks a login code and uses it up. Every guess counts against
// the phone's current code, whether or not it is right.
func (db *DB) VerifySMSCode(phone, code string) (bool, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var id int64
	var want string
	// datetime() on both sides: older rows hold RFC 3339 times, which compare
	// as text to "later today" for the rest of the day.
	err = tx.QueryRow(`
		SELECT rowid, code FROM sms_codes
		WHERE phone = ? AND used = 0 AND attempts < ? AND datetime(expires_at) > datetime('now')
		ORDER BY rowid DESC LIMIT 1`, phone, maxCodeAttempts).Scan(&id, &want)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ok := subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1
	if _, err := tx.Exec(`UPDATE sms_codes SET attempts = attempts + 1, used = ? WHERE rowid = ?`, ok, id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return ok, nil
}

// CleanExpiredSMSCodes drops codes once no limit counts them any more.
func (db *DB) CleanExpiredSMSCodes() error {
	_, err := db.conn.Exec(`DELETE FROM sms_codes WHERE created_at < datetime('now', '-1 day')`)
	return err
}

func sqlSeconds(d time.Duration) string {
	return fmt.Sprintf("%+d seconds", int(d.Seconds()))
}
