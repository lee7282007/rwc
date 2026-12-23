package wechat

import (
	"database/sql"
	"errors"
	"sort"
	"time"
)

// ChatVolume is one chat's messages in a time range.
type ChatVolume struct {
	ChatID string
	Name   string // chats.display_name, else the contact's remark, else nick, else ChatID
	Total  int
	Mine   int       // sender == self; 0 when self is "" (MCP then prints "你发 —": it decides from the self wxid it passed, never from Mine == 0)
	Days   int       // distinct days in loc with a message
	LastAt time.Time // latest message in the range, in loc
}

// ChatVolumes counts every chat's messages with from <= sent_at <= to (zero =
// open) in one scan of messages (chat_id, sender, sent_at), so chats without
// a chats row are listed too. Most messages first, then ChatID.
//
// Days are counted in Go, in loc: a home-zone day is not a fixed offset of
// sent_at once the zone has daylight saving time.
func (s *Store) ChatVolumes(from, to time.Time, self string, loc *time.Location) ([]ChatVolume, error) {
	fromU, toU := rangeBounds(from, to)
	rows, err := s.db.Query(`SELECT coalesce(chat_id,''), sent_at, ? <> '' AND coalesce(sender,'') = ?
		FROM messages WHERE sent_at BETWEEN ? AND ?`, self, self, fromU, toU)
	if err != nil {
		return nil, err
	}
	type tally struct {
		total, mine int
		last        int64
		days        map[int]bool
	}
	byChat := map[string]*tally{}
	for rows.Next() {
		var chatID string
		var at int64
		var mine bool
		if err := rows.Scan(&chatID, &at, &mine); err != nil {
			rows.Close()
			return nil, err
		}
		c := byChat[chatID]
		if c == nil {
			c = &tally{last: at, days: map[int]bool{}}
			byChat[chatID] = c
		}
		c.total++
		if mine {
			c.mine++
		}
		if at > c.last {
			c.last = at
		}
		y, m, d := time.Unix(at, 0).In(loc).Date()
		c.days[y*10000+int(m)*100+d] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(byChat))
	for id := range byChat {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	names, err := s.ChatNames(ids)
	if err != nil {
		return nil, err
	}
	var unnamed []string
	for _, id := range ids {
		if names[id] == "" {
			unnamed = append(unnamed, id)
		}
	}
	contacts, err := s.ContactNames(unnamed)
	if err != nil {
		return nil, err
	}
	out := make([]ChatVolume, 0, len(ids))
	for _, id := range ids {
		c := byChat[id]
		name := names[id]
		if name == "" {
			name = contacts[id]
		}
		if name == "" {
			name = id
		}
		out = append(out, ChatVolume{ChatID: id, Name: name, Total: c.total, Mine: c.mine, Days: len(c.days),
			LastAt: time.Unix(c.last, 0).In(loc)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out, nil
}

// hasChatMessagesSQL finds a chat through the messages primary key
// (chat_id, local_id): one index seek, however many messages there are.
const hasChatMessagesSQL = `SELECT 1 FROM messages WHERE chat_id = ? LIMIT 1`

// HasChatMessages reports whether chatID has any message: a chat the tools
// open by its exact id even without a chats row. "" has none.
func (s *Store) HasChatMessages(chatID string) (bool, error) {
	if chatID == "" {
		return false, nil
	}
	return s.hasRow(hasChatMessagesSQL, chatID)
}

// HasSender reports whether wxid sent any message. sender has no index, so
// this scans the table when wxid never occurs (about 0.4 s on 665k
// messages); only search_messages sender= calls it. "" is no sender.
func (s *Store) HasSender(wxid string) (bool, error) {
	if wxid == "" {
		return false, nil
	}
	return s.hasRow(`SELECT 1 FROM messages WHERE sender = ? LIMIT 1`, wxid)
}

// hasRow runs a SELECT 1 … LIMIT 1 query: true when it finds a row.
func (s *Store) hasRow(q string, args ...any) (bool, error) {
	var one int
	err := s.db.QueryRow(q, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
