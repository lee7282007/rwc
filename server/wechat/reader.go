package wechat

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

// Contact is one friend or group from contact.db.
type Contact struct {
	WxID    string
	Remark  string
	Nick    string
	IsGroup bool
}

// Chat is one conversation from session.db.
type Chat struct {
	ID          string
	DisplayName string
	LastAt      time.Time
}

// Message is one parsed message. Text is display-ready: for non-text kinds it
// is a placeholder or an extracted title, never raw binary or XML.
type Message struct {
	ChatID    string
	LocalID   int64
	Sender    string // 发言人的 wxid：群聊里是群成员；私聊里也有，由 real_sender_id 填（对方或本人）；只有部分系统消息为空
	Text      string
	Kind      string // text, image, voice, video, emoji, app, system, other
	RawType   int
	SentAt    time.Time
	ServerID  string
	MediaHint *MediaHint
	Media     []MediaLink
}

// MediaHint is verified metadata for a transferable file. It is absent for
// media messages that do not carry a stable identifier.
type MediaHint struct {
	Kind       string
	FileName   string
	StableID   string
	Size       int64
	MD5        string
	FileKey    string
	ServerID   string
	FileExt    string
	DurationMS int64
	Month      string
}

// zstdDecoder is safe for concurrent DecodeAll use.
var zstdDecoder, _ = zstd.NewReader(nil)

// openReadOnly opens a decrypted SQLite file for reading only.
//
// busy_timeout is set via "_pragma=busy_timeout(n)", the form the vendored
// modernc.org/sqlite driver recognizes; the mattn/go-sqlite3-style
// "_busy_timeout" param it replaced is silently ignored.
func openReadOnly(path string) (*sql.DB, error) {
	return sql.Open("sqlite", path+"?mode=ro&_pragma=busy_timeout(5000)")
}

// TableForChat returns the per-chat message table name, Msg_ followed by the
// hex MD5 of the chat's wxid.
func TableForChat(chatID string) string {
	sum := md5.Sum([]byte(chatID))
	return "Msg_" + hex.EncodeToString(sum[:])
}

// ChatIDsIn returns the wxids whose per-chat message tables live in this
// decrypted message database. It intersects the Name2Id user names with the
// Msg_<md5> tables actually present, so only real conversations are returned.
func ChatIDsIn(plainDB string) ([]string, error) {
	db, err := openReadOnly(plainDB)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	tables := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'Msg\_%' ESCAPE '\'`)
	if err != nil {
		return nil, fmt.Errorf("wechat: list msg tables: %w", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		tables[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(tables) == 0 {
		return nil, nil
	}

	names, err := db.Query(`SELECT user_name FROM Name2Id`)
	if err != nil {
		// No Name2Id (e.g. contact/session dbs): nothing to enumerate.
		return nil, nil
	}
	defer names.Close()

	var out []string
	for names.Next() {
		var uname string
		if err := names.Scan(&uname); err != nil {
			return nil, err
		}
		if uname != "" && tables[TableForChat(uname)] {
			out = append(out, uname)
		}
	}
	return out, names.Err()
}

// ReadContacts returns every contact in contact.db.
func ReadContacts(plainDB string) ([]Contact, error) {
	db, err := openReadOnly(plainDB)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.Query(`SELECT username, nick_name, remark FROM contact`)
	if err != nil {
		return nil, fmt.Errorf("wechat: query contacts: %w", err)
	}
	defer rows.Close()

	var out []Contact
	for rows.Next() {
		var uname string
		var nick, remark sql.NullString
		if err := rows.Scan(&uname, &nick, &remark); err != nil {
			return nil, err
		}
		out = append(out, Contact{
			WxID:    uname,
			Nick:    nick.String,
			Remark:  remark.String,
			IsGroup: strings.HasSuffix(uname, "@chatroom"),
		})
	}
	return out, rows.Err()
}

// ReadChats returns conversations with a real last message, newest first. The
// DisplayName defaults to the wxid; the caller resolves it against contacts.
func ReadChats(plainDB string) ([]Chat, error) {
	db, err := openReadOnly(plainDB)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.Query(`SELECT username, last_timestamp FROM SessionTable WHERE last_timestamp > 0 ORDER BY last_timestamp DESC`)
	if err != nil {
		return nil, fmt.Errorf("wechat: query sessions: %w", err)
	}
	defer rows.Close()

	var out []Chat
	for rows.Next() {
		var uname string
		var ts int64
		if err := rows.Scan(&uname, &ts); err != nil {
			return nil, err
		}
		out = append(out, Chat{ID: uname, DisplayName: uname, LastAt: time.Unix(ts, 0)})
	}
	return out, rows.Err()
}

// ReadMessages returns messages for chatID with local_id greater than
// afterLocalID, in ascending local_id order. A missing per-chat table (the
// chat lives in another message_N.db) yields no rows and no error.
func ReadMessages(plainDB, chatID string, afterLocalID int64) ([]Message, error) {
	db, err := openReadOnly(plainDB)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	table := TableForChat(chatID)
	var exists string
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&exists)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("wechat: look up %s: %w", table, err)
	}

	isGroup := strings.HasSuffix(chatID, "@chatroom")
	columns, err := tableColumns(db, table)
	if err != nil {
		return nil, fmt.Errorf("wechat: inspect %s: %w", table, err)
	}
	senders, err := name2IDSenders(db)
	if err != nil {
		return nil, err
	}
	q := fmt.Sprintf(`SELECT local_id, local_type, create_time, message_content, WCDB_CT_message_content, %s, %s, %s FROM "%s" WHERE local_id > ? ORDER BY local_id`, optionalTextColumn(columns, "server_id"), optionalTextColumn(columns, "real_sender_id"), optionalBlobColumn(columns, "packed_info_data"), table)
	rows, err := db.Query(q, afterLocalID)
	if err != nil {
		return nil, fmt.Errorf("wechat: query %s: %w", table, err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var localID int64
		var localType int
		var createTime int64
		var content []byte
		var ct sql.NullInt64
		var serverID, realSenderID string
		var packedInfo []byte
		if err := rows.Scan(&localID, &localType, &createTime, &content, &ct, &serverID, &realSenderID, &packedInfo); err != nil {
			return nil, err
		}
		raw := decodeContent(content, int(ct.Int64))
		sender, kind, text, mediaHint := classifyMessage(localType, raw, isGroup)
		if realSenderID != "" && senders[realSenderID] != "" {
			sender = senders[realSenderID]
		}
		sentAt := time.Unix(createTime, 0)
		mediaHint = messageMediaHint(localType, raw, string(packedInfo), serverID, sentAt, mediaHint)
		out = append(out, Message{
			ChatID:    chatID,
			LocalID:   localID,
			Sender:    sender,
			Text:      text,
			Kind:      kind,
			RawType:   localType,
			SentAt:    sentAt,
			ServerID:  serverID,
			MediaHint: mediaHint,
		})
	}
	return out, rows.Err()
}

// probeSource returns what chatID's message table in this decrypted message
// database holds at local_id anchor and at the nearest local_id below it.
// A missing table holds nothing.
func probeSource(plainDB, chatID string, anchor int64) (sourceProbe, error) {
	var p sourceProbe
	db, err := openReadOnly(plainDB)
	if err != nil {
		return p, err
	}
	defer db.Close()

	table := TableForChat(chatID)
	var exists string
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&exists)
	if err == sql.ErrNoRows {
		return p, nil
	}
	if err != nil {
		return p, fmt.Errorf("wechat: look up %s: %w", table, err)
	}
	columns, err := tableColumns(db, table)
	if err != nil {
		return p, fmt.Errorf("wechat: inspect %s: %w", table, err)
	}
	cols := `local_id, ` + optionalTextColumn(columns, "server_id") + `, create_time`
	read := func(q string, row *sourceRow) (bool, error) {
		var at sql.NullInt64
		err := db.QueryRow(q, anchor).Scan(&row.LocalID, &row.ServerID, &at)
		if err == sql.ErrNoRows {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("wechat: probe %s: %w", table, err)
		}
		row.SentAt = at.Int64
		return true, nil
	}
	if p.AnchorFound, err = read(fmt.Sprintf(`SELECT %s FROM "%s" WHERE local_id = ?`, cols, table), &p.Anchor); err != nil {
		return p, err
	}
	if p.BelowFound, err = read(fmt.Sprintf(`SELECT %s FROM "%s" WHERE local_id < ? ORDER BY local_id DESC LIMIT 1`, cols, table), &p.Below); err != nil {
		return p, err
	}
	return p, nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info("` + strings.ReplaceAll(table, `"`, `""`) + `")`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}

func optionalTextColumn(columns map[string]bool, name string) string {
	if columns[name] {
		return `COALESCE(CAST("` + name + `" AS TEXT), '')`
	}
	return `''`
}

func optionalBlobColumn(columns map[string]bool, name string) string {
	if columns[name] {
		return `"` + name + `"`
	}
	return `NULL`
}

// name2IDSenders maps a message's real_sender_id to the sender's wxid through
// Name2Id: the rowid in WeChat 4.x, or an explicit id column where one exists.
// Without Name2Id, group senders fall back to the content prefix.
func name2IDSenders(db *sql.DB) (map[string]string, error) {
	columns, err := tableColumns(db, "Name2Id")
	if err != nil {
		return map[string]string{}, nil
	}
	if !columns["user_name"] {
		return map[string]string{}, nil
	}
	// WeChat 4.x's Name2Id has no id column: real_sender_id is the rowid.
	idColumn := "rowid"
	for _, candidate := range []string{"id", "local_id", "user_id"} {
		if columns[candidate] {
			idColumn = `"` + candidate + `"`
			break
		}
	}
	rows, err := db.Query(`SELECT CAST(user_name AS TEXT), CAST(` + idColumn + ` AS TEXT) FROM Name2Id`)
	if err != nil {
		return nil, fmt.Errorf("wechat: read Name2Id: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var wxid, id string
		if err := rows.Scan(&wxid, &id); err != nil {
			return nil, err
		}
		if wxid != "" && id != "" {
			out[id] = wxid
		}
	}
	return out, rows.Err()
}

// decodeContent turns a stored message_content blob into a UTF-8 string,
// decompressing when the compression column marks it as zstd (value 4).
func decodeContent(content []byte, _ int) string {
	if len(content) == 0 {
		return ""
	}
	// WCDB compression flags vary by WeChat build. A successful decode is a
	// stronger signal than the flag itself; ordinary plaintext simply fails the
	// decoder and is returned unchanged.
	if dec, err := zstdDecoder.DecodeAll(content, nil); err == nil {
		return string(dec)
	}
	return string(content)
}

// classifyMessage maps a WeChat local_type and decoded content to a display
// kind, display text, and (for group messages) the sender wxid.
func classifyMessage(localType int, content string, isGroup bool) (sender, kind, text string, mediaHint *MediaHint) {
	if isGroup {
		if i := strings.Index(content, ":\n"); i >= 0 {
			sender = content[:i]
			content = content[i+2:]
		}
	}
	// WeChat stores transport flags in the high 32 bits of local_type. The
	// message kind itself is the low 32-bit value (for example, a file share is
	// 49 even when the stored value carries additional flags).
	switch uint32(localType) {
	case 1:
		return sender, "text", content, nil
	case 3:
		return sender, "image", "[图片]", nil
	case 34:
		return sender, "voice", "[语音]", nil
	case 43:
		return sender, "video", "[视频]", nil
	case 47:
		return sender, "emoji", "[表情]", nil
	case 42:
		return sender, "card", "[名片]", nil
	case 48:
		return sender, "location", "[位置]", nil
	case 50:
		return sender, "call", "[通话]", nil
	case 49:
		text, mediaHint = appSummary(content)
		return sender, "app", text, mediaHint
	case 10000:
		return sender, "system", content, nil
	default:
		return sender, "other", "[消息]", nil
	}
}

var packedFileKey = regexp.MustCompile(`(?i)["']?file[_-]?key["']?\s*[:=]\s*["']?([a-z0-9_-]+)`)

// messageMediaHint extracts only stable identifiers and declared metadata from
// the message itself. It deliberately does not infer a file from timestamps.
func messageMediaHint(localType int, content, packedInfo, serverID string, sentAt time.Time, existing *MediaHint) *MediaHint {
	baseType := uint32(localType)
	var doc struct {
		Img struct {
			MD5      string `xml:"md5,attr"`
			Length   string `xml:"length,attr"`
			HDLength string `xml:"hdlength,attr"`
		} `xml:"img"`
		Video struct {
			MD5        string `xml:"md5,attr"`
			Length     string `xml:"length,attr"`
			PlayLength string `xml:"playlength,attr"`
		} `xml:"videomsg"`
		Voice struct {
			Length string `xml:"voicelength,attr"`
		} `xml:"voicemsg"`
	}
	if baseType != 49 && xml.Unmarshal([]byte(content), &doc) != nil {
		return existing
	}
	month := sentAt.In(time.Local).Format("2006-01")
	fileKey := extractFileKey(packedInfo)
	switch baseType {
	case 3:
		size := parsePositiveInt(doc.Img.HDLength)
		if size == 0 {
			size = parsePositiveInt(doc.Img.Length)
		}
		if strings.TrimSpace(doc.Img.MD5) == "" && size == 0 && fileKey == "" {
			return nil
		}
		return &MediaHint{Kind: "image", MD5: strings.TrimSpace(doc.Img.MD5), Size: size, FileKey: fileKey, Month: month}
	case 43:
		size := parsePositiveInt(doc.Video.Length)
		if strings.TrimSpace(doc.Video.MD5) == "" && size == 0 && fileKey == "" {
			return nil
		}
		return &MediaHint{Kind: "video", MD5: strings.TrimSpace(doc.Video.MD5), Size: size, FileKey: fileKey, DurationMS: parsePositiveInt(doc.Video.PlayLength) * 1000, Month: month} // playlength is in seconds
	case 34:
		if serverID == "" && parsePositiveInt(doc.Voice.Length) == 0 {
			return nil
		}
		return &MediaHint{Kind: "voice", ServerID: serverID, DurationMS: parsePositiveInt(doc.Voice.Length), Month: month}
	case 49:
		if existing != nil {
			existing.Month = month
		}
		return existing
	default:
		return existing
	}
}

func parsePositiveInt(value string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if n < 0 {
		return 0
	}
	return n
}

// extractFileKey returns the media file keys named in packed_info_data, space
// separated and lowercased. The blob is protobuf, so rather than decode its
// schema this takes every standalone 32-character hex run, the form WeChat
// uses for media file names; a longer hex run is something else and is
// skipped whole. The JSON and key=value forms are kept for other payloads.
func extractFileKey(packedInfo string) string {
	var keys []string
	seen := map[string]bool{}
	add := func(key string) {
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "" && !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	var doc struct {
		FileKey string `json:"file_key"`
	}
	if json.Unmarshal([]byte(packedInfo), &doc) == nil && doc.FileKey != "" {
		add(doc.FileKey)
	} else if match := packedFileKey.FindStringSubmatch(packedInfo); len(match) == 2 {
		add(match[1])
	}
	start := -1
	for i := 0; i <= len(packedInfo); i++ {
		if i < len(packedInfo) && isHexByte(packedInfo[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start == 32 {
			add(packedInfo[start:i])
		}
		start = -1
	}
	return strings.Join(keys, " ")
}

func isHexByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// appSummary extracts a short label from an app message (local_type 49), whose
// content is an <appmsg> XML document. File shares get a "[文件]" prefix; links
// and other app messages fall back to their title, then description.
func appSummary(content string) (string, *MediaHint) {
	var doc struct {
		AppMsg struct {
			Title     string `xml:"title"`
			Des       string `xml:"des"`
			Type      int    `xml:"type"`
			MD5       string `xml:"md5"`
			AppAttach struct {
				TotalLen string `xml:"totallen"`
				AttachID string `xml:"attachid"`
				FileExt  string `xml:"fileext"`
			} `xml:"appattach"`
		} `xml:"appmsg"`
	}
	if err := xml.Unmarshal([]byte(content), &doc); err != nil {
		return "[链接]", nil
	}
	title := strings.TrimSpace(doc.AppMsg.Title)
	if title == "" {
		title = strings.TrimSpace(doc.AppMsg.Des)
	}
	if title == "" {
		return "[链接]", nil
	}
	// appmsg type 6 is a file transfer.
	if doc.AppMsg.Type == 6 {
		size, _ := strconv.ParseInt(strings.TrimSpace(doc.AppMsg.AppAttach.TotalLen), 10, 64)
		id := strings.TrimSpace(doc.AppMsg.AppAttach.AttachID)
		if id != "" && size > 0 {
			return "[文件] " + title, &MediaHint{Kind: "file", FileName: title, StableID: id, Size: size, MD5: strings.TrimSpace(doc.AppMsg.MD5), FileExt: strings.TrimSpace(doc.AppMsg.AppAttach.FileExt)}
		}
		return "[文件] " + title, nil
	}
	return title, nil
}
