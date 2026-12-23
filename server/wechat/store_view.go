package wechat

import (
	"database/sql"
	"sort"
	"strings"
	"time"
)

// IsSelf reports whether sender is the signed-in account. account is the
// account's folder name: the wxid, sometimes followed by "_" and a short
// suffix (e.g. wxid_abc_1f2e).
func IsSelf(sender, account string) bool {
	return sender != "" && (sender == account || strings.HasPrefix(account, sender+"_"))
}

// BestLink picks the most useful of a message's file versions: the video
// itself before its cover and thumbnail, a clearer image before a smaller one.
func BestLink(links []MediaLink) (MediaLink, bool) {
	if len(links) == 0 {
		return MediaLink{}, false
	}
	best := links[0]
	for _, link := range links[1:] {
		if variantRank(link.Variant) > variantRank(best.Variant) {
			best = link
		}
	}
	return best, true
}

// ContactNames returns each known wxid's display name: its remark, else its
// nickname. Unknown wxids are left out.
func (s *Store) ContactNames(wxids []string) (map[string]string, error) {
	stmt, err := s.db.Prepare(`SELECT coalesce(remark,''), coalesce(nick,'') FROM contacts WHERE wxid=?`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	out := map[string]string{}
	for _, id := range wxids {
		if _, done := out[id]; done || id == "" {
			continue
		}
		var remark, nick string
		switch err := stmt.QueryRow(id).Scan(&remark, &nick); {
		case err == sql.ErrNoRows:
			continue
		case err != nil:
			return nil, err
		case remark != "":
			out[id] = remark
		case nick != "":
			out[id] = nick
		}
	}
	return out, nil
}

// ContactByID is the contact with exactly this wxid; ok false when there is none.
func (s *Store) ContactByID(wxid string) (c Contact, ok bool, err error) {
	var group int
	err = s.db.QueryRow(`SELECT wxid, coalesce(remark,''), coalesce(nick,''), coalesce(is_group,0) FROM contacts WHERE wxid=?`, wxid).
		Scan(&c.WxID, &c.Remark, &c.Nick, &group)
	if err == sql.ErrNoRows {
		return Contact{}, false, nil
	}
	if err != nil {
		return Contact{}, false, err
	}
	c.IsGroup = group != 0
	return c, true, nil
}

// ChatNames returns each known chat's display name.
func (s *Store) ChatNames(chatIDs []string) (map[string]string, error) {
	stmt, err := s.db.Prepare(`SELECT coalesce(display_name,'') FROM chats WHERE chat_id=?`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	out := map[string]string{}
	for _, id := range chatIDs {
		if _, done := out[id]; done {
			continue
		}
		var name string
		switch err := stmt.QueryRow(id).Scan(&name); {
		case err == sql.ErrNoRows:
			continue
		case err != nil:
			return nil, err
		case name != "":
			out[id] = name
		}
	}
	return out, nil
}

// MessageHint returns the media metadata recorded for one message, if any.
func (s *Store) MessageHint(chatID string, localID int64) (MediaHint, bool, error) {
	var h MediaHint
	err := s.db.QueryRow(`SELECT coalesce(kind,''), coalesce(file_name,''), coalesce(size,0), coalesce(md5,''), coalesce(duration_ms,0), coalesce(month,'')
		FROM media_hints WHERE chat_id=? AND local_id=?`, chatID, localID).Scan(&h.Kind, &h.FileName, &h.Size, &h.MD5, &h.DurationMS, &h.Month)
	if err == sql.ErrNoRows {
		return MediaHint{}, false, nil
	}
	return h, err == nil, err
}

// ChatMediaItem is one file of a chat: linked to a message, or, with LocalID
// 0, known only to belong to the chat.
type ChatMediaItem struct {
	LocalID  int64
	SentAt   time.Time // the message's time; for a chat-level image its month's first second in the zone asked for
	Month    string    // "2006-01" in the zone asked for
	Kind     string
	Variant  string
	RelPath  string
	FileName string
}

// ChatMediaItems lists a chat's files in time order: each message's most
// useful version, and the images known only to belong to the chat. kind
// ("image", "video", "file", or "" for all) and the time range narrow it.
// loc is the zone months are taken in (the home zone), never time.Local.
func (s *Store) ChatMediaItems(chatID, kind string, from, to time.Time, limit int, loc *time.Location) ([]ChatMediaItem, error) {
	if limit <= 0 {
		limit = 100
	}
	fromU, toU := rangeBounds(from, to)
	rows, err := s.db.Query(`SELECT m.local_id, m.sent_at, a.kind, `+variantOf("a.sha256")+`, a.rel_path, coalesce(h.file_name,'')
		FROM message_media mm
		JOIN messages m ON m.chat_id=mm.chat_id AND m.local_id=mm.local_id
		JOIN media_assets a ON a.sha256=mm.sha256
		LEFT JOIN media_hints h ON h.chat_id=mm.chat_id AND h.local_id=mm.local_id
		WHERE mm.chat_id=? AND m.sent_at BETWEEN ? AND ? AND (?='' OR a.kind=?)`, chatID, fromU, toU, kind, kind)
	if err != nil {
		return nil, err
	}
	best := map[int64]ChatMediaItem{}
	for rows.Next() {
		var it ChatMediaItem
		var ts int64
		if err := rows.Scan(&it.LocalID, &ts, &it.Kind, &it.Variant, &it.RelPath, &it.FileName); err != nil {
			rows.Close()
			return nil, err
		}
		it.SentAt = time.Unix(ts, 0)
		it.Month = it.SentAt.In(loc).Format("2006-01")
		if prior, found := best[it.LocalID]; !found || variantRank(it.Variant) > variantRank(prior.Variant) {
			best[it.LocalID] = it
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	items := make([]ChatMediaItem, 0, len(best))
	for _, it := range best {
		items = append(items, it)
	}
	chatLevel, err := s.chatLevelMedia(chatID, kind, from, to, loc)
	if err != nil {
		return nil, err
	}
	items = append(items, chatLevel...)
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].SentAt.Equal(items[j].SentAt) {
			return items[i].SentAt.Before(items[j].SentAt)
		}
		return items[i].LocalID < items[j].LocalID
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// ChatMediaCount counts the images known only to belong to a chat whose
// month (in loc) falls in the time range.
func (s *Store) ChatMediaCount(chatID string, from, to time.Time, loc *time.Location) (int, error) {
	items, err := s.chatLevelMedia(chatID, "", from, to, loc)
	return len(items), err
}

// chatLevelMedia returns a chat's chat-level images, dated at the first
// second of their month in loc, keeping those whose month meets the range.
// The month is chatImageMonthSQL's, the one the timeline's undated_media
// counts: the earliest valid month over every media_sources row of the
// file, any scan_status. A file without one cannot be placed in time and is
// left out.
func (s *Store) chatLevelMedia(chatID, kind string, from, to time.Time, loc *time.Location) ([]ChatMediaItem, error) {
	rows, err := s.db.Query(`SELECT a.kind, `+variantOf("c.sha256")+`, a.rel_path, `+chatImageMonthSQL+`
		FROM chat_media c JOIN media_assets a ON a.sha256=c.sha256
		WHERE c.chat_id=? AND (?='' OR a.kind=?)`, chatID, kind, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMediaItem
	for rows.Next() {
		var it ChatMediaItem
		if err := rows.Scan(&it.Kind, &it.Variant, &it.RelPath, &it.Month); err != nil {
			return nil, err
		}
		start, err := time.ParseInLocation("2006-01", it.Month, loc)
		if err != nil {
			continue // no valid month: cannot place it in time
		}
		end := start.AddDate(0, 1, 0).Add(-time.Second)
		if (!from.IsZero() && end.Before(from)) || (!to.IsZero() && start.After(to)) {
			continue
		}
		it.SentAt = start
		out = append(out, it)
	}
	return out, rows.Err()
}

// prepareViewIndexes indexes media_sources by content hash: variantOf looks
// a hash up there once per row of the queries that use it.
func (s *Store) prepareViewIndexes() error {
	_, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS media_sources_sha256 ON media_sources(sha256)`)
	return err
}

// variantOf is the SQL for the version recorded for a content hash. It reads
// the sources a message links to: imported ones, and images queued for a
// re-read under a new decoder (pending_decode), which keep their links until
// the walk gets to them (LinkableMediaSources). Reading imported ones only
// would give such a link no version, and a thumbnail would read as an
// original for as long as the walk takes.
func variantOf(shaColumn string) string {
	return `coalesce((SELECT s.variant FROM media_sources s WHERE s.sha256=` + shaColumn + ` AND s.scan_status IN ('imported','pending_decode') LIMIT 1),'')`
}

// LinkCount is how many media messages of one kind there are, and how many
// of them are linked to a file on this machine.
//
// Linked counts every message with any linked file, a thumbnail included.
// Original and ThumbOnly split it by the best version the Mac has: Original
// is the message's original or HD copy (for a video, the video itself);
// ThumbOnly is a thumbnail or video cover and nothing better. Missing is the
// rest: nothing linked, because nothing on this Mac matched (the old history
// WeChat no longer keeps) or the import has not linked it yet.
type LinkCount struct {
	Linked    int `json:"linked"`
	Total     int `json:"total"`
	Original  int `json:"original"`
	ThumbOnly int `json:"thumb_only"`
	Missing   int `json:"missing"`
}

// linkSummarySQL counts, per media kind, the hints, the hints with any linked
// file, and the hints with a linked file better than a thumbnail or cover.
var linkSummarySQL = `SELECT coalesce(h.kind,''), count(*),
	sum(EXISTS(SELECT 1 FROM message_media mm WHERE mm.chat_id=h.chat_id AND mm.local_id=h.local_id)),
	sum(EXISTS(SELECT 1 FROM message_media mm WHERE mm.chat_id=h.chat_id AND mm.local_id=h.local_id
		AND ` + variantOf("mm.sha256") + ` NOT IN ('thumb','cover')))
	FROM media_hints h GROUP BY 1`

// LinkSummary returns, per media kind, how many messages carry media, how
// many of those are linked to a file, and how many of the linked ones have
// more than a thumbnail on this machine.
//
// It runs on every status poll over every media hint, so it is one grouped
// query: a message's links are found through the (chat_id, local_id, sha256)
// unique index and each link's version through media_sources_sha256 (about
// 0.2 s over 85k hints and 150k links). A link whose version is not recorded
// counts as an original, as versionLabel in the MCP view names it.
func (s *Store) LinkSummary() (map[string]LinkCount, error) {
	rows, err := s.db.Query(linkSummarySQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]LinkCount{}
	for rows.Next() {
		var kind string
		var c LinkCount
		if err := rows.Scan(&kind, &c.Total, &c.Linked, &c.Original); err != nil {
			return nil, err
		}
		c.ThumbOnly = c.Linked - c.Original
		c.Missing = c.Total - c.Linked
		if kind != "" {
			out[kind] = c
		}
	}
	return out, rows.Err()
}

// PersonContacts finds people (not groups, not "gh_" official accounts) whose
// wxid, remark or nick contains query; remarked contacts first, then remark,
// then nick; at most limit. An empty query matches every person.
func (s *Store) PersonContacts(query string, limit int) ([]Contact, error) {
	out := []Contact{}
	if limit <= 0 {
		return out, nil
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(query)) + "%"
	rows, err := s.db.Query(`SELECT wxid, coalesce(remark,''), coalesce(nick,'') FROM contacts
		WHERE coalesce(is_group,0) = 0 AND wxid NOT LIKE 'gh\_%' ESCAPE '\'
			AND (wxid LIKE ? ESCAPE '\' OR remark LIKE ? ESCAPE '\' OR nick LIKE ? ESCAPE '\')
		ORDER BY (coalesce(remark,'') = ''), remark, nick, wxid LIMIT ?`, like, like, like, limit)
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
