package wechat

import "time"

// FileMessage is a file someone sent in a chat (a message whose media is of
// kind "file"), as the sync stored it under wechat-media.
type FileMessage struct {
	SHA256   string
	RelPath  string // under wechat-media
	Size     int64
	Name     string // the name it was sent under; "" when unknown
	ChatID   string
	ChatName string
	LocalID  int64
	SentAt   time.Time
}

// FileMessages lists every stored file that a message links to, oldest
// message first, one row per file (the first message that sent it).
func (s *Store) FileMessages() ([]FileMessage, error) {
	rows, err := s.db.Query(`
		SELECT a.sha256, a.rel_path, a.size, m.chat_id, m.local_id,
			COALESCE(h.file_name, ''), COALESCE(msg.sent_at, 0), COALESCE(c.display_name, '')
		FROM media_assets a
		JOIN message_media m ON m.sha256 = a.sha256
		LEFT JOIN media_hints h ON h.chat_id = m.chat_id AND h.local_id = m.local_id
		LEFT JOIN messages msg ON msg.chat_id = m.chat_id AND msg.local_id = m.local_id
		LEFT JOIN chats c ON c.chat_id = m.chat_id
		WHERE a.kind = 'file'
		ORDER BY COALESCE(msg.sent_at, 0), m.chat_id, m.local_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []FileMessage
	for rows.Next() {
		var f FileMessage
		var ts int64
		if err := rows.Scan(&f.SHA256, &f.RelPath, &f.Size, &f.ChatID, &f.LocalID, &f.Name, &ts, &f.ChatName); err != nil {
			return nil, err
		}
		if seen[f.SHA256] {
			continue
		}
		seen[f.SHA256] = true
		if ts > 0 {
			f.SentAt = time.Unix(ts, 0)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
