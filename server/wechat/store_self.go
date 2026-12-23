package wechat

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// prepareSelf creates account_meta, what the node knows about the signed-in
// account: self_account (the account folder name, e.g. wxid_abc_1f2e),
// self_wxid (the sender id the account's own messages carry, "" until one
// is seen) and self_updated_at (unix seconds as text, when the two were last
// written). OpenStore calls it after prepareASR.
func (s *Store) prepareSelf() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS account_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	return err
}

// SetSelf records the WeChat account folder name and finds the self sender
// id: the first of selfCandidates(account) that occurs as messages.sender
// (SELECT 1 FROM messages WHERE sender = ? LIMIT 1, per candidate). When the
// stored account equals account and a wxid is stored, it returns at once.
// A different account clears the stored wxid first. "" is a no-op.
func (s *Store) SetSelf(account string) error {
	if account == "" {
		return nil
	}
	stored, wxid, err := s.Self()
	if err != nil {
		return err
	}
	if stored == account && wxid != "" {
		return nil
	}
	if stored != account {
		if err := s.putSelf(account, ""); err != nil {
			return err
		}
		wxid = ""
	}
	found := ""
	for _, c := range selfCandidates(account) {
		var one int
		err := s.db.QueryRow(`SELECT 1 FROM messages WHERE sender = ? LIMIT 1`, c).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		found = c
		break
	}
	if found == wxid {
		return nil // still no message of the account's own: nothing new to write
	}
	return s.putSelf(account, found)
}

// putSelf writes the account, its sender id and the time, in one transaction.
func (s *Store) putSelf(account, wxid string) error {
	return s.tx(func(tx *sql.Tx) error {
		for _, kv := range [][2]string{
			{"self_account", account},
			{"self_wxid", wxid},
			{"self_updated_at", strconv.FormatInt(time.Now().Unix(), 10)},
		} {
			if _, err := tx.Exec(`INSERT INTO account_meta (key, value) VALUES (?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value`, kv[0], kv[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// Self is what SetSelf stored; each part is "" when unknown.
func (s *Store) Self() (account, wxid string, err error) {
	rows, err := s.db.Query(`SELECT key, value FROM account_meta WHERE key IN ('self_account', 'self_wxid')`)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return "", "", err
		}
		if key == "self_account" {
			account = value
		} else {
			wxid = value
		}
	}
	return account, wxid, rows.Err()
}

// selfCandidates is account, then account cut at each "_" from the right:
// "wxid_abc_1f2e" → ["wxid_abc_1f2e", "wxid_abc", "wxid"]; "" → nil. These
// are the senders IsSelf counts as the account.
func selfCandidates(account string) []string {
	if account == "" {
		return nil
	}
	out := []string{account}
	for i := strings.LastIndex(account, "_"); i > 0; i = strings.LastIndex(account[:i], "_") {
		out = append(out, account[:i])
	}
	return out
}
