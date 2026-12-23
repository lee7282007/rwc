package timeline

import "github.com/lee7282007/rwc/server/wechat"

// The facts the 人物 page's WeChat suggestions read (faces.TimelineFacts,
// contract §6.7.10). They read the index through the reader handle and
// never name anything in an error.

// PhotoChats maps each library photo that was also sent in WeChat to the
// chats it was sent in: photo_wechat (matched to a message) ∪
// photo_chat_media (known only by its chat), distinct and sorted.
func (s *Service) PhotoChats() (map[string][]string, error) {
	rows, err := s.c.Index.ReadDB().Query(`SELECT photo_id, chat_id FROM photo_wechat
		UNION SELECT photo_id, chat_id FROM photo_chat_media ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var photo, chat string
		if err := rows.Scan(&photo, &chat); err != nil {
			return nil, err
		}
		out[photo] = append(out[photo], chat)
	}
	return out, rows.Err()
}

// PrivateChatDays maps each private chat to the days it has a message
// (chat_days of kind private), ascending. 文件传输助手 (kind self) and groups
// are not in it.
func (s *Service) PrivateChatDays() (map[string][]string, error) {
	rows, err := s.c.Index.ReadDB().Query(`SELECT chat_id, day FROM chat_days WHERE kind = ? ORDER BY chat_id, day`,
		wechat.ChatPrivate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var chat, day string
		if err := rows.Scan(&chat, &day); err != nil {
			return nil, err
		}
		out[chat] = append(out[chat], day)
	}
	return out, rows.Err()
}

// PrivateChatTotals is each private chat's messages over all time.
func (s *Service) PrivateChatTotals() (map[string]int, error) {
	rows, err := s.c.Index.ReadDB().Query(`SELECT chat_id, sum(total) FROM chat_days WHERE kind = ? GROUP BY chat_id`,
		wechat.ChatPrivate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var chat string
		var total int
		if err := rows.Scan(&chat, &total); err != nil {
			return nil, err
		}
		out[chat] = total
	}
	return out, rows.Err()
}
