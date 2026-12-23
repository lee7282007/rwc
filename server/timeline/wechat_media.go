package timeline

import (
	"database/sql"
	"fmt"
	"sort"

	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/wechat"
)

// mediaWechatRow is one photo_wechat row.
type mediaWechatRow struct {
	PhotoID, ChatID string
	LocalID, SentAt int64
}

// refreshWechatMedia rebuilds photo_wechat, photo_chat_media and
// undated_media (contract §7.6) when a WeChat store is up and its media row
// counts moved since the last rebuild (meta wechat_media_rows). It returns
// whether it rebuilt, and per chat whose set of library-photo messages
// changed, the span of the changed messages. Without a store, or when a
// store read fails, the three tables stay as they are.
func (b *Builder) refreshWechatMedia(photos []*model.Photo) (bool, []wechat.Change, error) {
	st := b.c.wechatState().Store
	if st == nil {
		return false, nil, nil
	}
	mm, cm, err := st.MediaRowCounts()
	if err != nil {
		return false, nil, err
	}
	counts := fmt.Sprintf("%d:%d", mm, cm)
	if last, err := b.c.Index.Meta(MetaWechatMediaRows); err != nil {
		return false, nil, err
	} else if last == counts {
		return false, nil, nil
	}

	libSHA := map[string]string{} // checksum → photo id (the smaller one when two share it)
	for _, p := range photos {
		if p.Checksum == "" {
			continue
		}
		if id, ok := libSHA[p.Checksum]; !ok || p.ID < id {
			libSHA[p.Checksum] = p.ID
		}
	}
	links, err := st.MessageMediaLinks()
	if err != nil {
		return false, nil, err
	}
	var sent []mediaWechatRow
	seen := map[mediaWechatRow]bool{}
	for _, l := range links {
		photoID, ok := libSHA[l.SHA256]
		if _, counted := wechat.ChatKindOf(l.ChatID); !ok || !counted {
			continue
		}
		at, ok, err := st.MessageSentAt(l.ChatID, l.LocalID)
		if err != nil {
			return false, nil, err
		}
		r := mediaWechatRow{PhotoID: photoID, ChatID: l.ChatID, LocalID: l.LocalID, SentAt: at}
		if !ok || seen[r] {
			continue
		}
		seen[r] = true
		sent = append(sent, r)
	}
	images, err := st.ChatMediaImages()
	if err != nil {
		return false, nil, err
	}
	type pair struct{ a, b string }
	chatPhotos := map[pair]bool{} // (photo id, chat id)
	undated := map[pair]int{}     // (month, chat id) → images
	for _, img := range images {
		if _, counted := wechat.ChatKindOf(img.ChatID); !counted {
			continue
		}
		if photoID, ok := libSHA[img.SHA256]; ok {
			chatPhotos[pair{photoID, img.ChatID}] = true
		} else if img.Month != "" {
			undated[pair{img.Month, img.ChatID}]++
		}
	}

	old, err := b.storedPhotoWechat()
	if err != nil {
		return false, nil, err
	}
	windows := mediaWindows(old, sent)
	err = b.c.Index.tx(func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM photo_wechat`, `DELETE FROM photo_chat_media`, `DELETE FROM undated_media`} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		for _, r := range sent {
			if _, err := tx.Exec(`INSERT INTO photo_wechat (photo_id, chat_id, local_id, sent_at) VALUES (?,?,?,?)`,
				r.PhotoID, r.ChatID, r.LocalID, r.SentAt); err != nil {
				return err
			}
		}
		for p := range chatPhotos {
			if _, err := tx.Exec(`INSERT INTO photo_chat_media (photo_id, chat_id) VALUES (?,?)`, p.a, p.b); err != nil {
				return err
			}
		}
		for p, n := range undated {
			if _, err := tx.Exec(`INSERT INTO undated_media (month, chat_id, images) VALUES (?,?,?)`, p.a, p.b, n); err != nil {
				return err
			}
		}
		return setMetaTx(tx, MetaWechatMediaRows, counts)
	})
	if err != nil {
		return false, nil, err
	}
	return true, windows, nil
}

// storedPhotoWechat reads every photo_wechat row.
func (b *Builder) storedPhotoWechat() ([]mediaWechatRow, error) {
	rows, err := b.c.Index.DB().Query(`SELECT photo_id, chat_id, local_id, sent_at FROM photo_wechat`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mediaWechatRow
	for rows.Next() {
		var r mediaWechatRow
		if err := rows.Scan(&r.PhotoID, &r.ChatID, &r.LocalID, &r.SentAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// mediaWindows compares each chat's set of library-photo messages (local
// ids) before and after, and gives every chat whose set changed one Change
// over the sent_at of the messages that joined or left it, sorted by chat.
func mediaWindows(before, after []mediaWechatRow) []wechat.Change {
	type msg struct {
		chat string
		id   int64
	}
	at := func(rows []mediaWechatRow) map[msg]int64 {
		out := map[msg]int64{}
		for _, r := range rows {
			out[msg{r.ChatID, r.LocalID}] = r.SentAt
		}
		return out
	}
	was, now := at(before), at(after)
	spans := map[string]*wechat.Change{}
	note := func(m msg, sentAt int64) {
		c := spans[m.chat]
		if c == nil {
			spans[m.chat] = &wechat.Change{ChatID: m.chat, MinAt: sentAt, MaxAt: sentAt}
			return
		}
		c.MinAt, c.MaxAt = min(c.MinAt, sentAt), max(c.MaxAt, sentAt)
	}
	for m, sentAt := range was {
		if _, ok := now[m]; !ok {
			note(m, sentAt)
		}
	}
	for m, sentAt := range now {
		if _, ok := was[m]; !ok {
			note(m, sentAt)
		}
	}
	out := make([]wechat.Change, 0, len(spans))
	for _, c := range spans {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChatID < out[j].ChatID })
	return out
}
