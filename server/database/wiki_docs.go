package database

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/lee7282007/rwc/server/model"
)

// A wiki page cites a 文档区 document with a source that starts "doc:<id>"
// ("doc:12 古籍 OCR 方案对比"), a WeChat message with
// "chat:<chat id>/<local id>", a photo with "photo:<id>".

var docSourceRe = regexp.MustCompile(`^doc:(\d+)(?:\s|$)`)

// WikiSourceDocID is the document a source cites, 0 when it cites none.
func WikiSourceDocID(source string) int64 {
	m := docSourceRe.FindStringSubmatch(strings.TrimSpace(source))
	if m == nil {
		return 0
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)
	return id
}

// WikiPagesCitingDocument lists owner's pages with a source citing document
// id, most recently written first.
func (db *DB) WikiPagesCitingDocument(owner string, id int64) ([]*model.WikiPage, error) {
	exact := fmt.Sprintf(`%%"doc:%d"%%`, id)
	more := fmt.Sprintf(`%%"doc:%d %%`, id)
	return db.queryWikiPages(`SELECT `+wikiColumns+` FROM wiki_pages
		WHERE owner_user_id = ? AND (sources LIKE ? OR sources LIKE ?)
		ORDER BY updated_at DESC, id DESC`, owner, exact, more)
}
