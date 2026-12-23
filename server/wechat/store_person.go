package wechat

import (
	"sort"
	"strings"
	"time"
)

// YearCount is one year's messages of a chat.
type YearCount struct{ Year, Count int }

// ChatYears is one chat's messages over all time, in a zone.
type ChatYears struct {
	Total, Mine   int         // Mine: sender == self; 0 when self is "" (MCP prints "你发 —" from the self wxid it passed)
	Years         []YearCount // ascending; only years with messages
	LastAt        time.Time   // zero without messages
	TopMonth      string      // "2006-01" with the most messages (ties: the earlier); "" without messages
	TopMonthCount int
}

// ChatYearly scans one chat's messages by its primary-key prefix (WHERE
// chat_id = ?) and counts them per year and month of loc, the home zone.
// LastAt is in loc too.
func (s *Store) ChatYearly(chatID string, loc *time.Location, self string) (ChatYears, error) {
	rows, err := s.db.Query(`SELECT coalesce(sender,''), coalesce(sent_at,0) FROM messages WHERE chat_id = ?`, chatID)
	if err != nil {
		return ChatYears{}, err
	}
	defer rows.Close()
	var out ChatYears
	years := map[int]int{}
	months := map[string]int{}
	var last int64
	for rows.Next() {
		var sender string
		var at int64
		if err := rows.Scan(&sender, &at); err != nil {
			return ChatYears{}, err
		}
		if out.Total == 0 || at > last {
			last = at
		}
		out.Total++
		if self != "" && sender == self {
			out.Mine++
		}
		t := time.Unix(at, 0).In(loc)
		years[t.Year()]++
		months[t.Format("2006-01")]++
	}
	if err := rows.Err(); err != nil {
		return ChatYears{}, err
	}
	if out.Total == 0 {
		return out, nil
	}
	out.LastAt = time.Unix(last, 0).In(loc)
	for y, n := range years {
		out.Years = append(out.Years, YearCount{Year: y, Count: n})
	}
	sort.Slice(out.Years, func(i, j int) bool { return out.Years[i].Year < out.Years[j].Year })
	for m, n := range months {
		if n > out.TopMonthCount || (n == out.TopMonthCount && m < out.TopMonth) {
			out.TopMonth, out.TopMonthCount = m, n
		}
	}
	return out, nil
}

// ExactPersonContacts lists person contacts (not groups, not gh_) whose
// remark or nick equals strings.TrimSpace(name), by wxid: the same letters,
// case included, nothing more. An empty name matches none.
func (s *Store) ExactPersonContacts(name string) ([]Contact, error) {
	out := []Contact{}
	name = strings.TrimSpace(name)
	if name == "" {
		return out, nil
	}
	rows, err := s.db.Query(`SELECT wxid, coalesce(remark,''), coalesce(nick,'') FROM contacts
		WHERE coalesce(is_group,0) = 0 AND wxid NOT LIKE 'gh\_%' ESCAPE '\'
			AND (remark = ? OR nick = ?)
		ORDER BY wxid`, name, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Contact
		if err := rows.Scan(&c.WxID, &c.Remark, &c.Nick); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
