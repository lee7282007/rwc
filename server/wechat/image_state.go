package wechat

import "database/sql"

// v2 fixes WXGF partition scanning: four-byte Annex-B records must be
// considered before three-byte markers, which otherwise can hide a payload.
const imageDecoderVersion = "pixels-middle-wxgf-v2"

// prepareImageDecode revalidates all historic images once when the decoder
// changes, including JPEGs previously produced by a magic-only validator.
func (s *Store) prepareImageDecode() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS image_decode_results (
 source_path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER, version TEXT,
 status TEXT, reason TEXT, raw_sha TEXT, output_sha TEXT);
 UPDATE media_sources SET scan_status='pending_decode'
 WHERE scan_status='imported' AND sha256 IN (SELECT sha256 FROM media_assets WHERE kind='image')
 AND NOT EXISTS (SELECT 1 FROM image_decode_results r WHERE r.source_path=media_sources.source_path
 AND r.mtime=media_sources.mtime AND r.size=media_sources.size AND r.version=?)`, imageDecoderVersion)
	return err
}

func (s *Store) recordImageResult(source, rawSHA, outputSHA string, mtime, size int64, status, reason string) error {
	_, err := s.db.Exec(`INSERT INTO image_decode_results(source_path,mtime,size,version,status,reason,raw_sha,output_sha)
 VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(source_path) DO UPDATE SET mtime=excluded.mtime,size=excluded.size,
 version=excluded.version,status=excluded.status,reason=excluded.reason,raw_sha=excluded.raw_sha,output_sha=excluded.output_sha`,
		source, mtime, size, imageDecoderVersion, status, reason, rawSHA, outputSHA)
	return err
}

// ImageDecodeSummary reports persistent outcomes, not a per-pass counter.
func (s *Store) ImageDecodeSummary() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT r.status,count(*) FROM image_decode_results r JOIN media_sources s ON s.source_path=r.source_path
 WHERE r.version=? AND r.mtime=s.mtime AND r.size=s.size GROUP BY r.status`, imageDecoderVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// deleteMessageImageLinks removes one message's links to image files. It
// checks each link's own file by key: a list of every image file would be
// rebuilt for each of the tens of thousands of image messages a link visits.
const deleteMessageImageLinks = `DELETE FROM message_media WHERE chat_id=? AND local_id=?
 AND EXISTS (SELECT 1 FROM media_assets a WHERE a.sha256=message_media.sha256 AND a.kind='image')`

// messageRef names one message.
type messageRef struct {
	chatID  string
	localID int64
}

// imageLink is one of a message's links to an image file.
type imageLink struct {
	sha256, method string
}

// messageImageLinks returns every message's links to image files: the rows
// replaceMessageImages replaces.
func (s *Store) messageImageLinks() (map[messageRef][]imageLink, error) {
	rows, err := s.db.Query(`SELECT m.chat_id, m.local_id, m.sha256, m.match_method FROM message_media m
 JOIN media_assets a ON a.sha256=m.sha256 WHERE a.kind='image'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[messageRef][]imageLink{}
	for rows.Next() {
		var ref messageRef
		var link imageLink
		if err := rows.Scan(&ref.chatID, &ref.localID, &link.sha256, &link.method); err != nil {
			return nil, err
		}
		out[ref] = append(out[ref], link)
	}
	return out, rows.Err()
}

// sameImageLinks reports whether a message's image links (have) are already
// exactly variants, each matched by method, so replacing them would change
// nothing. A message has at most one link per file.
func sameImageLinks(have []imageLink, variants []MediaSource, method string) bool {
	want := map[string]bool{}
	for _, v := range variants {
		want[v.SHA256] = true
	}
	if len(have) != len(want) {
		return false
	}
	for _, link := range have {
		if !want[link.sha256] || link.method != method {
			return false
		}
	}
	return true
}

// Replace only this message's image links in a transaction. Appending new
// SHAs leaves obsolete encrypted files visible to MCP's best-version chooser.
func (s *Store) replaceMessageImages(chat string, id int64, variants []MediaSource, method string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(deleteMessageImageLinks, chat, id); err != nil {
			return err
		}
		for _, v := range variants {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO message_media(chat_id,local_id,sha256,match_method) VALUES(?,?,?,?)`, chat, id, v.SHA256, method); err != nil {
				return err
			}
		}
		return nil
	})
}
